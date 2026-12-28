//go:build e2e

package e2e

import (
	"bufio"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"io"
	"log/slog"
	"maps"
	"net"
	"net/http"
	"os"
	goruntime "runtime"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/hashicorp/yamux"

	"github.com/lukaskoebe/sandbox-studio/internal/agentchan"
	"github.com/lukaskoebe/sandbox-studio/internal/agentproto"
	"github.com/lukaskoebe/sandbox-studio/internal/runtime"
	"github.com/lukaskoebe/sandbox-studio/internal/version"
)

// DefaultPorts are the ports a fresh fake guest reports as listening. Each serves a small
// HTTP page over the tcp stream, so previews work.
var DefaultPorts = []int{3000}

// Guest is a fake guest agent. It dials its sandbox's agent socket like studio-agent does
// over vsock, says hello, and serves the host's streams: config, pty (an echoing
// shell), sessions, kill, ports, stop-port (the port stops listening), tcp, home-files,
// start-session, acp (a scripted ACP agent in place of the harness's), in a browser VM
// browser and browser-downloads (browser.go), and in an MCP broker VM mcp-install, mcp and
// mcp-log (broker.go). It records what the host sent, for the tests
// to read through the control API, and makes calls to Studio as `studio-agent mcp` would. It
// also pushes to git remotes through the gateway (Push).
type Guest struct {
	id  string
	log *slog.Logger

	mu        sync.Mutex
	stop      chan struct{} // closed when the current boot ends
	sess      *yamux.Session
	egress    runtime.Egress
	config    *agentproto.Config
	configs   int
	home      []string
	live      map[string]string // the files under ~/studio/live/, as Studio last wrote them
	sessions  map[string]*session
	buffers   map[string]string // tmux paste buffers, see runTmux
	clones    []string          // the folders repositories were cloned to, see runGit
	ports     []int
	portNames map[int]string
	disks     []agentproto.Disk
	tools     *agentproto.Tools // what it has installed; nil is defaultTools
	kept      map[string]string // the version an update replaced, by harness
	// claudeAuth is what `claude auth status --text` prints, and claudeOut whether it exits 1
	// (not signed in); claudeLogouts counts `claude auth logout` runs, signOuts the deletes of
	// a fork's copy (SetClaudeAuth).
	claudeAuth    string
	claudeSigned  bool
	claudeLogouts int
	signOuts      int
	oldAgent      bool // it answers tools streams as a guest older than them does
	// worktrees adds two linked worktrees to what git status lists (files.go).
	worktrees bool
	forwards  []int // a browser VM's forwarded ports
	conns     []*Connection
	calls     []*Call
	mcp       []*MCPCall // calls to the MCP servers Studio owns, see mcp.go
	// A broker VM's installs, which outlive a boot, and its server processes (broker.go).
	installs map[string]agentproto.MCPRecord
	procs    []*MCPProcess
	// companions are the server's companion programs, and companionWatches wake its watch
	// streams (companion.go).
	companions       []*CompanionProc
	companionWatches []chan struct{}
	// logins are the broker's sign-ins, as its server's program keeps them in the home, and
	// loopback what its processes listen on for a sign-in's answer (broker_login.go).
	logins    map[string]string
	loopback  map[int]func(*http.Request) (int, string)
	hostPorts map[int]string // ports that are another server's, such as a Studio in the computer
	upstream  *Upstream
	browser   *browserVM // the browser of this boot, once Studio sent a browser stream
	acp       []*acpProcess
	noImages  bool // the chat agents it starts can't take images
	quiet     bool // the chat agents it starts answer in a line, without a tool call
	// quietContext is the tokens in use a quiet agent's answers report; 0 for none.
	quietContext int64
	// quietFail is the error a quiet agent's first prompt fails with; "" for none.
	quietFail string
	// quietPause is how long each turn of a quiet agent runs before its answer.
	quietPause time.Duration
	asks       bool // the chat agents it starts ask a question first (acpAskingTurns)
	// jobs are the agents' jobs of this boot, and jobWatches wake their watch streams (jobs.go).
	jobs       []*fakeJob
	jobWatches []chan struct{}
	// tasks are the outputs of the harnesses' background tasks, by task ID (SetTask).
	tasks map[string]agentproto.TaskLog
}

type session struct {
	agentproto.Session
	ptys   map[*ptyStream]struct{}
	pasted string // what tmux pasted into it, shown to every terminal that attaches
}

// Connection is an outbound HTTP request the guest made through the gateway.
type Connection struct {
	Host   string `json:"host"`
	Port   int    `json:"port"`
	Done   bool   `json:"done"`
	Status int    `json:"status,omitempty"`
	Body   string `json:"body,omitempty"`
	Error  string `json:"error,omitempty"`
}

func newGuest(id string, log *slog.Logger) *Guest {
	return &Guest{id: id, log: log, ports: slices.Clone(DefaultPorts)}
}

// boot starts the guest's connection loop on socket.
func (g *Guest) boot(socket string, egress runtime.Egress) {
	g.shutdown()
	g.mu.Lock()
	defer g.mu.Unlock()
	stop := make(chan struct{})
	g.stop, g.egress, g.sessions, g.browser, g.jobs = stop, egress, map[string]*session{}, nil, nil
	go g.run(socket, stop)
}

// shutdown disconnects the guest, as powering off its VM would.
func (g *Guest) shutdown() {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.stopCompanionsLocked("")
	if g.stop != nil {
		close(g.stop)
		g.stop = nil
	}
	if g.sess != nil {
		g.sess.Close()
		g.sess = nil
	}
}

// run connects until stop is closed, reconnecting like the real agent when the host
// drops the session.
func (g *Guest) run(socket string, stop chan struct{}) {
	for {
		select {
		case <-stop:
			return
		default:
		}
		if err := g.serveOnce(socket, stop); err != nil && g.log != nil {
			g.log.Debug("e2e guest disconnected", "sandbox", g.id, "err", err)
		}
		select {
		case <-stop:
			return
		case <-time.After(200 * time.Millisecond):
		}
	}
}

func (g *Guest) serveOnce(socket string, stop chan struct{}) error {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	conn, err := agentchan.Dial(ctx, socket)
	cancel()
	if err != nil {
		return err
	}
	sess, err := yamux.Client(conn, yamux.DefaultConfig())
	if err != nil {
		conn.Close()
		return err
	}
	defer sess.Close()
	g.mu.Lock()
	select {
	case <-stop:
		g.mu.Unlock()
		return nil
	default:
	}
	g.sess = sess
	g.mu.Unlock()

	st, err := sess.Open()
	if err != nil {
		return err
	}
	host, _ := os.Hostname()
	agentproto.WriteJSONLine(st, agentproto.Header{Kind: agentproto.KindHello})
	agentproto.WriteJSONLine(st, agentproto.Hello{Version: version.Version, Arch: goruntime.GOARCH, Hostname: host})
	st.Close()
	for {
		st, err := sess.Accept()
		if err != nil {
			return err
		}
		go g.handle(st)
	}
}

func (g *Guest) handle(st net.Conn) {
	defer st.Close()
	br := bufio.NewReader(st)
	var h agentproto.Header
	if err := agentproto.ReadJSONLine(br, &h); err != nil {
		return
	}
	var err error
	switch h.Kind {
	case agentproto.KindConfig:
		var cfg agentproto.Config
		if err = agentproto.ReadJSONLine(br, &cfg); err == nil {
			g.mu.Lock()
			g.config = &cfg
			g.configs++
			g.mu.Unlock()
			err = agentproto.WriteJSONLine(st, struct{}{})
		}
	case agentproto.KindHomeFiles:
		var files agentproto.HomeFiles
		if err = agentproto.ReadJSONLineLimit(br, &files, agentproto.MaxHomeFilesLine); err == nil {
			g.mu.Lock()
			for _, f := range files.Files {
				g.home = append(g.home, f.Path)
				if strings.HasPrefix(f.Path, agentproto.StudioDir+"/live/") {
					if g.live == nil {
						g.live = map[string]string{}
					}
					g.live[f.Path] = f.Content
				}
			}
			g.mu.Unlock()
			err = agentproto.WriteJSONLine(st, struct{}{})
		}
	case agentproto.KindStartSession:
		var req agentproto.StartSession
		if err = agentproto.ReadJSONLine(br, &req); err == nil {
			g.mu.Lock()
			s := g.sessionLocked(req.Name)
			s.Harness, s.Chat = req.Harness, req.Chat
			g.mu.Unlock()
			err = agentproto.WriteJSONLine(st, struct{}{})
		}
	case agentproto.KindSessions:
		err = agentproto.WriteJSONLine(st, g.Sessions())
	case agentproto.KindKill:
		g.kill(h.Session)
		err = agentproto.WriteJSONLine(st, struct{}{})
	case agentproto.KindTitle:
		var req agentproto.SessionTitle
		if err = agentproto.ReadJSONLine(br, &req); err == nil {
			g.mu.Lock()
			if s, ok := g.sessions[h.Session]; ok {
				s.Title = req.Title
			}
			g.mu.Unlock()
			err = agentproto.WriteJSONLine(st, struct{}{})
		}
	case agentproto.KindPorts:
		g.mu.Lock()
		ports := make([]agentproto.Port, 0, len(g.ports))
		for _, p := range g.ports {
			ports = append(ports, agentproto.Port{Port: p, Name: g.portNames[p]})
		}
		for _, j := range g.jobs {
			if j.State == agentproto.JobRunning && j.port > 0 && !slices.Contains(g.ports, j.port) {
				ports = append(ports, agentproto.Port{Port: j.port})
			}
		}
		g.mu.Unlock()
		err = agentproto.WriteJSONLine(st, ports)
	case agentproto.KindStopPort:
		g.mu.Lock()
		i := slices.Index(g.ports, h.Port)
		if i >= 0 {
			g.ports = slices.Delete(g.ports, i, i+1)
		}
		g.mu.Unlock()
		if i < 0 {
			err = agentproto.WriteJSONLine(st, agentproto.Error{Error: fmt.Sprintf("nothing listens on port %d", h.Port)})
		} else {
			err = agentproto.WriteJSONLine(st, agentproto.StoppedPort{Programs: []string{"node"}})
		}
	case agentproto.KindDisk:
		g.mu.Lock()
		disks := g.disksLocked()
		g.mu.Unlock()
		err = agentproto.WriteJSONLine(st, disks)
	case agentproto.KindClaudeSignOut:
		g.mu.Lock()
		g.signOuts++
		g.claudeSigned = false
		g.mu.Unlock()
		err = agentproto.WriteJSONLine(st, struct{}{})
	case agentproto.KindTools, agentproto.KindHarnessUpdate, agentproto.KindHarnessKept:
		err = g.serveTools(st, br, h.Kind)
	case agentproto.KindPTY:
		err = g.servePTY(st, br, h)
	case agentproto.KindTCP:
		if b, t := g.screencastTab(h.Port); t != nil {
			err = g.serveScreencast(st, br, b, t)
		} else if b, t := g.devToolsTab(h.Port); t != nil {
			err = g.serveDevTools(st, br, b, t, h.Port)
		} else {
			err = g.serveTCP(st, br, h.Port)
		}
	case agentproto.KindBrowser:
		err = g.serveBrowser(st, br)
	case agentproto.KindBrowserDownloads:
		err = g.serveBrowserDownloads(st, br)
	case agentproto.KindForwards:
		err = g.serveForwards(st, br)
	case agentproto.KindACP:
		err = g.serveACP(st, br)
	case agentproto.KindMCPInstall:
		err = g.serveMCPInstall(st, br)
	case agentproto.KindMCP:
		err = g.serveMCP(st, br)
	case agentproto.KindMCPLog:
		err = g.serveMCPLog(st, br)
	case agentproto.KindMCPForget:
		err = g.serveMCPForget(st, br)
	case agentproto.KindMCPCompanions:
		err = g.serveCompanions(st, br)
	case agentproto.KindMCPCompanionWatch:
		err = g.serveCompanionWatch(st, br)
	case agentproto.KindMCPCompanionRestart:
		err = g.serveCompanionRestart(st, br)
	case agentproto.KindMCPCompanionLog:
		err = g.serveCompanionLog(st, br)
	case agentproto.KindMCPCompanionTerm:
		err = g.serveCompanionTerm(st, br)
	case agentproto.KindJobStart:
		err = g.serveJobStart(st, br)
	case agentproto.KindJobStop:
		err = g.serveJobStop(st, br)
	case agentproto.KindJobLog:
		err = g.serveJobLog(st, br)
	case agentproto.KindTaskLog:
		err = g.serveTaskLog(st, br)
	case agentproto.KindJobWatch:
		err = g.serveJobWatch(st, br)
	case agentproto.KindFiles:
		var req agentproto.FilesRequest
		if err = agentproto.ReadJSONLine(br, &req); err == nil {
			reply, berr := browse(req)
			if berr == nil && req.Op == agentproto.FilesGit && g.hasWorktrees() {
				reply.Repos = append(reply.Repos, gitWorktrees...)
			}
			if berr != nil {
				err = agentproto.WriteJSONLine(st, agentproto.Error{Error: berr.Error()})
			} else {
				err = agentproto.WriteJSONLine(st, reply)
			}
		}
	case agentproto.KindPaste:
		var req agentproto.UploadRequest
		if err = agentproto.ReadJSONLine(br, &req); err == nil {
			if _, err = io.CopyN(io.Discard, br, req.Size); err == nil {
				err = agentproto.WriteJSONLine(st, agentproto.UploadReply{Name: req.Name, Size: req.Size})
			}
		}
	case agentproto.KindRun:
		var req agentproto.RunRequest
		if err = agentproto.ReadJSONLineLimit(br, &req, agentproto.MaxRunLine); err == nil {
			if len(req.Args) > 0 && req.Args[0] == "claude" {
				err = agentproto.WriteJSONLine(st, g.runClaude(req.Args))
			} else if len(req.Args) > 0 && req.Args[0] == "git" {
				ctx, cancel := context.WithTimeout(context.Background(), time.Duration(req.TimeoutSec)*time.Second)
				err = agentproto.WriteJSONLine(st, g.runGit(ctx, req))
				cancel()
			} else {
				err = agentproto.WriteJSONLine(st, g.runTmux(req))
			}
		}
	case agentproto.KindSnapshot:
		// A quiet guest's agents change no files, and its snapshots say so, so a scheduled run
		// on it can be quiet. The others take none: Studio counts their turns as changes.
		g.mu.Lock()
		quiet := g.quiet
		g.mu.Unlock()
		if !quiet {
			err = agentproto.WriteJSONLine(st, agentproto.Error{Error: "the e2e guest does not support " + h.Kind + " streams"})
			break
		}
		var req agentproto.SnapshotRequest
		if err = agentproto.ReadJSONLineLimit(br, &req, 1<<20); err == nil {
			err = agentproto.WriteJSONLine(st, agentproto.SnapshotReply{})
		}
	default:
		err = agentproto.WriteJSONLine(st, agentproto.Error{Error: "the e2e guest does not support " + h.Kind + " streams"})
	}
	if err != nil && !errors.Is(err, io.EOF) && g.log != nil {
		g.log.Debug("e2e guest stream", "sandbox", g.id, "kind", h.Kind, "err", err)
	}
}

// runTmux fakes the tmux commands Studio uses to type into an agent's terminal
// (sandboxes.Manager.SendToAgent): a paste and an Enter show on the session's terminals.
// if-shell -F runs its command when the session's program is the one it names.
func (g *Guest) runTmux(req agentproto.RunRequest) agentproto.RunResult {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.buffers == nil {
		g.buffers = map[string]string{}
	}
	return g.tmuxLocked(req.Args, req.Stdin)
}

func (g *Guest) tmuxLocked(a []string, stdin string) agentproto.RunResult {
	show := func(name, text string) agentproto.RunResult {
		s, ok := g.sessions[name]
		if !ok {
			return agentproto.RunResult{ExitCode: 1, Stderr: "can't find session: " + name}
		}
		text = strings.ReplaceAll(text, "\n", "\r\n")
		s.pasted += text
		for p := range s.ptys {
			p.write(text)
		}
		return agentproto.RunResult{}
	}
	switch {
	case len(a) == 5 && a[0] == "tmux" && a[1] == "load-buffer" && a[4] == "-":
		g.buffers[a[3]] = stdin
		return agentproto.RunResult{}
	case len(a) >= 7 && a[0] == "tmux" && a[1] == "if-shell" && a[2] == "-F" && a[3] == "-t":
		s, ok := g.sessions[a[4]]
		if !ok {
			return agentproto.RunResult{ExitCode: 1, Stderr: "can't find session: " + a[4]}
		}
		want, ok := strings.CutPrefix(a[5], "#{==:#{pane_current_command},")
		if !ok || !strings.HasSuffix(want, "}") {
			break
		}
		switch {
		case s.Command == strings.TrimSuffix(want, "}"):
			return g.tmuxLocked(append([]string{"tmux"}, strings.Fields(a[6])...), "")
		case len(a) > 7:
			return g.tmuxLocked(append([]string{"tmux"}, strings.Fields(a[7])...), "")
		}
		return agentproto.RunResult{}
	case len(a) == 4 && a[0] == "tmux" && a[1] == "delete-buffer":
		delete(g.buffers, a[3])
		return agentproto.RunResult{}
	case len(a) == 8 && a[0] == "tmux" && a[1] == "paste-buffer":
		text := g.buffers[a[5]]
		delete(g.buffers, a[5])
		return show(a[7], text)
	case len(a) == 5 && a[0] == "tmux" && a[1] == "send-keys" && a[4] == "Enter":
		return show(a[3], "\n")
	case len(a) == 6 && a[0] == "tmux" && a[1] == "capture-pane":
		// What a Claude Code terminal shows before its sign-in (sandboxes.claudeSignInURL).
		name := strings.TrimSuffix(strings.TrimPrefix(a[5], "="), ":")
		if s, ok := g.sessions[name]; ok && s.Harness == "claude" && !g.claudeSigned {
			return agentproto.RunResult{Stdout: "Welcome to Claude Code\n\nBrowser didn't open? Use the url below to sign in (c to copy)\n\n" +
				"https://claude.com/cai/oauth/authorize?code=true&client_id=e2e&response_type=code\n\nPaste code here if prompted >\n"}
		}
		return agentproto.RunResult{Stdout: "\n"}
	}
	return agentproto.RunResult{ExitCode: 127, Stderr: "the e2e guest doesn't run " + strings.Join(a, " ")}
}

func (g *Guest) sessionLocked(name string) *session {
	s, ok := g.sessions[name]
	if !ok {
		s = &session{Session: agentproto.Session{Name: name, Windows: 1, Created: time.Now().Unix(), Command: "bash", Path: "/workspace"}, ptys: map[*ptyStream]struct{}{}}
		g.sessions[name] = s
	}
	return s
}

// Sessions lists the guest's terminal sessions, oldest first.
func (g *Guest) Sessions() []agentproto.Session {
	g.mu.Lock()
	defer g.mu.Unlock()
	out := make([]agentproto.Session, 0, len(g.sessions))
	now := time.Now().Unix()
	for _, s := range g.sessions {
		v := s.Session
		v.Attached = len(s.ptys)
		v.Foreground = slices.Clone(v.Foreground)
		v.Clock = now
		out = append(out, v)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Created != out[j].Created {
			return out[i].Created < out[j].Created
		}
		return out[i].Name < out[j].Name
	})
	return out
}

// kill ends a session; its attached terminals see the shell exit.
func (g *Guest) kill(name string) {
	g.mu.Lock()
	var ptys []*ptyStream
	if s, ok := g.sessions[name]; ok {
		for p := range s.ptys {
			ptys = append(ptys, p)
		}
	}
	delete(g.sessions, name)
	g.mu.Unlock()
	for _, p := range ptys {
		p.exit()
	}
}

type ptyStream struct {
	mu sync.Mutex
	st net.Conn
}

func (p *ptyStream) write(s string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	agentproto.WriteFrame(p.st, agentproto.FrameData, []byte(s))
}

func (p *ptyStream) exit() {
	p.mu.Lock()
	defer p.mu.Unlock()
	agentproto.WriteFrame(p.st, agentproto.FrameExit, []byte("0"))
	p.st.Close()
}

const prompt = "agent@sandbox:/workspace$ "

// servePTY runs a line-based fake shell: it echoes input, and answers echo, printf, printenv,
// sleep, stty size and exit. Secret placeholders from the last config are its environment, as with the real
// agent's profile hook.
func (g *Guest) servePTY(st net.Conn, br *bufio.Reader, h agentproto.Header) error {
	name, size := h.Session, agentproto.Resize{Cols: h.Cols, Rows: h.Rows}
	if name == "" {
		name = "main"
	}
	p := &ptyStream{st: st}
	g.mu.Lock()
	s := g.sessionLocked(name)
	s.ptys[p] = struct{}{}
	g.mu.Unlock()
	defer func() {
		g.mu.Lock()
		delete(s.ptys, p)
		g.mu.Unlock()
	}()
	p.write(prompt + s.pasted)
	var line []byte
	for {
		typ, payload, err := agentproto.ReadFrame(br)
		if err != nil {
			return err
		}
		if typ == agentproto.FrameResize {
			_ = json.Unmarshal(payload, &size)
		}
		if typ != agentproto.FrameData {
			continue
		}
		for _, b := range payload {
			switch {
			case (b == '\r' || b == '\n') && string(line) == "stty size":
				line = line[:0]
				p.write(fmt.Sprintf("\r\n%d %d\r\n%s", size.Rows, size.Cols, prompt))
			case b == '\r' || b == '\n':
				p.write("\r\n")
				out, exit := g.shell(string(line))
				line = line[:0]
				if exit {
					g.kill(name)
					return nil
				}
				p.write(out + prompt)
			case b == 0x7f || b == 0x08:
				if len(line) > 0 {
					line = line[:len(line)-1]
					p.write("\b \b")
				}
			case b == 0x03:
				line = line[:0]
				p.write("^C\r\n" + prompt)
			case b >= 0x20:
				line = append(line, b)
				p.write(string([]byte{b}))
			}
		}
	}
}

func (g *Guest) shell(line string) (out string, exit bool) {
	fields := strings.Fields(line)
	if len(fields) == 0 {
		return "", false
	}
	env := g.Env()
	switch fields[0] {
	case "exit":
		return "", true
	case "echo":
		args := fields[1:]
		for i, a := range args {
			if v, ok := strings.CutPrefix(a, "$"); ok {
				args[i] = env[v]
			}
		}
		return strings.Join(args, " ") + "\r\n", false
	case "printf":
		// The escapes a terminal test needs, such as an OSC 52 copy: printf '\e]52;;aGk=\a'.
		arg := strings.Trim(strings.TrimSpace(strings.TrimPrefix(line, "printf")), "'\"")
		return strings.NewReplacer(`\e`, "\x1b", `\a`, "\a", `\n`, "\r\n").Replace(arg), false
	case "sleep":
		// Output with no input just before it: sleep 3; printf '\e]52;;aGk=\a'.
		_, then, _ := strings.Cut(line, ";")
		secs, _ := strconv.Atoi(strings.TrimSuffix(fields[1], ";"))
		time.Sleep(time.Duration(secs) * time.Second)
		return g.shell(then)
	case "printenv":
		if len(fields) > 1 {
			if v, ok := env[fields[1]]; ok {
				return v + "\r\n", false
			}
			return "", false
		}
		keys := make([]string, 0, len(env))
		for k := range env {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			out += k + "=" + env[k] + "\r\n"
		}
		return out, false
	}
	return fields[0] + ": command not found\r\n", false
}

// Env is the environment the guest's last config set: secret names and placeholders.
func (g *Guest) Env() map[string]string {
	g.mu.Lock()
	defer g.mu.Unlock()
	env := map[string]string{}
	if g.config != nil {
		for k, v := range g.config.Env {
			env[k] = v
		}
	}
	return env
}

// A page on the fake dev server that registers a service worker, which answers every
// navigation from its cache, as an offline-first app does.
const (
	pwaPage   = `<!doctype html><title>PWA</title><p id="app">PWA</p><script>navigator.serviceWorker.register("/pwa-sw.js")</script>`
	pwaWorker = `self.addEventListener("install",()=>self.skipWaiting());self.addEventListener("activate",e=>e.waitUntil(clients.claim()));self.addEventListener("fetch",e=>{if(e.request.mode==="navigate")e.respondWith(new Response("<p>cached app</p>",{headers:{"Content-Type":"text/html"}}))})`
	// The module worker, as Vite's PWA plugin registers it in development: a query without a
	// value, an absolute import, and that one's relative import.
	modulePage   = `<!doctype html><html><head><title>Module PWA</title></head><body><p id="app">Module PWA</p><script type="module">navigator.serviceWorker.register("/module-sw.js?dev-sw",{type:"module"}).then(r=>{document.body.dataset.scriptUrl=(r.installing||r.waiting||r.active).scriptURL})</script></body></html>`
	moduleWorker = `import {answer} from "/sw/answer.js";self.addEventListener("install",()=>self.skipWaiting());self.addEventListener("activate",e=>e.waitUntil(clients.claim()));self.addEventListener("fetch",e=>{if(e.request.mode==="navigate")e.respondWith(new Response("<p>"+answer+"</p>",{headers:{"Content-Type":"text/html"}}))})`
	moduleAnswer = `import {app} from './name.js';export const answer = "cached " + app`
	moduleName   = `export const app = "module app"`
	// A page under /nav, for the preview's address bar: a link within the app, a pushState, a
	// link to another site and one to another port of the sandbox. Top is a link within the
	// app that targets the top window, and Leave a script that tries to send Studio's page away.
	navPage = `<!doctype html><html><head><title>Nav</title></head><body><h1>Nav page %s</h1>` +
		`<a href="/nav/two?x=1">Two</a> <button onclick="history.pushState({},'','/nav/pushed')">Push</button> ` +
		`<a href="/nav/top" target="_top">Top</a> <button onclick="try{top.location.href='/escaped'}catch(e){}">Leave</button> ` +
		`<a href="https://example.com/docs">Docs</a> <a href="http://localhost:5173/from-link">Other port</a></body></html>`
	// A page whose script sends the frame to another port by localhost, as an app built for
	// localhost does.
	scriptRedirectPage = `<!doctype html><html><head><title>Script</title></head><body><p>Leaving</p><script>setTimeout(function(){location.href="http://localhost:5173/from-script"},100)</script></body></html>`
)

// redirects are the fake app's redirects, by path, as an app configured for localhost sends them:
// to its own port, to another one, to one nothing listens on, and to a sign-in on another site.
// /go/cookie sets a cookie for localhost on its way, as such an app's sign-in does.
var redirects = map[string]string{
	"/go/same":   "http://localhost:%d/landed?x=1#top",
	"/go/other":  "http://127.0.0.1:5173/landed?from=redirect",
	"/go/closed": "http://localhost:9999/nothing",
	"/go/away":   "https://example.com/signin?state=e2e",
	"/go/cookie": "http://localhost:%d/landed",
}

// serveTCP answers HTTP on the listening ports, as a dev server would: plain text, except for
// /pwa and its service worker, /private, which asks for HTTP basic auth as e2e/e2e, and the
// redirects under /go.
func (g *Guest) serveTCP(st net.Conn, br *bufio.Reader, port int) error {
	g.mu.Lock()
	app := g.servesLocked(port)
	listening := app || slices.Contains(g.ports, port)
	answer, forward := g.loopback[port], g.hostPorts[port]
	g.mu.Unlock()
	if forward != "" {
		return forwardTCP(st, br, forward)
	}
	if answer != nil {
		return serveLoopback(st, br, answer)
	}
	if !listening {
		return nil
	}
	for {
		req, err := http.ReadRequest(br)
		if err != nil {
			return err
		}
		io.Copy(io.Discard, req.Body)
		body, typ := fmt.Sprintf("Preview of sandbox %s on port %d, path %s\n", g.id, port, req.URL.Path), "text/plain"
		if strings.HasPrefix(req.URL.Path, "/private") {
			if user, pass, _ := req.BasicAuth(); user != "e2e" || pass != "e2e" {
				body := "who are you?"
				if _, err := fmt.Fprintf(st, "HTTP/1.1 401 Unauthorized\r\nWWW-Authenticate: Basic realm=\"Staging\"\r\nContent-Type: text/plain\r\nContent-Length: %d\r\n\r\n%s", len(body), body); err != nil {
					return err
				}
				continue
			}
			body = "Signed in to " + req.URL.Path + "\n"
		}
		if to, ok := redirects[req.URL.Path]; ok {
			if strings.Contains(to, "%d") {
				to = fmt.Sprintf(to, port)
			}
			cookie := ""
			if req.URL.Path == "/go/cookie" {
				cookie = "Set-Cookie: e2e_session=signed-in; Domain=localhost; Path=/\r\n"
			}
			if _, err := fmt.Fprintf(st, "HTTP/1.1 302 Found\r\nLocation: %s\r\n%sContent-Length: 0\r\n\r\n", to, cookie); err != nil {
				return err
			}
			continue
		}
		if req.URL.Path == "/landed" {
			// What a page that landed knows: its address, and its cookies.
			body = fmt.Sprintf("Landed on port %d at %s, cookies %q\n", port, req.URL.RequestURI(), req.Header.Get("Cookie"))
		}
		if req.URL.Path == "/go/script" {
			body, typ = scriptRedirectPage, "text/html"
		}
		if strings.HasPrefix(req.URL.Path, "/nav") {
			body, typ = fmt.Sprintf(navPage, html.EscapeString(req.URL.Path)), "text/html"
		}
		if app {
			body, typ = fmt.Sprintf(appPage, port, html.EscapeString(req.URL.Path)), "text/html"
		}
		switch req.URL.Path {
		case "/pwa":
			body, typ = pwaPage, "text/html"
		case "/pwa-sw.js":
			body, typ = pwaWorker, "text/javascript"
		case "/module-pwa":
			body, typ = modulePage, "text/html"
		case "/module-sw.js":
			body, typ = moduleWorker, "text/javascript"
			if req.URL.RawQuery != "dev-sw" {
				body = "throw new Error(" + strconv.Quote("the query reached the app as "+req.URL.RawQuery) + ")"
			}
		case "/sw/answer.js":
			body, typ = moduleAnswer, "text/javascript"
		case "/sw/name.js":
			body, typ = moduleName, "text/javascript"
		}
		if _, err := fmt.Fprintf(st, "HTTP/1.1 200 OK\r\nContent-Type: %s; charset=utf-8\r\nContent-Length: %d\r\n\r\n%s", typ, len(body), body); err != nil {
			return err
		}
		if req.Close {
			return nil
		}
	}
}

// SetImages says whether the chat agents the guest starts from now on take images.
func (g *Guest) SetImages(on bool) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.noImages = !on
}

// SetQuiet says whether the chat agents the guest starts from now on answer each prompt in a
// line, without a tool call: a scheduled run that does nothing the user must see. With context,
// each answer says that many tokens of ACPContextSize are in use; with fail, each agent's first
// prompt fails with that error; with pause, each turn runs that long first.
func (g *Guest) SetQuiet(on bool, context int64, fail string, pause time.Duration) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.quiet, g.quietContext, g.quietFail, g.quietPause = on, context, fail, pause
}

// SetAsks says whether the chat agents the guest starts from now on ask a question in each
// turn (acpAskingTurns).
func (g *Guest) SetAsks(on bool) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.asks = on
}

// TerminalWork is what runs in a fake terminal session, as the control API sets it.
type TerminalWork struct {
	Command    string   `json:"command"`              // the program tmux names, such as npm
	Foreground []string `json:"foreground,omitempty"` // its command line; none at a shell prompt
	Path       string   `json:"path,omitempty"`
	Harness    string   `json:"harness,omitempty"`
	PaneTitle  string   `json:"paneTitle,omitempty"` // the title the program set
	Idle       int64    `json:"idle"`                // seconds since the session last printed
}

// SetTerminal creates or changes session name to run w: started now, and last printing
// w.Idle seconds ago.
func (g *Guest) SetTerminal(name string, w TerminalWork) {
	g.mu.Lock()
	defer g.mu.Unlock()
	s := g.sessionLocked(name)
	now := time.Now().Unix()
	s.Command, s.Foreground, s.Harness, s.Activity = w.Command, slices.Clone(w.Foreground), w.Harness, now-w.Idle
	if w.Path != "" {
		s.Path = w.Path
	}
	s.PaneTitle = w.PaneTitle
	s.Started = 0
	if len(w.Foreground) > 0 {
		s.Started = now
	}
}

// SetClaudeAuth sets whether Claude Code is signed in in the computer, and when its sign-in
// ends, as `claude auth status --text` prints it.
func (g *Guest) SetClaudeAuth(signedIn bool, ends string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.claudeSigned, g.claudeAuth = signedIn, ""
	if signedIn {
		g.claudeAuth = "Logged in with a Claude subscription\n"
		if ends != "" {
			g.claudeAuth += "Sign-in ends: " + ends + "\n"
		}
	}
}

// ClaudeLogouts counts the `claude auth logout` runs and the deletes of a fork's sign-in.
func (g *Guest) ClaudeLogouts() (logouts, forkSignOuts int) {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.claudeLogouts, g.signOuts
}

// runClaude fakes the Claude Code commands Studio runs: its sign-in's status and sign-out.
func (g *Guest) runClaude(a []string) agentproto.RunResult {
	g.mu.Lock()
	defer g.mu.Unlock()
	switch {
	case len(a) >= 3 && a[1] == "auth" && a[2] == "status":
		if !g.claudeSigned {
			return agentproto.RunResult{ExitCode: 1, Stdout: "Not logged in. Run claude to sign in.\n"}
		}
		return agentproto.RunResult{Stdout: g.claudeAuth}
	case len(a) == 3 && a[1] == "auth" && a[2] == "logout":
		g.claudeLogouts++
		g.claudeSigned, g.claudeAuth = false, ""
		return agentproto.RunResult{Stdout: "Successfully logged out.\n"}
	}
	return agentproto.RunResult{ExitCode: 127, Stderr: "the e2e guest doesn't run " + strings.Join(a, " ")}
}

// forwardTCP joins a connection to a port of the guest with one to addr.
func forwardTCP(st net.Conn, br *bufio.Reader, addr string) error {
	c, err := net.Dial("tcp", addr)
	if err != nil {
		return err
	}
	defer c.Close()
	go func() {
		_, _ = io.Copy(c, br)
		_ = c.Close()
	}()
	_, err = io.Copy(st, c)
	return err
}

// Forward makes port of the guest the server at addr.
func (g *Guest) Forward(port int, addr string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.hostPorts == nil {
		g.hostPorts = map[int]string{}
	}
	g.hostPorts[port] = addr
	if !slices.Contains(g.ports, port) {
		g.ports = append(g.ports, port)
	}
}

// SetPortNames sets what the teammate calls its ports, as studio preview name does.
func (g *Guest) SetPortNames(names map[int]string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.portNames = names
}

// SetPorts replaces the ports the guest reports as listening.
func (g *Guest) SetPorts(ports []int) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.ports = slices.Clone(ports)
}

// defaultTools are the harnesses of the base image and a few tools from mise: the global
// config's, one a rebase kept and an older version nothing pins.
func defaultTools() agentproto.Tools {
	const global = "/opt/mise/config/config.toml"
	return agentproto.Tools{
		Keeps:     true,
		Harnesses: []agentproto.HarnessVersion{{Harness: "claude", Version: "2.1.325"}, {Harness: "codex", Version: "0.162.1"}, {Harness: "opencode", Version: "2.4.5"}},
		ClaudeACP: agentproto.ClaudeACPVersion,
		Mise: []agentproto.MiseTool{
			{Name: "node", Version: "22.1.0", Installed: true},
			{Name: "node", Version: "24.11.0", Requested: "24", Config: global, Installed: true, Active: true},
			{Name: "npm:prettier", Version: "3.6.2", Requested: "latest", Config: "/opt/mise/config/conf.d/studio-kept-tools.toml", Installed: true, Active: true},
			{Name: "python", Version: "3.12.12", Requested: "3.12", Config: global, Installed: true, Active: true},
		},
	}
}

// SetTools sets what the guest has installed; nil is defaultTools. Its Broken is a version that
// won't run once an update that keeps the old one installed it. With old it answers as a
// guest from before KindTools.
func (g *Guest) SetTools(t *agentproto.Tools, old bool) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.tools, g.oldAgent = t, old
}

// serveTools answers KindTools, and KindHarnessUpdate as the real guest does without npm: a
// moment later the version is installed. It answers KindHarnessKept too. Version 9.9.9 fails as npm does without a network.
func (g *Guest) serveTools(st net.Conn, br *bufio.Reader, kind string) error {
	g.mu.Lock()
	old := g.oldAgent
	g.mu.Unlock()
	if old {
		return agentproto.WriteJSONLine(st, agentproto.Error{Error: "unknown stream kind " + strconv.Quote(kind)})
	}
	if kind == agentproto.KindHarnessKept {
		return g.serveHarnessKept(st, br)
	}
	broken := ""
	if kind == agentproto.KindHarnessUpdate {
		var req agentproto.HarnessUpdate
		if err := agentproto.ReadJSONLine(br, &req); err != nil {
			return err
		}
		if !slices.Contains(agentproto.UpdatableHarnesses, req.Harness) || !agentproto.HarnessVersionPattern.MatchString(req.Version) {
			return agentproto.WriteJSONLine(st, agentproto.Error{Error: "not an update this guest takes"})
		}
		time.Sleep(400 * time.Millisecond)
		if req.Version == "9.9.9" {
			return agentproto.WriteJSONLine(st, agentproto.Error{Error: "npm install @anthropic-ai/claude-code@9.9.9: exit status 1: npm error code ECONNRESET"})
		}
		g.mu.Lock()
		t := defaultTools()
		if g.tools != nil {
			t = *g.tools
		}
		t.Harnesses = slices.Clone(t.Harnesses)
		for i := range t.Harnesses {
			if t.Harnesses[i].Harness == req.Harness {
				if g.kept == nil {
					g.kept = map[string]string{}
				}
				delete(g.kept, req.Harness)
				if req.Keep {
					g.kept[req.Harness] = t.Harnesses[i].Version
				}
				t.Harnesses[i].Version = req.Version
			}
		}
		g.tools = &t
		g.mu.Unlock()
		if req.Keep && t.Broken == req.Version {
			broken = req.Harness + " --version: exit code 1: no such module"
		}
	}
	g.mu.Lock()
	t := defaultTools()
	if g.tools != nil {
		t = *g.tools
	}
	g.mu.Unlock()
	t.Broken = broken
	return agentproto.WriteJSONLine(st, t)
}

// serveHarnessKept puts back the version an update kept, or forgets it.
func (g *Guest) serveHarnessKept(st net.Conn, br *bufio.Reader) error {
	var req agentproto.HarnessKept
	if err := agentproto.ReadJSONLine(br, &req); err != nil {
		return err
	}
	g.mu.Lock()
	version := g.kept[req.Harness]
	delete(g.kept, req.Harness)
	t := defaultTools()
	if g.tools != nil {
		t = *g.tools
	}
	t.Harnesses = slices.Clone(t.Harnesses)
	if req.Restore {
		for i := range t.Harnesses {
			if t.Harnesses[i].Harness == req.Harness && version != "" {
				t.Harnesses[i].Version = version
			}
		}
		g.tools = &t
	}
	g.mu.Unlock()
	if req.Restore && version == "" {
		return agentproto.WriteJSONLine(st, agentproto.Error{Error: "no version is kept"})
	}
	t.Broken = ""
	return agentproto.WriteJSONLine(st, t)
}

// SetDisks sets how full the guest's disks are; nil is the default, with plenty of room.
func (g *Guest) SetDisks(disks []agentproto.Disk) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.disks = slices.Clone(disks)
}

// disksLocked is how full the guest's disks are.
func (g *Guest) disksLocked() []agentproto.Disk {
	if g.disks != nil {
		return g.disks
	}
	return []agentproto.Disk{{Name: agentproto.DiskHome, Used: 1 << 30, Free: 3 << 30, Total: 4 << 30},
		{Name: agentproto.DiskWorkspace, Used: 2 << 30, Free: 18 << 30, Total: 20 << 30},
		{Name: agentproto.DiskDocker, Used: 5 << 30, Free: 15 << 30, Total: 20 << 30},
		{Name: agentproto.DiskRoot, Used: 1 << 30, Free: 3 << 30, Total: 4 << 30}}
}

// growRoot makes the guest's root disk total bytes large, the new room free.
func (g *Guest) growRoot(total int64) {
	g.mu.Lock()
	defer g.mu.Unlock()
	disks := slices.Clone(g.disksLocked())
	for i, d := range disks {
		if d.Name == agentproto.DiskRoot && total > d.Total {
			disks[i].Free, disks[i].Total = d.Free+total-d.Total, total
		}
	}
	g.disks = disks
}

// Connect makes an HTTP request to host:port through the gateway in the background, like
// a process in the sandbox would. The gateway holds it while the user decides.
func (g *Guest) Connect(host string, port int) {
	c := &Connection{Host: host, Port: port}
	g.mu.Lock()
	g.conns = append(g.conns, c)
	egress := g.egress
	g.mu.Unlock()
	go func() {
		status, body, err := request(egress, host, port)
		g.mu.Lock()
		defer g.mu.Unlock()
		c.Done, c.Status, c.Body = true, status, body
		if err != nil {
			c.Error = err.Error()
		}
	}()
}

// Call is a call the guest made to Studio, as `studio-agent mcp` forwards a tool call: the
// host answers it for the sandbox whose channel it came on.
type Call struct {
	ID     int             `json:"id"`
	Method string          `json:"method"`
	Params json.RawMessage `json:"params,omitempty"`
	Done   bool            `json:"done"`
	Result json.RawMessage `json:"result,omitempty"`
	Error  string          `json:"error,omitempty"`
}

// callTimeout is longer than Studio holds a call for an approval.
const callTimeout = 3 * time.Minute

// Call makes a call to Studio in the background, from chat's agent if chat isn't "". done is
// closed once it is answered.
func (g *Guest) Call(method string, params json.RawMessage, chat string) (id int, done <-chan struct{}) {
	g.mu.Lock()
	c := &Call{ID: len(g.calls), Method: method, Params: params}
	g.calls = append(g.calls, c)
	sess := g.sess
	g.mu.Unlock()
	ch := make(chan struct{})
	go func() {
		defer close(ch)
		reply, err := call(sess, agentproto.Call{Method: method, Params: params, Chat: chat})
		g.mu.Lock()
		defer g.mu.Unlock()
		c.Done, c.Result, c.Error = true, reply.Result, reply.Error
		if err != nil {
			c.Error = err.Error()
		}
	}()
	return c.ID, ch
}

// CallState returns a call the guest made.
func (g *Guest) CallState(id int) (Call, bool) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if id < 0 || id >= len(g.calls) {
		return Call{}, false
	}
	return *g.calls[id], true
}

// call sends one call over the guest's channel and reads Studio's reply.
func call(sess *yamux.Session, c agentproto.Call) (agentproto.CallReply, error) {
	var reply agentproto.CallReply
	if sess == nil || sess.IsClosed() {
		return reply, errors.New("not connected to Studio")
	}
	st, err := sess.Open()
	if err != nil {
		return reply, err
	}
	defer st.Close()
	st.SetDeadline(time.Now().Add(callTimeout))
	if err := agentproto.WriteJSONLine(st, agentproto.Header{Kind: agentproto.KindCall}); err != nil {
		return reply, err
	}
	if err := agentproto.WriteJSONLine(st, c); err != nil {
		return reply, err
	}
	err = agentproto.ReadJSONLineLimit(bufio.NewReader(st), &reply, agentproto.MaxCallLine)
	return reply, err
}

// request speaks SOCKS5 with the sandbox's gateway credentials, then HTTP/1.1.
func request(egress runtime.Egress, host string, port int) (int, string, error) {
	if egress.Proxy == "" {
		return 0, "", errors.New("the sandbox has no gateway")
	}
	c, err := net.DialTimeout("tcp", egress.Proxy, 5*time.Second)
	if err != nil {
		return 0, "", err
	}
	defer c.Close()
	// Longer than the gateway holds a connection for a decision.
	c.SetDeadline(time.Now().Add(90 * time.Second))
	user, pass := egress.User, os.Getenv(egress.PasswordEnv)
	if len(host) > 255 || len(user) > 255 || len(pass) > 255 {
		return 0, "", errors.New("name too long for SOCKS5")
	}
	msg := []byte{5, 1, 2, 1, byte(len(user))}
	msg = append(msg, user...)
	msg = append(msg, byte(len(pass)))
	msg = append(msg, pass...)
	msg = append(msg, 5, 1, 0, 3, byte(len(host)))
	msg = append(msg, host...)
	msg = binary.BigEndian.AppendUint16(msg, uint16(port))
	if _, err := c.Write(msg); err != nil {
		return 0, "", err
	}
	reply := make([]byte, 2+2+10)
	if _, err := io.ReadFull(c, reply); err != nil {
		return 0, "", fmt.Errorf("SOCKS5 handshake: %w", err)
	}
	if reply[1] != 2 || reply[3] != 0 || reply[5] != 0 {
		return 0, "", fmt.Errorf("SOCKS5 refused: % x", reply)
	}
	if _, err := fmt.Fprintf(c, "GET / HTTP/1.1\r\nHost: %s\r\nUser-Agent: e2e-guest\r\nConnection: close\r\n\r\n", host); err != nil {
		return 0, "", err
	}
	resp, err := http.ReadResponse(bufio.NewReader(c), nil)
	if err != nil {
		return 0, "", err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
	return resp.StatusCode, string(body), err
}

// State is what the control API reports about a guest.
type State struct {
	Connected bool              `json:"connected"`
	Configs   int               `json:"configs"`
	Env       map[string]string `json:"env"`
	CA        bool              `json:"ca"`
	HomeFiles []string          `json:"homeFiles"`
	// Live is what Studio last wrote of each file under ~/studio/live/, by path.
	Live       map[string]string    `json:"live"`
	Sessions   []agentproto.Session `json:"sessions"`
	Ports      []int                `json:"ports"`
	Connection []Connection         `json:"connections"`
	Calls      []Call               `json:"calls"`
	ACP        []ACPAgent           `json:"acp"`
	Clones     []string             `json:"clones"` // the folders repositories were cloned to
	// SystemFiles are the paths of the system files its last config carried, such as the
	// harnesses' MCP locks under /etc.
	SystemFiles []string  `json:"systemFiles"`
	MCP         []MCPCall `json:"mcp"`
	// MCPInstalls and MCPProcesses are a broker VM's installs and server processes (broker.go).
	MCPInstalls  []agentproto.MCPRecord `json:"mcpInstalls"`
	MCPProcesses []MCPProcess           `json:"mcpProcesses"`
	// MCPCompanions are a broker VM's companion programs (companion.go).
	MCPCompanions []CompanionProc `json:"mcpCompanions"`
	// Browser is the fake browser of a browser VM, once Studio drove it.
	Browser *BrowserState `json:"browser,omitempty"`
}

// State reports the guest's recorded state.
func (g *Guest) State() State {
	sessions := g.Sessions()
	env := g.Env()
	var browser *BrowserState
	if b, ok := g.BrowserState(); ok {
		browser = &b
	}
	agents := g.acpState()
	installs, procs := g.mcpState()
	g.mu.Lock()
	defer g.mu.Unlock()
	s := State{
		Connected: g.sess != nil && !g.sess.IsClosed(), Configs: g.configs, Env: env,
		CA: g.config != nil && strings.Contains(g.config.CA, "BEGIN CERTIFICATE"), HomeFiles: append([]string{}, g.home...), Live: maps.Clone(g.live),
		Sessions: sessions, Ports: slices.Clone(g.ports), Connection: []Connection{}, Calls: []Call{}, ACP: agents, Browser: browser,
		Clones: append([]string{}, g.clones...), SystemFiles: []string{}, MCP: []MCPCall{}, MCPInstalls: installs, MCPProcesses: procs,
		MCPCompanions: g.companionStateLocked(),
	}
	if g.config != nil {
		for _, f := range g.config.System {
			s.SystemFiles = append(s.SystemFiles, f.Path)
		}
	}
	for _, c := range g.mcp {
		s.MCP = append(s.MCP, *c)
	}
	for _, c := range g.conns {
		s.Connection = append(s.Connection, *c)
	}
	for _, c := range g.calls {
		s.Calls = append(s.Calls, *c)
	}
	return s
}
