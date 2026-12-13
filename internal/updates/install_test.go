package updates

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/sigstore/sigstore-go/pkg/bundle"
	"github.com/sigstore/sigstore-go/pkg/root"
)

// release is a fake GitHub release: an archive holding a studio that prints its version, and
// checksums.txt.
type release struct {
	tag     string
	archive []byte
	sums    string
	srv     *httptest.Server
}

func newRelease(t *testing.T, tag string) *release {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("the fake release's studio is a shell script")
	}
	name := "sandbox-studio_" + tag + "_" + runtime.GOOS + "_" + runtime.GOARCH
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	script := []byte("#!/bin/sh\necho \"studio " + tag + "\"\necho \"base image: x\"\n")
	for _, h := range []*tar.Header{
		{Name: name + "/", Typeflag: tar.TypeDir, Mode: 0o755},
		{Name: name + "/LICENSE", Typeflag: tar.TypeReg, Mode: 0o644, Size: 2},
		{Name: name + "/studio", Typeflag: tar.TypeReg, Mode: 0o755, Size: int64(len(script))},
	} {
		if err := tw.WriteHeader(h); err != nil {
			t.Fatal(err)
		}
		switch h.Name {
		case name + "/LICENSE":
			_, _ = tw.Write([]byte("ok"))
		case name + "/studio":
			_, _ = tw.Write(script)
		}
	}
	tw.Close()
	gz.Close()
	r := &release{tag: tag, archive: buf.Bytes()}
	sum := sha256.Sum256(r.archive)
	r.sums = hex.EncodeToString(sum[:]) + "  " + name + ".tar.gz\n"
	r.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		switch {
		case strings.HasSuffix(req.URL.Path, "/checksums.txt"):
			_, _ = io.WriteString(w, r.sums)
		case strings.HasSuffix(req.URL.Path, ".tar.gz"):
			_, _ = w.Write(r.archive)
		default:
			http.NotFound(w, req)
		}
	}))
	t.Cleanup(r.srv.Close)
	return r
}

// assets lists the release's files under their github.com URLs; the client below sends
// those to the fake server.
func (r *release) assets() []Asset {
	base := "https://github.com/" + Repository + "/releases/download/" + r.tag + "/"
	name := "sandbox-studio_" + r.tag + "_" + runtime.GOOS + "_" + runtime.GOARCH + ".tar.gz"
	return []Asset{{Name: name, URL: base + name}, {Name: "checksums.txt", URL: base + "checksums.txt"}}
}

func (r *release) client() *http.Client {
	target := r.srv.URL
	return &http.Client{Transport: roundTrip(func(req *http.Request) (*http.Response, error) {
		u := target + req.URL.Path
		out, err := http.NewRequestWithContext(req.Context(), req.Method, u, nil)
		if err != nil {
			return nil, err
		}
		return http.DefaultTransport.RoundTrip(out)
	})}
}

type roundTrip func(*http.Request) (*http.Response, error)

func (f roundTrip) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

type installFixture struct {
	in       *Installer
	exe, db  string
	restarts chan struct{}
	verified []string
}

func newInstall(t *testing.T, r *release) *installFixture {
	t.Helper()
	dir := t.TempDir()
	f := &installFixture{exe: filepath.Join(dir, "bin", "studio"), db: filepath.Join(dir, "data", "studio.db"), restarts: make(chan struct{}, 1)}
	for _, p := range []string{f.exe, f.db} {
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(f.exe, []byte("old binary"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(f.db, []byte("new schema"), 0o600); err != nil {
		t.Fatal(err)
	}
	busy := 2
	f.in = &Installer{
		Client: r.client(), Dir: filepath.Join(dir, "data", "updates"), Exe: f.exe, Current: "v1.0.0", DB: f.db,
		Verify: func(_ context.Context, digest []byte, tag string) error {
			f.verified = append(f.verified, hex.EncodeToString(digest)+" "+tag)
			return nil
		},
		Idle: func(context.Context) (bool, string, error) {
			busy--
			return busy < 0, "a chat is running", nil
		},
		Backup:   func(_ context.Context, path string) error { return os.WriteFile(path, []byte("old schema"), 0o644) },
		Restart:  func() { f.restarts <- struct{}{} },
		IdlePoll: 5 * time.Millisecond,
	}
	return f
}

func (f *installFixture) wait(t *testing.T, phase string) *InstallProgress {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		if p := f.in.Progress(); p != nil && p.Phase == phase {
			return p
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("never reached %s: %+v", phase, f.in.Progress())
	return nil
}

func read(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// An install downloads the archive, checks it against checksums.txt and its attestation,
// waits for Studio to be idle, backs up the database, swaps the binary and restarts.
func TestInstallSwapsInAVerifiedRelease(t *testing.T) {
	r := newRelease(t, "v1.1.0")
	f := newInstall(t, r)
	f.in.Start(Release{Tag: "v1.1.0", Assets: r.assets()})
	f.wait(t, PhaseWaiting)
	select {
	case <-f.restarts:
	case <-time.After(10 * time.Second):
		t.Fatalf("no restart: %+v", f.in.Progress())
	}
	sum := sha256.Sum256(r.archive)
	if len(f.verified) != 1 || f.verified[0] != hex.EncodeToString(sum[:])+" v1.1.0" {
		t.Errorf("verified %v", f.verified)
	}
	if got := read(t, f.exe); !strings.Contains(got, "studio v1.1.0") {
		t.Errorf("the binary is %q", got)
	}
	if got := read(t, f.exe+".old"); got != "old binary" {
		t.Errorf("the old binary is %q", got)
	}
	p, ok, err := readPending(f.in.Dir)
	if err != nil || !ok || p.State != StateSwapped || p.From != "v1.0.0" || p.To != "v1.1.0" || read(t, p.Backup) != "old schema" {
		t.Fatalf("record %+v %v %v", p, ok, err)
	}
	if fi, err := os.Stat(p.Backup); err != nil || runtime.GOOS != "windows" && fi.Mode().Perm() != 0o600 {
		t.Errorf("the backup isn't owner-only: %v %v", fi.Mode(), err)
	}
	f.in.Start(Release{Tag: "v1.1.0", Assets: r.assets()})
	if len(f.restarts) != 0 {
		t.Error("a second start installed again")
	}
}

// On Windows a tray still running from the old binary an earlier update left keeps it from
// being removed, but not from being renamed: a non-empty directory stands in for it here. The
// swap moves it aside and goes on; a later start removes what was moved aside.
func TestSwapMovesAsideAnOldBinaryItCantRemove(t *testing.T) {
	dir := t.TempDir()
	for _, name := range []string{"studiow.exe", "studio"} {
		exe := filepath.Join(dir, name)
		old := oldExe(exe)
		next := exe + ".new"
		for path, content := range map[string]string{exe: "second", next: "third", filepath.Join(old, "running"): "first"} {
			if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		if err := swap(exe, next, old); err != nil {
			t.Fatalf("swap %s: %v", name, err)
		}
		if read(t, exe) != "third" || read(t, old) != "second" {
			t.Fatalf("%s is %q, %s is %q", exe, read(t, exe), old, read(t, old))
		}
		prefix, suffix := asideParts(old)
		matches, _ := filepath.Glob(filepath.Join(dir, filepath.Base(prefix)+"*"+suffix))
		if len(matches) != 1 || read(t, filepath.Join(matches[0], "running")) != "first" {
			t.Fatalf("moved aside: %v", matches)
		}
	}

	// What still runs stays; files of their own are left alone.
	aside := []string{
		asideName(filepath.Join(dir, "studio-app.old.exe"), time.Unix(1, 0)),
		asideName(filepath.Join(dir, "studio.old.exe"), time.Unix(2, 0)),
		asideName(filepath.Join(dir, "studio.old"), time.Unix(3, 0)),
	}
	other := []string{filepath.Join(dir, "studio.old-notes.txt"), filepath.Join(dir, "studio.old-ABC.exe")}
	for _, path := range append(append([]string{}, aside...), other...) {
		if err := os.WriteFile(path, []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	removeAside(dir, []string{"studio.exe", "studio", "studio-app.exe"})
	for _, path := range aside {
		if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("%s stayed: %v", path, err)
		}
	}
	for _, path := range other {
		if _, err := os.Stat(path); err != nil {
			t.Errorf("%s went: %v", path, err)
		}
	}
}

// Nothing changes when the download doesn't match checksums.txt or its attestation doesn't
// verify, or the release isn't newer.
func TestInstallWaitsAgainIfSomethingStartedDuringTheBackup(t *testing.T) {
	r := newRelease(t, "v1.1.0")
	f := newInstall(t, r)
	var mu sync.Mutex
	answers := []bool{true, false, false, true, true}
	f.in.Idle = func(context.Context) (bool, string, error) {
		mu.Lock()
		defer mu.Unlock()
		idle := answers[0]
		answers = answers[1:]
		return idle, "a chat is running", nil
	}
	backups := 0
	backup := f.in.Backup
	f.in.Backup = func(ctx context.Context, path string) error {
		backups++
		return backup(ctx, path)
	}
	f.in.Start(Release{Tag: "v1.1.0", Assets: r.assets()})
	select {
	case <-f.restarts:
	case <-time.After(10 * time.Second):
		t.Fatalf("no restart: %+v", f.in.Progress())
	}
	if backups != 2 || len(answers) != 0 {
		t.Fatalf("backups = %d, idle answers left = %v", backups, answers)
	}
}

func TestInstallRefusesWhatDoesntVerify(t *testing.T) {
	for name, tc := range map[string]struct {
		tag   string
		spoil func(*release, *installFixture)
		want  string
	}{
		"checksum": {"v1.1.0", func(r *release, _ *installFixture) { r.sums = strings.Repeat("0", 64) + r.sums[64:] }, "doesn't match checksums.txt"},
		"attestation": {"v1.1.0", func(_ *release, f *installFixture) {
			f.in.Verify = func(context.Context, []byte, string) error { return errors.New("no attestation") }
		}, "no attestation"},
		"downgrade":  {"v0.9.0", func(*release, *installFixture) {}, "not newer"},
		"prerelease": {"v1.1.0-rc.1", func(*release, *installFixture) {}, "not a release version"},
	} {
		t.Run(name, func(t *testing.T) {
			r := newRelease(t, tc.tag)
			f := newInstall(t, r)
			tc.spoil(r, f)
			f.in.Start(Release{Tag: tc.tag, Assets: r.assets()})
			p := f.wait(t, PhaseFailed)
			if !strings.Contains(p.Error, tc.want) {
				t.Errorf("error %q", p.Error)
			}
			if read(t, f.exe) != "old binary" || len(f.restarts) != 0 {
				t.Error("the binary changed")
			}
			entries, _ := os.ReadDir(filepath.Dir(f.exe))
			if len(entries) != 1 {
				t.Errorf("left %v next to the binary", entries)
			}
		})
	}
}

// The new binary counts its starts and marks the install once it serves; under a service
// manager, too many starts roll it back. The old binary, started before the new one served,
// restores the database.
func TestResumeInstall(t *testing.T) {
	log := slog.New(slog.DiscardHandler)
	setup := func(t *testing.T, supervised bool) Pending {
		dir := t.TempDir()
		p := Pending{Dir: filepath.Join(dir, "updates"), From: "v1.0.0", To: "v1.1.0", Exe: filepath.Join(dir, "studio"), Old: filepath.Join(dir, "studio.old"),
			Backup: filepath.Join(dir, "updates", "v1.1.0", "studio-v1.0.0.db"), DB: filepath.Join(dir, "studio.db"), Supervised: supervised, State: StateSwapped}
		if err := os.MkdirAll(filepath.Dir(p.Backup), 0o700); err != nil {
			t.Fatal(err)
		}
		for path, body := range map[string]string{p.Exe: "new binary", p.Old: "old binary", p.Backup: "old schema", p.DB: "new schema", p.DB + "-wal": "wal"} {
			if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		if err := writePending(p.Dir, p); err != nil {
			t.Fatal(err)
		}
		return p
	}

	t.Run("served", func(t *testing.T) {
		p := setup(t, false)
		r, err := ResumeInstall(p.Dir, "v1.1.0", log)
		if err != nil || r.Exit || !r.Waiting() {
			t.Fatalf("%+v %v", r, err)
		}
		if pr := r.Served(log); pr.Phase != PhaseInstalled || pr.From != "v1.0.0" {
			t.Errorf("progress %+v", pr)
		}
		if _, err := os.Stat(p.Old); !errors.Is(err, os.ErrNotExist) {
			t.Error("the old binary stayed")
		}
		r, _ = ResumeInstall(p.Dir, "v1.1.0", log)
		if r.Waiting() || r.Progress.Phase != PhaseInstalled {
			t.Errorf("after serving: %+v", r)
		}
	})

	t.Run("too many starts", func(t *testing.T) {
		p := setup(t, true)
		for i := 1; i <= maxAttempts; i++ {
			if r, err := ResumeInstall(p.Dir, "v1.1.0", log); err != nil || r.Exit {
				t.Fatalf("start %d: %+v %v", i, r, err)
			}
		}
		r, err := ResumeInstall(p.Dir, "v1.1.0", log)
		if err != nil || !r.Exit || r.Progress.Phase != PhaseFailed || !strings.Contains(r.Progress.Error, "without serving") {
			t.Fatalf("%+v %v", r, err)
		}
		if read(t, p.Exe) != "old binary" || read(t, p.DB) != "old schema" || read(t, p.Exe+".failed") != "new binary" {
			t.Error("the rollback didn't restore the binary and the database")
		}
		if _, err := os.Stat(p.DB + "-wal"); !errors.Is(err, os.ErrNotExist) {
			t.Error("the new binary's WAL stayed")
		}
	})

	t.Run("old binary", func(t *testing.T) {
		p := setup(t, false)
		r, err := ResumeInstall(p.Dir, "v1.0.0", log)
		if err != nil || r.Exit || r.Waiting() || r.Progress.Phase != PhaseFailed {
			t.Fatalf("%+v %v", r, err)
		}
		if read(t, p.DB) != "old schema" {
			t.Error("the database wasn't restored")
		}
	})

	t.Run("other version", func(t *testing.T) {
		p := setup(t, false)
		if r, err := ResumeInstall(p.Dir, "v2.0.0", log); err != nil || r.Progress != nil {
			t.Fatalf("%+v %v", r, err)
		}
		if _, ok, _ := readPending(p.Dir); ok {
			t.Error("the stale record stayed")
		}
	})
}

// Without a service manager the old process starts the new binary and watches it; one that
// exits before serving is rolled back and the old binary starts again.
func TestRestartUnsupervisedRollsBack(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the binaries are shell scripts")
	}
	dir := t.TempDir()
	marker := filepath.Join(dir, "old-started")
	p := Pending{Dir: filepath.Join(dir, "updates"), From: "v1.0.0", To: "v1.1.0", Exe: filepath.Join(dir, "studio"), Old: filepath.Join(dir, "studio.old"),
		Backup: filepath.Join(dir, "updates", "v1.1.0", "studio-v1.0.0.db"), DB: filepath.Join(dir, "studio.db"), State: StateSwapped}
	if err := os.MkdirAll(filepath.Dir(p.Backup), 0o700); err != nil {
		t.Fatal(err)
	}
	for path, body := range map[string]string{
		p.Exe: "#!/bin/sh\nexit 3\n", p.Old: "#!/bin/sh\necho \"$@\" > " + marker + "\n", p.Backup: "old schema", p.DB: "new schema",
	} {
		if err := os.WriteFile(path, []byte(body), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := writePending(p.Dir, p); err != nil {
		t.Fatal(err)
	}
	if err := RestartUnsupervised(p.Dir, []string{"-no-browser"}, slog.New(slog.DiscardHandler)); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(10 * time.Second)
	for {
		if b, err := os.ReadFile(marker); err == nil && strings.TrimSpace(string(b)) == "-no-browser" {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the old binary didn't start")
		}
		time.Sleep(10 * time.Millisecond)
	}
	q, _, _ := readPending(p.Dir)
	if q.State != StateRolledBack || !strings.Contains(q.Error, "exited before serving") || read(t, p.DB) != "old schema" {
		t.Errorf("record %+v", q)
	}
}

// A new binary that exits cleanly before serving found another Studio on the same data, such
// as one the tray started on the new binary too: the watcher waits for that one to serve, and
// leaves the update installed rather than rolling back over it.
func TestRestartUnsupervisedLeavesAnotherStudioServing(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the binaries are shell scripts")
	}
	dir := t.TempDir()
	marker, exited := filepath.Join(dir, "old-started"), filepath.Join(dir, "new-exited")
	p := Pending{Dir: filepath.Join(dir, "updates"), From: "v1.0.0", To: "v1.1.0", Exe: filepath.Join(dir, "studio"), Old: filepath.Join(dir, "studio.old"),
		Backup: filepath.Join(dir, "updates", "v1.1.0", "studio-v1.0.0.db"), DB: filepath.Join(dir, "studio.db"), State: StateSwapped}
	if err := os.MkdirAll(filepath.Dir(p.Backup), 0o700); err != nil {
		t.Fatal(err)
	}
	for path, body := range map[string]string{
		p.Exe: "#!/bin/sh\ntouch " + exited + "\nexit 0\n", p.Old: "#!/bin/sh\ntouch " + marker + "\n", p.Backup: "old schema", p.DB: "new schema",
	} {
		if err := os.WriteFile(path, []byte(body), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := writePending(p.Dir, p); err != nil {
		t.Fatal(err)
	}
	// The other Studio serves a moment after this one gave way to it.
	go func() {
		for {
			if _, err := os.Stat(exited); err == nil {
				break
			}
			time.Sleep(10 * time.Millisecond)
		}
		time.Sleep(700 * time.Millisecond)
		q := p
		q.State = StateInstalled
		_ = writePending(p.Dir, q)
	}()
	done := make(chan error, 1)
	go func() { done <- RestartUnsupervised(p.Dir, []string{"-no-browser"}, slog.New(slog.DiscardHandler)) }()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the watcher didn't see the other Studio serve")
	}
	q, _, _ := readPending(p.Dir)
	if q.State != StateInstalled || read(t, p.DB) != "new schema" {
		t.Errorf("record %+v, database %q", q, read(t, p.DB))
	}
	if _, err := os.Stat(marker); err == nil {
		t.Error("the old binary started")
	}
}

// A rollback reads the record first: one another Studio marked installed stays as it is.
func TestRollbackLeavesAnInstalledUpdate(t *testing.T) {
	dir := t.TempDir()
	p := Pending{Dir: filepath.Join(dir, "updates"), From: "v1.0.0", To: "v1.1.0", Exe: filepath.Join(dir, "studio"), Old: filepath.Join(dir, "studio.old"),
		Backup: filepath.Join(dir, "updates", "v1.1.0", "studio-v1.0.0.db"), DB: filepath.Join(dir, "studio.db"), State: StateSwapped}
	if err := os.MkdirAll(filepath.Dir(p.Backup), 0o700); err != nil {
		t.Fatal(err)
	}
	for path, body := range map[string]string{p.Exe: "new", p.Old: "old", p.Backup: "old schema", p.DB: "new schema"} {
		if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	installed := p
	installed.State = StateInstalled
	if err := writePending(p.Dir, installed); err != nil {
		t.Fatal(err)
	}
	if q, ok := rollback(p, "too slow", slog.New(slog.DiscardHandler)); ok || q.State != StateInstalled {
		t.Fatalf("rolled back: %v, record %+v", ok, q)
	}
	if read(t, p.Exe) != "new" || read(t, p.DB) != "new schema" {
		t.Errorf("binary %q, database %q", read(t, p.Exe), read(t, p.DB))
	}
}

// Only the process systemd started counts as supervised: a Studio started in a terminal that
// a systemd service runs inherits INVOCATION_ID, and nothing would start it again.
func TestUnderSystemd(t *testing.T) {
	systemd := func() string { return "systemd" }
	shell := func() string { return "bash" }
	for _, c := range []struct {
		name       string
		invocation string
		execPID    string
		parent     func() string
		want       bool
	}{
		{"no service", "", "", systemd, false},
		{"the service's process", "abc", "42", shell, true},
		{"a terminal a service started", "abc", "7", systemd, false},
		{"systemd before 248 started it", "abc", "", systemd, true},
		{"a shell before 248", "abc", "", shell, false},
	} {
		if got := underSystemd(c.invocation, c.execPID, 42, c.parent); got != c.want {
			t.Errorf("%s: underSystemd = %v; want %v", c.name, got, c.want)
		}
	}
}

// The release workflow's attestation of v0.5.1's Linux archive verifies against Sigstore's
// trusted root for that tag and digest only.
func TestVerifyBundlesOfARealRelease(t *testing.T) {
	rootJSON, err := os.ReadFile("testdata/trusted_root.json")
	if err != nil {
		t.Fatal(err)
	}
	tr, err := root.NewTrustedRootFromJSON(rootJSON)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile("testdata/attestations-v0.5.1-linux-amd64.json")
	if err != nil {
		t.Fatal(err)
	}
	var list struct {
		Attestations []struct {
			Bundle json.RawMessage `json:"bundle"`
		} `json:"attestations"`
	}
	if err := json.Unmarshal(raw, &list); err != nil {
		t.Fatal(err)
	}
	var bundles []*bundle.Bundle
	for _, a := range list.Attestations {
		var b bundle.Bundle
		if err := b.UnmarshalJSON(a.Bundle); err != nil {
			t.Fatal(err)
		}
		bundles = append(bundles, &b)
	}
	digest, _ := hex.DecodeString("b2ba4f74498b20c1628657aade45cbcf45c5dbc0f2e7b51ba9caf46f166f55f6")
	if err := verifyBundles(tr, bundles, digest, Repository, "v0.5.1"); err != nil {
		t.Fatalf("the real attestation: %v", err)
	}
	other := bytes.Clone(digest)
	other[0] ^= 1
	for name, err := range map[string]error{
		"another tag":        verifyBundles(tr, bundles, digest, Repository, "v0.5.2"),
		"another digest":     verifyBundles(tr, bundles, other, Repository, "v0.5.1"),
		"another repository": verifyBundles(tr, bundles, digest, "someone/sandbox-studio", "v0.5.1"),
	} {
		if err == nil {
			t.Errorf("%s verified", name)
		}
	}
}

// On Windows the tray launcher and the app next to studio.exe are replaced along with it.
func TestInstallReplacesTheTrayLauncher(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the fake release's studio is a shell script")
	}
	tag := "v1.1.0"
	name := "sandbox-studio_" + tag + "_windows_amd64"
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for file, body := range map[string]string{
		"studio.exe":     "#!/bin/sh\necho \"studio " + tag + "\"\necho \"base image: x\"\n",
		"studiow.exe":    "new tray",
		"studio-app.exe": "new app",
	} {
		h := &zip.FileHeader{Name: name + "/" + file, Method: zip.Deflate}
		h.SetMode(0o755)
		w, err := zw.CreateHeader(h)
		if err != nil {
			t.Fatal(err)
		}
		_, _ = io.WriteString(w, body)
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(buf.Bytes())
	r := &release{tag: tag, archive: buf.Bytes(), sums: hex.EncodeToString(sum[:]) + "  " + name + ".zip\n"}
	r.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		switch {
		case strings.HasSuffix(req.URL.Path, "/checksums.txt"):
			_, _ = io.WriteString(w, r.sums)
		case strings.HasSuffix(req.URL.Path, ".zip"):
			_, _ = w.Write(r.archive)
		default:
			http.NotFound(w, req)
		}
	}))
	t.Cleanup(r.srv.Close)

	f := newInstall(t, r)
	exe := filepath.Join(filepath.Dir(f.exe), "studio.exe")
	tray := filepath.Join(filepath.Dir(f.exe), "studiow.exe")
	if err := os.Rename(f.exe, exe); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(tray, []byte("old tray"), 0o755); err != nil {
		t.Fatal(err)
	}
	app := filepath.Join(filepath.Dir(f.exe), "studio-app.exe")
	if err := os.WriteFile(app, []byte("old app"), 0o755); err != nil {
		t.Fatal(err)
	}
	f.in.Exe, f.in.GOOS, f.in.GOARCH = exe, "windows", "amd64"
	base := "https://github.com/" + Repository + "/releases/download/" + tag + "/"
	f.in.Start(Release{Tag: tag, Assets: []Asset{{Name: name + ".zip", URL: base + name + ".zip"}, {Name: "checksums.txt", URL: base + "checksums.txt"}}})
	select {
	case <-f.restarts:
	case <-time.After(10 * time.Second):
		t.Fatalf("no restart: %+v", f.in.Progress())
	}
	if got := read(t, tray); got != "new tray" {
		t.Errorf("the tray is %q", got)
	}
	if got := read(t, filepath.Join(filepath.Dir(exe), "studiow.old.exe")); got != "old tray" {
		t.Errorf("the old tray is %q", got)
	}
	if got := read(t, app); got != "new app" {
		t.Errorf("the app is %q", got)
	}
	if got := read(t, exe); !strings.Contains(got, "studio "+tag) {
		t.Errorf("the binary is %q", got)
	}
}

// On macOS the app is Sandbox Studio.app, replaced whole; an install with an earlier release's
// bare studio-app gets the bundle in its place.
func TestInstallReplacesTheAppBundle(t *testing.T) {
	for _, before := range []string{"bundle", "bare app"} {
		t.Run(before, func(t *testing.T) {
			if runtime.GOOS == "windows" {
				t.Skip("the fake release's studio is a shell script")
			}
			tag := "v1.1.0"
			name := "sandbox-studio_" + tag + "_darwin_arm64"
			var buf bytes.Buffer
			gz := gzip.NewWriter(&buf)
			tw := tar.NewWriter(gz)
			app := name + "/Sandbox Studio.app/Contents/"
			for _, f := range []struct {
				name, body string
				dir        bool
			}{
				{name: name + "/", dir: true},
				{name: name + "/studio", body: "#!/bin/sh\necho \"studio " + tag + "\"\necho \"base image: x\"\n"},
				{name: name + "/Sandbox Studio.app/", dir: true},
				{name: app, dir: true},
				{name: app + "Info.plist", body: "new plist"},
				{name: app + "MacOS/studio-app", body: "new app"},
			} {
				h := &tar.Header{Name: f.name, Typeflag: tar.TypeReg, Mode: 0o755, Size: int64(len(f.body))}
				if f.dir {
					h.Typeflag, h.Size = tar.TypeDir, 0
				}
				if err := tw.WriteHeader(h); err != nil {
					t.Fatal(err)
				}
				_, _ = io.WriteString(tw, f.body)
			}
			tw.Close()
			gz.Close()
			sum := sha256.Sum256(buf.Bytes())
			r := &release{tag: tag, archive: buf.Bytes(), sums: hex.EncodeToString(sum[:]) + "  " + name + ".tar.gz\n"}
			r.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
				switch {
				case strings.HasSuffix(req.URL.Path, "/checksums.txt"):
					_, _ = io.WriteString(w, r.sums)
				case strings.HasSuffix(req.URL.Path, ".tar.gz"):
					_, _ = w.Write(r.archive)
				default:
					http.NotFound(w, req)
				}
			}))
			t.Cleanup(r.srv.Close)

			f := newInstall(t, r)
			dir := filepath.Dir(f.exe)
			bundle := filepath.Join(dir, "Sandbox Studio.app")
			bare := filepath.Join(dir, "studio-app")
			if before == "bundle" {
				if err := os.MkdirAll(filepath.Join(bundle, "Contents", "Resources"), 0o755); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(filepath.Join(bundle, "Contents", "Resources", "stale"), []byte("old"), 0o644); err != nil {
					t.Fatal(err)
				}
			} else if err := os.WriteFile(bare, []byte("old app"), 0o755); err != nil {
				t.Fatal(err)
			}
			f.in.GOOS, f.in.GOARCH = "darwin", "arm64"
			base := "https://github.com/" + Repository + "/releases/download/" + tag + "/"
			f.in.Start(Release{Tag: tag, Assets: []Asset{{Name: name + ".tar.gz", URL: base + name + ".tar.gz"}, {Name: "checksums.txt", URL: base + "checksums.txt"}}})
			select {
			case <-f.restarts:
			case <-time.After(10 * time.Second):
				t.Fatalf("no restart: %+v", f.in.Progress())
			}
			if got := read(t, filepath.Join(bundle, "Contents", "MacOS", "studio-app")); got != "new app" {
				t.Errorf("the app is %q", got)
			}
			if got := read(t, filepath.Join(bundle, "Contents", "Info.plist")); got != "new plist" {
				t.Errorf("the plist is %q", got)
			}
			for _, gone := range []string{filepath.Join(bundle, "Contents", "Resources", "stale"), bare, bundle + ".old", filepath.Join(dir, ".Sandbox Studio.app-"+tag+".new")} {
				if _, err := os.Stat(gone); !errors.Is(err, os.ErrNotExist) {
					t.Errorf("%s is left: %v", gone, err)
				}
			}
		})
	}
}

// Update now with restart doesn't wait for idle, and Hurry ends the wait of an install that
// waits: either way Studio restarts into the release while it is busy.
func TestUpdateNowRestartsWithoutWaiting(t *testing.T) {
	r := newRelease(t, "v1.1.0")
	f := newInstall(t, r)
	f.in.Idle = func(context.Context) (bool, string, error) { return false, "a chat is running", nil }
	f.in.Start(Release{Tag: "v1.1.0", Assets: r.assets()})
	f.wait(t, PhaseWaiting)
	f.in.Hurry()
	select {
	case <-f.restarts:
	case <-time.After(10 * time.Second):
		t.Fatalf("no restart after Hurry: %+v", f.in.Progress())
	}

	f = newInstall(t, r)
	idle := 0
	f.in.Idle = func(context.Context) (bool, string, error) { idle++; return false, "a chat is running", nil }
	f.in.StartNow(Release{Tag: "v1.1.0", Assets: r.assets()}, true)
	select {
	case <-f.restarts:
	case <-time.After(10 * time.Second):
		t.Fatalf("no restart: %+v", f.in.Progress())
	}
	if idle != 0 {
		t.Errorf("asked whether Studio is idle %d times", idle)
	}
}

// A failed install waits a day before the automatic install tries again; Update now tries
// right away.
func TestUpdateNowRetriesAFailedInstall(t *testing.T) {
	r := newRelease(t, "v1.1.0")
	f := newInstall(t, r)
	f.in.SetProgress(&InstallProgress{Version: "v1.1.0", Phase: PhaseFailed, At: time.Now().UTC(), Error: "it broke"})
	f.in.Start(Release{Tag: "v1.1.0", Assets: r.assets()})
	if p := f.in.Progress(); p.Phase != PhaseFailed {
		t.Fatalf("the automatic install tried again: %+v", p)
	}
	f.in.StartNow(Release{Tag: "v1.1.0", Assets: r.assets()}, false)
	select {
	case <-f.restarts:
	case <-time.After(10 * time.Second):
		t.Fatalf("no restart: %+v", f.in.Progress())
	}
}

// Update now checks GitHub whatever the mode and installs a newer release; with none it says
// Studio is up to date, and without an installer that it can't install.
func TestInstallNowChecksAndInstalls(t *testing.T) {
	r := newRelease(t, "v1.1.0")
	f := newInstall(t, r)
	tag := "v1.0.0"
	gh := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		assets, _ := json.Marshal(r.assets())
		var list []map[string]any
		_ = json.Unmarshal(assets, &list)
		for _, a := range list {
			a["browser_download_url"] = a["url"]
		}
		body, _ := json.Marshal(map[string]any{"tag_name": tag, "html_url": "https://github.com/x", "assets": list})
		_, _ = w.Write(body)
	}))
	t.Cleanup(gh.Close)
	ctx := context.Background()
	c := &Checker{Settings: memSettings{settingKey: []byte(`{"mode":"off"}`)}, Client: gh.Client(), URL: gh.URL, Current: "v1.0.0"}
	if _, err := c.InstallNow(ctx, false); !errors.Is(err, ErrCannotInstall) {
		t.Fatalf("without an installer: %v", err)
	}
	c.Installer = f.in
	if _, err := c.InstallNow(ctx, false); !errors.Is(err, ErrUpToDate) {
		t.Fatalf("up to date: %v", err)
	}
	tag = "v1.1.0"
	st, err := c.InstallNow(ctx, false)
	if err != nil || st.Latest != "v1.1.0" || st.Install == nil || st.Mode != ModeOff {
		t.Fatalf("%+v %v", st, err)
	}
	select {
	case <-f.restarts:
	case <-time.After(10 * time.Second):
		t.Fatalf("no restart: %+v", f.in.Progress())
	}
}
