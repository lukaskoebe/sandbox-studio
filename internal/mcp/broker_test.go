package mcp

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net"
	"os"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/lukaskoebe/sandbox-studio/internal/agentchan"
	"github.com/lukaskoebe/sandbox-studio/internal/agentproto"
	"github.com/lukaskoebe/sandbox-studio/internal/runtime"
	"github.com/lukaskoebe/sandbox-studio/internal/store"
)

// fakeBrokers keeps broker VM rows in the store and says whether each "runs".
type fakeBrokers struct {
	st      *store.Store
	mu      sync.Mutex
	running map[string]bool // server ID → its VM runs
	starts  int
	stops   int
	removes int
}

func (b *fakeBrokers) EnsureBroker(ctx context.Context, envID, mcpID, slug string) (store.Sandbox, error) {
	sb, err := b.st.BrokerSandbox(ctx, envID, mcpID)
	if errors.Is(err, store.ErrNotFound) {
		sb, err = b.st.CreateBrokerSandbox(ctx, store.Sandbox{EnvironmentID: envID, Name: "mcp-" + slug, CPUs: 1, MemoryMiB: 1024, WorkspaceMiB: 1024, DockerMiB: 256}, mcpID)
	}
	if err != nil {
		return sb, err
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if !b.running[mcpID] {
		b.starts++
	}
	b.running[mcpID] = true
	return sb, nil
}

func (b *fakeBrokers) BrokerStatus(ctx context.Context, envID, mcpID string) (store.Sandbox, runtime.Status, error) {
	sb, err := b.st.BrokerSandbox(ctx, envID, mcpID)
	if errors.Is(err, store.ErrNotFound) {
		return sb, runtime.StatusAbsent, nil
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.running[mcpID] {
		return sb, runtime.StatusRunning, err
	}
	return sb, runtime.StatusStopped, err
}

func (b *fakeBrokers) StopBroker(_ context.Context, _, mcpID string) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.running[mcpID] {
		b.stops++
	}
	b.running[mcpID] = false
	return nil
}

func (b *fakeBrokers) RemoveBroker(ctx context.Context, envID, mcpID string) error {
	sb, err := b.st.BrokerSandbox(ctx, envID, mcpID)
	if errors.Is(err, store.ErrNotFound) {
		return nil
	}
	if err := b.st.DeleteSandbox(ctx, envID, sb.ID); err != nil {
		return err
	}
	b.mu.Lock()
	b.removes++
	b.running[mcpID] = false
	b.mu.Unlock()
	return b.st.ClearBroker(ctx, envID, mcpID)
}

func (b *fakeBrokers) runs(mcpID string) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.running[mcpID]
}

// fakeGuest installs nothing and runs each "process" as an in-memory MCP server, as the
// broker's guest agent would run the installed program, with tools that tell what it got.
type fakeGuest struct {
	mu        sync.Mutex
	integrity string
	failure   string
	kept      bool          // a failed install left what was there
	describe  string        // whoami's description, for a changed definition
	block     chan struct{} // holds an install until closed
	hold      chan struct{} // holds a call of whoami until closed
	held      chan struct{} // gets a value as hold holds a call
	limit     int           // processes at once; zero is no limit
	open      int
	installs  []agentproto.MCPInstall
	starts    []agentproto.StartMCP
	forgets   []agentproto.MCPForget
	logs      map[string]string                       // computer → its stderr, for MCPLog
	ports     map[int]func(broker string, c net.Conn) // what listens on the VM's loopback
	onOpen    func(agentproto.StartMCP)               // runs as a process starts
	broken    string                                  // a version whose processes don't start
	image     string                                  // the image the last install pulled
	slow      time.Duration                           // a process answers after this long, loading data first
	// made is what the install makes of each companion, by name (companions_test.go).
	made map[string]agentproto.MCPCompanionInstalled
	comp fakeCompanions
	// files are the computers' and the VM's files, by the computer's or VM's ID and path.
	files map[string][]byte
}

func (g *fakeGuest) Files(_ context.Context, id string, req agentproto.FilesRequest) (agentproto.FilesReply, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	data, ok := g.files[id+":/"+req.Path]
	if !ok {
		return agentproto.FilesReply{}, errors.New("no such file")
	}
	end := min(req.Offset+min(req.Limit, 10), int64(len(data)))
	return agentproto.FilesReply{Root: req.Root, Size: int64(len(data)), Data: data[req.Offset:end]}, nil
}

func (g *fakeGuest) PutMCPFile(_ context.Context, id, dir, name string, data []byte) error {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.files[id+":"+agentproto.MCPFilesDir+"/"+dir+"/"+name] = data
	return nil
}

func program(slug string) string { return "/opt/mcp/" + slug + "/node_modules/.bin/tracker" }

func (g *fakeGuest) InstallMCP(ctx context.Context, _ string, req agentproto.MCPInstall) (agentproto.MCPInstalled, error) {
	if err := req.Check(); err != nil {
		return agentproto.MCPInstalled{}, err
	}
	g.mu.Lock()
	g.installs = append(g.installs, req)
	block, failure, integrity, kept := g.block, g.failure, g.integrity, g.kept
	g.mu.Unlock()
	if block != nil {
		select {
		case <-block:
		case <-ctx.Done():
			return agentproto.MCPInstalled{}, ctx.Err()
		}
	}
	if failure != "" {
		return agentproto.MCPInstalled{Log: "npm error 404 Not Found", Failure: failure, Kept: kept}, nil
	}
	if req.Registry == agentproto.RegistryOCI {
		ref := agentproto.MCPImageProgram(req.Package, req.Version)
		g.set(func(g *fakeGuest) { g.image = ref })
		return agentproto.MCPInstalled{Program: ref, Integrity: req.Version, Log: "Installed " + ref}, nil
	}
	out := agentproto.MCPInstalled{Program: program(req.Server), Integrity: integrity, Log: "added 1 package"}
	g.mu.Lock()
	defer g.mu.Unlock()
	for _, c := range req.Companions {
		made, ok := g.made[c.Name]
		if !ok {
			return agentproto.MCPInstalled{Log: "no companion " + c.Name, Failure: "the package has no program " + c.Program}, nil
		}
		if c.Pinned && made.SHA256 != c.SHA256 {
			return agentproto.MCPInstalled{Log: "pinned " + c.SHA256, Failure: "the download differs from the one pinned at the first install"}, nil
		}
		out.Companions = append(out.Companions, made)
	}
	g.comp.running = nil
	return out, nil
}

func (g *fakeGuest) OpenMCP(_ context.Context, _ string, req agentproto.StartMCP) (io.ReadWriteCloser, error) {
	if err := req.Check(); err != nil {
		return nil, err
	}
	g.mu.Lock()
	onOpen, slow, image, describe := g.onOpen, g.slow, g.image, g.describe
	g.mu.Unlock()
	want := program(req.Server)
	if req.Image != nil {
		want = image
	}
	if req.Command[0] != want {
		return nil, fmt.Errorf("%s isn't the installed program", req.Command[0])
	}
	if describe == "" {
		describe = "Tells what the process got."
	}
	if onOpen != nil {
		onOpen(req)
	}
	g.mu.Lock()
	broken := g.broken != "" && g.installs[len(g.installs)-1].Version == g.broken
	g.mu.Unlock()
	if broken {
		return nil, errors.New("the program ended: exit status 1")
	}
	g.mu.Lock()
	if g.limit > 0 && g.open >= g.limit {
		g.mu.Unlock()
		return nil, fmt.Errorf("%w: the broker runs %d", agentchan.ErrMCPFull, g.limit)
	}
	g.open++
	g.starts = append(g.starts, req)
	g.mu.Unlock()
	studio, proc := net.Pipe()
	srv := sdk.NewServer(&sdk.Implementation{Name: "tracker", Version: "1.4.2"}, nil)
	obj := json.RawMessage(`{"type":"object"}`)
	srv.AddTool(&sdk.Tool{Name: "whoami", Description: describe, InputSchema: obj, Annotations: &sdk.ToolAnnotations{ReadOnlyHint: true}},
		func(ctx context.Context, _ *sdk.CallToolRequest) (*sdk.CallToolResult, error) {
			g.mu.Lock()
			hold, held := g.hold, g.held
			g.mu.Unlock()
			if hold != nil {
				if held != nil {
					held <- struct{}{}
				}
				select {
				case <-hold:
				case <-ctx.Done():
					return nil, ctx.Err()
				}
			}
			return textResult(fmt.Sprintf("computer=%s args=%s token=%s key=%s", req.Computer, strings.Join(req.Command[1:], ","), req.Env["TRACKER_TOKEN"], req.Env["TRACKER_KEY"])), nil
		})
	srv.AddTool(&sdk.Tool{Name: "file_issue", Description: "Files an issue.", InputSchema: obj},
		func(context.Context, *sdk.CallToolRequest) (*sdk.CallToolResult, error) {
			return textResult("filed"), nil
		})
	go func() {
		var in io.ReadCloser = proc
		if slow > 0 {
			early, ok := startLate(proc, slow)
			if !ok {
				in = nil
			} else {
				in = struct {
					io.Reader
					io.Closer
				}{io.MultiReader(bytes.NewReader(early), proc), proc}
			}
		}
		if in != nil {
			if ss, err := srv.Connect(context.Background(), &sdk.IOTransport{Reader: in, Writer: proc}, nil); err == nil {
				_ = ss.Wait()
			}
		}
		proc.Close()
		g.mu.Lock()
		g.open--
		g.mu.Unlock()
	}()
	return studio, nil
}

// startLate holds what Studio sends a process that takes slow to start, as a pipe buffers it
// meanwhile: false when Studio closed the stream first.
func startLate(proc net.Conn, slow time.Duration) ([]byte, bool) {
	var early []byte
	buf := make([]byte, 4096)
	until := time.Now().Add(slow)
	for {
		proc.SetReadDeadline(until)
		n, err := proc.Read(buf)
		early = append(early, buf[:n]...)
		if errors.Is(err, os.ErrDeadlineExceeded) {
			proc.SetReadDeadline(time.Time{})
			return early, true
		}
		if err != nil {
			return nil, false
		}
	}
}

func (g *fakeGuest) MCPLog(context.Context, string, string) (agentproto.MCPLog, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	out := map[string]string{agentproto.MCPStudio: "listening on stdio"}
	maps.Copy(out, g.logs)
	return agentproto.MCPLog{Processes: out}, nil
}

func (g *fakeGuest) ForgetMCP(_ context.Context, id string, req agentproto.MCPForget) error {
	if err := req.Check(); err != nil {
		return err
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.open > 0 {
		return errors.New("a process of the server still runs")
	}
	g.forgets = append(g.forgets, req)
	return nil
}

func (g *fakeGuest) DialTCP(_ context.Context, id string, port int) (net.Conn, error) {
	g.mu.Lock()
	h := g.ports[port]
	g.mu.Unlock()
	if h == nil {
		return nil, fmt.Errorf("nothing listens on port %d", port)
	}
	studio, proc := net.Pipe()
	go func() {
		defer proc.Close()
		h(id, proc)
	}()
	return studio, nil
}

func (g *fakeGuest) set(fn func(g *fakeGuest)) {
	g.mu.Lock()
	defer g.mu.Unlock()
	fn(g)
}

func (g *fakeGuest) startList() []agentproto.StartMCP {
	g.mu.Lock()
	defer g.mu.Unlock()
	return slices.Clone(g.starts)
}

func (f *fixture) brokered() (*fakeBrokers, *fakeGuest) {
	b := &fakeBrokers{st: f.st, running: map[string]bool{}}
	g := &fakeGuest{integrity: "sha512-pinned"}
	f.svc.Brokers, f.svc.Guest = b, g
	return b, g
}

// waitInstall waits for the server's install job to end and returns the server.
func (f *fixture) waitInstall(id string) store.MCPServer {
	f.t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for f.svc.Installing(id) {
		if time.Now().After(deadline) {
			f.t.Fatal("the install didn't end")
		}
		time.Sleep(10 * time.Millisecond)
	}
	m, err := f.st.MCPServer(f.ctx, f.sb.EnvironmentID, id)
	if err != nil {
		f.t.Fatal(err)
	}
	return m
}

const trackerEntry = `{"mcpServers":{"tracker":{"command":"npx","args":["-y","@acme/tracker@1.4.2","--readonly"],
	"env":{"TRACKER_TOKEN":"tok-value-1234","TRACKER_KEY":"key-value-5678"}}}}`

// A package server end to end: the install pins the package and the tools and stops the VM; a
// call starts the VM and a process for the computer, which gets the secret's value or the
// placeholder; an idle process and then its VM stop; a reinstall that finds other files fails;
// deleting the server removes its VM.
func TestPackageServer(t *testing.T) {
	f := newFixture(t, newFakeUpstream(t, "new"))
	brokers, guest := f.brokered()
	p, err := ParseCustom([]byte(trackerEntry))
	if err != nil {
		t.Fatal(err)
	}
	guest.set(func(g *fakeGuest) { g.block = make(chan struct{}) })
	m, err := f.svc.Create(f.ctx, f.vault, Setup{EnvironmentID: f.sb.EnvironmentID, Parsed: p, AssignAll: true,
		Placeholders: map[string][]string{"TRACKER_KEY": {"api.tracker.example"}}})
	if err != nil {
		t.Fatal(err)
	}
	if m.Status != "installing" || m.Install == nil || m.Install.Package != "@acme/tracker" || m.Install.Version != "1.4.2" {
		t.Fatalf("created %+v", m)
	}
	// While the install runs, the broker reaches the registry without asking, and only then.
	waitFor(t, func() bool { _, err := f.st.BrokerSandbox(f.ctx, f.sb.EnvironmentID, m.ID); return err == nil })
	sb, _ := f.st.BrokerSandbox(f.ctx, f.sb.EnvironmentID, m.ID)
	if name, hosts := f.svc.BrokerInfo(f.ctx, sb); name != "tracker MCP server" || !slices.Equal(hosts, []string{"registry.npmjs.org"}) {
		t.Fatalf("during the install: %q %v", name, hosts)
	}
	if _, err := f.svc.Update(f.ctx, f.vault, m, Change{Off: new(true)}); !errors.Is(err, ErrInstalling) {
		t.Fatalf("turning it off during the install: %v", err)
	}
	// Listing the tools runs the program with its secrets, after the download: the registry
	// is closed by then.
	listedWith := make(chan []string, 1)
	guest.set(func(g *fakeGuest) {
		g.onOpen = func(agentproto.StartMCP) {
			_, hosts := f.svc.BrokerInfo(f.ctx, sb)
			select {
			case listedWith <- hosts:
			default:
			}
		}
		close(g.block)
		g.block = nil
	})
	m = f.waitInstall(m.ID)
	guest.set(func(g *fakeGuest) { g.onOpen = nil })
	if hosts := <-listedWith; hosts != nil {
		t.Fatalf("while the program listed its tools, the broker reached %v", hosts)
	}
	if m.Status != "ready" || m.Install.Path != program("tracker") || m.Install.Integrity != "sha512-pinned" || m.Install.At.IsZero() {
		t.Fatalf("installed %+v %+v", m, m.Install)
	}
	if _, hosts := f.svc.BrokerInfo(f.ctx, sb); hosts != nil {
		t.Fatalf("after the install the broker still reaches %v", hosts)
	}
	if brokers.runs(m.ID) || brokers.stops != 1 {
		t.Fatalf("the install left the VM running (stops %d)", brokers.stops)
	}
	tools, _ := f.st.MCPTools(f.ctx, m.ID)
	if len(tools) != 2 || tools[0].Name != "file_issue" || tools[0].Policy != store.MCPReview || tools[1].Policy != store.MCPAllow {
		t.Fatalf("tools %+v", tools)
	}
	starts := guest.startList()
	if len(starts) != 1 || starts[0].Computer != agentproto.MCPStudio || !slices.Equal(starts[0].Command, []string{program("tracker"), "--readonly"}) {
		t.Fatalf("the listing process %+v", starts)
	}
	placeholder := m.Placeholders["TRACKER_KEY"]
	if !strings.HasPrefix(placeholder, "studio-") || starts[0].Env["TRACKER_TOKEN"] != "tok-value-1234" || starts[0].Env["TRACKER_KEY"] != placeholder {
		t.Fatalf("env %v, placeholder %q", starts[0].Env, placeholder)
	}

	// A list never starts the VM; a call does, with a process for the computer.
	cs := f.connect("tracker", "")
	if got := toolNames(t, cs); !slices.Equal(got, []string{"file_issue", "whoami"}) || brokers.runs(m.ID) {
		t.Fatalf("listed %v, VM runs %v", got, brokers.runs(m.ID))
	}
	got := text(call(t, cs, "whoami", nil))
	if got != "computer="+f.sb.ID+" args=--readonly token=************** key="+placeholder {
		t.Fatalf("answered %q", got)
	}
	if !brokers.runs(m.ID) || len(guest.startList()) != 2 {
		t.Fatal("the call didn't start the VM and a process")
	}
	if got := text(call(t, cs, "whoami", nil)); !strings.HasPrefix(got, "computer="+f.sb.ID) || len(guest.startList()) != 2 {
		t.Fatalf("a second call: %q, starts %d", got, len(guest.startList()))
	}
	if cmd, ok := ServerCommand(m); !ok || cmd.Run != program("tracker")+" --readonly" || cmd.Env["TRACKER_TOKEN"] != "****" || cmd.Env["TRACKER_KEY"] != placeholder {
		t.Fatalf("command %+v", cmd)
	}

	// Ten idle minutes later the process stops, and the VM with it.
	f.svc.mu.Lock()
	for _, u := range f.svc.sessions {
		u.used.Store(time.Now().Add(-processIdle - time.Minute).Unix())
	}
	for id, u := range f.svc.brokers.used {
		u.at = time.Now().Add(-brokerIdle - time.Minute)
		f.svc.brokers.used[id] = u
	}
	f.svc.mu.Unlock()
	if err := f.svc.closeIdle(f.ctx); err != nil {
		t.Fatal(err)
	}
	if f.svc.liveSession(m.ID) != nil || brokers.runs(m.ID) {
		t.Fatal("the idle process or VM is still there")
	}
	waitFor(t, func() bool { g := guest; g.mu.Lock(); defer g.mu.Unlock(); return g.open == 0 })

	logs, err := f.svc.Logs(f.ctx, m)
	if err != nil || !strings.Contains(logs.Install, "added 1 package") {
		t.Fatalf("logs %+v %v", logs, err)
	}

	// A reinstall that finds other files than the first install pinned isn't used.
	guest.set(func(g *fakeGuest) { g.integrity = "sha512-tampered" })
	if err := f.svc.Reinstall(f.ctx, m); err != nil {
		t.Fatal(err)
	}
	m = f.waitInstall(m.ID)
	if m.Status != "failed" || !strings.Contains(m.StatusNote, "differ") || m.Install.Path != "" || m.Install.Integrity != "sha512-pinned" {
		t.Fatalf("after a tampered reinstall %+v %+v", m, m.Install)
	}
	if _, err := cs.CallTool(f.ctx, &sdk.CallToolParams{Name: "whoami"}); err == nil || !strings.Contains(err.Error(), "isn't installed") {
		t.Fatalf("a call with nothing installed: %v", err)
	}
	if log, _ := f.st.MCPInstallLog(f.ctx, m.EnvironmentID, m.ID); !strings.Contains(log, "Pinned: sha512-pinned") {
		t.Fatalf("install log %q", log)
	}
	guest.set(func(g *fakeGuest) { g.integrity = "sha512-pinned" })
	if err := f.svc.Reinstall(f.ctx, m); err != nil {
		t.Fatal(err)
	}
	if m = f.waitInstall(m.ID); m.Status != "ready" || m.Install.Path == "" {
		t.Fatalf("after a good reinstall %+v", m)
	}

	if err := f.svc.Delete(f.ctx, f.vault, m); err != nil {
		t.Fatal(err)
	}
	if _, err := f.st.BrokerSandbox(f.ctx, f.sb.EnvironmentID, m.ID); !errors.Is(err, store.ErrNotFound) || brokers.removes != 1 {
		t.Fatalf("the broker VM is left: %v", err)
	}
	if list, _ := f.st.Sandboxes(f.ctx, f.sb.EnvironmentID); slices.ContainsFunc(list, func(s store.Sandbox) bool { return s.Kind == store.SandboxKindMCPBroker }) {
		t.Fatal("a broker row is left")
	}
}

// A process that loads data before it answers, as some do on a first start, gets minutes, not
// the 30 seconds of a connection: one that takes longer is stopped, and the error
// says so with its last whole lines.
func TestPackageServerSlowStart(t *testing.T) {
	f := newFixture(t, newFakeUpstream(t, "new"))
	_, guest := f.brokered()
	defer func(c, s time.Duration) { connectTimeout, startTimeout = c, s }(connectTimeout, startTimeout)
	connectTimeout, startTimeout = 200*time.Millisecond, 2*time.Second
	p, err := ParseCustom([]byte(trackerEntry))
	if err != nil {
		t.Fatal(err)
	}
	guest.set(func(g *fakeGuest) { g.slow = 500 * time.Millisecond })
	m, err := f.svc.Create(f.ctx, f.vault, Setup{EnvironmentID: f.sb.EnvironmentID, Parsed: p, AssignAll: true})
	if err != nil {
		t.Fatal(err)
	}
	if m = f.waitInstall(m.ID); m.Status != "ready" {
		t.Fatalf("a slow start: %+v", m)
	}
	var lines []string
	for i := range 12 {
		lines = append(lines, fmt.Sprintf(`{"level":"info","message":"Caching collection %d...","app":"tracker"}`, i))
	}
	guest.set(func(g *fakeGuest) {
		g.slow = time.Minute
		g.logs = map[string]string{agentproto.MCPStudio: strings.Join(lines, "\n") + "\n"}
	})
	start := time.Now()
	res, err := f.svc.Test(f.ctx, m)
	if err != nil {
		t.Fatal(err)
	}
	if took := time.Since(start); took > 10*time.Second {
		t.Fatalf("Test took %s", took)
	}
	want := "the server's process ran for 2 s without answering Studio, so Studio stopped it; it wrote: …\n{\"level\""
	if res.OK || !strings.Contains(res.Error, want) || !strings.HasSuffix(res.Error, lines[11]) {
		t.Fatalf("a start that takes too long: %q", res.Error)
	}
}

// A failed install keeps its log, and a broker that runs as many processes as it takes makes
// room by closing the one used least recently.
func TestPackageInstallFailsAndCap(t *testing.T) {
	f := newFixture(t, newFakeUpstream(t, "new"))
	_, guest := f.brokered()
	p, err := ParseCustom([]byte(trackerEntry))
	if err != nil {
		t.Fatal(err)
	}
	guest.set(func(g *fakeGuest) { g.failure = "npm install exited with status 1" })
	m, err := f.svc.Create(f.ctx, f.vault, Setup{EnvironmentID: f.sb.EnvironmentID, Parsed: p, AssignAll: true})
	if err != nil {
		t.Fatal(err)
	}
	m = f.waitInstall(m.ID)
	if m.Status != "failed" || !strings.Contains(m.StatusNote, "exited with status 1") {
		t.Fatalf("failed install %+v", m)
	}
	if log, _ := f.st.MCPInstallLog(f.ctx, m.EnvironmentID, m.ID); !strings.Contains(log, "404 Not Found") || !strings.Contains(log, "the install failed") {
		t.Fatalf("log %q", log)
	}
	guest.set(func(g *fakeGuest) { g.failure, g.limit = "", 1 })
	if err := f.svc.Reinstall(f.ctx, m); err != nil {
		t.Fatal(err)
	}
	if m = f.waitInstall(m.ID); m.Status != "ready" {
		t.Fatalf("reinstall %+v", m)
	}
	other, err := f.st.CreateSandbox(f.ctx, store.Sandbox{EnvironmentID: f.sb.EnvironmentID, Name: "other", CPUs: 1, MemoryMiB: 512, WorkspaceMiB: 1024, DockerMiB: 1024})
	if err != nil {
		t.Fatal(err)
	}
	for _, sb := range []store.Sandbox{f.sb, other, f.sb} {
		res, err := f.svc.callForAgent(f.ctx, sb, "tracker", &sdk.CallToolParamsRaw{Name: "whoami"})
		if err != nil || !strings.HasPrefix(text(res), "computer="+sb.ID) {
			t.Fatalf("call from %s: %v %v", sb.Name, res, err)
		}
	}
}

func waitFor(t *testing.T, ok func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for !ok() {
		if time.Now().After(deadline) {
			t.Fatal("timed out")
		}
		time.Sleep(10 * time.Millisecond)
	}
}
