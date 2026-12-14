// Package doctor checks that a host can run Studio: the msb runtime, hardware
// virtualization, the base image, the data directory and the loopback ports. Every check
// goes through an injected probe, so the checks are unit-testable on any OS.
//
// The package has no CGO dependencies; the probes that need the microsandbox SDK are
// filled in by cmd/studio.
package doctor

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"slices"
	"strings"
	"time"

	"github.com/lukaskoebe/sandbox-studio/internal/hostdisk"
	"github.com/lukaskoebe/sandbox-studio/internal/logfiles"
	"github.com/lukaskoebe/sandbox-studio/internal/resources"
)

// Status is the outcome of a check.
type Status string

// Check outcomes, from best to worst.
const (
	OK   Status = "ok"
	Warn Status = "warn"
	Fail Status = "fail"
)

func (s Status) rank() int {
	switch s {
	case Fail:
		return 2
	case Warn:
		return 1
	}
	return 0
}

// Check is the result of one check.
type Check struct {
	ID      string `json:"id" doc:"Stable identifier, e.g. msb or kvm"`
	Name    string `json:"name"`
	Status  Status `json:"status" enum:"ok,warn,fail"`
	Message string `json:"message"`
	Fix     string `json:"fix,omitempty" doc:"How to fix a warning or failure"`
}

// Report is the result of a doctor run.
type Report struct {
	Status    Status    `json:"status" enum:"ok,warn,fail" doc:"The worst status of all checks"`
	Checks    []Check   `json:"checks"`
	CheckedAt time.Time `json:"checkedAt"`
}

// Problems returns the checks that are not ok.
func (r Report) Problems() []Check {
	var out []Check
	for _, c := range r.Checks {
		if c.Status != OK {
			out = append(out, c)
		}
	}
	return out
}

// Probes are the doctor's view of the host. A nil probe skips the checks that need it.
type Probes struct {
	GOOS, GOARCH string

	// Embedder reports whether memory's embedding model is loaded, or why it can't load and
	// how to fix that.
	Embedder func() (ready bool, problem, fix string)

	// MSBDB checks msb's own database: problem is what makes it unusable and fix how to fix
	// that; repaired describes a repair Studio made to it when it started.
	MSBDB func(ctx context.Context) (problem, repaired, fix string)

	// LostVMs lists the sandboxes whose VM msb's catalog has no record of.
	LostVMs func(ctx context.Context) ([]LostVM, error)

	// Storage lists the sandboxes whose disks msb hasn't moved to the layout msb 0.7.12 and
	// later keep them in.
	Storage func(ctx context.Context) ([]StorageIssue, error)

	// Leftovers lists the VMs msb keeps under Studio's names that no sandbox of Studio's uses.
	Leftovers func(ctx context.Context) ([]LeftoverVM, error)

	// MSBPath returns the installed msb executable, or an error if there is none.
	MSBPath func() (string, error)
	// Run runs a program and returns its combined output. A non-zero exit is an error.
	Run func(ctx context.Context, name string, args ...string) (string, error)

	// Stat and Access inspect a device file; Access checks read and write permission.
	Stat   func(path string) (fs.FileInfo, error)
	Access func(path string) error
	// KVMGroup reports whether the user is listed in the kvm group, and whether this
	// process already has that group.
	KVMGroup func() (member, active bool, err error)

	// HVF reports whether Hypervisor.framework is available (macOS).
	HVF func() (bool, error)
	// WHP reports whether the Windows Hypervisor Platform is enabled (Windows).
	WHP func() (bool, error)
	// JobBlocksBreakaway reports whether Studio runs in a Windows job object that doesn't
	// let its child processes leave it (Windows).
	JobBlocksBreakaway func() (bool, error)

	// ImageCached reports whether msb already has the image.
	ImageCached func(ctx context.Context, ref string) (bool, error)
	// ImagePullable checks that the registry serves the image.
	ImagePullable func(ctx context.Context, ref string) error
	// RegistryLogins returns the registry hosts Docker's config has a saved login for.
	RegistryLogins func() ([]string, error)

	// Writable checks that a file can be created in dir.
	Writable func(dir string) error
	// DiskFree returns the bytes available to the user under dir.
	DiskFree func(dir string) (uint64, error)
	// Purgeable says DiskFree leaves out what the system can purge, as on macOS
	// (hostdisk.Purgeable): there Studio only warns of a full disk.
	Purgeable bool
	// PortFree checks that a TCP address can be listened on.
	PortFree func(addr string) error
	// Memory returns the host's total memory in bytes.
	Memory func() (uint64, error)
	// OOMKillers lists the out-of-memory killers running in user space (Linux).
	OOMKillers func() ([]OOMKiller, error)
	// MemInfo reads the host's memory and swap (Linux).
	MemInfo func() (MemInfo, error)

	// SSHAgent reports how many keys the host's SSH agent holds, or why Studio can't reach
	// it and how to fix that.
	SSHAgent func(ctx context.Context) (keys int, fix string, err error)

	// ComputersMemory is the memory Studio's running VMs are given, in MiB, how many run, and
	// the host's memory in bytes (0 when unknown).
	ComputersMemory func(ctx context.Context) (usedMiB uint64, running int, hostBytes uint64, err error)

	// LastRun is the crash file of Studio's run before this one (logfiles.LastRun); ok is
	// false when none left one.
	LastRun func() (c logfiles.Crash, ok bool, err error)
}

// LostVM is a sandbox whose VM msb's catalog has no record of, typically after its damaged
// database was rebuilt from an older copy.
type LostVM struct {
	Sandbox string // the sandbox's name
	VM      string // the VM Studio expects
	// Disks is whether the VM's disks are still in microsandbox's home, so that the sandbox
	// can be repaired.
	Disks bool
	// Known are the VMs of the sandbox's other generations msb still has a record of.
	Known []string
}

// LeftoverVM is a VM msb keeps under one of Studio's names that no sandbox of Studio's uses:
// left over from a create, fork or rebase whose cleanup didn't get through to msb.
type LeftoverVM struct {
	VM     string // the VM's name
	Status string // msb's status of it: running, stopped, …
	// Sandbox is the name of the sandbox it is an older VM of, or "" when no sandbox of
	// Studio's has its id.
	Sandbox string
}

// StorageIssue is a sandbox whose disks msb hasn't moved to its protected layout, which
// checkpoints, forks and disk resizes need.
type StorageIssue struct {
	Sandbox string // the sandbox's name
	VM      string
	// Status is msb's: eligible, in_progress, maintenance_required, recovery_required or
	// unavailable.
	Status  string
	Running bool
	Reasons []string
	// Leftover is whether no sandbox of Studio's uses the VM: the Leftover VMs check
	// reports it, to be removed rather than repaired.
	Leftover bool
}

// Options are what the checks look at.
type Options struct {
	DataDir    string
	Image      string
	MSBVersion string // the msb version the SDK expects; empty skips the comparison
	// Ports are the loopback addresses Studio listens on. Owned ones are already held by
	// this Studio process and are not probed.
	Ports []string
	Owned map[string]bool
	// AgentForges is the number of SSH forges that sign with the host's SSH agent; with
	// none, the agent isn't checked.
	AgentForges int
	// MSBHome is microsandbox's home, which keeps the images and the computers' disks: the
	// disk check looks at the fuller of its disk and the data directory's.
	MSBHome string
}

// LowMemory is the host memory below which the memory check warns: a computer takes
// resources.DefaultMemoryMiB by default, and a teammate's browser takes more besides. A
// machine sold with 8 GB reports about 7.6 GiB, the firmware and graphics keeping the rest,
// and passes.
const LowMemory = 7 << 30

// Run performs every check and returns the report.
func Run(ctx context.Context, p Probes, o Options) Report {
	var checks []Check
	checks = append(checks, checkMSB(ctx, p, o)...)
	if p.MSBDB != nil {
		checks = append(checks, checkMSBDB(ctx, p))
	}
	if p.LostVMs != nil {
		checks = append(checks, checkLostVMs(ctx, p))
	}
	if p.Leftovers != nil {
		checks = append(checks, checkLeftovers(ctx, p))
	}
	if p.Storage != nil {
		checks = append(checks, checkStorage(ctx, p))
	}
	checks = append(checks, checkVirtualization(p)...)
	if o.Image != "" {
		checks = append(checks, checkImage(ctx, p, o.Image))
	}
	checks = append(checks, checkData(p, o.DataDir, o.MSBHome)...)
	if p.Memory != nil {
		checks = append(checks, checkMemory(p))
	}
	if p.ComputersMemory != nil {
		checks = append(checks, checkComputersMemory(ctx, p))
	}
	if p.OOMKillers != nil {
		checks = append(checks, checkOOM(p))
	}
	for _, addr := range o.Ports {
		checks = append(checks, checkPort(p, addr, o.Owned[addr]))
	}
	if o.AgentForges > 0 && p.SSHAgent != nil {
		checks = append(checks, checkSSHAgent(ctx, p, o.AgentForges))
	}
	if p.Embedder != nil {
		checks = append(checks, checkEmbedder(p))
	}
	if p.LastRun != nil {
		checks = append(checks, checkLastRun(p))
	}
	r := Report{Status: OK, Checks: checks, CheckedAt: time.Now().UTC()}
	for _, c := range checks {
		if c.Status.rank() > r.Status.rank() {
			r.Status = c.Status
		}
	}
	return r
}

// checkLastRun warns when Studio crashed the last time it ran, naming the file with the
// crash's stacks.
func checkLastRun(p Probes) Check {
	c := Check{ID: "last-run", Name: "Last run"}
	last, ok, err := p.LastRun()
	switch {
	case err != nil:
		return c.with(Warn, "Whether Studio crashed last time is unknown: "+err.Error(), "")
	case !ok:
		return c.with(OK, "No earlier run of Studio left a crash file.", "")
	case last.Crashed():
		return c.with(Warn, fmt.Sprintf("Studio crashed last time: %s (started %s).", last.Path, last.At.Local().Format("2006-01-02 15:04")),
			"Studio started again by itself. If it keeps crashing, file a bug with `studio diagnostics`' archive, which holds this file, after looking at it.")
	}
	return c.with(OK, "Studio didn't crash last time.", "")
}

// checkEmbedder reports memory's embedding model. One that can't load is a warning: search
// still works, by keywords.
func checkEmbedder(p Probes) Check {
	c := Check{ID: "embedder", Name: "Memory embedding model", Status: OK}
	ready, problem, fix := p.Embedder()
	switch {
	case problem != "":
		c.Status, c.Message, c.Fix = Warn, problem+"; memory search uses keywords only", fix
	case ready:
		c.Message = "loaded"
	default:
		c.Message = "loads with the first memory that needs it"
	}
	return c
}

// checkMSBDB reports msb's database. An unusable one fails: no sandbox can be listed,
// started or created. One Studio repaired is a warning, as the repair may have lost rows.
func checkMSBDB(ctx context.Context, p Probes) Check {
	c := Check{ID: "msb-db", Name: "microsandbox database", Status: OK, Message: "passed its integrity check"}
	problem, repaired, fix := p.MSBDB(ctx)
	switch {
	case problem != "":
		c.Status, c.Message, c.Fix = Fail, problem, fix
	case repaired != "":
		c.Status, c.Message = Warn, repaired
		c.Fix = "Computers that msb no longer knows show as without a VM; their disks stay in ~/.microsandbox/sandboxes. " +
			"The damaged file stays where the message says until you delete it."
	}
	return c
}

// checkLostVMs reports the sandboxes msb's catalog has no VM for: they can't start. One whose
// disks are kept is repaired from its page.
func checkLostVMs(ctx context.Context, p Probes) Check {
	c := Check{ID: "msb-vms", Name: "Computer VMs", Status: OK, Message: "microsandbox has every computer's VM"}
	lost, err := p.LostVMs(ctx)
	if err != nil {
		return c.with(Warn, "could not compare Studio's computers with microsandbox's: "+err.Error(), "")
	}
	if len(lost) == 0 {
		return c
	}
	var each []string
	repairable, gone := 0, 0
	for _, l := range lost {
		s := fmt.Sprintf("%s (%s", l.Sandbox, l.VM)
		if len(l.Known) > 0 {
			s += "; microsandbox knows only " + strings.Join(l.Known, ", ")
		}
		if l.Disks {
			repairable++
		} else {
			gone++
			s += "; its disks are gone too"
		}
		each = append(each, s+")")
	}
	msg := fmt.Sprintf("microsandbox has no record of the VM of %s, so %s can't start: %s",
		plural(len(lost), "1 computer", fmt.Sprintf("%d computers", len(lost))), plural(len(lost), "it", "they"), strings.Join(each, "; "))
	var fix string
	switch {
	case gone == 0:
		fix = "Open " + plural(repairable, "it", "each") + " in Studio and choose Repair: Studio gives the VM a new record around its kept disks and starts it."
	case repairable == 0:
		fix = "Their disks aren't in microsandbox's home. If microsandbox's home moved, start Studio with MSB_HOME set to it; otherwise delete " + plural(gone, "the computer", "the computers") + "."
	default:
		fix = "Open the ones whose disks are kept in Studio and choose Repair. The others' disks aren't in microsandbox's home: if it moved, start Studio with MSB_HOME set to it."
	}
	return c.with(Fail, msg, fix)
}

// checkLeftovers reports the VMs msb keeps under Studio's names that no sandbox uses. They
// take disk space, and one that seems to run can stop msb moving other disks: msb self repair
// refuses with "cannot exclude a writer in sandbox …" while it can't rule it out.
func checkLeftovers(ctx context.Context, p Probes) Check {
	c := Check{ID: "msb-leftovers", Name: "Leftover VMs", Status: OK, Message: "every VM microsandbox keeps for Studio belongs to a computer"}
	left, err := p.Leftovers(ctx)
	if err != nil {
		return c.with(Warn, "could not compare microsandbox's VMs with Studio's computers: "+err.Error(), "")
	}
	if len(left) == 0 {
		return c
	}
	each := make([]string, len(left))
	vms := make([]string, len(left))
	for n, l := range left {
		vms[n] = l.VM
		what := l.Status
		if l.Sandbox != "" {
			what = "an older VM of " + l.Sandbox + ", " + what
		}
		each[n] = fmt.Sprintf("%s (%s)", l.VM, what)
	}
	msg := fmt.Sprintf("microsandbox keeps %s that no computer of Studio's uses, left over from creates, forks or rebases that failed: %s",
		plural(len(left), "1 VM", fmt.Sprintf("%d VMs", len(left))), strings.Join(each, ", "))
	fix := "Studio doesn't need " + plural(len(left), "it", "them") + " unless its data was reset or restored from an older copy, and microsandbox may refuse to move other disks while " +
		plural(len(left), "it seems", "they seem") + " to run. Remove " + plural(len(left), "it", "them") + " in a terminal with `" + msbCommand(p) + " remove --force " +
		strings.Join(vms, " ") + "`, which stops and deletes " + plural(len(left), "it", "them") + " with " + plural(len(left), "its", "their") + " disks."
	return c.with(Warn, msg, fix)
}

// msbCommand is how a fix names msb: its path when Studio knows it.
func msbCommand(p Probes) string {
	if p.MSBPath != nil {
		if path, err := p.MSBPath(); err == nil {
			return path
		}
	}
	return "msb"
}

// checkStorage reports the sandboxes whose disks msb has yet to move to the layout it keeps
// them in since 0.7.12. On Linux and Windows it moves them as a VM starts, so a VM that still
// runs as the older msb started it only needs a restart; on macOS Studio's Move disks, or msb
// self repair, moves them.
func checkStorage(ctx context.Context, p Probes) Check {
	c := Check{ID: "msb-storage", Name: "Computer storage", Status: OK, Message: "microsandbox keeps every computer's disks in its current layout"}
	// Before Studio first starts there is no msb to ask, and no disks yet. An install without
	// the msb Studio needs is asked all the same, and says what's wrong.
	if p.MSBPath != nil {
		if _, err := p.MSBPath(); errors.Is(err, fs.ErrNotExist) {
			return c.with(OK, "not checked: microsandbox isn't installed yet; Studio installs it on first start", "")
		}
	}
	issues, err := p.Storage(ctx)
	if err != nil {
		return c.with(Warn, "could not ask microsandbox how it keeps the computers' disks: "+err.Error(), "")
	}
	msbCmd := msbCommand(p)
	var restart, repair, waiting, leftovers []string
	var repairVMs, waitingVMs []string
	// The folders msb refused to move disks into because other accounts could change them.
	var unprotected []string
	for _, i := range issues {
		if i.Leftover {
			if i.Status != "eligible" || i.Running {
				leftovers = append(leftovers, i.VM)
			}
			continue
		}
		name := i.Sandbox
		if name == "" {
			name = i.VM
		}
		switch i.Status {
		case "eligible":
			if i.Running {
				restart = append(restart, name)
			} // a stopped one is moved when it starts
		case "in_progress":
			waiting = append(waiting, name)
			waitingVMs = append(waitingVMs, i.VM)
		default:
			s := name
			if len(i.Reasons) > 0 {
				s += " (" + strings.Join(i.Reasons, "; ") + ")"
			}
			for _, r := range i.Reasons {
				if dir := unprotectedDir(r); dir != "" && !slices.Contains(unprotected, dir) {
					unprotected = append(unprotected, dir)
				}
			}
			repair = append(repair, s)
			repairVMs = append(repairVMs, i.VM)
		}
	}
	var msgs, fixes []string
	status := OK
	if len(restart) > 0 {
		status = Warn
		msgs = append(msgs, fmt.Sprintf("%s still %s as the microsandbox before Studio's upgrade started %s, so checkpoints, forks and disk resizes fail",
			strings.Join(restart, ", "), plural(len(restart), "runs", "run"), plural(len(restart), "it", "them")))
		fixes = append(fixes, "Restart "+plural(len(restart), "it", "them")+": microsandbox moves the disks to its new layout as "+plural(len(restart), "it starts", "they start")+".")
	}
	if len(waiting) > 0 {
		status = Warn
		msgs = append(msgs, "microsandbox is moving the disks of "+strings.Join(waiting, ", "))
		fixes = append(fixes, "If "+plural(len(waiting), "it doesn't", "they don't")+" start, run "+repairCommands(msbCmd, waitingVMs)+" in a terminal.")
	}
	if len(repair) > 0 {
		status = Fail
		msgs = append(msgs, "microsandbox must move the disks of "+strings.Join(repair, "; ")+" to its new layout before "+plural(len(repair), "it starts", "they start"))
		move := "Move disks, in the notice on Home and on Computers, stops " + plural(len(repair), "it", "them") + ", moves the disks, keeping the originals, " +
			"and starts again what ran. Or stop the computers and run " + repairCommands(msbCmd, repairVMs) + " in a terminal: it shows what it moves and asks before it changes anything."
		if len(unprotected) > 0 {
			// Moving them fails the same way until the folders are fixed, and so does a
			// leftover's status, so neither is the first thing to do.
			move = "Make " + strings.Join(unprotected, ", ") + " and the folders below " + plural(len(unprotected), "it", "them") +
				" writable only by you: restart Studio, which does that when microsandbox's home is a link, or run `find " + strings.Join(unprotected, " ") +
				" -path '*/runtime/rootfs' -prune -o -type d -perm /022 -exec chmod g-w,o-w {} +` in a terminal, which leaves out what the computers see. " +
				"Then microsandbox moves the disks as the computers start. Where it still can't: " + move
		}
		fixes = append(fixes, move)
	}
	if len(leftovers) > 0 && (len(repair) > 0 || len(waiting) > 0) && len(unprotected) == 0 {
		fixes = append([]string{"First remove " + strings.Join(leftovers, ", ") + ", as Leftover VMs says: no computer uses " + plural(len(leftovers), "it", "them") +
			", and microsandbox won't move disks while " + plural(len(leftovers), "it seems", "one of them seems") + " to run."}, fixes...)
	}
	if status == OK {
		return c
	}
	return c.with(status, strings.Join(msgs, ". "), strings.Join(fixes, " "))
}

// unprotectedDir is the folder msb names in reason when it refuses to move disks into it because
// other accounts could change it, or "" for another reason. msb says "migration destination
// namespace <dir> is not protected from other accounts: ..." (crates/runtime
// checkpoint/migration/namespace.rs).
func unprotectedDir(reason string) string {
	const before, after = "namespace ", " is not protected from other accounts"
	end := strings.Index(reason, after)
	if end < 0 {
		return ""
	}
	start := strings.LastIndex(reason[:end], before)
	if start < 0 {
		return ""
	}
	return reason[start+len(before) : end]
}

// repairCommands are the msb self repair commands for vms.
func repairCommands(msbCmd string, vms []string) string {
	cmds := make([]string, len(vms))
	for n, vm := range vms {
		cmds[n] = "`" + msbCmd + " self repair --sandbox " + vm + "`"
	}
	return strings.Join(cmds, ", ")
}

func checkMSB(ctx context.Context, p Probes, o Options) []Check {
	if p.MSBPath == nil {
		return nil
	}
	path, err := p.MSBPath()
	if err != nil {
		return []Check{{ID: "msb", Name: "microsandbox runtime", Status: Warn,
			Message: "msb is not installed yet.",
			Fix:     "Studio installs msb and libkrunfw into microsandbox's home (MSB_HOME, or ~/.microsandbox) when it starts; it needs network access the first time."}}
	}
	version := Check{ID: "msb", Name: "microsandbox runtime", Status: OK, Message: "msb at " + path}
	if p.Run == nil {
		return []Check{version}
	}
	out, err := p.Run(ctx, path, "--version")
	if err != nil {
		version.Status, version.Message = Fail, fmt.Sprintf("msb at %s does not run: %s", path, firstLine(out, err))
		version.Fix = "Delete " + path + " and start Studio again to reinstall it."
		return []Check{version}
	}
	got := strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(out), "msb"))
	version.Message = fmt.Sprintf("msb %s at %s", got, path)
	if o.MSBVersion != "" && got != strings.TrimPrefix(o.MSBVersion, "v") {
		version.Status = Warn
		version.Message += fmt.Sprintf("; Studio is built for %s", o.MSBVersion)
		version.Fix = "Studio upgrades an older msb in microsandbox's home when it starts, which needs network access: restart Studio. " +
			"For a newer msb, run `msb self downgrade` to match."
	}
	doctor := Check{ID: "msb-doctor", Name: "msb doctor", Status: OK, Message: "msb's own host checks passed."}
	if out, err := p.Run(ctx, path, "doctor"); err != nil {
		doctor.Status = Fail
		doctor.Message = "msb doctor reported a problem: " + lastLines(out, err, 6)
		doctor.Fix = "Run `msb doctor` for details; `msb doctor --fix` applies the fixes it supports."
	}
	return []Check{version, doctor}
}

func checkVirtualization(p Probes) []Check {
	switch p.GOOS {
	case "linux":
		return []Check{checkKVM(p)}
	case "darwin":
		return []Check{checkHVF(p)}
	case "windows":
		return []Check{checkWHP(p), checkJob(p)}
	}
	return []Check{{ID: "virtualization", Name: "Virtualization", Status: Fail,
		Message: p.GOOS + " is not supported; Studio runs on Linux, macOS and Windows."}}
}

// kvmFix explains the two ways to get access to /dev/kvm.
const kvmFix = "Either log in on the machine's own seat (its local display and keyboard): " +
	"systemd-logind then gives your session an ACL on /dev/kvm, which SSH and other remote sessions do not get. " +
	"Or add yourself to the kvm group with `sudo usermod -aG kvm $USER`, then log out and back in."

func checkKVM(p Probes) Check {
	c := Check{ID: "kvm", Name: "KVM (/dev/kvm)"}
	if p.Stat == nil || p.Access == nil {
		return c.with(Warn, "KVM was not checked.", "")
	}
	if _, err := p.Stat("/dev/kvm"); err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return c.with(Fail, "/dev/kvm does not exist, so this host cannot run microVMs.",
				"Enable hardware virtualization (VT-x or AMD-V) in the firmware settings and load the kvm_intel or kvm_amd module. "+
					"Inside a VM, enable nested virtualization.")
		}
		return c.with(Fail, "/dev/kvm cannot be inspected: "+err.Error(), kvmFix)
	}
	if err := p.Access("/dev/kvm"); err == nil {
		return c.with(OK, "/dev/kvm is readable and writable.", "")
	}
	msg := "/dev/kvm exists, but this user cannot read and write it."
	if p.KVMGroup != nil {
		if member, active, err := p.KVMGroup(); err == nil && member && !active {
			return c.with(Fail, msg+" You are in the kvm group, but this session started before you were added.",
				"Log out and back in (or reboot) so the session picks up the kvm group.")
		}
	}
	return c.with(Fail, msg, kvmFix)
}

func checkHVF(p Probes) Check {
	c := Check{ID: "hvf", Name: "Hypervisor.framework"}
	if p.GOARCH != "arm64" {
		return c.with(Fail, "Intel Macs are not supported; microsandbox needs Apple Silicon.", "")
	}
	if p.HVF == nil {
		return c.with(Warn, "Hypervisor.framework was not checked.", "")
	}
	ok, err := p.HVF()
	switch {
	case err != nil:
		return c.with(Warn, "Hypervisor.framework support is unknown: "+err.Error(), "")
	case !ok:
		return c.with(Fail, "Hypervisor.framework is not available on this Mac.",
			"Run Studio on the Mac itself rather than in a VM without nested virtualization.")
	}
	return c.with(OK, "Hypervisor.framework is available.", "")
}

func checkWHP(p Probes) Check {
	c := Check{ID: "whp", Name: "Windows Hypervisor Platform"}
	if p.WHP == nil {
		return c.with(Warn, "The Windows Hypervisor Platform was not checked.", "")
	}
	ok, err := p.WHP()
	switch {
	case err != nil:
		return c.with(Fail, "The Windows Hypervisor Platform is not available: "+err.Error(), whpFix)
	case !ok:
		return c.with(Fail, "The Windows Hypervisor Platform is not enabled.", whpFix)
	}
	return c.with(OK, "The Windows Hypervisor Platform is enabled.", "")
}

// checkJob looks for a job object that keeps sandboxes from starting: msb starts each VM
// detached, breaking away from Studio's job, and Windows refuses that with "Access is denied"
// when the job doesn't allow it. CI runners and some service managers start programs in one.
func checkJob(p Probes) Check {
	c := Check{ID: "job", Name: "Detached computers"}
	if p.JobBlocksBreakaway == nil {
		return c.with(Warn, "Studio's job object was not checked.", "")
	}
	blocked, err := p.JobBlocksBreakaway()
	switch {
	case err != nil:
		return c.with(Warn, "Studio's job object could not be checked: "+err.Error(), "")
	case blocked:
		return c.with(Fail, "Studio runs in a Windows job object that doesn't let computers start detached from it; "+
			"creating or starting one fails with \"Access is denied\".",
			"Start Studio from a normal terminal or the Start menu rather than from the program that started it now "+
				"(a CI runner, a service manager or a tool that confines its children).")
	}
	return c.with(OK, "Computers can start detached from Studio.", "")
}

const whpFix = "Turn on \"Windows Hypervisor Platform\" in Windows Features (optionalfeatures.exe), or run " +
	"`Enable-WindowsOptionalFeature -Online -FeatureName HypervisorPlatform` in an administrator PowerShell, then reboot. " +
	"Virtualization must also be enabled in the firmware."

func checkImage(ctx context.Context, p Probes, ref string) Check {
	c := Check{ID: "image", Name: "Base image"}
	if p.ImageCached != nil {
		if ok, err := p.ImageCached(ctx, ref); err == nil && ok {
			return c.with(OK, ref+" is cached.", "")
		}
	}
	if !hasRegistry(ref) {
		return c.with(Fail, ref+" is not cached and has no registry to pull it from.",
			"Build and load the development image with `make image`.")
	}
	if p.ImagePullable == nil {
		return c.with(Warn, ref+" is not cached yet.", "")
	}
	if err := p.ImagePullable(ctx, ref); err != nil {
		return c.with(Warn, ref+" is not cached and its registry did not answer: "+err.Error(),
			"Check the network connection; the image is pulled when the first computer is created.")
	}
	// microsandbox pulls with a saved login when there is one, and an expired one fails
	// the pull of this public image (runtime.StaleLoginError).
	if host := savedLogin(p, ref); host != "" {
		return c.with(Warn, ref+" is not cached yet. Docker has a saved login for "+host+", which the pull uses; if it has expired, the pull fails.",
			"If creating a computer says "+host+" refused the login, run `docker logout "+host+"`.")
	}
	return c.with(OK, ref+" is not cached yet; it is pulled when the first computer is created.", "")
}

// savedLogin returns ref's registry host if Docker's config has a login for it.
func savedLogin(p Probes, ref string) string {
	if p.RegistryLogins == nil {
		return ""
	}
	host, _, _ := strings.Cut(ref, "/")
	logins, err := p.RegistryLogins()
	if err != nil || !slices.Contains(logins, host) {
		return ""
	}
	return host
}

func checkData(p Probes, dir, msbHome string) []Check {
	if dir == "" {
		return nil
	}
	var out []Check
	if p.Writable != nil {
		c := Check{ID: "data-dir", Name: "Data directory"}
		if err := p.Writable(dir); err != nil {
			out = append(out, c.with(Fail, dir+" is not writable: "+err.Error(),
				"Fix the directory's ownership and permissions, or point SANDBOX_STUDIO_HOME at a writable directory."))
		} else {
			out = append(out, c.with(OK, dir+" is writable.", ""))
		}
	}
	if p.DiskFree != nil {
		out = append(out, checkDisk(p, dir, msbHome))
	}
	return out
}

// checkDisk reports the free space of the fuller of the disks of the data directory and
// msb's home, with the thresholds Home and new computers go by (internal/hostdisk).
func checkDisk(p Probes, dir, msbHome string) Check {
	c := Check{ID: "disk", Name: "Free disk space"}
	dirs := []string{dir}
	if msbHome != "" {
		dirs = append(dirs, msbHome)
	}
	var firstErr error
	w := hostdisk.Watch{Dirs: dirs, Free: func(d string) (uint64, error) {
		free, err := p.DiskFree(d)
		if err != nil && firstErr == nil && d == dir {
			firstErr = err
		}
		return free, err
	}}
	st := w.Check()
	fix := "Computers, their checkpoints and microsandbox's images need room. Delete computers, forks and checkpoints you no longer need, " +
		"free space elsewhere on the disk, or move the data directory with SANDBOX_STUDIO_HOME."
	switch {
	case firstErr != nil && st.Dir == "":
		return c.with(Warn, "Free disk space is unknown: "+firstErr.Error(), "")
	case st.Level == hostdisk.Full && p.Purgeable:
		return c.with(Warn, fmt.Sprintf("Only %s free under %s, not counting what macOS can purge: running computers stop when the disk fills.",
			gib(st.Free), st.Dir), fix)
	case st.Level == hostdisk.Full:
		return c.with(Warn, fmt.Sprintf("Only %s free under %s: Studio makes no new computers under %s, and running ones stop when the disk fills.",
			gib(st.Free), st.Dir, gib(hostdisk.RefuseBelow)), fix)
	case st.Level == hostdisk.Low && p.Purgeable:
		return c.with(Warn, fmt.Sprintf("Only %s free under %s, not counting what macOS can purge; keep %s free.", gib(st.Free), st.Dir, gib(hostdisk.WarnBelow)), fix)
	case st.Level == hostdisk.Low:
		return c.with(Warn, fmt.Sprintf("Only %s free under %s; keep %s free.", gib(st.Free), st.Dir, gib(hostdisk.WarnBelow)), fix)
	}
	return c.with(OK, fmt.Sprintf("%s free.", gib(st.Free)), "")
}

// checkMemory reports the host's memory: under LowMemory, a computer and a browser leave the
// host little.
func checkMemory(p Probes) Check {
	c := Check{ID: "memory", Name: "Host memory"}
	total, err := p.Memory()
	switch {
	case err != nil:
		return c.with(Warn, "The host's memory is unknown: "+err.Error(), "")
	case total < LowMemory:
		return c.with(Warn, fmt.Sprintf("This machine has %s of memory. Each computer takes %s by default, plus the browser's.",
			gib(total), gib(resources.DefaultMemoryMiB<<20)),
			"Run one computer at a time and close other programs, or give computers less memory in their settings.")
	}
	return c.with(OK, gib(total)+" of memory.", "")
}

// checkComputersMemory warns when the running computers are given more than
// resources.MemoryShare of the host's memory: if they use it, the host runs out.
func checkComputersMemory(ctx context.Context, p Probes) Check {
	c := Check{ID: "computers-memory", Name: "Computers' memory"}
	used, n, total, err := p.ComputersMemory(ctx)
	switch {
	case err != nil:
		return c.with(Warn, "The running computers' memory is unknown: "+err.Error(), "")
	case n == 0:
		return c.with(OK, "No computer runs.", "")
	case total > 0 && resources.Overcommitted(used, total):
		return c.with(Warn, fmt.Sprintf("%s given %s of memory, more than %d%% of this machine's %s.",
			runningComputers(n), gib(used<<20), int(resources.MemoryShare*100), gib(total)),
			"If they use it, the host runs out and its out-of-memory killer may end a computer. Stop computers you don't need, or give them less memory in their settings.")
	case total > 0:
		return c.with(OK, fmt.Sprintf("%s given %s of this machine's %s of memory.", runningComputers(n), gib(used<<20), gib(total)), "")
	}
	return c.with(OK, fmt.Sprintf("%s given %s of memory.", runningComputers(n), gib(used<<20)), "")
}

// runningComputers is "The running computer is" or "The 3 running computers are".
func runningComputers(n int) string {
	if n == 1 {
		return "The running computer is"
	}
	return fmt.Sprintf("The %d running computers are", n)
}

func checkPort(p Probes, addr string, owned bool) Check {
	c := Check{ID: "port:" + addr, Name: "Port " + addr}
	if owned {
		return c.with(OK, addr+" is in use by Studio.", "")
	}
	if p.PortFree == nil {
		return c.with(Warn, addr+" was not checked.", "")
	}
	if err := p.PortFree(addr); err != nil {
		return c.with(Fail, addr+" is not free: "+err.Error(),
			"Another program, or another Studio, is listening on it. Stop it; `studio login-url` reaches a Studio that is already running.")
	}
	return c.with(OK, addr+" is free.", "")
}

// checkSSHAgent warns when SSH forges sign with an agent Studio can't reach, typically
// after an autostart without SSH_AUTH_SOCK. Studio still runs; only those forges fail.
func checkSSHAgent(ctx context.Context, p Probes, forges int) Check {
	c := Check{ID: "ssh-agent", Name: "SSH agent"}
	keys, fix, err := p.SSHAgent(ctx)
	if err != nil {
		return c.with(Warn, fmt.Sprintf("%s (needed by %d SSH %s).", strings.TrimSuffix(err.Error(), "."), forges, plural(forges, "forge", "forges")), fix)
	}
	return c.with(OK, fmt.Sprintf("The SSH agent holds %d %s.", keys, plural(keys, "key", "keys")), "")
}

func plural(n int, one, many string) string {
	if n == 1 {
		return one
	}
	return many
}

func (c Check) with(s Status, msg, fix string) Check {
	c.Status, c.Message, c.Fix = s, msg, fix
	return c
}

// hasRegistry reports whether ref names a registry host, as in ghcr.io/owner/image.
func hasRegistry(ref string) bool {
	host, _, ok := strings.Cut(ref, "/")
	return ok && (strings.ContainsAny(host, ".:") || host == "localhost")
}

func gib(n uint64) string { return fmt.Sprintf("%.1f GB", float64(n)/(1<<30)) }

func firstLine(out string, err error) string {
	if s := strings.TrimSpace(out); s != "" {
		line, _, _ := strings.Cut(s, "\n")
		return line
	}
	return err.Error()
}

func lastLines(out string, err error, n int) string {
	lines := strings.Split(strings.TrimSpace(out), "\n")
	if len(lines) == 1 && lines[0] == "" {
		return err.Error()
	}
	if len(lines) > n {
		lines = lines[len(lines)-n:]
	}
	return strings.Join(lines, " / ")
}

// With returns the report with more checks, such as remote access's, and its status updated.
func (r Report) With(checks ...Check) Report {
	r.Checks = append(slices.Clone(r.Checks), checks...)
	for _, c := range checks {
		if c.Status.rank() > r.Status.rank() {
			r.Status = c.Status
		}
	}
	return r
}
