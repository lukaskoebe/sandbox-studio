// Package sandboxes manages sandbox lifecycles: catalog records, VMs and agent channels.
package sandboxes

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	goruntime "runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/lukaskoebe/sandbox-studio/internal/agentchan"
	"github.com/lukaskoebe/sandbox-studio/internal/agentproto"
	"github.com/lukaskoebe/sandbox-studio/internal/events"
	"github.com/lukaskoebe/sandbox-studio/internal/paths"
	"github.com/lukaskoebe/sandbox-studio/internal/resources"
	"github.com/lukaskoebe/sandbox-studio/internal/runtime"
	"github.com/lukaskoebe/sandbox-studio/internal/store"
	"github.com/lukaskoebe/sandbox-studio/internal/templateimage"
	"github.com/lukaskoebe/sandbox-studio/internal/templateregistry"
	"github.com/lukaskoebe/sandbox-studio/internal/templatespec"
)

// ErrInvalidSpec remains the manager-facing alias used by API error mapping.
var ErrInvalidSpec = resources.ErrInvalid

// VMPrefix prefixes every microsandbox VM name Studio owns.
const VMPrefix = "ss-"

// Defaults for new sandboxes.
const (
	DefaultCPUs         = resources.DefaultCPUs
	DefaultMemoryMiB    = resources.DefaultMemoryMiB
	DefaultWorkspaceMiB = resources.DefaultWorkspaceMiB
	DefaultDockerMiB    = resources.DefaultDockerMiB
	DefaultHomeMiB      = resources.DefaultHomeMiB
)

// Manager coordinates the catalog, the runtime, the agent hub and the network gateway.
type Manager struct {
	Store     *store.Store
	Runtime   SandboxRuntime
	Templates interface {
		Resolve(context.Context, string, string) (templateregistry.Reference, error)
	}
	Hub    *agentchan.Hub
	Egress Egress
	CA     interface {
		CertPEM(ctx context.Context, envID string) ([]byte, error)
	}
	Secrets interface {
		Env(ctx context.Context, sb store.Sandbox) (map[string]string, error)
	}
	Paths paths.Paths
	Log   *slog.Logger
	// Builds builds the templates of imported sandboxes; nil disables template imports.
	Builds Builds
	// Forget removes host-side state kept for a sandbox elsewhere (git staging repos) once
	// it is deleted; nil keeps none.
	Forget func(envID, id string) error
	// KilledForMemory, if set, reports whether an out-of-memory killer of the host ended the VM
	// vm since then.
	KilledForMemory func(ctx context.Context, vm string, since time.Time) bool
	// VMsChanged, if set, is called after a rebase, a disk resize or a repair gave a sandbox a
	// new VM record, for a backup of msb's catalog with it.
	VMsChanged func()
	// Bus, if set, gets an events.TopicSandboxes notice whenever a sandbox changes: its
	// lifecycle, checkpoints, rebases, forks or history.
	Bus *events.Bus
	// BaseImage is the default image new sandboxes get, the runtime's, and BaseVersion the
	// Studio release that brought it. A sandbox on another base is outdated; empty knows none.
	BaseImage   string
	BaseVersion string
	// Transfers, if set, takes the archives source VMs upload to TransferHost when a fork, a
	// rebase or a disk resize copies their disks; without it they go over msb exec.
	Transfers *Transfers
	// DisksEvery is how often WatchDisks asks the guests how full their disks are; 0 is a
	// minute.
	DisksEvery time.Duration
	// NestedVirt says whether the host can give a VM nested virtualization, and why not when it
	// can't; nil can't.
	NestedVirt func(context.Context) (bool, string)
	// ForkSignInKept, if set, is told of a fork whose copy of Claude Code's sign-in the guest
	// couldn't be asked to delete: the fork may still hold the sign-in of the computer it
	// was made from (internal/claudesub puts a card on Home).
	ForkSignInKept func(ctx context.Context, fork store.Sandbox, err error)
	// LowDisk, if set, warns that what writes a lot to the host disk goes ahead while it is
	// low (hostdisk.Watch.Warn).
	LowDisk func(what string)
	// HostMemory, if set, is the host's memory in bytes: starting a computer that takes the
	// running VMs past resources.MemoryShare of it answers with a MemoryWarning.
	HostMemory func() (uint64, error)
	// RoomForNew, if set, refuses a new computer (a create, a fork, an import) when the host's
	// disk is nearly full (hostdisk.Watch.RoomForNew); running computers keep going.
	RoomForNew func() error
	// StorageEvery is how long views trust what msb last said of the layout of the VMs' disks;
	// 0 is 30 seconds. A move, or a start refused for the layout, asks again at once.
	StorageEvery time.Duration

	opsMu sync.Mutex
	ops   map[string]*operation // sandbox ID → its create or fork; see progress.go
	// copySlot lets one rebase or disk resize copy at a time; see waitForCopy.
	copySlotOnce sync.Once
	copySlot     chan struct{}
	// storage is the VMs whose disks msb has yet to move; see movedisks.go.
	storage storageStates
	// localNames caches which VMs can't look up the names under .local their environment lists.
	localNames localNames
	// browserKept has the IDs of the browser VMs that couldn't be made again since Studio
	// started (renewBrowser).
	browserKept sync.Map
	// browserNarrow has those that couldn't get more CPUs (widenBrowser).
	browserNarrow sync.Map

	configuring sync.Map // sandbox ID → chan struct{}, see Configure
	claude      claudeInstalls
	// harnessUpdates are the computers Studio updates a harness in by itself (harnessupdate.go).
	harnessUpdates harnessUpdating
	signIns        claudeSignIns
	autoFailed     sync.Map // sandbox ID → when its scheduled checkpoint last failed, see scheduledCheckpoint
	tasksDone      sync.Map // sandbox ID → when its newest task that changed files ended, see TaskDone
	lowDisks       sync.Map // sandbox ID → its nearly full []agentproto.Disk, see WatchDisks
	kickOnce       sync.Once
	kick           chan struct{} // see scheduleKick
	harness        harnessConfigs
	credentials    harnessConfigs // the files and environment of credentials (internal/credentials)
	system         atomic.Pointer[SystemConfig]
	// sandbox ID → *sync.Mutex held by lifecycle changes, see tryMutation. Entries stay for
	// the Manager's lifetime so a deleted sandbox's lock can't be swapped under a holder.
	mutating sync.Map
	// mutations counts the mutations held now, for Busy.
	mutations atomic.Int64
	held      sync.Map // sandbox ID → int of its mutations held now, see stopRequested
	stops     stopMarks

	terminals  terminalWatch // see WatchTerminals
	activity   activityLog   // see CountPreview and noteOutput
	imports    importState
	importPoll time.Duration                // build status poll interval; 0 means 1s
	diskFree   func(string) (uint64, error) // overrides the free-disk probe in tests
}

// SandboxRuntime is the runtime surface the manager needs. Keeping it narrow makes
// lifecycle transitions testable without an SDK or host runtime.
type SandboxRuntime interface {
	Create(context.Context, string, runtime.Spec, string, map[string]string) error
	Start(context.Context, string) error
	Stop(context.Context, string) error
	Pause(context.Context, string) error
	Resume(context.Context, string) error
	Resize(context.Context, string, runtime.Size) (runtime.Resized, error)
	// GrowRootDisk enlarges the VM's root disk in place, or leaves one that has the size.
	GrowRootDisk(ctx context.Context, name string, sizeMiB uint32) error
	Remove(context.Context, string) error
	Status(context.Context, string) (runtime.Status, error)
	Statuses(context.Context, string) (map[string]runtime.Status, error)
	CreateCheckpoint(context.Context, string, string, string) error
	RemoveCheckpoint(context.Context, string, string) error
	CheckpointRestoreSupported() bool
	RestoreCheckpoint(context.Context, string, string, string, runtime.Egress) error
}

// Egress is the host side of sandbox networking (internal/gateway).
type Egress interface {
	// Attach prepares a sandbox's resolver and gateway credentials. It must run before its
	// VM is created or started.
	Attach(sb store.Sandbox) (runtime.Egress, error)
	// Detach releases them when the sandbox is deleted.
	Detach(sandboxID string)
}

// View is a sandbox as shown to clients: catalog record plus live state.
type View struct {
	store.Sandbox
	Status                     runtime.Status    `json:"status" enum:"absent,created,starting,running,draining,suspended,stopped,crashed,creating,failed" doc:"The VM's runtime status; creating or failed while a create or fork runs or after it failed"`
	CheckpointRestoreSupported bool              `json:"checkpointRestoreSupported"`
	Agent                      *AgentInfo        `json:"agent,omitempty"`
	Progress                   *Progress         `json:"progress,omitempty" doc:"The create or fork that runs or failed"`
	TemplateName               string            `json:"templateName,omitempty" doc:"The display name of the template the sandbox runs, such as node-22+python-3.13@2"`
	ForkOf                     string            `json:"forkOf,omitempty" doc:"The ID of the sandbox this one was forked from, which it can be merged back into"`
	BaseVersion                string            `json:"baseVersion,omitempty" doc:"The Studio release whose base image the sandbox runs, such as v0.6.1; absent when unknown or for a template's base"`
	BaseOutdated               bool              `json:"baseOutdated,omitempty" doc:"Whether the sandbox runs an older base image than new sandboxes get; a rebase onto the current base, or onto its template rebuilt on it, brings it up to date"`
	LowDisks                   []agentproto.Disk `json:"lowDisks,omitempty" doc:"The sandbox's disks that are nearly full, as its guest said within the last minute while a tab was open; absent when none is"`
	Repairable                 bool              `json:"repairable,omitempty" doc:"With status absent: microsandbox lost the record of the sandbox's VM but its disks are still on hand, so repairSandboxVM can give it a new record and start it"`
	OldDiskLayout              bool              `json:"oldDiskLayout,omitempty" doc:"microsandbox keeps the sandbox's disks in its layout from before 0.7.12 and won't start or copy the sandbox until moveSandboxDisks moves them; a running one runs as the older microsandbox started it"`
	MemoryWarning              string            `json:"memoryWarning,omitempty" doc:"Set in the answer to a start, create or fork that takes the running VMs past 90% of the host's memory: how much they take. Studio starts it anyway"`
	StopReason                 string            `json:"stopReason,omitempty" enum:"unexpected,memory" doc:"Why a stopped sandbox stopped, when neither the user nor Studio stopped it: unexpectedly, or memory: the machine Studio runs on ran out of memory and its out-of-memory killer ended the VM. Absent once it runs again, or after a restart of Studio"`
	LocalNamesRefused          bool              `json:"localNamesRefused,omitempty" doc:"The environment's local network list has a name under .local, and the sandbox's VM can't look such names up: it was made by Studio 0.38 or older, or forked or restored from one that was. A rebase or a disk resize gives it a VM that can"`
}

// AgentInfo describes a connected guest agent.
type AgentInfo struct {
	Version string `json:"version"`
	Arch    string `json:"arch"`
}

// CreateRequest describes a new sandbox; zero values take the defaults.
type CreateRequest struct {
	Name         string `json:"name"`
	CPUs         int    `json:"cpus,omitempty"`
	MemoryMiB    int    `json:"memoryMiB,omitempty"`
	MaxMemoryMiB int    `json:"maxMemoryMiB,omitempty"`
	WorkspaceMiB int    `json:"workspaceMiB,omitempty"`
	DockerMiB    int    `json:"dockerMiB,omitempty"`
	HomeMiB      int    `json:"homeMiB,omitempty" doc:"The size of the home disk at /home/agent; 4096 when omitted"`
	TeammateID   string `json:"teammateId,omitempty" doc:"The teammate that owns the sandbox; omit for an unowned sandbox"`
	NestedVirt   bool   `json:"nestedVirt,omitempty" doc:"Let the VM run VMs of its own (nested virtualization); refused on a host without it, see getNestedVirt"`
}

// ErrNoNestedVirt means the host can't give a VM nested virtualization; the error says why.
var ErrNoNestedVirt = errors.New("this computer can't give a sandbox nested virtualization")

// NestedVirtSupport says whether the host can give a VM nested virtualization, and why not
// when it can't.
func (m *Manager) NestedVirtSupport(ctx context.Context) (bool, string) {
	if m.NestedVirt == nil {
		return false, "This Studio can't give a sandbox nested virtualization."
	}
	return m.NestedVirt(ctx)
}

// checkNestedVirt refuses nested virtualization, when want asks for it, on a host without it.
func (m *Manager) checkNestedVirt(ctx context.Context, want bool) error {
	if !want {
		return nil
	}
	if ok, why := m.NestedVirtSupport(ctx); !ok {
		return fmt.Errorf("%w. %s", ErrNoNestedVirt, why)
	}
	return nil
}

// VMName is the microsandbox name of the current generation of sb.
func VMName(sb store.Sandbox) string { return fmt.Sprintf("%s%s-g%d", VMPrefix, sb.ID, sb.Generation) }

// VMSandboxID is the sandbox a name of VMName's belongs to.
func VMSandboxID(name string) (string, bool) {
	id, _, ok := ParseVMName(name)
	return id, ok
}

// ParseVMName splits a name of VMName's into its sandbox's id and its generation.
func ParseVMName(name string) (id string, generation int, ok bool) {
	rest, ok := strings.CutPrefix(name, VMPrefix)
	if !ok {
		return "", 0, false
	}
	i := strings.LastIndex(rest, "-g")
	if i <= 0 {
		return "", 0, false
	}
	generation, err := strconv.Atoi(rest[i+2:])
	if err != nil {
		return "", 0, false
	}
	return rest[:i], generation, true
}

func vmNameAtGeneration(sb store.Sandbox, generation int) string {
	sb.Generation = generation
	return VMName(sb)
}

// Reconcile re-attaches agent listeners for every sandbox after Studio starts.
// Detached VMs keep running across Studio restarts; their agents reconnect on their own.
// A create or fork that ran when Studio stopped has failed (see recoverProgress).
func (m *Manager) Reconcile(ctx context.Context) error {
	m.recoverImports(ctx)
	m.recoverMerges(ctx)
	all, err := m.Store.AllSandboxes(ctx)
	if err != nil {
		return err
	}
	ops, err := m.Store.Restores(ctx)
	if err != nil {
		return err
	}
	pending := make(map[string]store.RestoreOperation, len(ops))
	for _, op := range ops {
		pending[op.SandboxID] = op
	}
	rebases, err := m.Store.Rebases(ctx)
	if err != nil {
		return err
	}
	pendingRebases := make(map[string]store.RebaseOperation, len(rebases))
	for _, op := range rebases {
		pendingRebases[op.SandboxID] = op
	}
	m.recoverCopyStarts(ctx, all, pendingRebases)
	failedCreates := m.recoverProgress(ctx, all)
	seen := make(map[string]bool, len(all))
	for _, sb := range all {
		seen[sb.ID] = true
		if sb.BuildJobID != "" || failedCreates[sb.ID] {
			continue
		}
		if op, ok := pending[sb.ID]; ok {
			if op.EnvironmentID != sb.EnvironmentID {
				m.Log.Warn("restore recovery", "sandbox", sb.ID, "err", store.ErrNotFound)
				m.Hub.Close(sb.ID)
				continue
			}
			if err := m.recoverRestore(ctx, sb, op); err != nil {
				m.Log.Warn("restore recovery", "sandbox", sb.ID, "err", err)
				continue // Fail closed for this sandbox; other sandboxes can still reconcile.
			}
			delete(pending, sb.ID)
		}
		if op, ok := pendingRebases[sb.ID]; ok {
			if err := m.recoverRebase(ctx, sb, op); err != nil {
				m.Log.Warn("rebase recovery", "sandbox", sb.ID, "err", err)
				m.Hub.Close(sb.ID)
				continue // Fail closed for this sandbox, as for restores.
			}
			delete(pendingRebases, sb.ID)
		}
		if err := m.settleRepair(ctx, sb); err != nil {
			m.Log.Warn("repair recovery", "sandbox", sb.ID, "err", err)
			m.Hub.Close(sb.ID)
			continue // Fail closed for this sandbox, as for rebases.
		}
		m.learnBase(ctx, sb)
		if err := m.Hub.Listen(sb.ID, m.Paths.AgentSocket(sb.ID)); err != nil {
			m.Log.Warn("agent listener", "sandbox", sb.ID, "err", err)
		}
		if _, err := m.Egress.Attach(sb); err != nil {
			m.Log.Warn("sandbox network", "sandbox", sb.ID, "err", err)
		}
	}
	for id := range pending {
		if !seen[id] {
			m.Log.Warn("restore recovery", "sandbox", id, "err", store.ErrNotFound)
		}
	}
	for id := range pendingRebases {
		if !seen[id] {
			m.Log.Warn("rebase recovery", "sandbox", id, "err", store.ErrNotFound)
		}
	}
	return nil
}

// learnBase records the base image of a sandbox made before Studio recorded it, from the
// image its VM was made from. A template sandbox learnt its template's base in the migration.
func (m *Manager) learnBase(ctx context.Context, sb store.Sandbox) {
	images, ok := m.Runtime.(interface {
		ImageOf(ctx context.Context, name string) (string, error)
	})
	if !ok || sb.BaseImage != "" || sb.TemplateID != "" || sb.Kind != "" {
		return
	}
	image, err := images.ImageOf(ctx, VMName(sb))
	if err == nil && image != "" {
		err = m.Store.SetSandboxBase(ctx, sb.EnvironmentID, sb.ID, image, "")
	}
	if err != nil {
		m.Log.Warn("sandbox base image", "sandbox", sb.ID, "err", err)
	}
}

// Create records a new sandbox and returns it in state creating. Its VM is created and
// booted in the background; see progress.go.
func (m *Manager) Create(ctx context.Context, envID string, req CreateRequest) (View, error) {
	resolved := resolveResources(req)
	if err := resolved.Validate(); err != nil {
		return View{}, err
	}
	if err := runtime.ValidName(req.Name); err != nil {
		return View{}, err
	}
	if err := m.checkNestedVirt(ctx, req.NestedVirt); err != nil {
		return View{}, err
	}
	if err := m.roomForNew(); err != nil {
		return View{}, err
	}
	rec, err := m.createOwnedRecord(ctx, envID, req.Name, resolved, int(resolved.Home()), "", req.TeammateID, req.NestedVirt)
	if err != nil {
		return View{}, err
	}
	return m.bootSandbox(ctx, rec, resolved, nil)
}

// CreateFromTemplateFor creates a fresh sandbox, owned by teammateID if it is set, from one
// ready, same-environment template, like Create. The catalog row pins the template before
// registry metadata is resolved or the VM is allocated. The runtime receives credentials
// only in its host-side image options.
func (m *Manager) CreateFromTemplateFor(ctx context.Context, envID, templateID, name, teammateID string) (View, error) {
	return m.CreateFromTemplateWith(ctx, envID, templateID, name, teammateID, false)
}

// CreateFromTemplateWith is CreateFromTemplateFor, with nested virtualization when nested is set.
func (m *Manager) CreateFromTemplateWith(ctx context.Context, envID, templateID, name, teammateID string, nested bool) (View, error) {
	if err := runtime.ValidName(name); err != nil {
		return View{}, err
	}
	if err := m.checkNestedVirt(ctx, nested); err != nil {
		return View{}, err
	}
	if err := m.roomForNew(); err != nil {
		return View{}, err
	}
	resolved, err := m.templateResources(ctx, envID, templateID)
	if err != nil {
		return View{}, err
	}
	home, err := m.homeFor(ctx, envID, templateID, resolved.Home())
	if err != nil {
		return View{}, err
	}
	rec, err := m.createOwnedRecord(ctx, envID, name, resolved, home, templateID, teammateID, nested)
	if err != nil {
		return View{}, err
	}
	image, err := m.templateImage(ctx, envID, templateID)
	if err != nil {
		if cleanupErr := m.removeUnstartedTemplateRecord(ctx, rec, false); cleanupErr != nil {
			return View{}, cleanupErr
		}
		return View{}, err
	}
	return m.bootSandbox(ctx, rec, resolved, image)
}

// templateResources checks that a template can back a sandbox on this host and returns
// the resources its specification pins.
func (m *Manager) templateResources(ctx context.Context, envID, templateID string) (resources.Resources, error) {
	template, err := m.Store.Template(ctx, envID, templateID)
	if err != nil {
		return resources.Resources{}, err
	}
	if template.State != store.TemplateStateReady {
		return resources.Resources{}, store.ErrConflict
	}
	spec, err := templatespec.ParseCanonicalJSON([]byte(template.Spec))
	if err != nil {
		return resources.Resources{}, errors.New("template specification is invalid")
	}
	resolved := spec.Resources
	if err := resolved.Validate(); err != nil {
		return resources.Resources{}, errors.New("template resources are invalid")
	}
	if !templateimage.SupportedExporterVersion(template.ExporterVersion) {
		return resources.Resources{}, errors.New("template exporter version is unsupported")
	}
	cacheKey, err := templateimage.CacheKey([]byte(template.Spec), template.BaseDigest, template.Platform, template.ExporterVersion)
	if err != nil || cacheKey != template.CacheKey {
		return resources.Resources{}, errors.New("template metadata is invalid")
	}
	if !templatePlatformCompatible(template.Platform, goruntime.GOARCH) {
		return resources.Resources{}, errors.New("template platform is not supported on this host")
	}
	if m.Templates == nil {
		return resources.Resources{}, errors.New("template registry is unavailable")
	}
	return resolved, nil
}

// homeFor is the home disk a sandbox made from templateID gets: mib, or 0 for none. A sandbox
// without a template is made from the base image, which has the home skeleton. A sandbox of
// a legacy template keeps its home on the root layer, next to the toolchains it needs: a
// home disk would hide them.
func (m *Manager) homeFor(ctx context.Context, envID, templateID string, mib int64) (int, error) {
	if templateID == "" {
		return int(mib), nil
	}
	template, err := m.Store.Template(ctx, envID, templateID)
	if err != nil {
		return 0, err
	}
	if !templateimage.HasHomeSkeleton(template.ExporterVersion) {
		return 0, nil
	}
	return int(mib), nil
}

// templateImage resolves the registry image of a template. A catalog record must pin the
// template first, so it cannot be deleted in the meantime.
func (m *Manager) templateImage(ctx context.Context, envID, templateID string) (*runtime.ImageSource, error) {
	ref, err := m.Templates.Resolve(ctx, envID, templateID)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) || errors.Is(err, store.ErrConflict) {
			return nil, err
		}
		return nil, errors.New("template image is unavailable")
	}
	if ref.Username != envID || ref.Password == "" || !templateImageReference(ref.Image, envID, templateID) {
		return nil, errors.New("template image is unavailable")
	}
	return &runtime.ImageSource{Reference: ref.Image, Username: ref.Username, Password: ref.Password}, nil
}

// bootSandbox attaches a new record's network and agent socket, then creates and boots its
// VM in the background and returns the sandbox in state creating. Until the background
// create starts, a failure removes the record. After that, a failure removes the VM and
// leaves the record failed, with the step, until it is deleted.
func (m *Manager) bootSandbox(ctx context.Context, rec store.Sandbox, resolved resources.Resources, image *runtime.ImageSource) (View, error) {
	egress, err := m.Egress.Attach(rec)
	if err != nil {
		return View{}, m.discardRecord(ctx, rec, err)
	}
	sock := m.Paths.AgentSocket(rec.ID)
	if err := m.Hub.Listen(rec.ID, sock); err != nil {
		return View{}, m.discardRecord(ctx, rec, err)
	}
	unlock, err := m.tryMutation(rec.ID)
	if err != nil {
		return View{}, m.discardRecord(ctx, rec, err)
	}
	if err := m.begin(ctx, rec, OperationCreate, createSteps); err != nil {
		unlock()
		return View{}, m.discardRecord(ctx, rec, err)
	}
	spec := runtime.Spec{
		CPUs: uint8(resolved.CPUs), MemoryMiB: uint32(resolved.MemoryMiB), MaxMemoryMiB: uint32(resolved.MaxMemoryMiB),
		WorkspaceMiB: uint32(rec.WorkspaceMiB), DockerMiB: uint32(rec.DockerMiB), HomeMiB: uint32(rec.HomeMiB),
		RootMiB:    uint32(rec.RootMiB),
		NestedVirt: rec.NestedVirt, Image: image, Egress: egress, Progress: m.runtimeProgress(rec.ID),
	}
	labels := sandboxLabels(rec)
	warning := m.memoryWarning(ctx, rec)
	m.background(rec, createTimeout, unlock, func(ctx context.Context) error {
		err := m.Runtime.Create(ctx, VMName(rec), spec, sock, labels)
		if err != nil && image != nil {
			// SDK errors can include private registry details.
			err = errors.New("sandbox creation from template failed")
		}
		if err == nil {
			err = m.awaitGuest(ctx, rec)
		}
		if err != nil {
			return m.removeFailedVM(ctx, rec, err, image != nil)
		}
		m.vmsChanged()
		m.markStarted(ctx, rec)
		m.recordEvent(ctx, eventFor(rec, store.EventCreate))
		return nil
	})
	v := m.acceptedView(ctx, rec)
	v.MemoryWarning = warning
	return v, nil
}

// discardRecord removes the record of a create or fork that never got a VM, and returns
// cause, joined with any failure to remove the record.
func (m *Manager) discardRecord(ctx context.Context, rec store.Sandbox, cause error) error {
	m.Hub.Close(rec.ID)
	m.Egress.Detach(rec.ID)
	if err := m.Store.DeleteSandbox(context.WithoutCancel(ctx), rec.EnvironmentID, rec.ID); err != nil {
		return errors.Join(cause, fmt.Errorf("remove unstarted sandbox record: %w", err))
	}
	return cause
}

// acceptedView is the view of a create or fork the API has accepted. A status that can't
// be read now doesn't undo the acceptance; the sandbox's progress shows in the view either way.
func (m *Manager) acceptedView(ctx context.Context, rec store.Sandbox) View {
	v, err := m.view(ctx, rec)
	if err != nil {
		return m.withAgent(View{Sandbox: rec, Status: StatusCreating, ForkOf: rec.ForkedFromID})
	}
	return v
}

// removeFailedVM cleans up after a failed create or fork: the VM, its network and agent
// socket go, and the record stays for its failed state. A template's VM, which carries the
// template's private image, is removed only if its labels still match (RemoveOwned).
func (m *Manager) removeFailedVM(ctx context.Context, rec store.Sandbox, cause error, fromTemplate bool) error {
	cleanupCtx, cancel := cleanupContext(ctx)
	defer cancel()
	m.Hub.Close(rec.ID)
	m.Egress.Detach(rec.ID)
	var err error
	if fromTemplate {
		err = m.removeOwnedVM(cleanupCtx, rec)
	} else {
		err = m.Runtime.Remove(cleanupCtx, VMName(rec))
	}
	if err != nil {
		m.Log.Error("could not remove the VM of a failed create or fork; deleting the sandbox tries again", "sandbox", rec.ID, "vm", VMName(rec), "err", err)
		return errors.Join(cause, fmt.Errorf("removing the VM failed: %w", err))
	}
	return cause
}

// removeOwnedVM removes a sandbox's VM with RemoveOwned, which checks the labels Studio
// gave it. A runtime without RemoveOwned removes it by name.
func (m *Manager) removeOwnedVM(ctx context.Context, rec store.Sandbox) error {
	if remover, ok := m.Runtime.(interface {
		RemoveOwned(context.Context, runtime.OwnedVM) error
	}); ok {
		return remover.RemoveOwned(ctx, ownedVM(rec))
	}
	return m.Runtime.Remove(ctx, VMName(rec))
}

func sandboxLabels(rec store.Sandbox) map[string]string {
	labels := map[string]string{
		"studio.sandbox-id":     rec.ID,
		"studio.environment-id": rec.EnvironmentID,
		"studio.sandbox-name":   rec.Name,
	}
	if rec.TemplateID != "" {
		labels["studio.template-id"] = rec.TemplateID
	}
	return labels
}

func (m *Manager) removeUnstartedTemplateRecord(ctx context.Context, rec store.Sandbox, detach bool) error {
	if detach {
		m.Hub.Close(rec.ID)
		m.Egress.Detach(rec.ID)
	}
	if err := m.Store.DeleteSandbox(context.WithoutCancel(ctx), rec.EnvironmentID, rec.ID); err != nil {
		return fmt.Errorf("remove unstarted sandbox record: %w", err)
	}
	return nil
}

func templatePlatformCompatible(platform, arch string) bool {
	parts := strings.Split(platform, "/")
	return (len(parts) == 2 || len(parts) == 3) && parts[0] == "linux" && parts[1] == arch &&
		(arch == "amd64" || arch == "arm64")
}

func templateImageReference(image, envID, templateID string) bool {
	parts := strings.Split(image, "/")
	if len(parts) != 4 || parts[0] == "" || parts[1] != "studio" || parts[2] != envID {
		return false
	}
	repository, digest, ok := strings.Cut(parts[3], "@")
	return ok && repository == templateID && !strings.Contains(digest, "@") && templateimage.ValidDigest(digest)
}

// Get returns one sandbox with its live state.
func (m *Manager) Get(ctx context.Context, envID, id string) (View, error) {
	rec, err := m.PublicSandbox(ctx, envID, id)
	if err != nil {
		return View{}, err
	}
	return m.view(ctx, rec)
}

// List returns the sandboxes of an environment with their live state.
func (m *Manager) List(ctx context.Context, envID string) ([]View, error) {
	recs, err := m.Store.Sandboxes(ctx, envID)
	if err != nil {
		return nil, err
	}
	public := recs[:0]
	for _, rec := range recs {
		if Public(rec) {
			public = append(public, rec)
		}
	}
	recs = public
	statuses, err := m.Runtime.Statuses(ctx, VMPrefix)
	if err != nil {
		return nil, err
	}
	names, err := m.Store.TemplateNames(ctx, envID)
	if err != nil {
		return nil, err
	}
	out := make([]View, 0, len(recs))
	for _, rec := range recs {
		st, ok := statuses[VMName(rec)]
		if !ok {
			st = runtime.StatusAbsent
		}
		out = append(out, m.withAgent(View{Sandbox: rec, Status: st, TemplateName: names[rec.TemplateID], ForkOf: rec.ForkedFromID}))
	}
	return out, nil
}

// roomForNew is RoomForNew, or nil without one.
func (m *Manager) roomForNew() error {
	if m.RoomForNew == nil {
		return nil
	}
	return m.RoomForNew()
}

// lowDisk logs, when the host disk is low, that what writes a lot to it goes ahead anyway: a
// rebase that copies, a checkpoint's restore, a helper VM a teammate or an MCP server needs.
func (m *Manager) lowDisk(what string) {
	if m.LowDisk != nil {
		m.LowDisk(what)
	}
}

// VMState is one of Studio's VMs, of any kind, and its runtime status.
type VMState struct {
	store.Sandbox
	Status runtime.Status
}

// AllVMs lists every VM Studio keeps, in every environment and of every kind (teammates'
// browsers, MCP brokers, builds), with its status.
func (m *Manager) AllVMs(ctx context.Context) ([]VMState, error) {
	recs, err := m.Store.AllSandboxes(ctx)
	if err != nil {
		return nil, err
	}
	statuses, err := m.Runtime.Statuses(ctx, VMPrefix)
	if err != nil {
		return nil, err
	}
	out := make([]VMState, 0, len(recs))
	for _, rec := range recs {
		st, ok := statuses[VMName(rec)]
		if !ok {
			st = runtime.StatusAbsent
		}
		out = append(out, VMState{Sandbox: rec, Status: st})
	}
	return out, nil
}

// LostVM is why a sandbox whose VM microsandbox no longer knows can't start, and what to do.
const LostVM = "microsandbox has no record of this sandbox's VM, so it can't start; its disks are kept. " +
	"Repair it from its page: Studio gives the VM a new record around its disks"

// LostVMAndDisks is LostVM for a sandbox whose disks aren't in microsandbox's home either.
const LostVMAndDisks = "microsandbox has no record of this sandbox's VM, and its disks aren't in microsandbox's home either, so it can't start"

// Start boots a stopped sandbox.
func (m *Manager) Start(ctx context.Context, envID, id string) (View, error) {
	defer m.publish(envID, id)
	if _, err := m.PublicSandbox(ctx, envID, id); err != nil {
		return View{}, err
	}
	unlock, err := m.tryMutation(id)
	if err != nil {
		return View{}, err
	}
	defer unlock()
	_, err = m.PublicSandbox(ctx, envID, id)
	if err != nil {
		return View{}, err
	}
	if err := m.ensureSettled(ctx, envID, id, ""); err != nil {
		return View{}, err
	}
	rec, err := m.PublicSandbox(ctx, envID, id)
	if err != nil {
		return View{}, err
	}
	if m.failedCreation(id) {
		return View{}, lifecycleError("the sandbox could not be created; delete it")
	}
	if status, err := m.Runtime.Status(ctx, VMName(rec)); err != nil {
		return View{}, err
	} else if status == runtime.StatusSuspended {
		return View{}, lifecycleError("the sandbox is suspended; resume it instead")
	} else if status == runtime.StatusAbsent {
		if ad, ok := m.Runtime.(vmAdopter); ok {
			if _, err := ad.LostDisks(VMName(rec)); errors.Is(err, runtime.ErrNoDisks) {
				return View{}, lifecycleError(LostVMAndDisks)
			}
		}
		return View{}, lifecycleError(LostVM)
	}
	if err := m.checkDisksMoved(ctx, rec); err != nil {
		return View{}, err
	}
	warning := m.memoryWarning(ctx, rec)
	rec, err = m.startVM(ctx, rec)
	if err != nil {
		return View{}, err
	}
	v, err := m.view(ctx, rec)
	v.MemoryWarning = warning
	return v, err
}

// startVM starts the VM of rec, which doesn't run, with its egress and its agent's socket.
// The caller holds the sandbox's mutation lock.
func (m *Manager) startVM(ctx context.Context, rec store.Sandbox) (store.Sandbox, error) {
	if _, err := m.Egress.Attach(rec); err != nil {
		return rec, err
	}
	if err := m.Hub.Listen(rec.ID, m.Paths.AgentSocket(rec.ID)); err != nil {
		return rec, err
	}
	if err := m.Runtime.Start(ctx, VMName(rec)); err != nil {
		return rec, err
	}
	return m.markStarted(ctx, rec), nil
}

// Stop shuts a sandbox down. Its disks and catalog record are kept.
func (m *Manager) Stop(ctx context.Context, envID, id string) (View, error) {
	defer m.publish(envID, id)
	if _, err := m.PublicSandbox(ctx, envID, id); err != nil {
		return View{}, err
	}
	unlock, err := m.tryMutation(id)
	if err != nil {
		return View{}, err
	}
	defer unlock()
	_, err = m.PublicSandbox(ctx, envID, id)
	if err != nil {
		return View{}, err
	}
	if err := m.ensureSettled(ctx, envID, id, ""); err != nil {
		return View{}, err
	}
	rec, err := m.PublicSandbox(ctx, envID, id)
	if err != nil {
		return View{}, err
	}
	if err := m.haltVM(ctx, VMName(rec)); err != nil {
		return View{}, err
	}
	return m.view(ctx, rec)
}

// Delete stops a sandbox and removes its VM, disks and record.
func (m *Manager) Delete(ctx context.Context, envID, id string) error {
	if _, err := m.PublicSandbox(ctx, envID, id); err != nil {
		return err
	}
	unlock, err := m.tryMutation(id)
	if errors.Is(err, ErrBusy) && m.failedCreation(id) {
		// A failed create or fork shows as failed a moment before it lets go of the sandbox.
		// Its error is the sandbox's, not the delete's.
		_ = m.Wait(ctx, id)
		unlock, err = m.tryMutation(id)
	}
	if err != nil {
		return err
	}
	defer unlock()
	_, err = m.PublicSandbox(ctx, envID, id)
	if err != nil {
		return err
	}
	if err := m.ensureSettled(ctx, envID, id, ""); err != nil {
		return err
	}
	rec, err := m.PublicSandbox(ctx, envID, id)
	if err != nil {
		return err
	}
	checkpoints, err := m.Store.Checkpoints(ctx, envID, id)
	if err != nil {
		return err
	}
	if err := m.deleteCheckpointsLocked(ctx, envID, id, checkpoints); err != nil {
		return err
	}
	if err := m.removeVM(ctx, rec); err != nil {
		return err
	}
	m.Hub.Close(rec.ID)
	m.Egress.Detach(rec.ID)
	failed := m.failedCreation(id)
	if err := m.Store.DeleteSandbox(ctx, envID, id); err != nil {
		return err
	}
	if !failed {
		tombstone := eventFor(rec, store.EventDelete)
		tombstone.OtherSandboxID = rec.ForkedFromID
		m.recordEvent(ctx, tombstone)
	}
	m.forgetProgress(ctx, id)
	m.forget(envID, id)
	m.closeMergesOf(ctx, envID, id)
	m.publish(envID, id)
	return nil
}

// forget removes a deleted sandbox's host-side state. Failures are logged, not returned:
// the sandbox is gone, and Studio sweeps leftovers at its next start.
func (m *Manager) forget(envID, id string) {
	if m.Forget == nil {
		return
	}
	if err := m.Forget(envID, id); err != nil {
		m.Log.Error("sandbox state cleanup", "sandbox", id, "err", err)
	}
}

// WaitReady waits until the sandbox's guest agent is connected.
func (m *Manager) WaitReady(ctx context.Context, id string, timeout time.Duration) error {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	return m.Hub.WaitConnected(ctx, id)
}

// Terminals lists the tmux sessions of a sandbox.
func (m *Manager) Terminals(ctx context.Context, envID, id string) ([]Terminal, error) {
	if _, err := m.PublicSandbox(ctx, envID, id); err != nil {
		return nil, err
	}
	return m.sessions(ctx, envID, id)
}

// RenameTerminal names the tmux session name for the UI, or removes its name for "". Its
// tmux name stays, so links to it keep working.
func (m *Manager) RenameTerminal(ctx context.Context, envID, id, name, title string) error {
	if _, err := m.PublicSandbox(ctx, envID, id); err != nil {
		return err
	}
	title = strings.TrimSpace(title)
	if err := agentproto.CheckTitle(title); err != nil {
		return fmt.Errorf("%w: %v", ErrTerminalTitle, err)
	}
	if err := m.Hub.SetSessionTitle(ctx, id, name, title); err != nil {
		return err
	}
	_, _ = m.sessions(ctx, envID, id) // announces the new label
	return nil
}

// OpenTerminal attaches to the tmux session name, creating it if needed.
func (m *Manager) OpenTerminal(ctx context.Context, envID, id, name string, cols, rows uint16) (*agentchan.PTY, error) {
	if _, err := m.PublicSandbox(ctx, envID, id); err != nil {
		return nil, err
	}
	return m.Hub.OpenPTY(ctx, id, name, cols, rows)
}

// CloseTerminal ends a tmux session and every terminal attached to it.
func (m *Manager) CloseTerminal(ctx context.Context, envID, id, name string) error {
	if _, err := m.PublicSandbox(ctx, envID, id); err != nil {
		return err
	}
	return m.Hub.KillSession(ctx, id, name)
}

// Ports lists the TCP ports listening inside a sandbox.
func (m *Manager) Ports(ctx context.Context, envID, id string) ([]agentproto.Port, error) {
	if _, err := m.PublicSandbox(ctx, envID, id); err != nil {
		return nil, err
	}
	ports, err := m.Hub.Ports(ctx, id)
	// In order: the guest lists them as the kernel's socket table has them, which shifts as
	// other ports open and close, and a preview with no port picked shows the first.
	slices.SortFunc(ports, func(a, b agentproto.Port) int { return a.Port - b.Port })
	return ports, err
}

// StopPort stops the programs listening on a port of a sandbox, which closes its preview,
// and names them.
func (m *Manager) StopPort(ctx context.Context, envID, id string, port int) ([]string, error) {
	if _, err := m.PublicSandbox(ctx, envID, id); err != nil {
		return nil, err
	}
	return m.Hub.StopPort(ctx, id, port)
}

// Screen starts or stops a sandbox's screen for graphical programs, or asks how it is.
func (m *Manager) Screen(ctx context.Context, envID, id, action string) (agentproto.Screen, error) {
	if _, err := m.PublicSandbox(ctx, envID, id); err != nil {
		return agentproto.Screen{}, err
	}
	return m.Hub.Screen(ctx, id, action)
}

// PublicSandbox returns one sandbox that belongs to envID unless it is reserved for a
// private build job. Builder sandboxes are catalogued for the worker and gateway, but are
// not part of the user-facing sandbox API.
func (m *Manager) PublicSandbox(ctx context.Context, envID, id string) (store.Sandbox, error) {
	sb, err := m.Store.Sandbox(ctx, envID, id)
	if err != nil {
		return store.Sandbox{}, err
	}
	if !Public(sb) {
		return store.Sandbox{}, store.ErrNotFound
	}
	return sb, nil
}

// Public reports whether a sandbox is part of the user-facing sandbox API. Build VMs and
// browser VMs are not: Studio drives them, and nothing else may reach them.
func Public(sb store.Sandbox) bool { return sb.BuildJobID == "" && sb.Kind == "" }

// DialPreviewTCP connects to a public sandbox's loopback port over its guest-agent
// channel. Build and browser VMs remain private even when their IDs are supplied as
// preview hosts: a preview of a browser VM would expose its DevTools and live-view ports.
func (m *Manager) DialPreviewTCP(ctx context.Context, sandboxID string, port int) (net.Conn, error) {
	sb, err := m.Store.LookupSandbox(ctx, sandboxID)
	if err != nil {
		return nil, err
	}
	if !Public(sb) {
		return nil, store.ErrNotFound
	}
	return m.Hub.DialTCP(ctx, sandboxID, port)
}

func (m *Manager) view(ctx context.Context, rec store.Sandbox) (View, error) {
	st, err := m.Runtime.Status(ctx, VMName(rec))
	if err != nil {
		m.Log.Warn("sandbox status", "sandbox", rec.ID, "vm", VMName(rec), "err", err)
		return View{}, err
	}
	name := ""
	if rec.TemplateID != "" {
		names, err := m.Store.TemplateNames(ctx, rec.EnvironmentID)
		if err != nil {
			return View{}, err
		}
		name = names[rec.TemplateID]
	}
	return m.withAgent(View{Sandbox: rec, Status: st, TemplateName: name, ForkOf: rec.ForkedFromID}), nil
}

// markStarted records that rec's VM has just started, and returns rec with that time. A
// failed write is logged: the VM runs either way, and only its uptime is lost.
func (m *Manager) markStarted(ctx context.Context, rec store.Sandbox) store.Sandbox {
	m.stops.started(rec)
	now := time.Now()
	if err := m.Store.MarkSandboxStarted(ctx, rec.EnvironmentID, rec.ID, now); err != nil {
		m.Log.Warn("record sandbox start", "sandbox", rec.ID, "err", err)
	}
	rec.StartedAt = &now
	rec.LiveCPUs, rec.LiveMemoryMiB = 0, 0
	return rec
}

func (m *Manager) withAgent(v View) View {
	v.CheckpointRestoreSupported = m.Runtime.CheckpointRestoreSupported()
	v.BaseVersion, v.BaseOutdated = v.Sandbox.BaseVersion, m.BaseOutdated(v.BaseImage)
	if hello, ok := m.Hub.Connected(v.ID); ok && v.Status.IsRunning() {
		v.Agent = &AgentInfo{Version: hello.Version, Arch: hello.Arch}
		v.LowDisks = m.LowDisks(v.ID)
	}
	v = m.withProgress(v)
	v.Repairable = m.repairable(v)
	v.OldDiskLayout = m.oldDiskLayout(VMName(v.Sandbox))
	if v.Status == runtime.StatusStopped || v.Status == runtime.StatusCrashed {
		v.StopReason = m.stopReason(v.ID)
	}
	v.LocalNamesRefused = v.Status != runtime.StatusAbsent && m.localNamesRefused(v.Sandbox)
	return v
}

// BaseOutdated is whether a sandbox or template on image runs an older base than new
// sandboxes get. An unknown base, or an unknown current one, is never outdated.
func (m *Manager) BaseOutdated(image string) bool {
	return image != "" && m.BaseImage != "" && shortImage(image) != shortImage(m.BaseImage)
}

// shortImage drops the Docker Hub prefixes a catalog may add to a reference such as
// sandbox-studio-base:dev.
func shortImage(ref string) string {
	for _, prefix := range []string{"docker.io/", "index.docker.io/", "library/"} {
		ref = strings.TrimPrefix(ref, prefix)
	}
	return ref
}

func resolveResources(req CreateRequest) resources.Resources {
	defaults := resources.Defaults()
	memory := resourceOrDefault(req.MemoryMiB, defaults.MemoryMiB)
	maxMemory := int64(req.MaxMemoryMiB)
	if maxMemory == 0 {
		maxMemory = memory
	}
	return resources.Resources{
		CPUs:         resourceOrDefault(req.CPUs, defaults.CPUs),
		MemoryMiB:    memory,
		MaxMemoryMiB: maxMemory,
		WorkspaceMiB: resourceOrDefault(req.WorkspaceMiB, defaults.WorkspaceMiB),
		DockerMiB:    resourceOrDefault(req.DockerMiB, defaults.DockerMiB),
		HomeMiB:      int64(req.HomeMiB),
	}
}

func resourceOrDefault(v int, def int64) int64 {
	if v == 0 {
		return def
	}
	return int64(v)
}
