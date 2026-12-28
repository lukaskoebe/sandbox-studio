package api

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"encoding/json"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	goruntime "runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/lukaskoebe/sandbox-studio/internal/agentproto"
	"github.com/lukaskoebe/sandbox-studio/internal/autostart"
	"github.com/lukaskoebe/sandbox-studio/internal/diagnostics"
	"github.com/lukaskoebe/sandbox-studio/internal/doctor"
	"github.com/lukaskoebe/sandbox-studio/internal/reports"
	"github.com/lukaskoebe/sandbox-studio/internal/sandboxes"
	"github.com/lukaskoebe/sandbox-studio/internal/sshconfig"
	"github.com/lukaskoebe/sandbox-studio/internal/store"
	"github.com/lukaskoebe/sandbox-studio/internal/updates"
)

func TestSystemSettings(t *testing.T) {
	h, s := newTestServer(t)
	home := t.TempDir()
	gh := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"tag_name":"v9.0.0","html_url":"https://github.com/lukaskoebe/sandbox-studio/releases/tag/v9.0.0"}`))
	}))
	defer gh.Close()
	s.System = System{
		Doctor: func(context.Context) doctor.Report {
			return doctor.Report{Status: doctor.Warn, Checks: []doctor.Check{{ID: "kvm", Status: doctor.Warn}}}
		},
		Autostart: &autostart.Service{GOOS: "linux", Home: home, ConfigHome: filepath.Join(home, ".config"), Exe: "/usr/bin/studio"},
		Updates:   &updates.Checker{Settings: s.Store, Client: gh.Client(), URL: gh.URL, Current: "v1.0.0"},
	}

	rec := do(h, "GET", "http://localhost:7878/api/system/doctor", "")
	var report doctor.Report
	if rec.Code != 200 || json.Unmarshal(rec.Body.Bytes(), &report) != nil || report.Status != doctor.Warn {
		t.Fatalf("doctor: %d %s", rec.Code, rec.Body)
	}

	var st autostart.Status
	rec = do(h, "PUT", "http://localhost:7878/api/system/autostart", `{"enabled":true}`)
	if rec.Code != 200 || json.Unmarshal(rec.Body.Bytes(), &st) != nil || !st.Enabled {
		t.Fatalf("enable autostart: %d %s", rec.Code, rec.Body)
	}
	rec = do(h, "PUT", "http://localhost:7878/api/system/autostart", `{"enabled":false}`)
	if json.Unmarshal(rec.Body.Bytes(), &st) != nil || st.Enabled {
		t.Fatalf("disable autostart: %d %s", rec.Code, rec.Body)
	}

	var up updates.State
	rec = do(h, "GET", "http://localhost:7878/api/system/updates", "")
	if json.Unmarshal(rec.Body.Bytes(), &up) != nil || up.Mode != updates.ModeTell || up.Available || up.CanInstall {
		t.Fatalf("updates default: %d %s", rec.Code, rec.Body)
	}
	rec = do(h, "PUT", "http://localhost:7878/api/system/updates", `{"mode":"tell"}`)
	if json.Unmarshal(rec.Body.Bytes(), &up) != nil || !up.Available || up.Latest != "v9.0.0" {
		t.Fatalf("enable updates: %d %s", rec.Code, rec.Body)
	}
	// This Studio has no installer.
	if rec = do(h, "PUT", "http://localhost:7878/api/system/updates", `{"mode":"install"}`); rec.Code != http.StatusConflict {
		t.Fatalf("install mode without an installer: %d %s", rec.Code, rec.Body)
	}
}

// Shut down and Restart in the Studio menu call the System's funcs, where it has them.
func TestShutdownAndRestart(t *testing.T) {
	h, s := newTestServer(t)
	for path, set := range map[string]func(func()){
		"shutdown": func(f func()) { s.System.Shutdown = f },
		"restart":  func(f func()) { s.System.Restart = f },
	} {
		url := "http://localhost:7878/api/system/" + path
		if rec := do(h, "POST", url, ""); rec.Code != http.StatusServiceUnavailable {
			t.Fatalf("%s without its func: %d %s", path, rec.Code, rec.Body)
		}
		called := make(chan struct{})
		set(func() { close(called) })
		if rec := do(h, "POST", url, ""); rec.Code != http.StatusAccepted {
			t.Fatalf("%s: %d %s", path, rec.Code, rec.Body)
		}
		select {
		case <-called:
		case <-time.After(5 * time.Second):
			t.Fatalf("%s's func was not called", path)
		}
	}
}

// SSH access adds Studio's config to the user's, and names a host per sandbox.
func TestSSHAccess(t *testing.T) {
	h, s := newTestServer(t)
	dir := t.TempDir()
	userConfig := filepath.Join(dir, "home", ".ssh", "config")
	s.System = System{
		SSH: &sshconfig.Service{Dir: filepath.Join(dir, "data", "ssh"), UserConfig: userConfig, Exe: "/usr/bin/studio", Addr: "127.0.0.1:7878"},
		SSHSandboxes: func(context.Context) ([]store.Sandbox, error) {
			return []store.Sandbox{{ID: "a1", Name: "api"}}, nil
		},
	}
	var st SSHAccess
	rec := do(h, "GET", "http://localhost:7878/api/system/ssh", "")
	if rec.Code != 200 || json.Unmarshal(rec.Body.Bytes(), &st) != nil || st.Enabled || st.UserConfig != userConfig ||
		len(st.Hosts) != 1 || st.Hosts[0] != (SSHHost{Alias: "api.studio", SandboxID: "a1"}) {
		t.Fatalf("ssh status: %d %s", rec.Code, rec.Body)
	}
	rec = do(h, "PUT", "http://localhost:7878/api/system/ssh", `{"enabled":true}`)
	if rec.Code != 200 || json.Unmarshal(rec.Body.Bytes(), &st) != nil || !st.Enabled {
		t.Fatalf("enable ssh: %d %s", rec.Code, rec.Body)
	}
	if b, err := os.ReadFile(userConfig); err != nil || !strings.Contains(string(b), `Include "`+st.Config+`"`) {
		t.Fatalf("user config = %q, %v", b, err)
	}
	rec = do(h, "PUT", "http://localhost:7878/api/system/ssh", `{"enabled":false}`)
	if rec.Code != 200 || json.Unmarshal(rec.Body.Bytes(), &st) != nil || st.Enabled {
		t.Fatalf("disable ssh: %d %s", rec.Code, rec.Body)
	}

	// A config Studio can't change says which line to add.
	if err := os.Chmod(filepath.Dir(userConfig), 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(filepath.Dir(userConfig), 0o700) })
	if os.Geteuid() != 0 && goruntime.GOOS != "windows" {
		rec = do(h, "PUT", "http://localhost:7878/api/system/ssh", `{"enabled":true}`)
		if rec.Code != http.StatusUnprocessableEntity || !strings.Contains(rec.Body.String(), "Include") {
			t.Fatalf("enable on a read-only config: %d %s", rec.Code, rec.Body)
		}
	}
}

// Previews are off until someone turns them on. Studio asks for the one-time notice only while
// nobody has chosen and there are sandboxes to preview; any choice ends it.
func TestPreviewSettingIsOffWithANoticeOnce(t *testing.T) {
	h, s := newTestServer(t)
	get := func() PreviewSetting {
		t.Helper()
		var st PreviewSetting
		rec := do(h, "GET", "http://localhost:7878/api/system/previews", "")
		if rec.Code != 200 || json.Unmarshal(rec.Body.Bytes(), &st) != nil {
			t.Fatalf("get: %d %s", rec.Code, rec.Body)
		}
		return st
	}
	if st := get(); st.Enabled || st.Notice {
		t.Fatalf("no sandboxes: %+v", st)
	}
	ctx := context.Background()
	env, err := s.Store.CreateEnvironment(ctx, "work")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Store.CreateSandbox(ctx, store.Sandbox{EnvironmentID: env.ID, Name: "api"}); err != nil {
		t.Fatal(err)
	}
	if st := get(); st.Enabled || !st.Notice {
		t.Fatalf("a sandbox, no choice: %+v", st)
	}
	if rec := do(h, "PUT", "http://localhost:7878/api/system/previews", `{"enabled":true}`); rec.Code != 200 {
		t.Fatalf("enable: %d %s", rec.Code, rec.Body)
	}
	if st := get(); !st.Enabled || st.Notice {
		t.Fatalf("enabled: %+v", st)
	}
	do(h, "PUT", "http://localhost:7878/api/system/previews", `{"enabled":false}`)
	if st := get(); st.Enabled || st.Notice {
		t.Fatalf("disabled: %+v", st)
	}
}

// Chats fold the agent's steps until someone asks to see every one, and the choice is kept.
func TestChatStepsSettingIsFoldedUntilChanged(t *testing.T) {
	h, _ := newTestServer(t)
	get := func() ChatStepsSetting {
		t.Helper()
		var st ChatStepsSetting
		rec := do(h, "GET", "http://localhost:7878/api/system/chat-steps", "")
		if rec.Code != 200 || json.Unmarshal(rec.Body.Bytes(), &st) != nil {
			t.Fatalf("get: %d %s", rec.Code, rec.Body)
		}
		return st
	}
	if get().Every {
		t.Fatal("every step shown before anyone chose it")
	}
	if rec := do(h, "PUT", "http://localhost:7878/api/system/chat-steps", `{"every":true}`); rec.Code != 200 {
		t.Fatalf("put: %d %s", rec.Code, rec.Body)
	}
	if !get().Every {
		t.Fatal("the choice wasn't kept")
	}
	do(h, "PUT", "http://localhost:7878/api/system/chat-steps", `{"every":false}`)
	if get().Every {
		t.Fatal("folding again wasn't kept")
	}
}

// Em dashes stay until someone has Studio replace them, and then the harness gets the hook.
func TestWritingSettingIsOffUntilChanged(t *testing.T) {
	h, s := newTestServer(t)
	s.Sandboxes = &sandboxes.Manager{Store: s.Store, Log: s.Log}
	const url = "http://localhost:7878/api/system/writing"
	get := func() bool {
		t.Helper()
		var ws sandboxes.WritingSetting
		rec := do(h, "GET", url, "")
		if rec.Code != 200 || json.Unmarshal(rec.Body.Bytes(), &ws) != nil {
			t.Fatalf("get: %d %s", rec.Code, rec.Body)
		}
		return ws.PlainDashes
	}
	call := json.RawMessage(`{"title":"a — b","branch":"x — y"}`)
	if in := s.Sandboxes.PlainDashesIn(t.Context(), agentproto.MethodGitPullRequestCreate, call); get() || string(in) != string(call) {
		t.Fatalf("on before anyone chose it: %s", in)
	}
	if rec := do(h, "PUT", url, `{"plainDashes":true}`); rec.Code != 200 {
		t.Fatalf("put: %d %s", rec.Code, rec.Body)
	}
	if !get() {
		t.Fatal("the choice wasn't kept")
	}
	if in := s.Sandboxes.PlainDashesIn(t.Context(), agentproto.MethodGitPullRequestCreate, call); string(in) != `{"branch":"x — y","title":"a - b"}` {
		t.Fatalf("a pull request's texts: %s", in)
	}
	// A search looks for what is there.
	call = json.RawMessage(`{"query":"a — b","text":"a — b"}`)
	if in := s.Sandboxes.PlainDashesIn(t.Context(), agentproto.MethodMemorySearch, call); string(in) != string(call) {
		t.Fatalf("a search was changed: %s", in)
	}
	do(h, "PUT", url, `{"plainDashes":false}`)
	if get() {
		t.Fatal("off again wasn't kept")
	}
}

func TestDiagnosticsReport(t *testing.T) {
	h, s := newTestServer(t)
	ctx := context.Background()
	env, err := s.Store.CreateEnvironment(ctx, "Acme Rocket")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Store.CreateTeammate(ctx, store.Teammate{EnvironmentID: env.ID, Name: "Maximiliane", Harness: "claude", GitEmail: "max@acme.example"}); err != nil {
		t.Fatal(err)
	}
	s.System = System{
		Doctor: func(context.Context) doctor.Report {
			return doctor.Report{Status: doctor.Warn, Checks: []doctor.Check{{ID: "kvm", Name: "Virtualization", Status: doctor.OK, Message: "ok"},
				{ID: "disk", Name: "Disk space", Status: doctor.Warn, Message: "low under /srv/lab-data"}}}
		},
		MSBVersion: "0.8.3", DataDir: "/srv/lab-data",
		Log: func(n int) []string {
			return []string{`level=INFO msg="teammate started" teammate=Maximiliane env="Acme Rocket" from=lab.corp.internal`}
		},
		HostNames: func() []reports.Name { return []reports.Name{{Text: "labhost", Label: "machine"}} },
	}
	rec := do(h, "POST", "http://localhost:7878/api/system/diagnostics/report", "")
	var r DiagnosticsReport
	if rec.Code != 200 || json.Unmarshal(rec.Body.Bytes(), &r) != nil {
		t.Fatalf("report: %d %s", rec.Code, rec.Body)
	}
	for _, leak := range []string{"Maximiliane", "Acme Rocket", "lab.corp.internal", "/srv/lab-data"} {
		if strings.Contains(r.Text, leak) {
			t.Errorf("%q survives:\n%s", leak, r.Text)
		}
	}
	for _, want := range []string{"msb     0.8.3", "Host checks: 1 check passed · 1 warning: Disk space", "teammates 1", "teammate=<teammate-1>"} {
		if !strings.Contains(r.Text, want) {
			t.Errorf("no %q in\n%s", want, r.Text)
		}
	}
	if r.Replaced == 0 {
		t.Error("nothing replaced")
	}
}

func TestDiagnosticsArchive(t *testing.T) {
	h, s := newTestServer(t)
	ctx := context.Background()
	env, err := s.Store.CreateEnvironment(ctx, "Acme Rocket")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Vault.Create(ctx, store.Secret{EnvironmentID: env.ID, Name: "DB_PASSWORD", Hosts: []string{"db.example.com"}}, "plain words pass 42"); err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	logPath := filepath.Join(dir, "studio.log")
	if err := os.WriteFile(logPath, []byte("level=WARN msg=\"login failed\" env=\"Acme Rocket\" password=\"plain words pass 42\" host=lab.corp.internal\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	s.System = System{
		Doctor:     func(context.Context) doctor.Report { return doctor.Report{Status: doctor.OK} },
		MSBVersion: "0.8.3", DataDir: dir,
		Log:       func(int) []string { return []string{`level=INFO msg=started host=lab.corp.internal`} },
		HostNames: func() []reports.Name { return nil },
		ArchiveFiles: func() []diagnostics.File {
			return []diagnostics.File{{Name: "logs/studio.log", Path: logPath}, {Name: "logs/studio.log.1", Path: logPath + ".1"}}
		},
	}
	rec := do(h, "POST", "http://localhost:7878/api/system/diagnostics/archive", "")
	if rec.Code != 200 || rec.Header().Get("Content-Type") != "application/gzip" {
		t.Fatalf("archive: %d %s %s", rec.Code, rec.Header(), rec.Body)
	}
	gz, err := gzip.NewReader(rec.Body)
	if err != nil {
		t.Fatal(err)
	}
	files := map[string]string{}
	tr := tar.NewReader(gz)
	for {
		hdr, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		b, _ := io.ReadAll(tr)
		files[hdr.Name] = string(b)
	}
	for _, name := range []string{"studio-diagnostics/README.txt", "studio-diagnostics/report.txt", "studio-diagnostics/logs/studio.log"} {
		if _, ok := files[name]; !ok {
			t.Errorf("no %s in %v", name, slices.Collect(maps.Keys(files)))
		}
	}
	if _, ok := files["studio-diagnostics/logs/studio.log.1"]; ok {
		t.Error("a log that doesn't exist is in the archive")
	}
	for name, body := range files {
		for _, leak := range []string{"plain words pass 42", "Acme Rocket", "lab.corp.internal", dir} {
			if strings.Contains(body, leak) {
				t.Errorf("%q survives in %s:\n%s", leak, name, body)
			}
		}
	}
	// One replacer for the whole archive: the host reads the same stand-in in the report and the log file.
	if !strings.Contains(files["studio-diagnostics/report.txt"], "host=<host-1>") || !strings.Contains(files["studio-diagnostics/logs/studio.log"], "host=<host-1>") ||
		!strings.Contains(files["studio-diagnostics/logs/studio.log"], `password="<secret-1>"`) {
		t.Errorf("stand-ins differ:\n%s\n%s", files["studio-diagnostics/report.txt"], files["studio-diagnostics/logs/studio.log"])
	}
	if !strings.Contains(files["studio-diagnostics/README.txt"], "What was left out") {
		t.Errorf("README:\n%s", files["studio-diagnostics/README.txt"])
	}
}
