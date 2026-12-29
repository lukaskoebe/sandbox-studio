package mcp

import (
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"net"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/lukaskoebe/sandbox-studio/internal/agentchan"
	"github.com/lukaskoebe/sandbox-studio/internal/agentproto"
	"github.com/lukaskoebe/sandbox-studio/internal/runtime"
	"github.com/lukaskoebe/sandbox-studio/internal/store"
	"github.com/lukaskoebe/sandbox-studio/internal/version"
)

// A package server (docs/mcp.md#local-servers) runs in a broker VM of its own. Studio installs
// the package there at setup, then stops the VM. The first call that needs the server starts
// the VM and a process of the server for the calling computer, whose stdio the guest agent
// carries over a KindMCP stream; Studio's MCP client speaks to it as to a remote server. Lists
// come from the pinned tools, so a list never starts the VM. A process stops after
// processIdle without calls, and the VM once it sat idle for the server's Stop when idle for
// (idle.go).

// Brokers runs the broker VMs of package servers (sandboxes.Manager).
type Brokers interface {
	EnsureBroker(ctx context.Context, envID, mcpID, slug string) (store.Sandbox, error)
	BrokerStatus(ctx context.Context, envID, mcpID string) (store.Sandbox, runtime.Status, error)
	StopBroker(ctx context.Context, envID, mcpID string) error
	RemoveBroker(ctx context.Context, envID, mcpID string) error
}

// Guest reaches the guest agent of a broker VM (agentchan.Hub).
type Guest interface {
	InstallMCP(ctx context.Context, id string, req agentproto.MCPInstall) (agentproto.MCPInstalled, error)
	OpenMCP(ctx context.Context, id string, req agentproto.StartMCP) (io.ReadWriteCloser, error)
	MCPLog(ctx context.Context, id, server string) (agentproto.MCPLog, error)
	// ForgetMCP removes a server's sign-in from the VM's home (broker_login.go).
	ForgetMCP(ctx context.Context, id string, req agentproto.MCPForget) error
	// Files reads a file of a computer, or of the VM, and PutMCPFile writes one into the VM
	// (put.go).
	Files(ctx context.Context, id string, req agentproto.FilesRequest) (agentproto.FilesReply, error)
	PutMCPFile(ctx context.Context, id, dir, name string, data []byte) error
	// DialTCP connects to a port on the VM's loopback: a replay reaches the program there.
	DialTCP(ctx context.Context, id string, port int) (net.Conn, error)
	// SetCompanions has the VM run exactly req's companions (companions.go), and
	// WatchCompanions follows how they stand until ctx ends or the VM stops.
	SetCompanions(ctx context.Context, id string, req agentproto.MCPCompanions) (agentproto.MCPCompanionStates, error)
	WatchCompanions(ctx context.Context, id, server string, each func(agentproto.MCPCompanionStates)) error
	RestartCompanion(ctx context.Context, id string, ref agentproto.MCPCompanionRef) error
	CompanionLog(ctx context.Context, id string, ref agentproto.MCPCompanionRef) (string, error)
	OpenCompanionTerminal(ctx context.Context, id string, ref agentproto.MCPCompanionRef, cols, rows uint16) (*agentchan.PTY, error)
}

const (
	// processIdle stops a computer's process of a package server after this long without calls.
	processIdle = 10 * time.Minute
	// brokerIdle is how long a broker VM may sit idle by default (MCPServer.StopIdleMinutes 0).
	brokerIdle = 10 * time.Minute
	// installTimeout bounds an install job: booting the VM, the install and listing the tools.
	installTimeout = agentproto.MCPInstallTimeout*time.Second + 5*time.Minute
	// fullWait bounds the wait for a slot in a broker that runs as many processes as it takes,
	// after Studio closed the one used least recently.
	fullWait = 10 * time.Second
)

// ErrInstalling is a change Studio can't make while the server's install runs.
var ErrInstalling = errors.New("the server's install is running: wait for it to finish")

// errNoBrokers is a package server on a Studio that runs no VMs, as in some tests.
var errNoBrokers = errors.New("this Studio runs no broker VMs, so it can't run local MCP servers")

type installJob struct {
	cancel context.CancelFunc
	done   chan struct{}
	// downloaded is set once the package manager is done: the program runs next, to list
	// its tools, with its secrets and without the registry.
	downloaded atomic.Bool
	// hosts are those the companions' downloads reach, set before the install asks the VM.
	hosts []string
}

type brokerUse struct {
	envID string
	at    time.Time
}

// brokerState is the part of Service that tracks broker VMs and installs.
type brokerState struct {
	installs map[string]*installJob // server ID → its running install
	used     map[string]brokerUse   // server ID → when its broker VM last served a call
	locks    map[string]*sync.Mutex // server ID → one start of its VM at a time
	// companions is what Studio knows of each running broker VM's companions (companions.go).
	companions map[string]*companionWatch
	// viewers counts each server's open companion terminals, which keep its VM up.
	viewers map[string]int
}

// Installing tells whether a server's install runs now.
func (s *Service) Installing(mcpID string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.brokers.installs[mcpID] != nil
}

// downloading reports whether a server's install is still fetching its package, the only
// time its broker reaches the registry.
func (s *Service) downloading(mcpID string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	job := s.brokers.installs[mcpID]
	return job != nil && !job.downloaded.Load()
}

// installHosts are the hosts a server's install downloads its companions from, while it does.
func (s *Service) installHosts(mcpID string) []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	if job := s.brokers.installs[mcpID]; job != nil && !job.downloaded.Load() {
		return job.hosts
	}
	return nil
}

func (s *Service) setInstallHosts(mcpID string, hosts []string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if job := s.brokers.installs[mcpID]; job != nil {
		job.hosts = hosts
	}
}

// downloadsDone closes the registry to a server's install: the package manager is done.
func (s *Service) downloadsDone(mcpID string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if job := s.brokers.installs[mcpID]; job != nil {
		job.downloaded.Store(true)
	}
}

// startInstall installs a package server in the background (install).
func (s *Service) startInstall(m store.MCPServer) error { return s.startJob(m, false) }

// startUpdate installs m, a server's next version, in the background. The store has the old one
// until the new one works; if it doesn't, the old one stays, or is installed again.
func (s *Service) startUpdate(m store.MCPServer) error { return s.startJob(m, true) }

func (s *Service) startJob(m store.MCPServer, update bool) error {
	s.mu.Lock()
	if s.brokers.installs[m.ID] != nil {
		s.mu.Unlock()
		return ErrInstalling
	}
	ctx, cancel := context.WithCancel(context.Background())
	job := &installJob{cancel: cancel, done: make(chan struct{})}
	if s.brokers.installs == nil {
		s.brokers.installs = map[string]*installJob{}
	}
	s.brokers.installs[m.ID] = job
	s.mu.Unlock()
	go func() {
		defer func() {
			cancel()
			s.mu.Lock()
			delete(s.brokers.installs, m.ID)
			s.mu.Unlock()
			close(job.done)
			// A page that looked as the status changed still found the install running.
			s.publish(m.EnvironmentID, m.ID)
		}()
		err := s.runInstall(ctx, m, update)
		var failed *updateError
		if errors.As(err, &failed) {
			err = s.undoUpdate(ctx, m, failed)
		}
		if err != nil {
			s.log().Warn("installing an MCP server", "mcp", m.Slug, "err", err)
			if ctx.Err() == nil {
				s.endedInstalling(m, err)
			}
		}
	}()
	return nil
}

// runInstall is one install of a server's running job, within installTimeout.
func (s *Service) runInstall(ctx context.Context, m store.MCPServer, update bool) error {
	s.mu.Lock()
	if job := s.brokers.installs[m.ID]; job != nil {
		job.downloaded.Store(false)
		job.hosts = nil
	}
	s.mu.Unlock()
	ctx, cancel := context.WithTimeout(ctx, installTimeout)
	defer cancel()
	return s.install(ctx, m, update)
}

// stopInstall ends a server's running install, if any, and waits for it.
func (s *Service) stopInstall(mcpID string) {
	s.mu.Lock()
	job := s.brokers.installs[mcpID]
	s.mu.Unlock()
	if job != nil {
		job.cancel()
		<-job.done
	}
}

// install installs a package server in its broker VM and lists its tools. The first install
// pins the package's integrity and the tools as a setup does; a reinstall must find the same
// files, and compares the tools as a session does. The VM stops again afterwards. With update,
// m is another version than the store has: it is recorded once it listed its tools, and a
// failure before that records nothing and is an updateError.
func (s *Service) install(ctx context.Context, m store.MCPServer, update bool) error {
	in := *m.Install
	gone := false // the VM lost what the server had installed
	path := ""    // the old version's program, while the store says there is none
	// failed ends an install after which nothing runs; kept one that may have left what was there.
	failed := func(err error, log string) error {
		if update {
			return &updateError{err: err, log: log, gone: gone, path: path}
		}
		return s.installFailed(ctx, m, in, err, log)
	}
	kept := func(err error, log string) error {
		if update {
			return &updateError{err: err, log: log, gone: gone, path: path}
		}
		return s.updateFailed(ctx, m, in, err, log)
	}
	if s.Brokers == nil || s.Guest == nil {
		return failed(errNoBrokers, "")
	}
	image := IsImage(m)
	if image {
		s.setStatus(ctx, m, "installing", "Looking up the image "+in.Package)
		if err := s.prepareImage(ctx, m, &in); err != nil {
			return kept(err, "")
		}
	}
	// A release that needs a Python Studio can't offer fails before the VM starts.
	if err := s.installPython(ctx, m, &in); err != nil {
		return failed(err, "")
	}
	s.setStatus(ctx, m, "installing", "Starting the broker VM")
	sb, err := s.broker(ctx, m)
	if err != nil {
		return kept(fmt.Errorf("Studio couldn't start the broker VM: %w", err), "")
	}
	req, err := installRequest(m.Slug, in, m.Companions)
	if err != nil {
		return failed(err, "")
	}
	if len(req.Companions) > 0 {
		s.setStatus(ctx, m, "installing", "Looking up the companion programs' downloads")
		s.setInstallHosts(m.ID, s.downloadHosts(ctx, req))
	}
	// The install replaces the server's directory: the guest stops its companions.
	s.forgetCompanions(m.ID)
	note := strings.TrimSpace("Installing " + in.Package + " " + in.Version)
	if in.Python != "" {
		note += " on Python " + in.Python
	}
	s.setStatus(ctx, m, "installing", note)
	if update {
		// From here on the VM may have either version. Should Studio stop now, nothing starts under
		// the old one's record until it is installed again.
		if path, err = s.unrecordInstall(ctx, m); err != nil {
			return kept(err, "")
		}
	}
	res, err := s.Guest.InstallMCP(ctx, sb.ID, req)
	s.downloadsDone(m.ID)
	if why := pythonNote(in); why != "" {
		res.Log = "Sandbox Studio: " + why + ".\n" + res.Log
	}
	gone = !res.Kept
	if err != nil {
		return kept(err, "")
	}
	if res.Failure != "" && res.Kept {
		return kept(errors.New(res.Failure), res.Log)
	}
	if res.Failure != "" {
		return failed(errors.New(res.Failure), res.Log)
	}
	if in.Integrity != "" && !sameIntegrity(in.Registry, in.Integrity, res.Integrity) {
		return failed(fmt.Errorf("the package's files differ from those pinned at the first install, so Studio doesn't run them. "+
			"Remove the server and set it up again to trust the new files"), res.Log+"\nPinned: "+in.Integrity+"\nFound:  "+res.Integrity+"\n")
	}
	if in.Integrity == "" {
		in.Integrity = res.Integrity
	}
	pins, err := companionPins(m.Companions, res.Companions)
	if err != nil {
		return failed(err, res.Log)
	}
	in.Companions = pins
	in.Path, in.At = res.Program, time.Now().UTC().Truncate(time.Second)
	if !update {
		if err := s.Store.SetMCPInstall(ctx, m.EnvironmentID, m.ID, &in, res.Log); err != nil {
			return err
		}
	}
	s.setStatus(ctx, m, "installing", "Listing the tools")
	fresh, err := s.Store.MCPServer(ctx, m.EnvironmentID, m.ID)
	if err != nil {
		return failed(err, res.Log)
	}
	if update {
		// The settings are the store's: the user may have changed one meanwhile.
		if fresh.ServerJSON, err = setVersion(fresh.ServerJSON, fresh.Target, in.Version); err != nil {
			return failed(err, res.Log)
		}
		fresh.Install = &in
	}
	listed, err := s.listUpstream(ctx, fresh)
	if err != nil && update && len(fresh.Companions) == 0 {
		return failed(fmt.Errorf("it doesn't list its tools: %w", err), res.Log)
	}
	if update {
		if err := s.Store.SetMCPVersion(ctx, m.EnvironmentID, m.ID, fresh.ServerJSON, &in, res.Log); err != nil {
			return failed(err, res.Log)
		}
	}
	if err != nil {
		if len(fresh.Companions) > 0 {
			// A companion may wait for the user, as for a sign-in on its terminal: the VM stays up
			// until idle, and Test lists the tools again.
			s.touchBroker(m)
		} else {
			s.stopBroker(ctx, m)
		}
		s.setStatus(ctx, m, "failed", "Installed, but Studio couldn't list the tools: "+err.Error())
		return err
	}
	pinned, err := s.Store.MCPTools(ctx, m.ID)
	if err != nil {
		return err
	}
	if len(pinned) == 0 {
		tools, err := SetupTools(listed)
		if err != nil {
			s.stopBroker(ctx, m)
			s.setStatus(ctx, m, "failed", err.Error())
			return err
		}
		for i := range tools {
			tools[i].MCPID = m.ID
		}
		if err := s.Store.PutMCPTools(ctx, tools); err != nil {
			return err
		}
		s.proposedPolicies(ctx, m)
	} else if _, err := s.Sync(ctx, fresh, listed); err != nil {
		return err
	}
	if keepsRunning(fresh) {
		// A companion in keep mode keeps the VM up: it runs already, as the listing waited for it.
		if _, err := s.ensureCompanions(ctx, fresh, sb.ID); err != nil {
			s.log().Warn("starting an MCP server's companions", "mcp", m.Slug, "err", err)
		}
		s.touchBroker(m)
	} else {
		s.stopBroker(ctx, m)
	}
	s.setStatus(ctx, m, "ready", "")
	return nil
}

// installFailed records a failed install: the package is gone from the VM, so nothing runs
// until a reinstall works. The pinned integrity stays.
func (s *Service) installFailed(ctx context.Context, m store.MCPServer, in store.MCPInstall, err error, log string) error {
	in.Path = ""
	return s.installEnded(ctx, m, in, "The install failed: ", err, log)
}

// updateFailed records an install that failed with what the server had installed still in its
// VM, as when a container image can't be pulled again: the server goes on with that. Any other
// failed for good.
func (s *Service) updateFailed(ctx context.Context, m store.MCPServer, in store.MCPInstall, err error, log string) error {
	had, serr := s.Store.MCPServer(context.WithoutCancel(ctx), m.EnvironmentID, m.ID)
	if !IsImage(m) || serr != nil || had.Install == nil || had.Install.Path == "" {
		return s.installFailed(ctx, m, in, err, log)
	}
	return s.installEnded(ctx, m, *had.Install, "The install failed, and the server still runs the image it had: ", err, log)
}

// endReason is an install's error in words for the user.
func endReason(err error) error {
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return fmt.Errorf("it took longer than %d minutes or was stopped", int(installTimeout.Minutes()))
	}
	return err
}

// installEnded records why an install failed, and in, what the server has now.
func (s *Service) installEnded(ctx context.Context, m store.MCPServer, in store.MCPInstall, note string, err error, log string) error {
	ctx = context.WithoutCancel(ctx)
	err = endReason(err)
	log = strings.TrimRight(log, "\n")
	if log != "" {
		log += "\n"
	}
	log += "Sandbox Studio: the install failed: " + err.Error() + "\n"
	if serr := s.Store.SetMCPInstall(ctx, m.EnvironmentID, m.ID, &in, log); serr != nil && !errors.Is(serr, store.ErrNotFound) {
		s.log().Warn("recording an MCP server's failed install", "mcp", m.Slug, "err", serr)
	}
	s.stopBroker(ctx, m)
	s.setStatus(ctx, m, "failed", note+err.Error())
	return err
}

// sameIntegrity tells whether a reinstall found the files the first install pinned: the same
// npm integrity, or PyPI files that were all pinned.
func sameIntegrity(registry, pinned, found string) bool {
	if registry != agentproto.RegistryPyPI {
		return pinned == found
	}
	have := strings.Fields(pinned)
	got := strings.Fields(found)
	return len(got) > 0 && !slices.ContainsFunc(got, func(h string) bool { return !slices.Contains(have, h) })
}

// setStatus records a server's status and what it is doing, and tells open tabs.
func (s *Service) setStatus(ctx context.Context, m store.MCPServer, status, note string) {
	if err := s.Store.SetMCPServerStatus(context.WithoutCancel(ctx), m.EnvironmentID, m.ID, status, note); err == nil {
		s.publish(m.EnvironmentID, m.ID)
	}
}

// Reinstall installs a package server again, in the broker VM it has: its learned network
// rules and its processes' files stay. Its sessions end first.
func (s *Service) Reinstall(ctx context.Context, m store.MCPServer) error {
	if !IsPackage(m) || m.Install == nil {
		return invalid("%s is a remote server: there is nothing to install", m.Title)
	}
	if s.Installing(m.ID) {
		return ErrInstalling
	}
	s.closeServer(m.ID)
	s.setStatus(ctx, m, "installing", "Waiting to install")
	return s.startInstall(m)
}

// InstallLog is a package server's install output, and the tail of each process's stderr
// when its broker VM runs.
type InstallLog struct {
	Install   string            `json:"install" doc:"The output of the last install, its tail"`
	Processes map[string]string `json:"processes" doc:"The tail of each process's stderr since it started, by computer: a sandbox ID, or studio for the one that lists the tools. Empty while the broker VM is stopped"`
}

// Logs returns a package server's install output and its processes' stderr.
func (s *Service) Logs(ctx context.Context, m store.MCPServer) (InstallLog, error) {
	out := InstallLog{Processes: map[string]string{}}
	if !IsPackage(m) {
		return out, invalid("%s is a remote server: it has no install log", m.Title)
	}
	log, err := s.Store.MCPInstallLog(ctx, m.EnvironmentID, m.ID)
	if err != nil {
		return out, err
	}
	out.Install = log
	if s.Brokers == nil || s.Guest == nil {
		return out, nil
	}
	sb, status, err := s.Brokers.BrokerStatus(ctx, m.EnvironmentID, m.ID)
	if err != nil || !brokerRuns(status) {
		return out, nil
	}
	if l, err := s.Guest.MCPLog(ctx, sb.ID, m.Slug); err == nil && l.Processes != nil {
		out.Processes = l.Processes
	}
	return out, nil
}

func brokerRuns(st runtime.Status) bool {
	return st == runtime.StatusRunning || st == runtime.StatusStarting || st == runtime.StatusSuspended
}

// BrokerInfo describes a broker VM to the gateway: its server's name for the network cards,
// and the hosts its install downloads from while the package manager runs
// (gateway.Gateway.Broker). Listing the tools after it runs the program with its secrets, so
// the registry is closed by then.
func (s *Service) BrokerInfo(ctx context.Context, sb store.Sandbox) (string, []string) {
	m, err := s.Store.BrokerServer(ctx, sb.EnvironmentID, sb.ID)
	if err != nil {
		return "an MCP server", nil
	}
	name := m.Title + " MCP server"
	if m.Install != nil && s.downloading(m.ID) {
		return name, append(agentproto.MCPInstallHosts(m.Install.Registry), s.installHosts(m.ID)...)
	}
	return name, nil
}

// broker starts a server's broker VM if it doesn't run, one start at a time per server, and
// notes that it is in use.
func (s *Service) broker(ctx context.Context, m store.MCPServer) (store.Sandbox, error) {
	s.mu.Lock()
	if s.brokers.locks == nil {
		s.brokers.locks = map[string]*sync.Mutex{}
	}
	l := s.brokers.locks[m.ID]
	if l == nil {
		l = &sync.Mutex{}
		s.brokers.locks[m.ID] = l
	}
	s.mu.Unlock()
	l.Lock()
	defer l.Unlock()
	s.mu.Lock()
	_, known := s.brokers.used[m.ID]
	s.mu.Unlock()
	sb, err := s.Brokers.EnsureBroker(ctx, m.EnvironmentID, m.ID, m.Slug)
	if err == nil {
		s.touchBroker(m)
		if !known {
			s.publish(m.EnvironmentID, m.ID) // it started, most likely: the server's page says so
		}
	}
	return sb, err
}

func (s *Service) touchBroker(m store.MCPServer) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.brokers.used == nil {
		s.brokers.used = map[string]brokerUse{}
	}
	s.brokers.used[m.ID] = brokerUse{envID: m.EnvironmentID, at: time.Now()}
}

func (s *Service) stopBroker(ctx context.Context, m store.MCPServer) {
	s.mu.Lock()
	delete(s.brokers.used, m.ID)
	s.mu.Unlock()
	if s.Brokers == nil {
		return
	}
	if err := s.Brokers.StopBroker(context.WithoutCancel(ctx), m.EnvironmentID, m.ID); err != nil {
		s.log().Warn("stopping an MCP server's broker VM", "mcp", m.Slug, "err", err)
	}
	s.publish(m.EnvironmentID, m.ID)
}

// usedBroker notes a call through one of a server's broker processes: the VM's idle time starts
// again. It says whether the last use was over a minute ago, so the server's page, which shows
// when the VM stops, is worth telling. The caller holds s.mu.
func (s *Service) usedBroker(u *upstream) bool {
	if u.proc == nil {
		return false
	}
	if s.brokers.used == nil {
		s.brokers.used = map[string]brokerUse{}
	}
	now := time.Now()
	last, ok := s.brokers.used[u.proc.server.ID]
	s.brokers.used[u.proc.server.ID] = brokerUse{envID: u.proc.server.EnvironmentID, at: now}
	return !ok || last.at.Before(now.Add(-time.Minute))
}

// stopIdleBrokers stops the broker VMs that sat idle for their server's Stop when idle for
// (idle.go): no call for that long, no process, install or companion terminal.
func (s *Service) stopIdleBrokers(ctx context.Context) {
	now := time.Now()
	s.mu.Lock()
	busy := map[string]bool{}
	for k := range s.sessions {
		busy[k.mcpID] = true
	}
	for id := range s.brokers.installs {
		busy[id] = true
	}
	for id := range s.brokers.viewers {
		busy[id] = true // a companion's terminal is open
	}
	var quiet []store.MCPServer
	since := map[string]time.Time{}
	for id, u := range s.brokers.used {
		// The shortest time a server can set: whether it is that server's comes next.
		if !busy[id] && u.at.Before(now.Add(-time.Minute)) {
			quiet = append(quiet, store.MCPServer{ID: id, EnvironmentID: u.envID})
			since[id] = u.at
		}
	}
	s.mu.Unlock()
	for _, m := range quiet {
		full, err := s.Store.MCPServer(ctx, m.EnvironmentID, m.ID)
		if err == nil && keepsRunning(full) {
			s.touchBroker(full) // a companion in keep mode runs
			continue
		}
		if err == nil {
			if idle := stopIdleFor(full); idle == 0 || since[m.ID].After(now.Add(-idle)) {
				continue // set to never stop, or not idle long enough yet
			}
		}
		if _, st, err := s.Brokers.BrokerStatus(ctx, m.EnvironmentID, m.ID); err == nil && !brokerRuns(st) {
			s.mu.Lock()
			delete(s.brokers.used, m.ID)
			s.mu.Unlock()
			continue
		}
		s.log().Info("stopping an idle MCP broker VM", "mcp", m.ID, "stops", stopIdleNote(full))
		s.stopBroker(ctx, m)
	}
}

// unrecordInstall has the store say that nothing of m's recorded version is installed, and returns
// the program it had.
func (s *Service) unrecordInstall(ctx context.Context, m store.MCPServer) (path string, err error) {
	old, err := s.Store.MCPServer(ctx, m.EnvironmentID, m.ID)
	if err != nil || old.Install == nil || old.Install.Path == "" {
		return "", err
	}
	log, err := s.Store.MCPInstallLog(ctx, m.EnvironmentID, m.ID)
	if err != nil {
		return "", err
	}
	in := *old.Install
	in.Path = ""
	return old.Install.Path, s.Store.SetMCPInstall(ctx, m.EnvironmentID, m.ID, &in, log)
}

// endedInstalling marks a server failed whose install ended without saying so, as when the store
// couldn't be written: "installing" would refuse its calls until Studio restarts.
func (s *Service) endedInstalling(m store.MCPServer, why error) {
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	if now, err := s.Store.MCPServer(ctx, m.EnvironmentID, m.ID); err == nil && now.Status == "installing" {
		s.setStatus(ctx, m, "failed", "The install didn't finish: "+endReason(why).Error()+". Reinstall the server")
	}
}

// Recover runs as Studio starts: an install that Studio's stop cut short failed, and every
// broker VM is watched, so that one left running stops once idle.
func (s *Service) Recover(ctx context.Context) error {
	envs, err := s.Store.Environments(ctx)
	if err != nil {
		return err
	}
	for _, env := range envs {
		list, err := s.Store.MCPServers(ctx, env.ID)
		if err != nil {
			return err
		}
		for _, m := range list {
			if m.Status == "installing" && !s.Installing(m.ID) {
				s.setStatus(ctx, m, "failed", "Studio stopped during the install: reinstall the server")
			}
			if m.BrokerID != "" && s.Brokers != nil {
				s.touchBroker(m)
			}
		}
	}
	return nil
}

// launch is how Studio starts a package server's process: the installed program with its
// arguments, and the environment, its extra variables included, with secret values, or the
// placeholders of fields in placeholder mode, filled in.
func (s *Service) launch(ctx context.Context, m store.MCPServer) (endpoint, error) {
	p, err := PackageOf(m)
	if err != nil {
		return endpoint{}, err
	}
	if m.Install == nil || m.Install.Path == "" {
		return endpoint{}, fmt.Errorf("%s isn't installed: reinstall it in Studio", m.Title)
	}
	values := maps.Clone(m.FieldValues)
	if values == nil {
		values = map[string]string{}
	}
	var secrets [][]byte
	for field, id := range m.Secrets {
		v, err := s.Vault.Value(ctx, m.EnvironmentID, id)
		if err != nil {
			return endpoint{}, fmt.Errorf("the secret of field %s: %w", field, err)
		}
		secrets = append(secrets, []byte(v))
		s.warnWeak(m, field, []byte(v))
		if ph := m.Placeholders[field]; ph != "" && len(m.PlaceholderHosts[field]) > 0 {
			v = ph
		}
		values[field] = v
	}
	args, env := p.run(values)
	env = withExtraEnv(env, m.Extras, values)
	run, err := startImage(p, *m.Install)
	if err != nil {
		return endpoint{}, err
	}
	return endpoint{Kind: "stdio", Start: agentproto.StartMCP{Server: m.Slug, Command: append([]string{m.Install.Path}, args...), Env: env, Image: run},
		Secrets: secrets, server: m}, nil
}

// dialStdio starts a package server's process for a computer in its broker VM, starting the
// VM if need be, and connects Studio's MCP client to its stdio. A broker that runs as many
// processes as it takes loses the one of this server used least recently.
func (s *Service) dialStdio(ctx context.Context, e endpoint, computer string, opts *sdk.ClientOptions) (*upstream, error) {
	if s.Brokers == nil || s.Guest == nil {
		return nil, errNoBrokers
	}
	m := e.server
	sb, err := s.broker(ctx, m)
	if err != nil {
		return nil, fmt.Errorf("Studio couldn't start the broker VM: %w", err)
	}
	// The process starts once the companions' ready ports answer, which it may wait for.
	wait, err := s.ensureCompanions(ctx, m, sb.ID)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, startTimeout+wait)
	defer cancel()
	req := e.Start
	req.Computer = computer
	if req.Computer == "" {
		req.Computer = agentproto.MCPStudio
	}
	rwc, err := s.Guest.OpenMCP(ctx, sb.ID, req)
	if errors.Is(err, agentchan.ErrMCPFull) && s.dropOldest(m.ID) {
		deadline := time.Now().Add(fullWait)
		for errors.Is(err, agentchan.ErrMCPFull) && time.Now().Before(deadline) && ctx.Err() == nil {
			time.Sleep(250 * time.Millisecond)
			rwc, err = s.Guest.OpenMCP(ctx, sb.ID, req)
		}
	}
	if err != nil {
		return nil, maskErr(err, e.Secrets)
	}
	client := sdk.NewClient(&sdk.Implementation{Name: "sandbox-studio", Version: version.Version}, opts)
	cs, err := client.Connect(ctx, &sdk.IOTransport{Reader: rwc, Writer: closeOnce{rwc}}, nil)
	if err != nil {
		rwc.Close()
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			err = fmt.Errorf("the server's process ran for %s without answering Studio, so Studio stopped it", spell(startTimeout+wait))
		} else {
			err = fmt.Errorf("the server's process: %w", err)
		}
		if tail := s.stderrTail(ctx, sb.ID, m.Slug, req.Computer); tail != "" {
			err = fmt.Errorf("%w; it wrote: %s", err, tail)
		}
		return nil, maskErr(err, e.Secrets)
	}
	u := &upstream{cs: cs, config: e.hash(), idle: processIdleFor(m),
		proc: &brokerProc{server: m, brokerID: sb.ID, computer: req.Computer, started: time.Now()}}
	u.used.Store(time.Now().Unix())
	return u, nil
}

// closeOnce leaves the stream's closing to the reader's side: IOTransport closes both.
type closeOnce struct{ io.Writer }

func (closeOnce) Close() error { return nil }

// stderrTail is the last lines a process wrote to stderr, to say why it didn't start.
func (s *Service) stderrTail(ctx context.Context, brokerID, slug, computer string) string {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	if name, ok := agentproto.CallerCompanion(computer); ok {
		// A companion's output, for a device code it printed.
		out, err := s.Guest.CompanionLog(ctx, brokerID, agentproto.MCPCompanionRef{Server: slug, Name: name})
		if err != nil {
			return ""
		}
		if len(out) > 2000 {
			out = out[len(out)-2000:]
		}
		return out
	}
	l, err := s.Guest.MCPLog(ctx, brokerID, slug)
	if err != nil {
		return ""
	}
	return lastLines(strings.TrimSpace(l.Processes[computer]), 500)
}

// lastLines is the end of out, at most n bytes, from the start of a line when it has a whole
// one: a line cut in the middle reads as garbage.
func lastLines(out string, n int) string {
	if len(out) <= n {
		return out
	}
	out = out[len(out)-n:]
	if i := strings.IndexByte(out, '\n'); i >= 0 && i < len(out)-1 {
		out = out[i+1:]
	}
	return "…\n" + out
}

// dropOldest closes the session of a server used least recently, to make room for another.
func (s *Service) dropOldest(mcpID string) bool {
	s.mu.Lock()
	var key sessionKey
	var oldest *upstream
	for k, u := range s.sessions {
		if k.mcpID == mcpID && (oldest == nil || u.used.Load() < oldest.used.Load()) {
			key, oldest = k, u
		}
	}
	s.mu.Unlock()
	if oldest == nil {
		return false
	}
	s.drop(key, oldest)
	return true
}

// liveSession returns a session of a server that is open, if any: a package server's list is
// read on it, as a list never starts a broker VM.
func (s *Service) liveSession(mcpID string) *upstream {
	s.mu.Lock()
	defer s.mu.Unlock()
	for k, u := range s.sessions {
		if k.mcpID == mcpID {
			return u
		}
	}
	return nil
}
