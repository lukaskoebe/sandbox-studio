//go:build !e2e

package main

import (
	"context"
	"crypto/x509"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/lukaskoebe/sandbox-studio/internal/agentbin"
	"github.com/lukaskoebe/sandbox-studio/internal/agentmem"
	"github.com/lukaskoebe/sandbox-studio/internal/diskspace"
	"github.com/lukaskoebe/sandbox-studio/internal/doctor"
	"github.com/lukaskoebe/sandbox-studio/internal/gateway"
	"github.com/lukaskoebe/sandbox-studio/internal/harnessupdates"
	"github.com/lukaskoebe/sandbox-studio/internal/hostlogins"
	"github.com/lukaskoebe/sandbox-studio/internal/imagecache"
	"github.com/lukaskoebe/sandbox-studio/internal/mcp"
	"github.com/lukaskoebe/sandbox-studio/internal/memory"
	"github.com/lukaskoebe/sandbox-studio/internal/msbdb"
	"github.com/lukaskoebe/sandbox-studio/internal/npmrelease"
	"github.com/lukaskoebe/sandbox-studio/internal/paths"
	"github.com/lukaskoebe/sandbox-studio/internal/policy"
	"github.com/lukaskoebe/sandbox-studio/internal/remote"
	"github.com/lukaskoebe/sandbox-studio/internal/runtime"
	"github.com/lukaskoebe/sandbox-studio/internal/sandboxes"
	"github.com/lukaskoebe/sandbox-studio/internal/sshconfig"
	"github.com/lukaskoebe/sandbox-studio/internal/store"
)

// The production side of the seams the e2e build (runtime_e2e.go) fills with fakes.

func installGuestAgent(dir, arch string) error { return agentbin.Install(dir, arch) }

func ensureRuntime(ctx context.Context) (*runtime.Upgrade, error) { return runtime.Ensure(ctx) }

func newRuntime(opts runtime.Options, log *slog.Logger) studioRuntime {
	opts.Log = log
	return runtime.New(opts)
}

// nestedVirt is what msb says of the host's nested virtualization.
func nestedVirt(ctx context.Context) (bool, string) { return runtime.NestedVirt(ctx) }

// msbVMs is vmHost on the real microsandbox.
type msbVMs struct{ rt *runtime.Runtime }

func hostVMs() vmHost { return msbVMs{runtime.New(runtime.Options{})} }

func (m msbVMs) names(ctx context.Context) ([]string, error) {
	statuses, err := m.rt.Statuses(ctx, "")
	if err != nil {
		return nil, err
	}
	return slices.Sorted(maps.Keys(statuses)), nil
}

func (m msbVMs) stop(ctx context.Context, name string) error   { return m.rt.Stop(ctx, name) }
func (m msbVMs) remove(ctx context.Context, name string) error { return m.rt.Remove(ctx, name) }
func (m msbVMs) removeCheckpoints(ctx context.Context, sandboxIDs []string) error {
	return runtime.RemoveCheckpoints(ctx, sandboxIDs)
}

// hostDiskDirs are the directories whose disks the host disk watch looks at: the data
// directory and microsandbox's home, which keeps the images and the computers' disks.
func hostDiskDirs(data string) []string {
	dirs := []string{data}
	if home, err := msbdb.Home(); err == nil {
		dirs = append(dirs, home)
	}
	return dirs
}

// imageCache is microsandbox's image cache and where it is.
func imageCache(string) (imagecache.Images, string) {
	return runtime.ImageCache{}, runtime.ImageCacheDir()
}

// hostMemoryTotal is the host's memory, which starting a computer warns about filling.
func hostMemoryTotal() (uint64, error) { return doctor.HostMemory() }

// hostMemoryFree reads the host's available and total memory, for the computers to give their
// file cache back when it runs short; nil where the doctor can't read it (only Linux can).
func hostMemoryFree() func() (available, total uint64, err error) {
	read := doctor.HostProbes().MemInfo
	if read == nil {
		return nil
	}
	return func() (uint64, uint64, error) {
		m, err := read()
		return m.Available, m.Total, err
	}
}

// hostDiskFree is the free space under a directory, for the host disk watch.
func hostDiskFree(dir string) (uint64, error) { return diskspace.Free(dir) }

func hostProbes() doctor.Probes {
	p := doctor.HostProbes()
	p.MSBPath = runtime.MSBPath
	p.ImageCached = runtime.ImageCached
	p.MSBDB = checkMSBDB
	return p
}

// msbRepaired describes the repair repairMSBDB made when Studio started, if it made one;
// msbHeldFix says what to do when it couldn't, because other processes had the database open.
var msbRepaired, msbHeldFix string

// prepareMSBHome makes microsandbox's home private to this account and checks the directories
// above it the way msb 0.7.12 and later does, before Studio locks it or upgrades msb. msb
// refuses a database that another account could swap out, and every msb call fails then; so
// Studio stops here instead, before it changes anything, and an update rolls back to the
// Studio that still works with the old msb.
func prepareMSBHome(log *slog.Logger) error {
	home, err := msbdb.Home()
	if err != nil {
		return nil
	}
	tightened, err := msbdb.PrepareHome(home)
	if tightened {
		log.Info("made microsandbox's home private to this account, and behind a link its storage folders writable only by it, as msb requires", "home", home)
	}
	if _, unsafe := errors.AsType[*msbdb.UnsafeHome](err); unsafe {
		return err
	}
	if err != nil {
		log.Warn("could not check microsandbox's home", "home", home, "err", err)
	}
	return nil
}

// lockMSB takes a lock in microsandbox's home for this Studio. Two Studios with different
// data directories share it otherwise, and one repairing msb's database while the other uses
// it damages the database.
func lockMSB() (release func() error, dir string, err error) {
	path, err := msbdb.Path()
	if err != nil {
		return nil, "", err
	}
	dir = filepath.Dir(path)
	// msb makes its db directory private itself; this is the same mode before it does.
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, dir, err
	}
	release, err = store.TryLock(filepath.Join(dir, "studio.lock"))
	return release, dir, err
}

// gitByDefault moves teammates and environments into git (internal/gitdefault).
const gitByDefault = true

// disksEvery is how often Studio asks the guests how full their disks are: 0 is the
// sandbox manager's minute.
const disksEvery = 0

// storageEvery is how long views trust what msb last said of the layout of the VMs' disks: 0 is
// the manager's default.
const storageEvery = 0

// repairMSBDB checks msb's database before any msb call opens it. A damaged one is moved
// aside and rebuilt from the rows that can still be read; then msb indexes the snapshots on
// disk again, so the checkpoints are found.
func repairMSBDB(ctx context.Context, log *slog.Logger) {
	path, err := msbdb.Path()
	if err != nil {
		return
	}
	var d *msbdb.Damaged
	if err := msbdb.Check(ctx, path); !errors.As(err, &d) {
		if err != nil {
			log.Warn("could not check microsandbox's database", "path", path, "err", err)
		}
		return
	}
	// VMs outlive Studio, and Studio's SSH proxies and msb commands open the database too.
	// Moving it aside under them damages the new one: SQLite there deletes the -wal and -shm
	// files at the old paths when it closes them, which by then are the new database's.
	if held := msbHeld(runningVMs(sandboxes.VMPrefix), msbHolders(path)); held != "" {
		msbHeldFix = held + " Then start Studio again: it moves the damaged database aside, keeping it, and rebuilds it from what it can still read."
		log.Error("microsandbox's database is damaged, but other processes have it open, so Studio leaves it as it is", "path", path, "problem", d.Detail, "held", held)
		return
	}
	log.Error("microsandbox's database is damaged; repairing it", "path", path, "problem", d.Detail)
	r, err := msbdb.Fix(ctx, path, time.Now())
	if err != nil {
		log.Error("could not repair microsandbox's database", "path", path, "err", err)
		return
	}
	msbRepaired = r.Summary()
	msbdb.Seal()
	if n, err := runtime.ReindexSnapshots(ctx); err != nil {
		log.Error("msb could not index its snapshots again", "err", err)
		msbRepaired += "; indexing the checkpoints again failed: " + err.Error()
	} else {
		msbRepaired += fmt.Sprintf("; msb indexed %d snapshots again", n)
	}
	log.Warn("repaired microsandbox's database", "aside", r.Aside, "salvaged", r.Salvaged, "rows", r.Rows,
		"partial", r.Partial, "summary", msbRepaired)
}

// keepMSBDBBeforeUpgrade copies msb's catalog before this Studio's msb first opens it: a newer
// msb migrates it, and the copy is what an older one could still use.
func keepMSBDBBeforeUpgrade(ctx context.Context, log *slog.Logger) {
	path, err := msbdb.Path()
	if err != nil {
		return
	}
	out, err := msbdb.KeepBefore(ctx, path, runtime.MSBVersion(), 2)
	if err != nil {
		log.Warn("could not copy microsandbox's database before this msb opens it", "path", path, "err", err)
	} else if out != "" {
		log.Info("copied microsandbox's database before this msb opens it", "copy", out)
	}
}

func init() { runtime.CatalogID = catalogID }

// catalogID asks a new process of this binary for the id of msb's record of the VM name:
// this one's msb library has the catalog open, and only msb may open it here.
func catalogID(ctx context.Context, name string) (int64, error) {
	out, err := runSelf(ctx, 30*time.Second, "msb-sandbox-id", name)
	if err != nil {
		return 0, err
	}
	return strconv.ParseInt(out, 10, 64)
}

// runSelf runs a new process of this binary with args and returns what it printed, or what it
// printed to stderr as the error. It is how this process touches msb's catalog files once its
// msb library has the catalog open (see msbdb.ErrSealed).
func runSelf(ctx context.Context, timeout time.Duration, args ...string) (string, error) {
	self, err := os.Executable()
	if err != nil {
		return "", err
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, self, args...)
	var stderr strings.Builder
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		if msg := strings.TrimSpace(stderr.String()); msg != "" {
			return "", errors.New(msg)
		}
		return "", err
	}
	return strings.TrimSpace(string(out)), nil
}

// msbBackup has a new process of this binary copy msb's catalog, and returns the copy. This
// process must not: it reads the catalog's files, and a file a process closes drops every
// POSIX lock the process holds on it, the msb library's SQLite locks too. Without them,
// another msb process (a VM's, a command's) that closes the catalog takes itself for its last
// user, checkpoints it and deletes its WAL under the library. From then on, what the library
// writes is lost to every other process, and what it reads can fail as "database disk image
// is malformed".
func msbBackup(ctx context.Context) (string, error) {
	return runSelf(ctx, 2*time.Minute, "msb-backup")
}

// runMSBBackup copies msb's catalog next to it and prints the copy, for msbBackup.
func runMSBBackup(args []string) int {
	if len(args) != 0 {
		fmt.Fprintln(os.Stderr, "usage: studio msb-backup")
		return 2
	}
	path, err := msbdb.Path()
	if err == nil {
		var out string
		if out, err = msbdb.Backup(context.Background(), path, time.Now(), msbBackupsKept); err == nil {
			fmt.Println(out)
			return 0
		}
	}
	fmt.Fprintln(os.Stderr, err)
	return 1
}

// runMSBSandboxID prints the id of msb's record of the VM name, for catalogID.
func runMSBSandboxID(args []string) int {
	if len(args) != 1 {
		fmt.Fprintln(os.Stderr, "usage: studio msb-sandbox-id NAME")
		return 2
	}
	path, err := msbdb.Path()
	if err == nil {
		var id int64
		if id, err = msbdb.SandboxID(context.Background(), path, args[0]); err == nil {
			fmt.Println(id)
			return 0
		}
	}
	fmt.Fprintln(os.Stderr, err)
	return 1
}

// checkMSBDB is the doctor's probe of msb's database: its integrity, while this process's
// msb library hasn't opened it yet, then whether msb can read it.
func checkMSBDB(ctx context.Context) (problem, repaired, fix string) {
	if home, err := msbdb.Home(); err == nil {
		if u, unsafe := errors.AsType[*msbdb.UnsafeHome](msbdb.CheckHome(home)); unsafe {
			return strings.TrimSuffix(u.Error(), " "+u.Fix), "", u.Fix
		}
	}
	if path, err := msbdb.Path(); err == nil && !msbdb.Sealed() {
		var d *msbdb.Damaged
		if err := msbdb.Check(ctx, path); errors.As(err, &d) {
			if msbHeldFix != "" {
				return d.Error(), "", msbHeldFix
			}
			return d.Error(), "", runtime.RepairOnRestart
		}
	}
	// msb opens the catalog next: from then on only msb reads it in this process.
	msbdb.Seal()
	var ce *runtime.CatalogError
	if err := runtime.CheckCatalog(ctx); errors.As(err, &ce) {
		return ce.Err.Error(), "", ce.Fix
	}
	return "", msbRepaired, ""
}

// storageProbe is the doctor's question to msb of how far it has moved the disks of Studio's
// sandboxes, from list, to its protected layout.
func storageProbe(list func(context.Context) ([]store.Sandbox, error)) func(context.Context) ([]doctor.StorageIssue, error) {
	return func(ctx context.Context) ([]doctor.StorageIssue, error) {
		states, err := runtime.StorageStates(ctx, sandboxes.VMPrefix)
		if err != nil || len(states) == 0 {
			return nil, err
		}
		names := map[string]string{}
		var byID map[string]store.Sandbox
		if sbs, err := list(ctx); err == nil {
			byID = sandboxesByID(sbs)
			for _, sb := range sbs {
				names[sandboxes.VMName(sb)] = sb.Name
			}
		}
		issues := make([]doctor.StorageIssue, len(states))
		for n, st := range states {
			_, leftover := leftoverVM(byID, st.VM)
			issues[n] = doctor.StorageIssue{Sandbox: names[st.VM], VM: st.VM, Status: st.Status, Running: st.Running, Reasons: st.Reasons, Leftover: leftover}
		}
		return issues, nil
	}
}

// lostVMsProbe is the doctor's comparison of Studio's sandboxes, from list, with the VMs msb's
// catalog has.
func lostVMsProbe(list func(context.Context) ([]store.Sandbox, error)) func(context.Context) ([]doctor.LostVM, error) {
	return func(ctx context.Context) ([]doctor.LostVM, error) {
		sbs, err := list(ctx)
		if err != nil {
			return nil, err
		}
		if len(sbs) == 0 {
			return nil, nil
		}
		statuses, err := runtime.New(runtime.Options{}).Statuses(ctx, sandboxes.VMPrefix)
		if err != nil {
			return nil, err
		}
		return findLostVMs(sbs, statuses, runtime.LostDisks), nil
	}
}

// leftoversProbe is the doctor's search for VMs msb keeps under Studio's names that no
// sandbox of Studio's, from list, uses.
func leftoversProbe(list func(context.Context) ([]store.Sandbox, error)) func(context.Context) ([]doctor.LeftoverVM, error) {
	return func(ctx context.Context) ([]doctor.LeftoverVM, error) {
		sbs, err := list(ctx)
		if err != nil || len(sbs) == 0 {
			return nil, err
		}
		statuses, err := runtime.New(runtime.Options{}).Statuses(ctx, sandboxes.VMPrefix)
		if err != nil {
			return nil, err
		}
		return findLeftoverVMs(sbs, statuses), nil
	}
}

func sandboxEgress(gw *gateway.Gateway) sandboxes.Egress { return gw }

// leadUtility is the model Lead calls: the environment's utility model, as memory calls it.
func leadUtility(u func(store.Provider, string) (agentmem.LLM, agentmem.UtilityModel, error)) func(store.Provider, string) (agentmem.LLM, agentmem.UtilityModel, error) {
	return u
}

// viewUtility is the model that writes the sentences of MCP calls' cards: the environment's
// utility model, as memory calls it.
func viewUtility(u func(store.Provider, string) (agentmem.LLM, agentmem.UtilityModel, error)) func(store.Provider, string) (agentmem.LLM, agentmem.UtilityModel, error) {
	return u
}

func serveSSH(ctx context.Context, vm string, keys runtime.SSHKeys) error {
	return runtime.ServeSSH(ctx, vm, keys)
}

func sshUserConfig(paths.Paths) (string, error) { return sshconfig.DefaultUserConfig() }

// upstreamDial is the gateway's dialer; nil is its default, public addresses only.
func upstreamDial() gatewayDial { return nil }

// upstreamRoots are the roots the gateway checks upstream certificates against; nil is the
// system's.
func upstreamRoots() *x509.CertPool { return nil }

// forgeClient is the git remote's client for forges; nil is its default, public addresses
// only.
func forgeClient(string) *http.Client { return nil }

// modelsClient lists the models of OpenAI-compatible endpoints; nil is its default, public
// addresses only.
func modelsClient() *http.Client { return nil }

// mcpClient reaches the MCP servers Studio owns; nil is its default, public addresses only.
func mcpClient() *http.Client { return nil }

// embedAssets are the embedding model and llama.cpp, downloaded into dir on the first memory
// write.
func embedAssets(dir string) memory.Assets { return memory.DefaultAssets(dir) }

// mcpHold is how long a call to review is held for a decision; 0 is mcp's 30 s.
const mcpHold = 0

// mcpConnectHold is how long request_mcp waits for the user; 0 is mcpHold.
const mcpConnectHold = 0

// heartbeatEvery is how often the check-ins and scheduled runs are looked at; 0 is a minute.
const heartbeatEvery = 0

// reminderEvery is how often due reminders are looked for; 0 is 15 s.
const reminderEvery = 0

// mcpRegistry searches the official MCP Registry, public addresses only.
func mcpRegistry() *mcp.Registry { return &mcp.Registry{} }

// mcpImages resolves MCP servers' container images, at registries on public addresses only.
func mcpImages() mcp.Images { return mcp.NewImages() }

// mcpIndex reads npm, PyPI and GitHub, public addresses only.
func mcpIndex() *mcp.Index { return &mcp.Index{} }

// mcpTemplates are templates besides Studio's own: none.
func mcpTemplates() []mcp.Template { return nil }

// harnessReleases asks npm for the harnesses' newest releases.
func harnessReleases() *npmrelease.Finder { return &npmrelease.Finder{} }

// harnessPace and harnessMode are how the coding agents' updates start out.
var harnessPace, harnessMode = harnessupdates.DefaultPace, harnessupdates.ModeTell

// hostLogins finds the CLIs' logins in the home directory of the user Studio runs as.
func hostLogins(string) *hostlogins.Finder {
	home, err := os.UserHomeDir()
	if err != nil {
		return nil
	}
	return &hostlogins.Finder{Home: home}
}

// registerControl adds the e2e control API to the API mux; production has none.
func registerControl(*http.ServeMux, *store.Store, *policy.Engine, *gateway.Gateway, *remote.Server) {
}

// msbBackupEvery is how often Studio looks whether msb's catalog changed since its last copy,
// and msbBackupsKept how many copies it keeps.
const (
	msbBackupEvery = 5 * time.Minute
	msbBackupsKept = 10
)

// msbBackuper keeps copies of msb's catalog next to it, so a catalog damaged later can be
// restored with its sandboxes' current VMs: `studio restore-msb-db` picks the copy that
// knows the most of them.
type msbBackuper struct{ soon chan struct{} }

// Soon asks for a copy now, after a change of a sandbox's VM.
func (b *msbBackuper) Soon() {
	select {
	case b.soon <- struct{}{}:
	default:
	}
}

// backupMSBDB copies msb's catalog whenever it changed, every msbBackupEvery or when asked,
// each time in a process of its own (msbBackup).
func backupMSBDB(ctx context.Context, log *slog.Logger) *msbBackuper {
	b := &msbBackuper{soon: make(chan struct{}, 1)}
	path, err := msbdb.Path()
	if err != nil {
		return b
	}
	go func() {
		var copied time.Time // when the catalog had last changed at the last copy
		tick := time.NewTicker(msbBackupEvery)
		defer tick.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-tick.C:
			case <-b.soon:
			}
			changed := msbdb.Changed(path)
			if changed.IsZero() || !changed.After(copied) {
				continue
			}
			if out, err := msbBackup(ctx); err != nil {
				log.Warn("could not back up microsandbox's database", "path", path, "err", err)
			} else {
				copied = changed
				log.Debug("backed up microsandbox's database", "copy", out)
			}
		}
	}()
	return b
}

// connectedSSH is the ssh program that reaches the Studios on other computers.
func connectedSSH() (string, []string) { return "ssh", nil }
