package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/lukaskoebe/sandbox-studio/internal/autostart"
	"github.com/lukaskoebe/sandbox-studio/internal/cli"
	"github.com/lukaskoebe/sandbox-studio/internal/doctor"
	"github.com/lukaskoebe/sandbox-studio/internal/gitreview"
	"github.com/lukaskoebe/sandbox-studio/internal/launcher"
	"github.com/lukaskoebe/sandbox-studio/internal/logfiles"
	"github.com/lukaskoebe/sandbox-studio/internal/memory"
	"github.com/lukaskoebe/sandbox-studio/internal/msbdb"
	"github.com/lukaskoebe/sandbox-studio/internal/paths"
	"github.com/lukaskoebe/sandbox-studio/internal/runtime"
	"github.com/lukaskoebe/sandbox-studio/internal/sandboxes"
	"github.com/lukaskoebe/sandbox-studio/internal/store"
)

// doctorCheck runs the host checks. Studio's own listeners count as healthy when owned.
// The SSH agent is checked when agentForges SSH forges sign with it.
//
// sandboxList lists Studio's sandboxes, to compare with the VMs msb has; nil leaves that out.
func doctorCheck(ctx context.Context, dataDir, image, addr string, owned bool, agentForges int, embedder *memory.Llama,
	sandboxList func(context.Context) ([]store.Sandbox, error)) doctor.Report {
	p := hostProbes()
	if sandboxList != nil {
		p.LostVMs = lostVMsProbe(sandboxList)
		p.Storage = storageProbe(sandboxList)
		p.Leftovers = leftoversProbe(sandboxList)
	}
	if embedder != nil {
		p.Embedder = func() (bool, string, string) {
			var u memory.Unavailable
			if errors.As(embedder.Failure(), &u) {
				return false, u.Err.Error(), u.Fix
			}
			return embedder.Ready(), "", ""
		}
	}
	p.SSHAgent = func(ctx context.Context) (int, string, error) {
		st := gitreview.CheckAgent(ctx)
		if !st.Available {
			return 0, st.Fix, errors.New(st.Message)
		}
		return len(st.Keys), "", nil
	}
	p.LastRun = func() (logfiles.Crash, bool, error) { return lastRun(dataDir, owned) }
	if liveComputersMemory != nil {
		p.ComputersMemory = liveComputersMemory
	} else if sandboxList != nil {
		p.ComputersMemory = runningComputersMemory(sandboxList)
	}
	ports := []string{addr}
	if gatewayAddr, registryAddr, err := serviceAddrs(addr); err == nil {
		ports = append(ports, gatewayAddr, registryAddr)
	}
	o := doctor.Options{DataDir: dataDir, Image: image, MSBVersion: runtime.MSBVersion(), Ports: ports, Owned: map[string]bool{},
		AgentForges: agentForges}
	if dirs := hostDiskDirs(dataDir); len(dirs) > 1 {
		o.MSBHome = dirs[1]
	}
	for _, port := range ports {
		o.Owned[port] = owned
	}
	return doctor.Run(ctx, p, o)
}

// liveComputersMemory is the running Studio's count of the memory its running VMs are given
// (sandboxes.Manager.RunningMemory), set once it serves; a command such as `studio doctor`
// counts the VMs msb runs instead (runningComputersMemory).
var liveComputersMemory func(ctx context.Context) (uint64, int, uint64, error)

// runningComputersMemory counts the memory of the VMs msb runs that the catalog knows, for a
// doctor run outside Studio. Where processes can't be listed, it sees none.
func runningComputersMemory(sandboxList func(context.Context) ([]store.Sandbox, error)) func(context.Context) (uint64, int, uint64, error) {
	return func(ctx context.Context) (uint64, int, uint64, error) {
		sbs, err := sandboxList(ctx)
		if err != nil {
			return 0, 0, 0, err
		}
		running := map[string]bool{}
		for _, vm := range runningVMs(sandboxes.VMPrefix) {
			running[vm.Name] = true
		}
		var used uint64
		n := 0
		for _, sb := range sbs {
			if running[sandboxes.VMName(sb)] {
				mib := sb.MemoryMiB
				if sb.LiveMemoryMiB > 0 {
					mib = sb.LiveMemoryMiB
				}
				used += uint64(mib)
				n++
			}
		}
		total, _ := hostMemoryTotal()
		return used, n, total, nil
	}
}

// logDoctor logs a summary of the first-run check; Studio starts regardless.
func logDoctor(log *slog.Logger, r doctor.Report) {
	problems := r.Problems()
	if len(problems) == 0 {
		log.Info("host checks passed", "checks", len(r.Checks))
		return
	}
	for _, c := range problems {
		log.Warn("host check: "+c.Name, "status", c.Status, "problem", c.Message, "fix", c.Fix)
	}
	log.Warn("some host checks did not pass; Studio starts anyway. Run `studio doctor` or open Settings for details", "problems", len(problems))
}

// runDoctor is `studio doctor`. It exits non-zero if a check fails.
func runDoctor(w io.Writer, addr, image string) int {
	p, err := paths.Default()
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	ctx := context.Background()
	// The catalog is only read, so a running Studio keeps it. The agent checked is this
	// shell's; the Git page shows the one the running Studio reaches.
	agentForges, _ := store.CountAgentForges(ctx, p.DB())
	r := doctorCheck(ctx, p.Data, image, addr, studioRunning(ctx, addr), agentForges, nil, func(ctx context.Context) ([]store.Sandbox, error) {
		if _, err := os.Stat(p.DB()); errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		return store.ReadSandboxes(ctx, p.DB())
	})
	for _, c := range r.Checks {
		fmt.Fprintf(w, "%-5s %-28s %s\n", c.Status, c.Name, c.Message)
		if c.Fix != "" {
			fmt.Fprintf(w, "%-5s %-28s fix: %s\n", "", "", c.Fix)
		}
	}
	if r.Status == doctor.Fail {
		return 1
	}
	return 0
}

// runningVMs lists the VM processes msb runs, and msbHolders the other processes with msb's
// database open; tests replace them.
var (
	runningVMs = msbdb.RunningVMs
	msbHolders = msbdb.Holders
)

// msbHeld says which processes have msb's database open and how to stop them, or "" when none
// does: msb's VMs by name, other processes by PID.
func msbHeld(vms []msbdb.VM, holders []int) string {
	var list []string
	seen := map[int]bool{}
	for _, vm := range vms {
		list = append(list, fmt.Sprintf("the VM of %s (pid %d)", vm.Name, vm.PID))
		seen[vm.PID] = true
	}
	for _, pid := range holders {
		if !seen[pid] {
			list = append(list, fmt.Sprintf("pid %d", pid))
		}
	}
	if len(list) == 0 {
		return ""
	}
	return fmt.Sprintf("Other processes have microsandbox's database open: %s. Stop them first, for example with kill <pid> "+
		"(a sandbox's disks are kept), and quit any other Studio.", strings.Join(list, ", "))
}

// runRestoreMSBDB rebuilds microsandbox's catalog from one that a repair moved aside, by
// default the newest: a repair that kept none of its rows left msb an empty catalog, and so
// lost its sandboxes, though their disks are kept. The catalog in place is moved aside in
// turn. It refuses while Studio runs, and while the catalog in place knows sandboxes unless
// -replace is given, since those would be lost from msb then.
func runRestoreMSBDB(w io.Writer, addr string, args []string) int {
	replace := false
	var from string
	for _, a := range args {
		switch {
		case a == "-replace" || a == "--replace":
			replace = true
		case strings.HasPrefix(a, "-") || from != "":
			fmt.Fprintf(os.Stderr, "studio restore-msb-db: unexpected %q. Usage: studio restore-msb-db [-replace] [file]\n", a)
			return cli.ExitUsage
		default:
			from = a
		}
	}
	ctx := context.Background()
	if studioRunning(ctx, addr) {
		fmt.Fprintf(os.Stderr, "studio restore-msb-db: Studio is running on %s. Quit it first, then run this again.\n", addr)
		return 1
	}
	// Studio may run on another address; holding its lock keeps one from starting meanwhile.
	if p, err := paths.Default(); err == nil {
		release, err := store.TryLock(filepath.Join(p.Data, "studio.lock"))
		if errors.Is(err, store.ErrLocked) {
			fmt.Fprintf(os.Stderr, "studio restore-msb-db: Studio is running with its data in %s. Quit it first, then run this again.\n", p.Data)
			return 1
		}
		if err == nil {
			defer func() { _ = release() }()
		}
	}
	release, dir, err := lockMSB()
	if errors.Is(err, store.ErrLocked) {
		fmt.Fprintf(os.Stderr, "studio restore-msb-db: another Studio uses microsandbox's home %s. Quit it first, then run this again.\n", filepath.Dir(dir))
		return 1
	}
	if err == nil {
		defer func() { _ = release() }()
	}
	path, err := msbdb.Path()
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	// A VM that outlived Studio, or another process, holds the catalog open and writes to it.
	if held := msbHeld(runningVMs(sandboxes.VMPrefix), msbHolders(path)); held != "" {
		fmt.Fprintln(os.Stderr, "studio restore-msb-db: "+held+" Then run this again.")
		return 1
	}
	expected := expectedVMs(ctx)
	if from == "" {
		var err error
		if from, err = pickSaved(ctx, w, path, expected); err != nil {
			fmt.Fprintln(os.Stderr, "studio restore-msb-db:", err)
			return 1
		}
	}
	if known, err := msbdb.Sandboxes(ctx, path); err == nil && len(known) > 0 && !replace {
		fmt.Fprintf(os.Stderr, "studio restore-msb-db: %s knows %d sandboxes (%s), which msb would lose. "+
			"Run it with -replace to restore anyway; the database in place is kept aside.\n", path, len(known), strings.Join(known, ", "))
		return 1
	}
	r, err := msbdb.Restore(ctx, path, from, time.Now())
	if err != nil {
		fmt.Fprintln(os.Stderr, "studio restore-msb-db:", err)
		return 1
	}
	known, _ := msbdb.Sandboxes(ctx, path)
	fmt.Fprintf(w, "Rebuilt %s from %s: %d rows, %d sandboxes.\n", path, from, r.Rows, len(known))
	if len(r.Partial) > 0 {
		fmt.Fprintf(w, "Rows were lost from %s.\n", strings.Join(r.Partial, ", "))
	}
	if _, err := os.Stat(r.Aside); err == nil {
		fmt.Fprintf(w, "The database that was in place is kept at %s.\n", r.Aside)
	}
	if missing := missingVMs(expected, known); len(missing) > 0 {
		fmt.Fprintf(w, "It has no record of %s, which Studio expects. Start Studio and open each: Repair gives a VM whose disks are kept a new record.\n",
			strings.Join(missing, ", "))
	}
	fmt.Fprintln(w, "Start Studio again; the sandboxes start from their disks. If one hangs while starting, stop it and start it again.")
	return 0
}

// studioRunning reports whether a Studio answers on addr, whose ports are then in use by it,
// waiting for the keychain included.
func studioRunning(ctx context.Context, addr string) bool {
	return launcher.HTTPServing(addr)(ctx)
}

// runAutostart is `studio autostart enable|disable|status`.
func runAutostart(w io.Writer, args []string) int {
	svc, err := autostart.Default()
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	var st autostart.Status
	switch strings.Join(args, " ") {
	case "enable":
		st, err = svc.Enable()
	case "disable":
		st, err = svc.Disable()
	case "status", "":
		st, err = svc.Status()
	default:
		fmt.Fprintln(os.Stderr, "usage: studio autostart enable|disable|status")
		return 2
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	switch {
	case !st.Enabled:
		fmt.Fprintln(w, "autostart is off")
	case st.Stale:
		fmt.Fprintf(w, "autostart is on (%s), but its entry is out of date; run `studio autostart enable` to update it\n", st.Path)
	default:
		fmt.Fprintf(w, "autostart is on: %s starts %s at login\n", st.Path, st.Command)
	}
	return 0
}

// findLostVMs lists the sandboxes of sbs whose VM isn't among statuses, msb's VMs by name;
// lostDisks finds a lost VM's disks. A sandbox that never started and has no disks is left
// out: its VM is being made, or making it failed.
func findLostVMs(sbs []store.Sandbox, statuses map[string]runtime.Status, lostDisks func(string) (string, error)) []doctor.LostVM {
	var lost []doctor.LostVM
	for _, sb := range sbs {
		vm := sandboxes.VMName(sb)
		if _, ok := statuses[vm]; ok {
			continue
		}
		_, err := lostDisks(vm)
		disks := err == nil
		if !disks && sb.StartedAt == nil {
			continue
		}
		l := doctor.LostVM{Sandbox: sb.Name, VM: vm, Disks: disks}
		for name := range statuses {
			if id, ok := sandboxes.VMSandboxID(name); ok && id == sb.ID {
				l.Known = append(l.Known, name)
			}
		}
		slices.Sort(l.Known)
		lost = append(lost, l)
	}
	return lost
}

// findLeftoverVMs lists the VMs among statuses, msb's VMs by name, that no sandbox of sbs
// uses: see leftoverVM.
func findLeftoverVMs(sbs []store.Sandbox, statuses map[string]runtime.Status) []doctor.LeftoverVM {
	byID := sandboxesByID(sbs)
	var left []doctor.LeftoverVM
	for name, status := range statuses {
		if sandbox, ok := leftoverVM(byID, name); ok {
			left = append(left, doctor.LeftoverVM{VM: name, Status: string(status), Sandbox: sandbox})
		}
	}
	slices.SortFunc(left, func(a, b doctor.LeftoverVM) int { return strings.Compare(a.VM, b.VM) })
	return left
}

// leftoverVM reports whether vm, a VM msb keeps, is one no sandbox of byID uses: one whose
// sandbox Studio has no record of, or an older generation of a sandbox's, whose name it
// returns. A newer generation is no leftover: it is a rebase's or a restore's, still being
// made. Nor is any VM while Studio has no sandboxes at all: its data is new, or the VMs are
// another Studio's that shares microsandbox's home.
func leftoverVM(byID map[string]store.Sandbox, vm string) (sandbox string, ok bool) {
	id, generation, named := sandboxes.ParseVMName(vm)
	if !named || len(byID) == 0 {
		return "", false
	}
	sb, known := byID[id]
	if !known {
		return "", true
	}
	return sb.Name, generation < sb.Generation
}

func sandboxesByID(sbs []store.Sandbox) map[string]store.Sandbox {
	byID := make(map[string]store.Sandbox, len(sbs))
	for _, sb := range sbs {
		byID[sb.ID] = sb
	}
	return byID
}

// expectedVMs are the VMs Studio's catalog expects msb to have, read without changing it; none
// when it can't be read.
func expectedVMs(ctx context.Context) []string {
	p, err := paths.Default()
	if err != nil {
		return nil
	}
	if _, err := os.Stat(p.DB()); err != nil {
		return nil
	}
	sbs, err := store.ReadSandboxes(ctx, p.DB())
	if err != nil {
		return nil
	}
	var vms []string
	for _, sb := range sbs {
		vms = append(vms, sandboxes.VMName(sb))
	}
	return vms
}

// missingVMs are the VMs of expected that known lacks.
func missingVMs(expected, known []string) []string {
	var missing []string
	for _, vm := range expected {
		if !slices.Contains(known, vm) {
			missing = append(missing, vm)
		}
	}
	return missing
}

// pickSaved chooses the saved catalog next to path to restore from: the one that knows the
// most of the VMs Studio expects, the newest of those, and only if it knows more of them than
// the catalog in place. It lists what each one knows on w. Without expected VMs (Studio's own
// catalog can't be read) it is the newest damaged one, as before.
func pickSaved(ctx context.Context, w io.Writer, path string, expected []string) (string, error) {
	saved, err := msbdb.Saved(path)
	if err != nil {
		return "", err
	}
	if len(saved) == 0 {
		return "", fmt.Errorf("there is no saved database next to %s to restore from", path)
	}
	if len(expected) == 0 {
		asides, err := msbdb.Asides(path)
		if err != nil || len(asides) == 0 {
			return saved[0], err
		}
		return asides[0], nil
	}
	count := func(known []string) int { return len(expected) - len(missingVMs(expected, known)) }
	inPlace := -1
	if known, _, _, err := msbdb.Inspect(ctx, path); err == nil {
		inPlace = count(known)
		fmt.Fprintf(w, "%s (in place): knows %d of the %d VMs Studio expects\n", path, inPlace, len(expected))
	} else {
		fmt.Fprintf(w, "%s (in place): can't be read: %v\n", path, err)
	}
	best, bestN := "", -1
	for _, f := range saved {
		known, _, _, err := msbdb.Inspect(ctx, f)
		if err != nil {
			fmt.Fprintf(w, "%s: can't be read: %v\n", f, err)
			continue
		}
		n := count(known)
		fmt.Fprintf(w, "%s: knows %d of them\n", f, n)
		if n > bestN { // saved is newest first, so a tie keeps the newer
			best, bestN = f, n
		}
	}
	switch {
	case best == "":
		return "", errors.New("none of the saved databases can be read")
	case bestN <= inPlace:
		missing := ""
		if inPlace < len(expected) {
			missing = " Start Studio and open the sandboxes that can't start: Repair gives a VM whose disks are kept a new record."
		}
		return "", fmt.Errorf("none of the saved databases knows more of Studio's VMs than the one in place, so it stays.%s "+
			"To restore one anyway, name it: studio restore-msb-db -replace <file>", missing)
	}
	fmt.Fprintf(w, "Restoring from %s.\n", best)
	return best, nil
}
