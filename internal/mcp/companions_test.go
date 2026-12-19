package mcp

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/lukaskoebe/sandbox-studio/internal/agentchan"
	"github.com/lukaskoebe/sandbox-studio/internal/agentproto"
	"github.com/lukaskoebe/sandbox-studio/internal/store"
)

// fakeCompanions is the companions part of fakeGuest: it "runs" what the host sets, as
// running, and tells a watch of each change.
type fakeCompanions struct {
	sets     []agentproto.MCPCompanions
	running  []agentproto.StartCompanion
	restarts []string
	watchers []chan agentproto.MCPCompanionStates
	output   string
}

func (g *fakeGuest) companionStatesLocked() agentproto.MCPCompanionStates {
	out := agentproto.MCPCompanionStates{Companions: []agentproto.MCPCompanionState{}, Clock: time.Now().Unix()}
	for _, c := range g.comp.running {
		out.Companions = append(out.Companions, agentproto.MCPCompanionState{Name: c.Name, State: agentproto.CompanionRunning, Started: time.Now().Unix(),
			Restarts: strings.Count(strings.Join(g.comp.restarts, " "), c.Name)})
	}
	return out
}

func (g *fakeGuest) tellWatchersLocked() {
	st := g.companionStatesLocked()
	for _, w := range g.comp.watchers {
		select {
		case w <- st:
		default:
		}
	}
}

func (g *fakeGuest) SetCompanions(_ context.Context, _ string, req agentproto.MCPCompanions) (agentproto.MCPCompanionStates, error) {
	if err := req.Check(); err != nil {
		return agentproto.MCPCompanionStates{}, err
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	g.comp.sets = append(g.comp.sets, req)
	g.comp.running = slices.Clone(req.Companions)
	g.tellWatchersLocked()
	return g.companionStatesLocked(), nil
}

func (g *fakeGuest) WatchCompanions(ctx context.Context, _, _ string, each func(agentproto.MCPCompanionStates)) error {
	ch := make(chan agentproto.MCPCompanionStates, 16)
	g.mu.Lock()
	g.comp.watchers = append(g.comp.watchers, ch)
	st := g.companionStatesLocked()
	g.mu.Unlock()
	each(st)
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case st := <-ch:
			each(st)
		}
	}
}

func (g *fakeGuest) RestartCompanion(_ context.Context, _ string, ref agentproto.MCPCompanionRef) error {
	g.mu.Lock()
	defer g.mu.Unlock()
	if !slices.ContainsFunc(g.comp.running, func(c agentproto.StartCompanion) bool { return c.Name == ref.Name }) {
		return fmt.Errorf("companion %s doesn't run in this VM", ref.Name)
	}
	g.comp.restarts = append(g.comp.restarts, ref.Name)
	g.tellWatchersLocked()
	return nil
}

func (g *fakeGuest) CompanionLog(context.Context, string, agentproto.MCPCompanionRef) (string, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.comp.output, nil
}

func (g *fakeGuest) OpenCompanionTerminal(context.Context, string, agentproto.MCPCompanionRef, uint16, uint16) (*agentchan.PTY, error) {
	return nil, errors.New("no terminals here")
}

func (g *fakeGuest) companionSets() []agentproto.MCPCompanions {
	g.mu.Lock()
	defer g.mu.Unlock()
	return slices.Clone(g.comp.sets)
}

func TestResolveCompanionURL(t *testing.T) {
	old := companionArch
	companionArch = "arm64"
	defer func() { companionArch = old }()
	ok := map[string]string{
		"https://github.com/acme/tool/releases/download/v1/tool-{os}-{arch}": "https://github.com/acme/tool/releases/download/v1/tool-linux-arm64",
		"https://example.com/tool.tar.gz":                                    "https://example.com/tool.tar.gz",
		"https://example.com/{arch}/tool?platform={os}":                      "https://example.com/arm64/tool?platform=linux",
		"https://example.com:443/releases/tool-{arch}.sha256":                "https://example.com:443/releases/tool-arm64.sha256",
		"": "",
	}
	for in, want := range ok {
		if got, err := resolveCompanionURL(in); err != nil || got != want {
			t.Errorf("%s: %q, %v", in, got, err)
		}
	}
	for _, in := range []string{
		"https://{arch}.example.com/tool", // a template in the host
		"https://example.com/tool-{version}",
		"https://example.com/tool-{arch",
		"http://example.com/tool",
		"https://user:pw@example.com/tool",
		"https://example.com:8443/tool",
	} {
		if got, err := resolveCompanionURL(in); err == nil {
			t.Errorf("%s gave %q", in, got)
		}
	}
}

func TestCheckCompanions(t *testing.T) {
	f := newFixture(t, newFakeUpstream(t, "new"))
	env := f.sb.EnvironmentID
	sec, err := f.st.CreateSecret(f.ctx, store.Secret{ID: store.NewID(), EnvironmentID: env, Name: "DB_KEY", Sealed: []byte("x"), Placeholder: "p-db"})
	if err != nil {
		t.Fatal(err)
	}
	mine, err := f.st.CreateSecret(f.ctx, store.Secret{ID: store.NewID(), EnvironmentID: env, SandboxID: f.sb.ID, Name: "BOX_KEY", Sealed: []byte("x"), Placeholder: "p-box"})
	if err != nil {
		t.Fatal(err)
	}
	sha := strings.Repeat("ab", 32)
	got, err := f.svc.checkCompanions(f.ctx, store.MCPServer{EnvironmentID: env}, []store.MCPCompanion{
		{Name: "bridge", URL: " https://example.com/bridge-linux-{arch} ", ChecksumURL: "https://example.com/bridge-linux-{arch}.sha256", ReadyPort: 8080,
			Secrets: map[string]string{"DB_KEY": sec.ID}, Mode: store.CompanionKeep},
		{Name: "db", URL: "https://example.com/db.tar.gz", Path: "db/bin/db", SHA256: strings.ToUpper(sha), Env: map[string]string{"DB_DIR": "data"}},
		{Name: "indexer", Program: "tracker-indexer", Args: []string{"--watch"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if got[0].URL != "https://example.com/bridge-linux-{arch}" || got[1].SHA256 != sha || got[1].Mode != store.CompanionWithServer || got[2].Env == nil || got[2].Secrets == nil {
		t.Fatalf("checked %+v", got)
	}
	bad := map[string]store.MCPCompanion{
		"a bad name":           {Name: "Bridge", Program: "x"},
		"no source":            {Name: "x"},
		"two sources":          {Name: "x", Program: "x", URL: "https://example.com/x"},
		"a hash on a program":  {Name: "x", Program: "x", SHA256: sha},
		"a hash and checksum":  {Name: "x", URL: "https://example.com/x", SHA256: sha, ChecksumURL: "https://example.com/x.sha256"},
		"a short hash":         {Name: "x", URL: "https://example.com/x", SHA256: "abc"},
		"an archive, no path":  {Name: "x", URL: "https://example.com/x.zip"},
		"a path, no archive":   {Name: "x", URL: "https://example.com/x", Path: "bin/x"},
		"a path out":           {Name: "x", URL: "https://example.com/x.tgz", Path: "../x"},
		"plain http":           {Name: "x", URL: "http://example.com/x"},
		"a template host":      {Name: "x", URL: "https://{os}.example.com/x"},
		"a bad mode":           {Name: "x", Program: "x", Mode: "always"},
		"a reserved variable":  {Name: "x", Program: "x", Env: map[string]string{"PATH": "/tmp"}},
		"a reserved prefix":    {Name: "x", Program: "x", Env: map[string]string{"LD_PRELOAD": "/tmp/x.so"}},
		"a value and a secret": {Name: "x", Program: "x", Env: map[string]string{"DB_KEY": "v"}, Secrets: map[string]string{"DB_KEY": sec.ID}},
		"no such secret":       {Name: "x", Program: "x", Secrets: map[string]string{"K": "nope"}},
		"a computer's secret":  {Name: "x", Program: "x", Secrets: map[string]string{"K": mine.ID}},
		"a bad port":           {Name: "x", Program: "x", ReadyPort: 70000},
		"a long timeout":       {Name: "x", Program: "x", ReadyPort: 80, ReadyTimeout: 601},
		"a timeout, no port":   {Name: "x", Program: "x", ReadyTimeout: 5},
	}
	for name, c := range bad {
		if _, err := f.svc.checkCompanions(f.ctx, store.MCPServer{EnvironmentID: env}, []store.MCPCompanion{c}); !errors.Is(err, ErrInvalid) {
			t.Errorf("%s: %v", name, err)
		}
	}
	if _, err := f.svc.checkCompanions(f.ctx, store.MCPServer{EnvironmentID: env}, []store.MCPCompanion{{Name: "x", Program: "a"}, {Name: "x", Program: "b"}}); !errors.Is(err, ErrInvalid) {
		t.Errorf("two of a name: %v", err)
	}
	five := make([]store.MCPCompanion, 5)
	for i := range five {
		five[i] = store.MCPCompanion{Name: fmt.Sprintf("c%d", i), Program: "x"}
	}
	if _, err := f.svc.checkCompanions(f.ctx, store.MCPServer{EnvironmentID: env}, five); !errors.Is(err, ErrInvalid) {
		t.Errorf("five companions: %v", err)
	}
}

// redirectTransport answers a download with a redirect to a storage host, as a release does.
type redirectTransport struct{}

func (redirectTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	resp := &http.Response{StatusCode: http.StatusOK, Header: http.Header{}, Body: io.NopCloser(strings.NewReader("")), Request: r}
	if r.URL.Host == "releases.example.com" {
		resp.StatusCode = http.StatusFound
		resp.Header.Set("Location", "https://objects.storage.example/blob/1?sig=x")
	}
	return resp, nil
}

// A package server with companions: the install downloads them from their hosts and the
// hosts they redirect to, then pins each download; the broker runs the installed ones before
// a process starts, with their secrets; a keep-mode companion keeps the VM up; a reinstall
// sends the pins; a changed source waits for a reinstall.
func TestPackageServerCompanions(t *testing.T) {
	f := newFixture(t, newFakeUpstream(t, "new"))
	f.svc.HTTPClient = &http.Client{Transport: redirectTransport{}}
	brokers, guest := f.brokered()
	old := companionArch
	companionArch = "amd64"
	defer func() { companionArch = old }()
	sec, err := f.st.CreateSecret(f.ctx, store.Secret{ID: store.NewID(), EnvironmentID: f.sb.EnvironmentID, Name: "DB_KEY", Sealed: []byte("x"), Placeholder: "p-db"})
	if err != nil {
		t.Fatal(err)
	}
	f.vault.set(sec.ID, "db-key-value-42")
	sha := strings.Repeat("c", 64)
	guest.set(func(g *fakeGuest) {
		g.block = make(chan struct{})
		g.made = map[string]agentproto.MCPCompanionInstalled{
			"bridge":  {Name: "bridge", Program: "/opt/mcp/tracker/companions/bridge/bridge-linux-amd64", SHA256: sha},
			"indexer": {Name: "indexer", Program: "/opt/mcp/tracker/node_modules/.bin/tracker-indexer"},
		}
	})
	p, err := ParseCustom([]byte(trackerEntry))
	if err != nil {
		t.Fatal(err)
	}
	bridge := store.MCPCompanion{Name: "bridge", URL: "https://releases.example.com/bridge-linux-{arch}", ChecksumURL: "https://releases.example.com/bridge-linux-{arch}.sha256",
		Args: []string{"-port", "8080"}, Secrets: map[string]string{"DB_KEY": sec.ID}, ReadyPort: 8080, ReadyTimeout: 5, Mode: store.CompanionKeep}
	indexer := store.MCPCompanion{Name: "indexer", Program: "tracker-indexer"}
	m, err := f.svc.Create(f.ctx, f.vault, Setup{EnvironmentID: f.sb.EnvironmentID, Parsed: p, AssignAll: true, Companions: []store.MCPCompanion{bridge, indexer}})
	if err != nil {
		t.Fatal(err)
	}
	waitFor(t, func() bool {
		guest.mu.Lock()
		defer guest.mu.Unlock()
		return len(guest.installs) == 1
	})
	sb, _ := f.st.BrokerSandbox(f.ctx, f.sb.EnvironmentID, m.ID)
	if _, hosts := f.svc.BrokerInfo(f.ctx, sb); !slices.Equal(hosts, []string{"registry.npmjs.org", "releases.example.com", "objects.storage.example"}) {
		t.Fatalf("during the install: %v", hosts)
	}
	req := guest.installs[0]
	if len(req.Companions) != 2 || req.Companions[0].URL != "https://releases.example.com/bridge-linux-amd64" ||
		req.Companions[0].ChecksumURL != "https://releases.example.com/bridge-linux-amd64.sha256" || req.Companions[0].Pinned || req.Companions[1].Program != "tracker-indexer" {
		t.Fatalf("install request %+v", req.Companions)
	}
	guest.set(func(g *fakeGuest) { close(g.block); g.block = nil })
	m = f.waitInstall(m.ID)
	if m.Status != "ready" || len(m.Install.Companions) != 2 || m.Install.Companions[0].SHA256 != sha || m.Install.Companions[0].Source != bridge.Source() {
		t.Fatalf("installed %+v %+v", m, m.Install)
	}
	// The listing process started after the companions, which the VM runs with their secrets;
	// the bridge keeps the VM up.
	sets := guest.companionSets()
	if len(sets) == 0 {
		t.Fatal("the companions never ran")
	}
	last := sets[len(sets)-1].Companions
	if len(last) != 2 || !slices.Equal(last[0].Command, []string{m.Install.Companions[0].Installed, "-port", "8080"}) || last[0].Env["DB_KEY"] != "db-key-value-42" ||
		last[0].ReadyPort != 8080 || last[1].Command[0] != "/opt/mcp/tracker/node_modules/.bin/tracker-indexer" {
		t.Fatalf("companions run %+v", last)
	}
	if !brokers.runs(m.ID) {
		t.Fatal("the install stopped the VM a companion keeps running")
	}
	waitFor(t, func() bool {
		st := f.svc.CompanionStatuses(m)
		return len(st) == 2 && st[0].State == "running" && st[0].SHA256 == sha && st[0].Started != nil
	})
	f.svc.mu.Lock()
	f.svc.brokers.used[m.ID] = brokerUse{envID: m.EnvironmentID, at: time.Now().Add(-time.Hour)}
	f.svc.mu.Unlock()
	f.svc.stopIdleBrokers(f.ctx)
	if !brokers.runs(m.ID) {
		t.Fatal("an idle VM with a companion in keep mode stopped")
	}
	if st := f.svc.BrokerStateOf(f.ctx, m); st.State != BrokerRunning || st.HeldBy != HeldByKeep || st.StopsAt != nil {
		t.Fatalf("held up by the companion %+v", st)
	}
	if err := f.svc.StopBrokerNow(f.ctx, m); !errors.Is(err, ErrInvalid) || !brokers.runs(m.ID) {
		t.Fatalf("Stop now with a companion in keep mode: %v", err)
	}

	// Restart and the log, its secrets masked.
	guest.set(func(g *fakeGuest) { g.comp.output = "paired, key db-key-value-42\n" })
	if err := f.svc.RestartCompanion(f.ctx, m, "bridge"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, func() bool { return f.svc.CompanionStatuses(m)[0].Restarts == 1 })
	if out, err := f.svc.CompanionLog(f.ctx, m, "bridge"); err != nil || strings.Contains(out, "db-key-value-42") || !strings.Contains(out, "paired") {
		t.Fatalf("log %q, %v", out, err)
	}
	if err := f.svc.RestartCompanion(f.ctx, m, "nope"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("restarting no companion: %v", err)
	}

	// A change of arguments applies at once; a changed source waits for a reinstall, which
	// sends the pins of the sources that stayed.
	bridge.Args = []string{"-port", "8080", "-verbose"}
	changed := []store.MCPCompanion{bridge, {Name: "indexer", Program: "tracker-indexer2"}}
	m, err = f.svc.Update(f.ctx, f.vault, m, Change{Companions: &changed})
	if err != nil {
		t.Fatal(err)
	}
	waitFor(t, func() bool {
		sets := guest.companionSets()
		last := sets[len(sets)-1].Companions
		return len(last) == 1 && slices.Contains(last[0].Command, "-verbose")
	})
	if st := f.svc.CompanionStatuses(m); st[1].State != "not-installed" {
		t.Fatalf("a changed source: %+v", st[1])
	}
	if err := f.svc.RestartCompanion(f.ctx, m, "indexer"); !errors.Is(err, ErrInvalid) {
		t.Fatalf("restarting one not installed: %v", err)
	}
	guest.set(func(g *fakeGuest) {
		g.made["indexer"] = agentproto.MCPCompanionInstalled{Name: "indexer", Program: "/opt/mcp/tracker/node_modules/.bin/tracker-indexer2"}
	})
	if err := f.svc.Reinstall(f.ctx, m); err != nil {
		t.Fatal(err)
	}
	m = f.waitInstall(m.ID)
	guest.mu.Lock()
	req = guest.installs[len(guest.installs)-1]
	guest.mu.Unlock()
	if !req.Companions[0].Pinned || req.Companions[0].SHA256 != sha || req.Companions[0].ChecksumURL != "" {
		t.Fatalf("the reinstall didn't send the pin: %+v", req.Companions[0])
	}
	if st := f.svc.CompanionStatuses(m); m.Status != "ready" || st[1].State == "not-installed" {
		t.Fatalf("after the reinstall %s %+v", m.Status, st)
	}

	// Off stops the companions; the VM then stops when idle.
	m, err = f.svc.Update(f.ctx, f.vault, m, Change{Off: new(true)})
	if err != nil {
		t.Fatal(err)
	}
	waitFor(t, func() bool {
		sets := guest.companionSets()
		return len(sets[len(sets)-1].Companions) == 0
	})
	if keepsRunning(m) {
		t.Fatal("an off server keeps its VM running")
	}

	// Deleting the server stops the watch.
	if err := f.svc.Delete(f.ctx, f.vault, m); err != nil {
		t.Fatal(err)
	}
	f.svc.mu.Lock()
	_, watched := f.svc.brokers.companions[m.ID]
	f.svc.mu.Unlock()
	if watched {
		t.Fatal("a deleted server's companions are still watched")
	}
}

// A companion in keep mode starts with Studio: the job starts its broker VM.
func TestKeepCompanions(t *testing.T) {
	f := newFixture(t, newFakeUpstream(t, "new"))
	brokers, guest := f.brokered()
	guest.set(func(g *fakeGuest) {
		g.made = map[string]agentproto.MCPCompanionInstalled{"daemon": {Name: "daemon", Program: "/opt/mcp/tracker/node_modules/.bin/tracker-daemon"}}
	})
	p, err := ParseCustom([]byte(trackerEntry))
	if err != nil {
		t.Fatal(err)
	}
	m, err := f.svc.Create(f.ctx, f.vault, Setup{EnvironmentID: f.sb.EnvironmentID, Parsed: p, AssignAll: true,
		Companions: []store.MCPCompanion{{Name: "daemon", Program: "tracker-daemon", Mode: store.CompanionKeep}}})
	if err != nil {
		t.Fatal(err)
	}
	m = f.waitInstall(m.ID)
	if !keepsRunning(m) || !brokers.runs(m.ID) {
		t.Fatalf("installed %+v, VM runs %v", m, brokers.runs(m.ID))
	}
	// Studio stops; the VM with it.
	f.svc.dropCompanions(m.ID)
	if err := brokers.StopBroker(f.ctx, m.EnvironmentID, m.ID); err != nil {
		t.Fatal(err)
	}
	if err := f.svc.keepCompanions(f.ctx); err != nil {
		t.Fatal(err)
	}
	if !brokers.runs(m.ID) {
		t.Fatal("the job didn't start the VM")
	}
	waitFor(t, func() bool { return f.svc.CompanionStatuses(m)[0].State == "running" })
}

func TestCompanionValues(t *testing.T) {
	f := newFixture(t, newFakeUpstream(t, "new"))
	_, guest := f.brokered()
	guest.set(func(g *fakeGuest) {
		g.made = map[string]agentproto.MCPCompanionInstalled{"bridge": {Name: "bridge", Program: "/opt/mcp/tracker/node_modules/.bin/tracker-bridge"}}
	})
	p, err := ParseCustom([]byte(trackerEntry))
	if err != nil {
		t.Fatal(err)
	}
	for name, c := range map[string]store.MCPCompanion{
		"an empty value":        {Name: "bridge", Program: "x", Values: map[string]string{"DB_KEY": ""}},
		"a value and a literal": {Name: "bridge", Program: "x", Env: map[string]string{"DB_KEY": "v"}, Values: map[string]string{"DB_KEY": "w"}},
		"a reserved name":       {Name: "bridge", Program: "x", Values: map[string]string{"PATH": "w"}},
	} {
		if _, err := f.svc.Create(f.ctx, f.vault, Setup{EnvironmentID: f.sb.EnvironmentID, Parsed: p, AssignAll: true, Companions: []store.MCPCompanion{c}}); !errors.Is(err, ErrInvalid) {
			t.Errorf("%s: %v", name, err)
		}
	}
	before, err := f.st.Secrets(f.ctx, f.sb.EnvironmentID)
	if err != nil {
		t.Fatal(err)
	}

	// A value goes into a secret Studio keeps, which the server's companion takes.
	bridge := store.MCPCompanion{Name: "bridge", Program: "tracker-bridge", Values: map[string]string{"DB_KEY": "first-key"}}
	m, err := f.svc.Create(f.ctx, f.vault, Setup{EnvironmentID: f.sb.EnvironmentID, Parsed: p, AssignAll: true, Companions: []store.MCPCompanion{bridge}})
	if err != nil {
		t.Fatal(err)
	}
	m = f.waitInstall(m.ID)
	c := m.Companions[0]
	id := c.Secrets["DB_KEY"]
	if id == "" || c.Values != nil || !slices.Equal(c.Kept, []string{"DB_KEY"}) {
		t.Fatalf("companion %+v", c)
	}
	sec, err := f.st.SecretByID(f.ctx, f.sb.EnvironmentID, id)
	if err != nil || !sec.StudioOnly || sec.Note != companionSecretNote(m.Slug, "bridge", "DB_KEY") {
		t.Fatalf("its secret %+v, %v", sec, err)
	}
	value := func(m store.MCPServer) string {
		t.Helper()
		starts, _, err := f.svc.companionStarts(f.ctx, m)
		if err != nil || len(starts) != 1 {
			t.Fatalf("starts %+v, %v", starts, err)
		}
		return starts[0].Env["DB_KEY"]
	}
	if v := value(m); v != "first-key" {
		t.Fatalf("the companion takes %q", v)
	}

	// A new value with the kept secret replaces its value; the API's echo of kept is ignored.
	c.Values = map[string]string{"DB_KEY": "second-key"}
	m, err = f.svc.Update(f.ctx, f.vault, m, Change{Companions: &[]store.MCPCompanion{c}})
	if err != nil {
		t.Fatal(err)
	}
	if m.Companions[0].Secrets["DB_KEY"] != id || value(m) != "second-key" {
		t.Fatalf("after a new value: %+v, %q", m.Companions[0], value(m))
	}

	// Another variable takes its place: the old secret goes, as the new one does with the server.
	c = m.Companions[0]
	c.Secrets, c.Values = map[string]string{}, map[string]string{"STORE_KEY": "third-key"}
	m, err = f.svc.Update(f.ctx, f.vault, m, Change{Companions: &[]store.MCPCompanion{c}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.st.SecretByID(f.ctx, f.sb.EnvironmentID, id); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("the unused secret stayed: %v", err)
	}
	other := m.Companions[0].Secrets["STORE_KEY"]
	if other == "" || other == id {
		t.Fatalf("after another variable: %+v", m.Companions[0])
	}
	if err := f.svc.Delete(f.ctx, f.vault, m); err != nil {
		t.Fatal(err)
	}
	if after, err := f.st.Secrets(f.ctx, f.sb.EnvironmentID); err != nil || len(after) != len(before) {
		t.Fatalf("secrets after the delete: %d, before %d, %v", len(after), len(before), err)
	}
}
