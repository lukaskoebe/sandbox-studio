// Package runtime wraps the microsandbox Go SDK. Nothing else in Studio imports the SDK,
// so upgrades and API churn stay contained here.
package runtime

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	goruntime "runtime"
	"strconv"
	"strings"
	"sync"
	"time"

	msb "github.com/superradcompany/microsandbox/sdk/go"

	"github.com/lukaskoebe/sandbox-studio/internal/agentproto"
	"github.com/lukaskoebe/sandbox-studio/internal/templateimage"
)

// Status is the runtime state of a sandbox VM.
type Status string

// Runtime states. StatusAbsent means no VM exists for the name. StatusSuspended is msb's
// "paused": the VM process, its memory, disks and network stay, but its vCPUs don't run.
const (
	StatusAbsent    Status = "absent"
	StatusCreated   Status = "created"
	StatusStarting  Status = "starting"
	StatusRunning   Status = "running"
	StatusDraining  Status = "draining"
	StatusSuspended Status = "suspended"
	StatusStopped   Status = "stopped"
	StatusCrashed   Status = "crashed"
)

// statusOf maps an SDK state to Studio's.
func statusOf(s msb.SandboxStatus) Status {
	if s == msb.SandboxStatusPaused {
		return StatusSuspended
	}
	return Status(s)
}

// Options configure every sandbox Studio creates.
type Options struct {
	Image    string // OCI reference of the base image
	GuestDir string // host directory mounted read-only at /opt/studio
	// BeforeBoot, if set, runs before a sandbox VM is created or started, when Studio may
	// change GuestDir's files that no VM holds.
	BeforeBoot func(context.Context)
	// Log, if set, hears of VMs Studio had to force off; see endStuckDrain.
	Log *slog.Logger
}

// Spec is the per-sandbox configuration.
type Spec struct {
	CPUs         uint8
	MemoryMiB    uint32
	MaxMemoryMiB uint32
	WorkspaceMiB uint32
	DockerMiB    uint32
	// HomeMiB is the size of the owned disk mounted at /home/agent; 0 leaves the home on
	// the root disk (browser and template build VMs).
	HomeMiB uint32
	// RootMiB is the size of the root disk, what the VM writes outside its volumes; 0 for
	// msb's own size, DefaultRootMiB.
	RootMiB uint32
	// NestedVirt lets the VM run VMs of its own; see NestedVirt for the hosts that can.
	NestedVirt bool
	// Image selects a private, environment-scoped image source for internal
	// builder VMs. It is host-side SDK configuration and is never serialized.
	Image *ImageSource `json:"-"`
	// BaseImage replaces Options.Image for this sandbox: the browser VM runs the browser
	// image. Image wins over it.
	BaseImage string `json:"-"`
	Egress    Egress
	// Progress, if set, receives the creation's phases as they start. It must not block.
	Progress func(Progress) `json:"-"`
}

// ImageSource contains host-side credentials and a private immutable image
// reference. Its fields must never be serialized into guest or job data.
type ImageSource struct {
	Reference string `json:"-"`
	Username  string `json:"-"`
	Password  string `json:"-"`
}

// Egress routes a sandbox's traffic through Studio: DNS to its own resolver, and every
// TCP connection through the SOCKS5 gateway, which asks the network rules.
type Egress struct {
	Nameserver  string // host address of the sandbox's resolver
	Proxy       string // host address of the gateway
	User        string // the gateway user name
	PasswordEnv string // the Studio environment variable holding the gateway password
}

// Runtime creates and controls sandbox VMs.
type Runtime struct {
	opts Options

	runMu      sync.Mutex
	runSlots   map[string]*runTask // keyed by owned VM name
	runBackend runBackend
	runLimits  runLimits

	drainMu    sync.Mutex
	drainSince map[string]time.Time // keyed by VM name: see drainStart
}

// guestShutdownExecTimeout allows the guest's three sequential 20-second service-stop
// windows, its 5-second margin, and time for msb to start and return the command.
const guestShutdownExecTimeout = 70 * time.Second

// New returns a runtime with the given options.
func New(opts Options) *Runtime { return &Runtime{opts: opts} }

func (r *Runtime) beforeBoot(ctx context.Context) {
	if r.opts.BeforeBoot != nil {
		r.opts.BeforeBoot(ctx)
	}
}

// BaseReference returns the configured OCI image reference used for new VMs.
func (r *Runtime) BaseReference() string {
	if r == nil {
		return ""
	}
	return r.opts.Image
}

// TargetPlatform returns the supported Linux host platform, or an empty string
// when this host architecture is not supported by the runtime.
func (r *Runtime) TargetPlatform() string {
	if r == nil {
		return ""
	}
	switch goruntime.GOARCH {
	case "amd64", "arm64":
		return "linux/" + goruntime.GOARCH
	default:
		return ""
	}
}

// Create creates and boots a detached sandbox VM. agentSocket is the host Unix socket
// that the guest agent reaches over vsock.
func (r *Runtime) Create(ctx context.Context, name string, spec Spec, agentSocket string, labels map[string]string) error {
	return r.create(ctx, name, spec, agentSocket, labels, true)
}

// egressNetwork is the network of a sandbox's VM. Only DNS to the host and TCP to public
// addresses leave the guest, and the TCP goes through the gateway. UDP and ICMP would bypass it;
// QUIC falls back to TCP.
//
// TCP to port 53 of a public address is denied, ahead of the rule that allows the rest: msb
// answers port 53 itself, and a query to a resolver the guest picked (dig +tcp @1.1.1.1) it sends
// there directly if the rules allow the address, past the sandbox's resolver and the gateway.
// msb takes the first rule that matches.
//
// microsandbox's own rebind protection is off: with it, 0.8 answers every name under .local with
// NXDOMAIN before the sandbox's resolver hears of it, so .local hosts behind a VPN on the local
// network list could not be looked up (RefusesLocalNames). The sandbox's resolver is Studio's
// and the only one a VM reaches, and it keeps private answers from a sandbox itself
// (gateway/dns.go).
func egressNetwork(egress Egress) *msb.NetworkConfig {
	rebind := false
	return &msb.NetworkConfig{
		Rules: []msb.PolicyRule{
			msb.Rule.AllowDNS(),
			{Action: msb.PolicyActionDeny, Direction: msb.PolicyDirectionEgress, Destination: "public", Protocols: []msb.PolicyProtocol{msb.PolicyProtocolTCP}, Port: "53"},
			{Action: msb.PolicyActionAllow, Direction: msb.PolicyDirectionEgress, Destination: "public", Protocols: []msb.PolicyProtocol{msb.PolicyProtocolTCP}},
		},
		DefaultEgress:  msb.PolicyActionDeny,
		DefaultIngress: msb.PolicyActionAllow,
		DNS:            &msb.DNSConfig{Nameservers: []string{egress.Nameserver}, RebindProtection: &rebind},
	}
}

// CreateForTransfer creates a detached sandbox VM like Create, but in transfer mode: it
// does not run `studio-agent boot`, so no services and no agent run. Boot starts them
// later. The network and egress configuration is the same as Create's.
func (r *Runtime) CreateForTransfer(ctx context.Context, name string, spec Spec, agentSocket string, labels map[string]string) error {
	return r.create(ctx, name, spec, agentSocket, labels, false)
}

func (r *Runtime) create(ctx context.Context, name string, spec Spec, agentSocket string, labels map[string]string, bootGuest bool) error {
	r.beforeBoot(ctx)
	imageOptions, err := privateImageSourceOptions(spec.Image)
	if err != nil {
		return fmt.Errorf("create sandbox: %w", err)
	}
	maxCPUs, maxMemoryMiB := bootCapacity(spec.CPUs, spec.MemoryMiB, spec.MaxMemoryMiB)
	network := egressNetwork(spec.Egress)
	proxy := msb.SOCKS5Proxy(spec.Egress.Proxy).Credentials(spec.Egress.User, msb.SecretSourceEnv(spec.Egress.PasswordEnv))
	image := r.opts.Image
	if spec.BaseImage != "" {
		image = spec.BaseImage
	}
	mounts := map[string]msb.MountConfig{
		WorkspacePath: msb.Mount.Owned(msb.OwnedVolumeOptions{Kind: msb.VolumeKindDisk, SizeMiB: spec.WorkspaceMiB}),
		DockerPath:    msb.Mount.Owned(msb.OwnedVolumeOptions{Kind: msb.VolumeKindDisk, SizeMiB: spec.DockerMiB}),
		"/opt/studio": msb.Mount.Bind(r.opts.GuestDir, msb.MountOptions{Readonly: true}),
	}
	if spec.HomeMiB > 0 {
		mounts[HomePath] = msb.Mount.Owned(msb.OwnedVolumeOptions{Kind: msb.VolumeKindDisk, SizeMiB: spec.HomeMiB})
	}
	options := []msb.SandboxOption{
		msb.WithImage(image),
		msb.WithCPUs(spec.CPUs),
		msb.WithMaxCPUs(maxCPUs),
		msb.WithMemory(spec.MemoryMiB),
		msb.WithMaxMemory(maxMemoryMiB),
		msb.WithHostname(hostname(labels["studio.sandbox-name"])),
		msb.WithMounts(mounts),
		msb.WithShell(loginShellPath),
		msb.WithVsock(msb.VsockRoute{HostSocket: agentSocket, Port: agentproto.VsockPort}),
		msb.WithNetwork(network),
		msb.WithProxy(proxy),
		msb.WithLabels(labels),
		msb.WithDetached(),
	}
	if spec.RootMiB > 0 {
		options = append(options, msb.WithRootDisk(msb.RootDisk.Managed(spec.RootMiB)))
	}
	if spec.NestedVirt {
		options = append(options, msb.WithNestedVirt(true))
	}
	options = append(options, imageOptions...)
	report := func(p Progress) {
		if spec.Progress != nil {
			spec.Progress(p)
		}
	}
	report(Progress{Phase: PhasePull})
	events, results := createSandboxWithProgress(ctx, name, options...)
	var counter pullCounter
	for e := range events {
		if p, ok := counter.observe(e); ok {
			report(p)
		}
	}
	result, ok := <-results
	if !ok {
		return errors.New("create sandbox: microsandbox returned no result")
	}
	sb := result.Sandbox
	if result.Err != nil {
		_ = release(ctx, sb)
		return fmt.Errorf("create sandbox: %w", explainPull(ctx, result.Err))
	}
	if sb == nil {
		return errors.New("create sandbox: microsandbox returned no sandbox")
	}
	r.drainEnd(name) // a VM of the name before was gone, and its drain with it
	if !bootGuest {
		return release(ctx, sb)
	}
	report(Progress{Phase: PhaseBoot})
	return errors.Join(boot(ctx, sb), release(ctx, sb))
}

// privateImageSourceOptions validates and translates private registry
// credentials into SDK host options. It never puts credentials in guest env,
// vsock, or an error message.
func privateImageSourceOptions(source *ImageSource) ([]msb.SandboxOption, error) {
	if source == nil {
		return nil, nil
	}
	if err := validatePrivateImageSource(*source); err != nil {
		return nil, err
	}
	return []msb.SandboxOption{
		msb.WithImage(source.Reference),
		msb.WithRegistryAuth(msb.RegistryAuth{Username: source.Username, Password: source.Password}),
		msb.WithRegistryInsecure(),
		msb.WithPullPolicy(msb.PullPolicyIfMissing),
	}, nil
}

func validatePrivateImageSource(source ImageSource) error {
	if source.Password == "" {
		return errors.New("private image source credentials are required")
	}
	if !validImageSourceID(source.Username) {
		return errors.New("private image source has invalid environment scope")
	}
	if strings.TrimSpace(source.Reference) != source.Reference || strings.ContainsAny(source.Reference, "\\?# \t\r\n") {
		return errors.New("private image reference is not canonical")
	}
	authority, imagePath, ok := strings.Cut(source.Reference, "/")
	if !ok {
		return errors.New("private image reference is not canonical")
	}
	host, port, err := net.SplitHostPort(authority)
	if err != nil {
		return errors.New("private image reference is not a loopback registry address")
	}
	address := net.ParseIP(host)
	if address == nil || address.To4() == nil || !address.IsLoopback() || host != address.String() {
		return errors.New("private image reference is not a canonical IPv4 loopback address")
	}
	portNumber, err := strconv.ParseUint(port, 10, 16)
	if err != nil || portNumber == 0 || strconv.FormatUint(portNumber, 10) != port {
		return errors.New("private image reference has an invalid registry port")
	}

	parts := strings.Split(imagePath, "/")
	if len(parts) != 3 || parts[0] != "studio" || !validImageSourceID(parts[1]) || parts[1] != source.Username {
		return errors.New("private image reference has invalid environment scope")
	}
	repository, digest, ok := strings.Cut(parts[2], "@")
	if !ok || (repository != "base" && !validImageSourceID(repository)) || !templateimage.ValidDigest(digest) {
		return errors.New("private image reference must be a digest-pinned Studio image")
	}
	return nil
}

func validImageSourceID(id string) bool {
	if len(id) != 13 {
		return false
	}
	for i := 0; i < len(id); i++ {
		if (id[i] < 'a' || id[i] > 'z') && (id[i] < '2' || id[i] > '7') {
			return false
		}
	}
	return true
}

// Start boots a stopped sandbox in detached mode.
func (r *Runtime) Start(ctx context.Context, name string) error {
	r.beforeBoot(ctx)
	sb, err := r.startVM(ctx, name)
	if err != nil {
		return moveError(catalogError(err))
	}
	return errors.Join(boot(ctx, sb), release(ctx, sb))
}

// StartForTransfer starts a stopped sandbox in transfer mode, without its services.
func (r *Runtime) StartForTransfer(ctx context.Context, name string) error {
	r.beforeBoot(ctx)
	sb, err := r.startVM(ctx, name)
	if err != nil {
		return moveError(catalogError(err))
	}
	return release(ctx, sb)
}

// startDetached is startSandboxDetached, which a test replaces.
var startDetached = startSandboxDetached

// startVM starts the stopped VM name, detached. Once it runs, the drain of its last stop is
// over: a later stop counts from its own request, with the whole stuckAfter grace.
func (r *Runtime) startVM(ctx context.Context, name string) (*msb.Sandbox, error) {
	sb, err := startDetached(ctx, name)
	if err == nil {
		r.drainEnd(name)
	}
	return sb, err
}

// ImageOf returns the OCI reference of the image a VM was made from, as msb's catalog has it.
func (r *Runtime) ImageOf(ctx context.Context, name string) (string, error) {
	h, err := lookup(ctx, name)
	if err != nil {
		return "", err
	}
	defer func() { _ = release(ctx, h) }()
	cfg, err := h.Config(ctx)
	if err != nil {
		return "", err
	}
	return imageReference(cfg.Spec.Image)
}

// Boot starts the services of a running sandbox that was created or started in
// transfer mode.
func (r *Runtime) Boot(ctx context.Context, name string) error {
	sb, err := connectRunning(ctx, name)
	if err != nil {
		return catalogError(err)
	}
	return errors.Join(boot(ctx, sb), release(ctx, sb))
}

// AgentPath is the agent's path in the guest, under Options.GuestDir.
const AgentPath = "/opt/studio/bin/studio-agent"

// loginShellPath is what an SSH session runs, also under Options.GuestDir (agentbin.Install).
// msb reads it from the VM's config, so a VM keeps the shell it was created with.
const loginShellPath = "/opt/studio/bin/login-shell"

// boot starts the guest's services. Sandboxes have no init system, so that microsandbox
// can freeze all of their processes; see guest.Boot.
func boot(ctx context.Context, sb *msb.Sandbox) error {
	out, err := agentExec(ctx, sb, []string{"boot"}, msb.WithExecUser("root"), msb.WithExecTimeout(30*time.Second))
	if err != nil {
		return fmt.Errorf("boot guest: %w", err)
	}
	if !out.Success() {
		return fmt.Errorf("boot guest: exit code %d: %s", out.ExitCode(), strings.TrimSpace(out.Stderr()))
	}
	return nil
}

// Stop shuts a sandbox down gracefully: the guest stops Docker and its containers before
// the VM goes down.
func (r *Runtime) Stop(ctx context.Context, name string) error {
	return r.stop(ctx, name, true)
}

func (r *Runtime) stop(ctx context.Context, name string, graceful bool) error {
	h, err := lookup(ctx, name)
	if err != nil {
		if msb.IsKind(err, msb.ErrSandboxNotFound) {
			return nil
		}
		return catalogError(err)
	}
	defer func() { _ = release(ctx, h) }()
	s, err := statusNow(ctx, h)
	if err != nil {
		return catalogError(err)
	}
	if s == StatusStopped || s == StatusCrashed || s == StatusCreated {
		r.drainEnd(name)
		return nil
	}
	if s == StatusDraining && graceful {
		// An earlier stop asked already and timed out, or another one waits for it now.
		return catalogError(r.endDrain(ctx, h, name, r.drainStart(name), errStillDraining))
	}
	if s != StatusDraining {
		r.drainEnd(name)
	}
	if s == StatusSuspended {
		// A paused guest can't run the shutdown or answer msb's stop request, so it is
		// resumed first and then stopped like a running one.
		if err := h.Resume(ctx); err != nil {
			return fmt.Errorf("resume suspended sandbox before stopping: %w", err)
		}
		s = StatusRunning
	}
	var shutdownErr error
	if graceful && s == StatusRunning {
		// Best effort: report a graceful shutdown failure, but still stop the VM below.
		shutdownErr = shutdownGuest(ctx, h)
	}
	since := r.drainStart(name)
	stopErr := h.Stop(ctx, msb.WithStopTimeout(30*time.Second))
	if graceful && msb.IsKind(stopErr, msb.ErrSandboxStopTimedOut) {
		stopErr = r.endDrain(ctx, h, name, since, stopErr)
	}
	if stopErr == nil {
		r.drainEnd(name)
	}
	return catalogError(errors.Join(shutdownErr, stopErr))
}

// endDrain ends name's drain with endStuckDrain, and says so when it had to kill the VM.
func (r *Runtime) endDrain(ctx context.Context, h *msb.Sandbox, name string, since time.Time, timedOut error) error {
	killed, err := endStuckDrain(ctx, msbDraining{h}, since, timedOut)
	if err == nil {
		r.drainEnd(name)
	}
	if killed && r.opts.Log != nil {
		r.opts.Log.Warn("forced a VM off after its graceful stop hung",
			"vm", name, "draining", time.Since(since).Round(time.Second).String())
	}
	return err
}

// shutdownGuest runs the guest's shutdown in the running VM h names.
func shutdownGuest(ctx context.Context, h *msb.Sandbox) error {
	out, err := agentExec(ctx, h, []string{"shutdown"},
		msb.WithExecUser("root"), msb.WithExecTimeout(guestShutdownExecTimeout))
	switch {
	case err != nil:
		return fmt.Errorf("run graceful guest shutdown: %w", err)
	case out == nil:
		return errors.New("run graceful guest shutdown: SDK returned no command result")
	case !out.Success():
		return fmt.Errorf("run graceful guest shutdown: exit code %d: %s", out.ExitCode(), strings.TrimSpace(out.Stderr()))
	}
	return nil
}

// Pause suspends a running sandbox in place: its vCPUs stop, while the VM process, its
// memory, disks, network and egress configuration stay as they are. It needs no snapshot
// or restore. Guest flush "auto" skips the optional filesystem writeback, which a pause
// that is never captured doesn't need. A paused VM does not survive a host reboot.
func (r *Runtime) Pause(ctx context.Context, name string) error {
	h, err := lookup(ctx, name)
	if err != nil {
		return catalogError(err)
	}
	defer func() { _ = release(ctx, h) }()
	// The handle carries the VM's identity, so a VM replaced under the same name is refused.
	err = h.PauseWithGuestFlush(ctx, msb.GuestFlushAuto)
	// msb checks its install lease on every pause.
	forgetOnRefusal(err)
	return err
}

// Resume continues a paused sandbox; msb corrects the guest's wall clock first.
func (r *Runtime) Resume(ctx context.Context, name string) error {
	h, err := lookup(ctx, name)
	if err != nil {
		return catalogError(err)
	}
	defer func() { _ = release(ctx, h) }()
	return h.Resume(ctx)
}

// Remove stops and deletes a sandbox and its owned disks. Missing sandboxes are fine.
//
// A VM whose start just failed can still be letting go of its sandbox when Remove runs: msb
// then keeps the half-made record ("Sandbox creation or restore has not finished") and
// refuses to remove it while the VM's process holds it. So a removal msb refuses because the
// sandbox still runs is tried again for a while, killing the VM first, as `msb remove --force`
// does; a record left behind would hold the disks and block msb self repair.
//
// A VM that holds disks another VM handed over is refused (ErrDisksHandedOver) until
// UndoHandOver or FinishHandOver settles them.
func (r *Runtime) Remove(ctx context.Context, name string) error {
	if handedOver(name) {
		return fmt.Errorf("remove %s: %w", name, ErrDisksHandedOver)
	}
	err := r.stop(ctx, name, false)
	for try := 0; ; try++ {
		if err == nil {
			err = removeSandbox(ctx, name)
			if err != nil && msb.IsKind(err, msb.ErrSandboxNotFound) {
				return nil
			}
		}
		if err == nil || !stillHeld(err) || try == len(removeBackoff) {
			return catalogError(err)
		}
		select {
		case <-ctx.Done():
			return catalogError(errors.Join(err, ctx.Err()))
		case <-time.After(removeBackoff[try]):
		}
		err = r.kill(ctx, name)
	}
}

// removeBackoff is how long Remove waits before each new try on a sandbox msb still holds.
var removeBackoff = []time.Duration{500 * time.Millisecond, time.Second, 2 * time.Second, 4 * time.Second, 8 * time.Second}

// stillHeld reports whether msb refused to stop or remove a sandbox because something still
// holds it: its VM process, a start or a create that hasn't let go yet, or a busy catalog.
func stillHeld(err error) bool {
	if msb.IsKind(err, msb.ErrSandboxStillRunning) || msb.IsKind(err, msb.ErrSandboxStopTimedOut) || catalogBusy(err) {
		return true
	}
	msg := strings.ToLower(err.Error())
	for _, held := range []string{"still running", "still owns", "startup cleanup pending", "may still be live", "status is running", "status is starting", "status is draining"} {
		if strings.Contains(msg, held) {
			return true
		}
	}
	return false
}

// kill force-stops name unless msb has it stopped already.
func (r *Runtime) kill(ctx context.Context, name string) error {
	h, err := lookup(ctx, name)
	if err != nil {
		if msb.IsKind(err, msb.ErrSandboxNotFound) {
			return nil
		}
		return err
	}
	defer func() { _ = release(ctx, h) }()
	s, err := statusNow(ctx, h)
	if err != nil {
		return err
	}
	switch s {
	case StatusStopped, StatusCrashed, StatusCreated:
		return nil
	}
	return h.Kill(ctx, msb.WithKillTimeout(10*time.Second))
}

// Status returns the runtime state of name.
//
// msb's catalog is busy now and then while another sandbox starts, stops or checkpoints, so a
// busy catalog is tried again shortly, and then read through the list call, which fails less
// often.
func (r *Runtime) Status(ctx context.Context, name string) (Status, error) {
	var err error
	for try := 0; ; try++ {
		var s Status
		s, err = statusOf1(ctx, name)
		if err == nil {
			return s, nil
		}
		if msb.IsKind(err, msb.ErrSandboxNotFound) {
			return StatusAbsent, nil
		}
		if !catalogBusy(err) || try == len(busyBackoff) {
			break
		}
		select {
		case <-ctx.Done():
			return "", ctx.Err()
		case <-time.After(busyBackoff[try]):
		}
	}
	if catalogBusy(err) {
		if all, lerr := r.Statuses(ctx, name); lerr == nil {
			if st, ok := all[name]; ok {
				return st, nil
			}
		}
	}
	return "", catalogError(err)
}

// statusOf1 looks the VM name up and returns its state.
func statusOf1(ctx context.Context, name string) (Status, error) {
	h, err := lookup(ctx, name)
	if err != nil {
		return "", err
	}
	defer func() { _ = release(ctx, h) }()
	return statusNow(ctx, h)
}

// busyBackoff is how long Status waits before each new try on a busy catalog.
var busyBackoff = []time.Duration{50 * time.Millisecond, 150 * time.Millisecond, 400 * time.Millisecond}

// catalogBusy reports whether msb failed because another writer held its database: SQLite's
// "database is locked" or "database table is locked", or its connection pool waiting too long.
func catalogBusy(err error) bool {
	msg := strings.ToLower(err.Error())
	for _, busy := range []string{"database is locked", "table is locked", "sqlite_busy", "pool timed out"} {
		if strings.Contains(msg, busy) {
			return true
		}
	}
	return false
}

// Statuses returns the state of every sandbox whose name starts with prefix.
func (r *Runtime) Statuses(ctx context.Context, prefix string) (map[string]Status, error) {
	out := map[string]Status{}
	var cursor *string
	for {
		opts := []msb.SandboxListOption{msb.WithListLimit(100)}
		if cursor != nil {
			opts = append(opts, msb.WithListCursor(*cursor))
		}
		page, err := listSandboxes(ctx, opts...)
		if err != nil {
			return nil, catalogError(err)
		}
		var failed error
		for _, h := range page.Sandboxes {
			if failed == nil && strings.HasPrefix(h.Name(), prefix) {
				var s Status
				if s, failed = statusNow(ctx, h); failed == nil {
					out[h.Name()] = s
				} else if msb.IsKind(failed, msb.ErrSandboxNotFound) {
					failed = nil // removed since the list
				}
			}
			_ = h.Close()
		}
		if failed != nil {
			return nil, catalogError(failed)
		}
		if page.NextCursor == nil || *page.NextCursor == "" {
			return out, nil
		}
		cursor = page.NextCursor
	}
}

// IsRunning reports whether s is a state in which the guest can be reached.
func (s Status) IsRunning() bool { return s == StatusRunning || s == StatusStarting }

// ErrInvalidName is returned for sandbox names that can't be used as hostnames.
var ErrInvalidName = errors.New("sandbox names use lowercase letters, digits and dashes (max 40)")

// ValidName checks a user-facing sandbox name.
func ValidName(name string) error {
	if name == "" || len(name) > 40 || name[0] == '-' || name[len(name)-1] == '-' {
		return ErrInvalidName
	}
	for _, r := range name {
		if (r < 'a' || r > 'z') && (r < '0' || r > '9') && r != '-' {
			return ErrInvalidName
		}
	}
	return nil
}

func hostname(name string) string {
	if ValidName(name) != nil {
		return "sandbox"
	}
	return name
}
