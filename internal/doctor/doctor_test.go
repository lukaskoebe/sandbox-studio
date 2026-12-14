package doctor

import (
	"context"
	"errors"
	"io/fs"
	"strings"
	"testing"
	"time"

	"github.com/lukaskoebe/sandbox-studio/internal/logfiles"
)

// healthy returns probes for a Linux host on which every check passes.
func healthy() Probes {
	return Probes{
		GOOS: "linux", GOARCH: "amd64",
		MSBPath: func() (string, error) { return "/home/u/.microsandbox/bin/msb", nil },
		Run: func(_ context.Context, _ string, args ...string) (string, error) {
			if args[0] == "--version" {
				return "msb 0.7.7\n", nil
			}
			return "all good\n", nil
		},
		Stat:          func(string) (fs.FileInfo, error) { return nil, nil },
		Access:        func(string) error { return nil },
		KVMGroup:      func() (bool, bool, error) { return true, true, nil },
		ImageCached:   func(context.Context, string) (bool, error) { return true, nil },
		ImagePullable: func(context.Context, string) error { return nil },
		Writable:      func(string) error { return nil },
		DiskFree:      func(string) (uint64, error) { return 100 << 30, nil },
		PortFree:      func(string) error { return nil },
	}
}

var opts = Options{DataDir: "/data", Image: "ghcr.io/o/base@sha256:abc", MSBVersion: "0.7.7", Ports: []string{"127.0.0.1:7878"}}

func find(t *testing.T, r Report, id string) Check {
	t.Helper()
	for _, c := range r.Checks {
		if c.ID == id {
			return c
		}
	}
	t.Fatalf("no check %q in %+v", id, r.Checks)
	return Check{}
}

func TestHealthyHost(t *testing.T) {
	r := Run(context.Background(), healthy(), opts)
	if r.Status != OK || len(r.Problems()) != 0 {
		t.Fatalf("status %s, problems %+v", r.Status, r.Problems())
	}
	for _, id := range []string{"msb", "msb-doctor", "kvm", "image", "data-dir", "disk", "port:127.0.0.1:7878"} {
		find(t, r, id)
	}
}

func TestKVM(t *testing.T) {
	cases := []struct {
		name   string
		mod    func(*Probes)
		status Status
		fix    string
	}{
		{"missing", func(p *Probes) { p.Stat = func(string) (fs.FileInfo, error) { return nil, fs.ErrNotExist } }, Fail, "nested virtualization"},
		{"no access", func(p *Probes) {
			p.Access = func(string) error { return fs.ErrPermission }
			p.KVMGroup = func() (bool, bool, error) { return false, false, nil }
		}, Fail, "usermod -aG kvm"},
		{"seat ACL is explained too", func(p *Probes) {
			p.Access = func(string) error { return fs.ErrPermission }
			p.KVMGroup = func() (bool, bool, error) { return false, false, errors.New("no kvm group") }
		}, Fail, "systemd-logind"},
		{"group not active yet", func(p *Probes) {
			p.Access = func(string) error { return fs.ErrPermission }
			p.KVMGroup = func() (bool, bool, error) { return true, false, nil }
		}, Fail, "log out and back in"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			p := healthy()
			tc.mod(&p)
			c := find(t, Run(context.Background(), p, opts), "kvm")
			if c.Status != tc.status || !strings.Contains(strings.ToLower(c.Fix), strings.ToLower(tc.fix)) {
				t.Fatalf("got %+v", c)
			}
		})
	}
}

func TestMacAndWindows(t *testing.T) {
	p := healthy()
	p.GOOS, p.GOARCH = "darwin", "amd64"
	if c := find(t, Run(context.Background(), p, opts), "hvf"); c.Status != Fail || !strings.Contains(c.Message, "Intel") {
		t.Fatalf("intel mac: %+v", c)
	}
	p.GOARCH = "arm64"
	p.HVF = func() (bool, error) { return true, nil }
	if c := find(t, Run(context.Background(), p, opts), "hvf"); c.Status != OK {
		t.Fatalf("apple silicon: %+v", c)
	}
	p.HVF = func() (bool, error) { return false, nil }
	if c := find(t, Run(context.Background(), p, opts), "hvf"); c.Status != Fail {
		t.Fatalf("no hvf: %+v", c)
	}

	p = healthy()
	p.GOOS = "windows"
	p.WHP = func() (bool, error) { return false, nil }
	if c := find(t, Run(context.Background(), p, opts), "whp"); c.Status != Fail || !strings.Contains(c.Fix, "HypervisorPlatform") {
		t.Fatalf("whp off: %+v", c)
	}
	p.WHP = func() (bool, error) { return true, nil }
	if c := find(t, Run(context.Background(), p, opts), "whp"); c.Status != OK {
		t.Fatalf("whp on: %+v", c)
	}
	p.JobBlocksBreakaway = func() (bool, error) { return true, nil }
	if c := find(t, Run(context.Background(), p, opts), "job"); c.Status != Fail || !strings.Contains(c.Message, "Access is denied") {
		t.Fatalf("job blocks breakaway: %+v", c)
	}
	p.JobBlocksBreakaway = func() (bool, error) { return false, nil }
	if c := find(t, Run(context.Background(), p, opts), "job"); c.Status != OK {
		t.Fatalf("job allows breakaway: %+v", c)
	}
}

func TestMSB(t *testing.T) {
	p := healthy()
	p.MSBPath = func() (string, error) { return "", errors.New("not installed") }
	r := Run(context.Background(), p, opts)
	if c := find(t, r, "msb"); c.Status != Warn {
		t.Fatalf("missing msb: %+v", c)
	}
	if r.Status != Warn {
		t.Fatalf("report status %s", r.Status)
	}

	p = healthy()
	p.Run = func(_ context.Context, _ string, args ...string) (string, error) {
		if args[0] == "--version" {
			return "msb 0.7.6", nil
		}
		return "line1\nKVM: permission denied\n", errors.New("exit status 1")
	}
	r = Run(context.Background(), p, opts)
	if c := find(t, r, "msb"); c.Status != Warn || !strings.Contains(c.Message, "0.7.6") {
		t.Fatalf("version mismatch: %+v", c)
	}
	if c := find(t, r, "msb-doctor"); c.Status != Fail || !strings.Contains(c.Message, "permission denied") {
		t.Fatalf("msb doctor: %+v", c)
	}
	if r.Status != Fail {
		t.Fatalf("report status %s", r.Status)
	}
}

func TestImage(t *testing.T) {
	p := healthy()
	p.ImageCached = func(context.Context, string) (bool, error) { return false, nil }
	if c := find(t, Run(context.Background(), p, opts), "image"); c.Status != OK || !strings.Contains(c.Message, "pulled") {
		t.Fatalf("pullable: %+v", c)
	}
	// A saved login for the registry is what the pull uses, and an expired one breaks it.
	p.RegistryLogins = func() ([]string, error) { return []string{"docker.io", "ghcr.io"}, nil }
	if c := find(t, Run(context.Background(), p, opts), "image"); c.Status != Warn || !strings.Contains(c.Fix, "docker logout ghcr.io") {
		t.Fatalf("saved login: %+v", c)
	}
	p.RegistryLogins = nil
	p.ImagePullable = func(context.Context, string) error { return errors.New("offline") }
	if c := find(t, Run(context.Background(), p, opts), "image"); c.Status != Warn {
		t.Fatalf("offline: %+v", c)
	}
	dev := opts
	dev.Image = "sandbox-studio-base:dev"
	if c := find(t, Run(context.Background(), p, dev), "image"); c.Status != Fail || !strings.Contains(c.Fix, "make image") {
		t.Fatalf("dev image: %+v", c)
	}
}

func TestDataAndPorts(t *testing.T) {
	p := healthy()
	p.Writable = func(string) error { return fs.ErrPermission }
	p.DiskFree = func(string) (uint64, error) { return 2 << 30, nil }
	p.PortFree = func(string) error { return errors.New("address already in use") }
	o := opts
	o.Ports = []string{"127.0.0.1:7878", "127.0.0.1:7879"}
	o.Owned = map[string]bool{"127.0.0.1:7879": true}
	r := Run(context.Background(), p, o)
	if c := find(t, r, "data-dir"); c.Status != Fail {
		t.Fatalf("data dir: %+v", c)
	}
	if c := find(t, r, "disk"); c.Status != Warn || !strings.Contains(c.Message, "2.0 GB") {
		t.Fatalf("disk: %+v", c)
	}
	if c := find(t, r, "port:127.0.0.1:7878"); c.Status != Fail {
		t.Fatalf("busy port: %+v", c)
	}
	if c := find(t, r, "port:127.0.0.1:7879"); c.Status != OK {
		t.Fatalf("owned port: %+v", c)
	}
}

func TestSSHAgent(t *testing.T) {
	p := healthy()
	p.SSHAgent = func(context.Context) (int, string, error) {
		return 0, "Start the agent.", errors.New("SSH agent not available: SSH_AUTH_SOCK is not set in Studio's environment")
	}
	o := opts
	o.AgentForges = 2
	r := Run(context.Background(), p, o)
	if c := find(t, r, "ssh-agent"); c.Status != Warn || !strings.Contains(c.Message, "needed by 2 SSH forges") || c.Fix == "" {
		t.Fatalf("agent: %+v", c)
	}
	// A forge that can't reach its agent fails only that forge, not the host.
	if r.Status != Warn {
		t.Fatalf("status %s", r.Status)
	}
	p.SSHAgent = func(context.Context) (int, string, error) { return 2, "", nil }
	if c := find(t, Run(context.Background(), p, o), "ssh-agent"); c.Status != OK || c.Message != "The SSH agent holds 2 keys." {
		t.Fatalf("agent with keys: %+v", c)
	}
	o.AgentForges = 0
	for _, c := range Run(context.Background(), p, o).Checks {
		if c.ID == "ssh-agent" {
			t.Fatal("the agent is checked without agent forges")
		}
	}
}

func TestHostProbesRun(t *testing.T) {
	// The real probes must not panic; their results depend on the host.
	p := HostProbes()
	p.ImagePullable = nil // no network in tests
	r := Run(context.Background(), p, Options{DataDir: t.TempDir(), Ports: []string{"127.0.0.1:0"}})
	if c := find(t, r, "data-dir"); c.Status != OK {
		t.Fatalf("temp dir: %+v", c)
	}
}

// An embedding model that can't load is a warning with its fix; search still works.
func TestEmbedder(t *testing.T) {
	p := healthy()
	p.Embedder = func() (bool, string, string) { return false, "", "" }
	if c := find(t, Run(context.Background(), p, opts), "embedder"); c.Status != OK || !strings.Contains(c.Message, "first memory") {
		t.Fatalf("not loaded yet: %+v", c)
	}
	p.Embedder = func() (bool, string, string) {
		return false, "load llama.cpp: libstdc++.so.6: cannot open shared object file", "enable programs.nix-ld"
	}
	r := Run(context.Background(), p, opts)
	if c := find(t, r, "embedder"); r.Status != Warn || c.Status != Warn || !strings.Contains(c.Message, "keywords only") || c.Fix != "enable programs.nix-ld" {
		t.Fatalf("broken: %s %+v", r.Status, c)
	}
}

func TestMSBDB(t *testing.T) {
	p := healthy()
	p.MSBDB = func(context.Context) (string, string, string) { return "", "", "" }
	if c := find(t, Run(context.Background(), p, opts), "msb-db"); c.Status != OK {
		t.Fatalf("sound: %+v", c)
	}
	p.MSBDB = func(context.Context) (string, string, string) {
		return "", "Studio moved the damaged database aside to /h/msb.db.broken-x and rebuilt it", ""
	}
	if c := find(t, Run(context.Background(), p, opts), "msb-db"); c.Status != Warn || !strings.Contains(c.Message, "broken-x") || c.Fix == "" {
		t.Fatalf("repaired: %+v", c)
	}
	p.MSBDB = func(context.Context) (string, string, string) {
		return "microsandbox's database is damaged: file is not a database", "", "Restart Studio"
	}
	r := Run(context.Background(), p, opts)
	if c := find(t, r, "msb-db"); r.Status != Fail || c.Status != Fail || c.Fix != "Restart Studio" {
		t.Fatalf("damaged: %s %+v", r.Status, c)
	}
}

func findCheck(r Report, id string) (Check, bool) {
	for _, c := range r.Checks {
		if c.ID == id {
			return c, true
		}
	}
	return Check{}, false
}

// The case from a damaged database rebuilt from a copy older than a rebase: Studio expects the
// new generation's VM, msb only knows the old one, and the new one's disks are kept.
func TestLostVMsFailWithTheRepairAsTheFix(t *testing.T) {
	p := healthy()
	p.LostVMs = func(context.Context) ([]LostVM, error) {
		return []LostVM{{Sandbox: "katara", VM: "ss-mjbm-g2", Disks: true, Known: []string{"ss-mjbm-g1"}}}, nil
	}
	c, ok := findCheck(Run(context.Background(), p, Options{}), "msb-vms")
	if !ok || c.Status != Fail {
		t.Fatalf("check %+v, want a failure", c)
	}
	for _, want := range []string{"katara", "ss-mjbm-g2", "knows only ss-mjbm-g1"} {
		if !strings.Contains(c.Message, want) {
			t.Errorf("message %q lacks %q", c.Message, want)
		}
	}
	if !strings.Contains(c.Fix, "Repair") {
		t.Errorf("fix %q doesn't say Repair", c.Fix)
	}

	p.LostVMs = func(context.Context) ([]LostVM, error) { return []LostVM{{Sandbox: "gone", VM: "ss-x-g1"}}, nil }
	c, _ = findCheck(Run(context.Background(), p, Options{}), "msb-vms")
	if c.Status != Fail || !strings.Contains(c.Message, "disks are gone too") || strings.Contains(c.Fix, "Repair") {
		t.Fatalf("lost disks: %+v", c)
	}

	p.LostVMs = func(context.Context) ([]LostVM, error) { return nil, nil }
	if c, _ = findCheck(Run(context.Background(), p, Options{}), "msb-vms"); c.Status != OK {
		t.Fatalf("nothing lost: %+v", c)
	}
	p.LostVMs = func(context.Context) ([]LostVM, error) { return nil, errors.New("catalog busy") }
	if c, _ = findCheck(Run(context.Background(), p, Options{}), "msb-vms"); c.Status != Warn {
		t.Fatalf("a failed comparison: %+v, want a warning", c)
	}
}

func TestStorageSaysWhichSandboxesToRestartOrRepair(t *testing.T) {
	p := healthy()
	p.MSBPath = func() (string, error) { return "/h/.microsandbox/bin/msb", nil }
	issues := []StorageIssue{
		{Sandbox: "katara", VM: "ss-k-g1", Status: "eligible", Running: true},
		{Sandbox: "idle", VM: "ss-i-g1", Status: "eligible"},
	}
	p.Storage = func(context.Context) ([]StorageIssue, error) { return issues, nil }
	c, ok := findCheck(Run(context.Background(), p, Options{}), "msb-storage")
	if !ok || c.Status != Warn || !strings.Contains(c.Message, "katara still runs") || strings.Contains(c.Message, "idle") ||
		!strings.Contains(c.Fix, "Restart it") {
		t.Fatalf("a running VM to restart: %+v", c)
	}
	issues = append(issues, StorageIssue{Sandbox: "mac", VM: "ss-m-g1", Status: "maintenance_required", Reasons: []string{"legacy disks"}})
	c, _ = findCheck(Run(context.Background(), p, Options{}), "msb-storage")
	if c.Status != Fail || !strings.Contains(c.Message, "mac (legacy disks)") ||
		!strings.Contains(c.Fix, "Move disks") || !strings.Contains(c.Fix, "`/h/.microsandbox/bin/msb self repair --sandbox ss-m-g1`") {
		t.Fatalf("a VM to repair: %+v", c)
	}
	issues = issues[1:2]
	if c, _ = findCheck(Run(context.Background(), p, Options{}), "msb-storage"); c.Status != OK {
		t.Errorf("only a stopped VM that moves as it starts: %+v", c)
	}
}

// The case from a teammate's Mac: failed forks left VMs msb counts as running, which no
// sandbox uses and which stop msb moving other disks.
func TestLeftoverVMsWarnWithTheRemoveCommand(t *testing.T) {
	p := healthy()
	p.MSBPath = func() (string, error) { return "/h/.microsandbox/bin/msb", nil }
	p.Leftovers = func(context.Context) ([]LeftoverVM, error) {
		return []LeftoverVM{{VM: "ss-fvio-g1", Status: "starting"}, {VM: "ss-mjbm-g1", Status: "stopped", Sandbox: "katara"}}, nil
	}
	c, ok := findCheck(Run(context.Background(), p, Options{}), "msb-leftovers")
	if !ok || c.Status != Warn {
		t.Fatalf("check %+v, want a warning", c)
	}
	for _, want := range []string{"2 VMs", "ss-fvio-g1 (starting)", "ss-mjbm-g1 (an older VM of katara, stopped)"} {
		if !strings.Contains(c.Message, want) {
			t.Errorf("message %q lacks %q", c.Message, want)
		}
	}
	if !strings.Contains(c.Fix, "`/h/.microsandbox/bin/msb remove --force ss-fvio-g1 ss-mjbm-g1`") {
		t.Errorf("fix %q lacks the remove command", c.Fix)
	}

	p.Leftovers = func(context.Context) ([]LeftoverVM, error) { return nil, nil }
	if c, _ = findCheck(Run(context.Background(), p, Options{}), "msb-leftovers"); c.Status != OK {
		t.Fatalf("no leftovers: %+v", c)
	}
	p.Leftovers = func(context.Context) ([]LeftoverVM, error) { return nil, errors.New("catalog busy") }
	if c, _ = findCheck(Run(context.Background(), p, Options{}), "msb-leftovers"); c.Status != Warn {
		t.Fatalf("a failed search: %+v, want a warning", c)
	}
}

// A leftover VM's disks are removed, not repaired, and removed first, since msb won't move a
// sandbox's disks while a leftover seems to run.
func TestStorageLeavesLeftoverVMsToTheirCheck(t *testing.T) {
	p := healthy()
	p.MSBPath = func() (string, error) { return "/h/.microsandbox/bin/msb", nil }
	issues := []StorageIssue{{VM: "ss-xgof-g1", Status: "unavailable", Leftover: true}}
	p.Storage = func(context.Context) ([]StorageIssue, error) { return issues, nil }
	if c, _ := findCheck(Run(context.Background(), p, Options{}), "msb-storage"); c.Status != OK {
		t.Fatalf("only a leftover: %+v, want it left to Leftover VMs", c)
	}
	issues = append(issues, StorageIssue{Sandbox: "mac", VM: "ss-m-g1", Status: "maintenance_required"})
	c, _ := findCheck(Run(context.Background(), p, Options{}), "msb-storage")
	if c.Status != Fail || strings.Contains(c.Message, "ss-xgof-g1") || strings.Contains(c.Fix, "--sandbox ss-xgof-g1") ||
		!strings.HasPrefix(c.Fix, "First remove ss-xgof-g1") {
		t.Fatalf("a leftover beside a VM to repair: %+v", c)
	}
}

// The case from a Linux upgrade from msb 0.7.8 with ~/.microsandbox a link: msb refused to move
// any sandbox's disks into folders of mode 775, and the leftover VMs it listed were refused the
// same way, so removing them first would have changed nothing.
func TestStorageNamesFoldersOtherAccountsCouldChange(t *testing.T) {
	p := healthy()
	p.MSBPath = func() (string, error) { return "/h/.microsandbox/bin/msb", nil }
	refused := "migration destination namespace /h/.microsandbox/sandboxes is not protected from other accounts: storage directory permits untrusted namespace mutation; " +
		"preserve the storage and secure its permissions before retrying"
	p.Storage = func(context.Context) ([]StorageIssue, error) {
		return []StorageIssue{
			{Sandbox: "finn", VM: "ss-f-g1", Status: "maintenance_required", Reasons: []string{refused}},
			{Sandbox: "test", VM: "ss-t-g2", Status: "maintenance_required", Reasons: []string{refused}},
			{VM: "ss-old-g1", Status: "unavailable", Leftover: true},
		}, nil
	}
	c, _ := findCheck(Run(context.Background(), p, Options{}), "msb-storage")
	if c.Status != Fail || !strings.Contains(c.Message, "finn (") {
		t.Fatalf("check %+v", c)
	}
	if !strings.HasPrefix(c.Fix, "Make /h/.microsandbox/sandboxes and the folders below it writable only by you: restart Studio") ||
		strings.Count(c.Fix, "/h/.microsandbox/sandboxes") != 2 ||
		!strings.Contains(c.Fix, "`find /h/.microsandbox/sandboxes -path '*/runtime/rootfs' -prune -o -type d -perm /022 -exec chmod g-w,o-w {} +`") ||
		!strings.Contains(c.Fix, "Where it still can't: Move disks") || strings.Contains(c.Fix, "First remove") {
		t.Errorf("fix %q", c.Fix)
	}
	if got := unprotectedDir("legacy disks"); got != "" {
		t.Errorf("unprotectedDir of another reason = %q", got)
	}
}

// Under 8 GiB a computer and a browser leave the host little: a warning; otherwise the
// amount, for the record.
func TestMemory(t *testing.T) {
	p := healthy()
	p.Memory = func() (uint64, error) { return 6 << 30, nil }
	if c := find(t, Run(context.Background(), p, opts), "memory"); c.Status != Warn ||
		!strings.Contains(c.Message, "6.0 GB") || !strings.Contains(c.Message, "4.0 GB by default") || c.Fix == "" {
		t.Fatalf("6 GiB: %+v", c)
	}
	p.Memory = func() (uint64, error) { return 16 << 30, nil }
	if c := find(t, Run(context.Background(), p, opts), "memory"); c.Status != OK || c.Message != "16.0 GB of memory." {
		t.Fatalf("16 GiB: %+v", c)
	}
	// A machine sold with 8 GB reports a little less.
	p.Memory = func() (uint64, error) { return 7800 << 20, nil }
	if c := find(t, Run(context.Background(), p, opts), "memory"); c.Status != OK || c.Message != "7.6 GB of memory." {
		t.Fatalf("8 GB machine: %+v", c)
	}
	p.Memory = func() (uint64, error) { return 0, errors.New("no sysctl") }
	if c := find(t, Run(context.Background(), p, opts), "memory"); c.Status != Warn || !strings.Contains(c.Message, "no sysctl") {
		t.Fatalf("unknown: %+v", c)
	}
	if total, err := HostProbes().Memory(); err == nil && total == 0 {
		t.Fatal("this host reports no memory")
	}
}

// Before Studio's first start msb isn't installed: the storage check doesn't ask it, and
// isn't a warning.
func TestStorageBeforeMSBIsInstalled(t *testing.T) {
	p := healthy()
	p.MSBPath = func() (string, error) { return "", fs.ErrNotExist }
	p.Storage = func(context.Context) ([]StorageIssue, error) {
		t.Fatal("asked microsandbox")
		return nil, nil
	}
	c := find(t, Run(context.Background(), p, opts), "msb-storage")
	if c.Status != OK || !strings.Contains(c.Message, "isn't installed yet") {
		t.Fatalf("storage: %+v", c)
	}
	// An install without the msb Studio needs is asked, and the row says what went wrong.
	p.MSBPath = func() (string, error) { return "", errors.New("runtime not installed: msb 0.8.3") }
	p.Storage = func(context.Context) ([]StorageIssue, error) { return nil, errors.New("io error") }
	c = find(t, Run(context.Background(), p, opts), "msb-storage")
	if c.Status != Warn || !strings.Contains(c.Message, "io error") {
		t.Fatalf("storage with another msb: %+v", c)
	}
}

func TestLastRun(t *testing.T) {
	p := healthy()
	p.LastRun = func() (logfiles.Crash, bool, error) {
		return logfiles.Crash{Path: "/data/logs/crash-20261214-100000.log", At: time.Date(2026, 12, 14, 10, 0, 0, 0, time.UTC), Size: 812}, true, nil
	}
	if c := find(t, Run(context.Background(), p, opts), "last-run"); c.Status != Warn ||
		!strings.Contains(c.Message, "Studio crashed last time: /data/logs/crash-20261214-100000.log") || !strings.Contains(c.Fix, "studio diagnostics") {
		t.Fatalf("crashed: %+v", c)
	}
	p.LastRun = func() (logfiles.Crash, bool, error) { return logfiles.Crash{Path: "/data/logs/crash-x.log"}, true, nil }
	if c := find(t, Run(context.Background(), p, opts), "last-run"); c.Status != OK || c.Message != "Studio didn't crash last time." {
		t.Fatalf("clean: %+v", c)
	}
	p.LastRun = func() (logfiles.Crash, bool, error) { return logfiles.Crash{}, false, nil }
	if c := find(t, Run(context.Background(), p, opts), "last-run"); c.Status != OK {
		t.Fatalf("first run: %+v", c)
	}
}

func TestDiskThresholds(t *testing.T) {
	p := healthy()
	o := opts
	o.MSBHome = "/msb"
	for _, c := range []struct {
		data, msb uint64
		status    Status
		want      string
	}{
		{100 << 30, 80 << 30, OK, "80.0 GB free."},
		{100 << 30, 12 << 30, Warn, "Only 12.0 GB free under /msb; keep 15.0 GB free."},
		{3 << 30, 80 << 30, Warn, "Only 3.0 GB free under /data: Studio makes no new computers under 5.0 GB"},
	} {
		p.DiskFree = func(dir string) (uint64, error) {
			if dir == "/msb" {
				return c.msb, nil
			}
			return c.data, nil
		}
		got := find(t, Run(context.Background(), p, o), "disk")
		if got.Status != c.status || !strings.Contains(got.Message, c.want) {
			t.Errorf("%d/%d GB: %+v, want %s %q", c.data>>30, c.msb>>30, got, c.status, c.want)
		}
	}
	// On macOS the free space leaves out what it can purge, so a full disk only warns.
	p.Purgeable = true
	p.DiskFree = func(string) (uint64, error) { return 3 << 30, nil }
	if got := find(t, Run(context.Background(), p, o), "disk"); got.Status != Warn || !strings.Contains(got.Message, "not counting what macOS can purge") ||
		strings.Contains(got.Message, "no new computers") {
		t.Errorf("purgeable: %+v", got)
	}
	p.Purgeable = false
	p.DiskFree = func(string) (uint64, error) { return 0, errors.New("statfs failed") }
	if got := find(t, Run(context.Background(), p, o), "disk"); got.Status != Warn || !strings.Contains(got.Message, "statfs failed") {
		t.Errorf("unknown: %+v", got)
	}
}

func TestComputersMemory(t *testing.T) {
	p := healthy()
	p.ComputersMemory = func(context.Context) (uint64, int, uint64, error) { return 3 * 4096, 3, 13 << 30, nil }
	if c := find(t, Run(context.Background(), p, opts), "computers-memory"); c.Status != Warn ||
		!strings.Contains(c.Message, "The 3 running computers are given 12.0 GB of memory, more than 90% of this machine's 13.0 GB.") || c.Fix == "" {
		t.Fatalf("overcommitted: %+v", c)
	}
	p.ComputersMemory = func(context.Context) (uint64, int, uint64, error) { return 2 * 4096, 2, 32 << 30, nil }
	if c := find(t, Run(context.Background(), p, opts), "computers-memory"); c.Status != OK || c.Message != "The 2 running computers are given 8.0 GB of this machine's 32.0 GB of memory." {
		t.Fatalf("roomy: %+v", c)
	}
	p.ComputersMemory = func(context.Context) (uint64, int, uint64, error) { return 0, 0, 32 << 30, nil }
	if c := find(t, Run(context.Background(), p, opts), "computers-memory"); c.Status != OK || c.Message != "No computer runs." {
		t.Fatalf("none: %+v", c)
	}
}
