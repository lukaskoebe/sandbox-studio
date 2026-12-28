// Package claudeacp is the agent side of the Agent Client Protocol for a chat with a Claude
// subscription: `studio-agent claude-acp` serves one session on stdio and runs Claude Code
// itself for its turns, `claude -p` with stream-json (docs/harnesses.md, "Chats (ACP)").
// Its output becomes ACP updates, and its permission prompts become Studio's approval cards
// (permission.go). The shim never holds the credential: the guest has the placeholder, and
// the gateway swaps it on the way to Anthropic.
package claudeacp

import (
	"bufio"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/lukaskoebe/sandbox-studio/internal/acp"
	"github.com/lukaskoebe/sandbox-studio/internal/version"
)

// PermissionTool is the tool Claude Code calls for permission prompts: the prompt tool of the
// plugin's permissions server, named mcp__plugin_<plugin>_<server>__<tool> (plugin.go).
const PermissionTool = "mcp__plugin_" + pluginName + "_" + permissionServer + "__" + promptTool

// SocketEnv names the variable that gives the permission server the path of the shim's socket.
const SocketEnv = "STUDIO_CLAUDE_PERMISSION_SOCKET"

const (
	pluginName       = "studio"
	permissionServer = "permissions"
	promptTool       = "prompt"
	agentName        = "studio-claude-acp"
	// codeResourceNotFound is ACP's error for a session the agent doesn't have.
	codeResourceNotFound = -32002
	// stopGrace is how long Claude Code gets to exit after SIGTERM before it is killed.
	stopGrace = 5 * time.Second
)

// Options are the shim's dependencies. The zero value runs the real binaries.
type Options struct {
	// Claude is the Claude Code binary. Default: $CLAUDE_CODE_EXECUTABLE, else "claude".
	Claude string
	// ClaudeEnv is added to the environment of every Claude Code process (tests use it).
	ClaudeEnv []string
	// Self is the binary the permission server runs from. Default: this executable.
	Self string
	// Log receives diagnostics and Claude Code's stderr. Default: os.Stderr.
	Log io.Writer
}

// Serve answers ACP requests read from in and writes replies and updates to out until in
// ends or ctx is done. It serves one session: a second session/new or session/resume is
// refused. When it returns, Claude Code has been stopped and the session's files removed.
func Serve(ctx context.Context, in io.Reader, out io.Writer, opts Options) error {
	if opts.Log == nil {
		opts.Log = os.Stderr
	}
	ctx, cancel := context.WithCancel(ctx)
	a := &agent{ctx: ctx, cancel: cancel, opts: opts, out: out, pending: map[int64]chan rpcMessage{}}
	defer a.shutdown()
	done := make(chan error, 1)
	go func() {
		done <- eachLine(in, func(line []byte) {
			var m rpcMessage
			if json.Unmarshal(line, &m) == nil {
				a.dispatch(m)
			}
		})
	}()
	select {
	case err := <-done:
		return err
	case <-ctx.Done():
		return ctx.Err()
	}
}

// rpcMessage is one JSON-RPC 2.0 message; ACP is newline-delimited JSON-RPC.
type rpcMessage struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method,omitempty"`
	Params  json.RawMessage `json:"params,omitempty"`
	Result  json.RawMessage `json:"result,omitempty"`
	Error   *rpcError       `json:"error,omitempty"`
}

type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

func (e *rpcError) Error() string { return e.Message }

// agent is the ACP agent on one stream.
type agent struct {
	ctx    context.Context
	cancel context.CancelFunc
	opts   Options
	out    io.Writer
	wmu    sync.Mutex // one line at a time

	mu      sync.Mutex // guards the fields below
	sess    *session
	nextID  int64
	pending map[int64]chan rpcMessage // requests to Studio, awaiting their replies
}

// shutdown ends the session and the agent's requests to Studio.
func (a *agent) shutdown() {
	a.cancel()
	a.mu.Lock()
	s := a.sess
	a.mu.Unlock()
	if s != nil {
		s.stop()
	}
}

func (a *agent) dispatch(m rpcMessage) {
	switch {
	case m.Method != "" && len(m.ID) > 0:
		go a.request(m)
	case m.Method != "":
		a.notification(m)
	case len(m.ID) > 0:
		a.response(m)
	}
}

// request answers one request from Studio.
func (a *agent) request(m rpcMessage) {
	result, rerr := a.handle(m)
	if rerr != nil {
		_ = a.write(rpcMessage{JSONRPC: "2.0", ID: m.ID, Error: rerr})
		return
	}
	a.reply(m.ID, result)
}

func (a *agent) handle(m rpcMessage) (any, *rpcError) {
	switch m.Method {
	case acp.MethodInitialize:
		return acp.InitializeResponse{
			ProtocolVersion: acp.ProtocolVersion,
			AgentCapabilities: acp.AgentCapabilities{
				PromptCapabilities:  acp.PromptCapabilities{Image: true, EmbeddedContext: true},
				SessionCapabilities: acp.SessionCapabilities{Resume: json.RawMessage("{}")},
			},
			AgentInfo: &acp.Implementation{Name: agentName, Version: version.Version},
			Meta:      steeringMeta(),
		}, nil
	case acp.MethodSessionNew:
		var req acp.NewSessionRequest
		if err := json.Unmarshal(m.Params, &req); err != nil {
			return nil, invalid(err)
		}
		id, err := newSessionID()
		if err != nil {
			return nil, internal(err)
		}
		if err := a.open(id, req.Cwd, req.MCPServers); err != nil {
			return nil, internal(err)
		}
		return acp.NewSessionResponse{SessionID: id}, nil
	case acp.MethodSessionResume:
		var req acp.LoadSessionRequest
		if err := json.Unmarshal(m.Params, &req); err != nil {
			return nil, invalid(err)
		}
		if !validSessionID(req.SessionID) {
			return nil, &rpcError{Code: acp.CodeInvalidParams, Message: "invalid session ID"}
		}
		if !transcriptExists(req.SessionID) {
			// Studio ends the chat when its session is gone.
			return nil, &rpcError{Code: codeResourceNotFound, Message: "Resource not found: session " + req.SessionID}
		}
		if err := a.open(req.SessionID, req.Cwd, req.MCPServers); err != nil {
			return nil, internal(err)
		}
		return struct{}{}, nil
	case acp.MethodSetConfigOption:
		var req acp.SetConfigOptionRequest
		if err := json.Unmarshal(m.Params, &req); err != nil {
			return nil, invalid(err)
		}
		if req.ConfigID != acp.ConfigModel && req.ConfigID != configEffort {
			return nil, &rpcError{Code: acp.CodeInvalidParams, Message: "unknown config option: " + req.ConfigID}
		}
		s := a.session(req.SessionID)
		if s == nil {
			return nil, &rpcError{Code: acp.CodeInvalidParams, Message: "unknown session"}
		}
		set := s.setModel
		if req.ConfigID == configEffort {
			set = s.setEffort
		}
		if err := set(req.Value); err != nil {
			return nil, &rpcError{Code: acp.CodeInvalidParams, Message: err.Error()}
		}
		return map[string]any{"configOptions": []any{}}, nil
	case acp.MethodSessionPrompt:
		var req acp.PromptRequest
		if err := json.Unmarshal(m.Params, &req); err != nil {
			return nil, invalid(err)
		}
		s := a.session(req.SessionID)
		if s == nil {
			return nil, &rpcError{Code: acp.CodeInvalidParams, Message: "unknown session"}
		}
		content, err := claudeContent(req.Prompt)
		if err != nil {
			return nil, &rpcError{Code: acp.CodeInvalidParams, Message: err.Error()}
		}
		resp, err := s.prompt(content)
		if err != nil {
			return nil, internal(err)
		}
		return resp, nil
	case acp.MethodSessionSteering:
		var req acp.SteerRequest
		if err := json.Unmarshal(m.Params, &req); err != nil {
			return nil, invalid(err)
		}
		s := a.session(req.SessionID)
		if s == nil {
			return nil, &rpcError{Code: acp.CodeInvalidParams, Message: "unknown session"}
		}
		if len(req.Prompt) == 0 {
			return nil, &rpcError{Code: acp.CodeInvalidParams, Message: "steer params require a non-empty prompt"}
		}
		content, err := claudeContent(req.Prompt)
		if err != nil {
			return nil, &rpcError{Code: acp.CodeInvalidParams, Message: err.Error()}
		}
		resp, err := s.steer(content)
		if err != nil {
			return nil, internal(err)
		}
		return resp, nil
	}
	return nil, &rpcError{Code: acp.CodeMethodNotFound, Message: "method not found: " + m.Method}
}

// steeringMeta advertises _session/steering, as claude-agent-acp does.
func steeringMeta() *acp.InitializeMeta {
	m := &acp.InitializeMeta{}
	m.Steering.Supported = true
	return m
}

func invalid(err error) *rpcError {
	return &rpcError{Code: acp.CodeInvalidParams, Message: err.Error()}
}

func internal(err error) *rpcError { return &rpcError{Code: acp.CodeInternal, Message: err.Error()} }

// notification handles session/cancel; the other notifications are ignored.
func (a *agent) notification(m rpcMessage) {
	if m.Method != acp.MethodSessionCancel {
		return
	}
	var req acp.SessionRequest
	if json.Unmarshal(m.Params, &req) != nil {
		return
	}
	if s := a.session(req.SessionID); s != nil {
		s.cancel()
	}
}

// response routes a reply to one of the agent's requests to Studio.
func (a *agent) response(m rpcMessage) {
	id, err := parseID(m.ID)
	if err != nil {
		return
	}
	a.mu.Lock()
	ch := a.pending[id]
	delete(a.pending, id)
	a.mu.Unlock()
	if ch != nil {
		ch <- m
	}
}

// call sends a request to Studio and waits for its reply or for ctx.
func (a *agent) call(ctx context.Context, method string, params any) (json.RawMessage, error) {
	p, err := json.Marshal(params)
	if err != nil {
		return nil, err
	}
	ch := make(chan rpcMessage, 1)
	a.mu.Lock()
	a.nextID++
	id := a.nextID
	a.pending[id] = ch
	a.mu.Unlock()
	forget := func() {
		a.mu.Lock()
		delete(a.pending, id)
		a.mu.Unlock()
	}
	if err := a.write(rpcMessage{JSONRPC: "2.0", ID: json.RawMessage(fmt.Sprint(id)), Method: method, Params: p}); err != nil {
		forget()
		return nil, err
	}
	select {
	case m := <-ch:
		if m.Error != nil {
			return nil, m.Error
		}
		return m.Result, nil
	case <-ctx.Done():
		forget()
		return nil, ctx.Err()
	}
}

// reply writes a successful response.
func (a *agent) reply(id json.RawMessage, result any) {
	b, err := json.Marshal(result)
	if err != nil {
		_ = a.write(rpcMessage{JSONRPC: "2.0", ID: id, Error: internal(err)})
		return
	}
	_ = a.write(rpcMessage{JSONRPC: "2.0", ID: id, Result: b})
}

// write sends one message. A failed write means Studio has gone, and nothing else can be
// sent to it either, so the error is only returned to the callers that can use it.
func (a *agent) write(m rpcMessage) error {
	m.JSONRPC = "2.0"
	b, err := json.Marshal(m)
	if err != nil {
		return err
	}
	a.wmu.Lock()
	defer a.wmu.Unlock()
	_, err = a.out.Write(append(b, '\n'))
	return err
}

func (a *agent) session(id string) *session {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.sess == nil || a.sess.id != id {
		return nil
	}
	return a.sess
}

// open creates the session with its run directory, plugin and permission socket.
func (a *agent) open(id, cwd string, servers []acp.MCPServer) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.sess != nil {
		return errors.New("the agent serves one session")
	}
	if !filepath.IsAbs(cwd) {
		return fmt.Errorf("the working directory %q is not absolute", cwd)
	}
	self := a.opts.Self
	if self == "" {
		exe, err := os.Executable()
		if err != nil {
			return err
		}
		self = selfPath(exe)
	}
	s, err := newSession(a, id, cwd, self, servers)
	if err != nil {
		return err
	}
	a.sess = s
	return nil
}

// claudeBinary is the Claude Code binary the session runs.
func (a *agent) claudeBinary() string {
	if a.opts.Claude != "" {
		return a.opts.Claude
	}
	if p := os.Getenv("CLAUDE_CODE_EXECUTABLE"); p != "" {
		return p
	}
	return "claude"
}

// session is the agent's one ACP session, which runs Claude Code for its turns.
type session struct {
	a      *agent
	id     string
	cwd    string
	dir    string       // the run directory, private to this agent
	plugin string       // the plugin Claude Code loads with --plugin-dir
	socket net.Listener // where the permission server asks
	// allowed are the tools Claude Code runs without asking: the MCP tools of Studio's own
	// servers, which decide what the teammate may do (the permissions server is asked about).
	allowed []string

	mu    sync.Mutex // guards proc, turn, cycle, model, asking, their fields, and the context
	proc  *process   // the running Claude Code process, if any
	turn  *turn      // the prompt being answered, if any
	cycle *cycle     // the model cycle Claude Code runs on its own, if any
	model string     // what --model Claude Code runs with; empty for the settings' model
	named bool       // a model was asked for, if only the settings' own: a resumed session goes on that one
	// effort is what --effort Claude Code runs with; empty for the settings' or the model's own.
	effort string
	// asking counts the permission requests waiting on Studio: a message steered in meanwhile
	// waits for the answer rather than interrupting the tool call that asked.
	asking int
	// background are the tasks Claude Code runs in the background, by ID: commands run with
	// run_in_background and background agents, from its background_tasks_changed. Ending the
	// process ends them, so the shim only does that when asked to stop.
	background map[string]string
	// taskRuns is what each task that started runs, by its ID (taskStarted).
	taskRuns map[string]string
	// controls wait for the answers to the control requests sent, by request ID.
	controls map[string]chan controlResponse
	// context is what the conversation holds, as claude-agent-acp reports it: the tokens of the
	// last top-level assistant message (or what a compaction left), the model it came from,
	// and the model's window from the last result.
	context struct {
		used   int64
		model  string
		window int64
	}
}

// turn is a prompt being answered.
type turn struct {
	prompt    string // the uuid of the prompt's message
	cancelled bool   // set by cancel; guarded by session.mu
	done      chan turnResult
	// steers are the uuids of the messages steered into the turn that no result has answered
	// yet. While one is open, a result is that of the cycle the message interrupted, and the
	// turn goes on; guarded by session.mu.
	steers map[string]bool
}

// names says whether a cycle's init or result names one of the turn's messages. Called with
// session.mu held.
func (t *turn) names(m streamMessage) bool {
	for _, id := range m.answered() {
		if id == t.prompt || t.steers[id] {
			return true
		}
	}
	return false
}

// cycle is a model cycle Claude Code starts on its own, with no message to answer: the
// follow-up once a command that a steered message moved to the background finishes, for one.
// Its result answers no prompt, so it ends no turn, and Studio learns of it as an async task of
// the turn type, as claude-agent-acp tells a client of the AIR extension.
type cycle struct {
	id        string
	cancelled bool // set by cancel; guarded by session.mu
}

// turnResult ends a turn: its response, or the error the prompt returns.
type turnResult struct {
	resp acp.PromptResponse
	err  error
}

// agentPath is where studio-agent runs in a computer. Claude Code's managed settings allow
// the permission server by that exact command when Studio gives the computer MCP servers
// (docs/mcp.md), so the plugin names it so when exe is that file.
const agentPath = "/opt/studio/bin/studio-agent"

func selfPath(exe string) string {
	a, err := os.Stat(agentPath)
	if err != nil {
		return exe
	}
	if b, err := os.Stat(exe); err == nil && os.SameFile(a, b) {
		return agentPath
	}
	return exe
}

func newSession(a *agent, id, cwd, self string, servers []acp.MCPServer) (*session, error) {
	dir, err := os.MkdirTemp("", "studio-claude-")
	if err != nil {
		return nil, err
	}
	fail := func(err error) (*session, error) {
		os.RemoveAll(dir)
		return nil, err
	}
	sock := filepath.Join(dir, "permission.sock")
	ln, err := net.Listen("unix", sock)
	if err != nil {
		return fail(err)
	}
	if err := os.Chmod(sock, 0o600); err != nil {
		ln.Close()
		return fail(err)
	}
	plugin := filepath.Join(dir, "plugin")
	if err := writePlugin(plugin, sock, self, servers); err != nil {
		ln.Close()
		return fail(err)
	}
	s := &session{a: a, id: id, cwd: cwd, dir: dir, plugin: plugin, socket: ln}
	for _, srv := range servers {
		s.allowed = append(s.allowed, "mcp__plugin_"+pluginName+"_"+srv.Name+"__*")
	}
	go s.acceptPermissions(ln)
	return s, nil
}

// stop ends the session's Claude Code process, if it runs, and removes its files.
func (s *session) stop() {
	s.mu.Lock()
	p := s.proc
	s.mu.Unlock()
	if p != nil {
		p.stdin.Close()
		p.terminate()
		<-p.exited
	}
	s.socket.Close()
	os.RemoveAll(s.dir)
}

// prompt sends one user message to the session's Claude Code process, starting the process
// if it isn't running, and returns when the turn ends.
func (s *session) prompt(content []any) (acp.PromptResponse, error) {
	s.mu.Lock()
	if s.turn != nil {
		s.mu.Unlock()
		return acp.PromptResponse{}, errors.New("the agent is still working on the last request")
	}
	p := s.proc
	if p == nil {
		var err error
		if p, err = s.start(); err != nil {
			s.mu.Unlock()
			return acp.PromptResponse{}, err
		}
		s.proc = p
	}
	id, err := newSessionID()
	if err != nil {
		s.mu.Unlock()
		return acp.PromptResponse{}, err
	}
	t := &turn{prompt: id, done: make(chan turnResult, 1)}
	s.turn = t
	s.mu.Unlock()
	msg, err := s.userMessage(content, id, "")
	if err == nil {
		err = p.write(msg)
	}
	if err != nil {
		p.terminate() // its exit ends the turn with an error
	}
	r := <-t.done
	return r.resp, r.err
}

// steer puts a message into the running turn, as claude-agent-acp does with the Agent SDK:
// Claude Code takes a user message at priority "now" at once, interrupting the model's
// generation or moving a running tool to the background, and one at "later" once the open
// permission request is answered. The interrupted cycle ends with a result of its own, which
// doesn't end the turn: the result that names the message does. With no turn running, the
// message is left to Studio, which sends it as the next prompt.
func (s *session) steer(content []any) (acp.SteerResponse, error) {
	id, err := newSessionID() // a version 4 UUID, which Claude Code takes as a message's
	if err != nil {
		return acp.SteerResponse{}, err
	}
	s.mu.Lock()
	t, p := s.turn, s.proc
	if t == nil || p == nil || t.cancelled {
		s.mu.Unlock()
		return acp.SteerResponse{Outcome: acp.SteerPromptRequired, Reason: "noRunningTurn"}, nil
	}
	priority := "now"
	if s.asking > 0 {
		priority = "later"
	}
	// Marked before it is written, so the result of the cycle it interrupts can't end the turn.
	if t.steers == nil {
		t.steers = map[string]bool{}
	}
	t.steers[id] = true
	s.mu.Unlock()
	msg, err := s.userMessage(content, id, priority)
	if err == nil {
		err = p.write(msg)
	}
	if err != nil {
		s.mu.Lock()
		delete(t.steers, id)
		s.mu.Unlock()
		return acp.SteerResponse{}, err
	}
	return acp.SteerResponse{Outcome: acp.SteerInjected}, nil
}

// userMessage is a line of Claude Code's stream-json input with the user's content, stamped
// with id, or a new uuid, which the results that answer it name.
func (s *session) userMessage(content []any, id, priority string) ([]byte, error) {
	if id == "" {
		var err error
		if id, err = newSessionID(); err != nil {
			return nil, err
		}
	}
	return json.Marshal(userMessage{Type: "user", Message: userBody{Role: "user", Content: content},
		SessionID: s.id, UUID: id, Priority: priority, Origin: &messageOrigin{Kind: "human"}})
}

// setModel runs the session's next turns on model, "default" being the settings' own. A running
// Claude Code takes it with a set_model control request, so its background work goes on; one
// too old for that stops once it waits for a prompt, and the next prompt resumes the session
// in a new one; a running turn ends on the model it started with.
func (s *session) setModel(model string) error {
	if model == "default" {
		model = ""
	}
	if model != "" && (strings.HasPrefix(model, "-") || strings.ContainsAny(model, " \t\n")) {
		return errors.New("invalid model")
	}
	s.mu.Lock()
	changed := s.model != model || !s.named
	s.model, s.named = model, true
	p := s.proc
	s.mu.Unlock()
	if !changed || p == nil {
		return nil
	}
	var to any // null: the settings' model
	if model != "" {
		to = model
	}
	err := s.control(p, map[string]any{"subtype": "set_model", "model": to})
	if err == nil {
		return nil
	}
	fmt.Fprintf(s.a.opts.Log, "claude-acp: set_model: %v; restarting Claude Code on it\n", err)
	s.restartIdle(p)
	return nil
}

// configEffort is the config option of the thinking level, as claude-agent-acp names it.
const configEffort = "effort"

// setEffort runs the session's next turns with the thinking level effort, "default" being the
// settings' or the model's own. A running Claude Code takes it as a setting of the session, which
// lowers a level its model lacks to one it has; one that refuses, or that was started with
// another level to go back from, starts again once it waits for a prompt, as with setModel.
func (s *session) setEffort(effort string) error {
	if effort == "default" {
		effort = ""
	} else if !slices.Contains([]string{"low", "medium", "high", "xhigh", "max"}, effort) {
		return errors.New("unknown effort level")
	}
	s.mu.Lock()
	changed := s.effort != effort
	s.effort = effort
	p := s.proc
	s.mu.Unlock()
	if !changed || p == nil {
		return nil
	}
	var to any // null: the settings' level
	if effort != "" {
		to = effort
	}
	if effort != "" || !slices.Contains(p.cmd.Args, "--effort") {
		err := s.control(p, map[string]any{"subtype": "apply_flag_settings", "settings": map[string]any{"effortLevel": to}})
		if err == nil {
			return nil
		}
		fmt.Fprintf(s.a.opts.Log, "claude-acp: apply_flag_settings: %v; restarting Claude Code on it\n", err)
	}
	s.restartIdle(p)
	return nil
}

// restartIdle stops p unless a turn runs: the next prompt resumes the session in a new process.
func (s *session) restartIdle(p *process) {
	s.mu.Lock()
	idle := s.turn == nil
	s.mu.Unlock()
	if idle {
		p.stdin.Close()
		p.terminate()
		<-p.exited
	}
}

// controlTimeout is how long a control request waits for Claude Code's answer.
var controlTimeout = 10 * time.Second

// controlResponse is Claude Code's answer to a control request.
type controlResponse struct {
	Subtype   string `json:"subtype"`
	RequestID string `json:"request_id"`
	Error     string `json:"error"`
}

// control sends Claude Code a control request and waits for its answer.
func (s *session) control(p *process, request map[string]any) error {
	id, err := newSessionID()
	if err != nil {
		return err
	}
	reply := make(chan controlResponse, 1)
	s.mu.Lock()
	if s.controls == nil {
		s.controls = map[string]chan controlResponse{}
	}
	s.controls[id] = reply
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		delete(s.controls, id)
		s.mu.Unlock()
	}()
	line, err := json.Marshal(map[string]any{"type": "control_request", "request_id": id, "request": request})
	if err != nil {
		return err
	}
	if err := p.write(line); err != nil {
		return err
	}
	select {
	case r := <-reply:
		if r.Subtype != "success" {
			return fmt.Errorf("claude code refused: %s", r.Error)
		}
		return nil
	case <-p.exited:
		return errors.New("claude code ended")
	case <-time.After(controlTimeout):
		return errors.New("no answer from claude code")
	}
}

// answer hands a control response to the request that waits for it.
func (s *session) answer(raw json.RawMessage) {
	var r controlResponse
	if json.Unmarshal(raw, &r) != nil {
		return
	}
	s.mu.Lock()
	reply := s.controls[r.RequestID]
	s.mu.Unlock()
	if reply != nil {
		select {
		case reply <- r:
		default:
		}
	}
}

// cancel ends the running turn and the cycle Claude Code runs on its own. Claude Code is
// stopped, and the next prompt resumes the session in a new process: Claude Code
// leaves an interrupted turn as it is on resume.
func (s *session) cancel() {
	s.mu.Lock()
	t, c, p := s.turn, s.cycle, s.proc
	if t != nil {
		t.cancelled = true
	}
	if c != nil {
		c.cancelled = true
	}
	s.mu.Unlock()
	if (t != nil || c != nil) && p != nil {
		p.terminate()
	}
}

// start runs Claude Code for the session with s.mu held. The first run creates the session
// with its ID; later runs resume it, once its transcript exists.
func (s *session) start() (*process, error) {
	args := []string{
		"-p", "--input-format", "stream-json", "--output-format", "stream-json", "--verbose",
		"--include-partial-messages",
		// The VM is the sandbox, as in the TUI: tools run without asking. The prompt tool
		// still gets what Claude Code asks about in every mode, such as AskUserQuestion.
		"--permission-mode", "bypassPermissions",
		"--permission-prompt-tool", PermissionTool,
		"--plugin-dir", s.plugin,
	}
	resume := transcriptExists(s.id)
	if resume {
		args = append(args, "--resume", s.id)
	} else {
		args = append(args, "--session-id", s.id)
	}
	if s.model != "" {
		args = append(args, "--model", s.model)
	} else if resume && s.named {
		// Without a name a resumed session stays on the model it ran on last.
		args = append(args, "--model", "default")
	}
	if s.effort != "" {
		args = append(args, "--effort", s.effort)
	}
	if len(s.allowed) > 0 {
		// Last, since this flag takes a list of values.
		args = append(append(args, "--allowedTools"), s.allowed...)
	}
	cmd := exec.Command(s.a.claudeBinary(), args...)
	cmd.Dir = s.cwd
	cmd.Env = append(os.Environ(), s.a.opts.ClaudeEnv...)
	cmd.Stderr = s.a.opts.Log
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		return nil, fmt.Errorf("start claude: %w", err)
	}
	p := &process{cmd: cmd, stdin: stdin, exited: make(chan struct{}), mapper: newMapper()}
	go s.read(p, stdout)
	return p, nil
}

// read maps the process's output until it ends, then reaps the process and ends its turn.
func (s *session) read(p *process, out io.Reader) {
	readErr := eachLine(out, func(line []byte) {
		var m streamMessage
		if json.Unmarshal(line, &m) == nil {
			s.handle(p, m)
		}
	})
	if readErr != nil {
		_, _ = io.Copy(io.Discard, out) // let the process finish writing
	}
	err := p.cmd.Wait()
	if err == nil {
		err = readErr
	}
	s.exited(p, err)
	close(p.exited)
}

// maxLine bounds a line the shim reads: a prompt from the host carries its attachments, up
// to 15 MiB through the API, and Claude Code's output can hold a large tool result.
const maxLine = 32 << 20

// eachLine calls fn with each line of r until r ends, which is a nil error. A line over
// maxLine is skipped: one message lost, rather than every message after it.
func eachLine(r io.Reader, fn func(line []byte)) error {
	br := bufio.NewReaderSize(r, 64<<10)
	for {
		line, err := acp.ReadLine(br, maxLine)
		switch {
		case errors.Is(err, acp.ErrLineTooLong):
		case errors.Is(err, io.EOF):
			return nil
		case err != nil:
			return err
		default:
			fn(line)
		}
	}
}

// handle maps one message of the process to updates and, for its result, ends the turn.
// Messages of subagents (parent_tool_use_id set) aren't shown.
func (s *session) handle(p *process, m streamMessage) {
	if m.ParentToolUseID != nil {
		// What a subagent runs may go on in the background, though.
		if m.Type == "assistant" {
			p.mapper.note(m.Message)
		}
		return
	}
	switch m.Type {
	case "system":
		s.system(p, m)
	case "stream_event":
		s.updates(p.mapper.stream(m.Event))
	case "assistant":
		s.measure(m.Message)
		s.updates(p.mapper.assistant(m.Message))
	case "user":
		s.updates(p.mapper.user(m.Message))
	case "result":
		s.result(m)
	case "control_response":
		s.answer(m.Response)
	}
}

func (s *session) system(p *process, m streamMessage) {
	switch m.Subtype {
	case "init":
		for _, srv := range m.MCPServers {
			if srv.Status != "connected" {
				fmt.Fprintf(s.a.opts.Log, "claude-acp: MCP server %s is %s\n", srv.Name, srv.Status)
			}
		}
		s.begin(m)
	case "compact_boundary":
		// The summary is what the context holds now; without a count, the next message tells.
		var used int64
		if m.CompactMetadata != nil && m.CompactMetadata.PostTokens != nil {
			used = *m.CompactMetadata.PostTokens
		}
		s.mu.Lock()
		s.context.used = used
		s.mu.Unlock()
		s.updates([]acp.SessionUpdate{{Kind: acp.UpdateCompaction, Status: "completed"}})
	case "task_started":
		s.taskStarted(m.TaskID, firstNonEmpty(p.mapper.runs[m.ToolUseID], m.Prompt))
	case "background_tasks_changed":
		s.backgroundTasks(m.Tasks)
	}
}

// backgroundTask is one of the tasks a background_tasks_changed lists: all that run.
type backgroundTask struct {
	TaskID      string `json:"task_id"`
	TaskType    string `json:"task_type"`
	Description string `json:"description"`
}

// backgroundTasks reports the tasks that started and ended since the last list, as async
// tasks of the background type: Studio keeps a chat's agent running while one runs.
func (s *session) backgroundTasks(tasks []backgroundTask) {
	now := map[string]string{}
	for _, t := range tasks {
		if t.TaskID != "" {
			now[t.TaskID] = firstNonEmpty(t.Description, t.TaskType)
		}
	}
	s.mu.Lock()
	before := s.background
	s.background = now
	runs := map[string]string{}
	for id := range now {
		runs[id] = s.taskRuns[id]
	}
	for id := range before {
		if _, ok := now[id]; !ok {
			delete(s.taskRuns, id)
		}
	}
	s.mu.Unlock()
	var out []acp.SessionUpdate
	for id, name := range now {
		if _, ok := before[id]; !ok {
			out = append(out, acp.SessionUpdate{Kind: acp.UpdateAsyncTaskSpawned, AsyncTaskID: id, TaskType: acp.TaskBackground, Name: name, Description: runs[id]})
		}
	}
	for id := range before {
		if _, ok := now[id]; !ok {
			out = append(out, acp.SessionUpdate{Kind: acp.UpdateAsyncTaskState, AsyncTaskID: id, TaskType: acp.TaskBackground, State: acp.TaskCompleted})
		}
	}
	s.updates(out)
}

// maxTaskRuns bounds the tasks taskRuns holds: those in the foreground are never listed as ended.
const maxTaskRuns = 500

// taskStarted notes what the task id runs: a command, or what a subagent was asked. Claude Code
// lists a background task before or after it says that it started.
func (s *session) taskStarted(id, runs string) {
	if id == "" || runs == "" {
		return
	}
	runs = clip(runs, 2000)
	s.mu.Lock()
	if s.taskRuns == nil || len(s.taskRuns) >= maxTaskRuns {
		s.taskRuns = map[string]string{}
	}
	s.taskRuns[id] = runs
	_, listed := s.background[id]
	s.mu.Unlock()
	if listed {
		s.updates([]acp.SessionUpdate{{Kind: acp.UpdateAsyncTaskState, AsyncTaskID: id, TaskType: acp.TaskBackground, State: acp.TaskRunning, Description: runs}})
	}
}

// begin notes the init of a model cycle. One that starts while no turn runs and names no
// message to answer is Claude Code's own (see cycle); a prompt sent meanwhile waits for it to
// end. A cycle that names one ends a cycle of its own whose result never came.
func (s *session) begin(m streamMessage) {
	named := len(m.answered()) > 0
	s.mu.Lock()
	var ended, started *cycle
	if named {
		ended, s.cycle = s.cycle, nil
	} else if s.turn == nil && s.cycle == nil {
		if id, err := newSessionID(); err == nil {
			started = &cycle{id: "autonomous-turn-" + id}
			s.cycle = started
		}
	}
	s.mu.Unlock()
	if ended != nil {
		s.updates([]acp.SessionUpdate{cycleEnded(ended, acp.TaskCompleted, "")})
	}
	if started != nil {
		s.updates([]acp.SessionUpdate{{Kind: acp.UpdateAsyncTaskSpawned, AsyncTaskID: started.id, TaskType: acp.TaskTurn,
			Name: "Claude is working", Description: "Claude Code started a turn without a prompt."}})
	}
}

// cycleEnded is the update that ends the async task of a cycle, in state.
func cycleEnded(c *cycle, state, summary string) acp.SessionUpdate {
	return acp.SessionUpdate{Kind: acp.UpdateAsyncTaskState, AsyncTaskID: c.id, State: state, Summary: acp.StringOnly(summary)}
}

// measure keeps how full the context is after a top-level assistant message. Claude Code's
// own banners (model "<synthetic>") carry no usage and don't count.
func (s *session) measure(raw json.RawMessage) {
	var msg struct {
		Model string `json:"model"`
		Usage *struct {
			Input       int64 `json:"input_tokens"`
			Output      int64 `json:"output_tokens"`
			CacheRead   int64 `json:"cache_read_input_tokens"`
			CacheCreate int64 `json:"cache_creation_input_tokens"`
		} `json:"usage"`
	}
	if json.Unmarshal(raw, &msg) != nil || msg.Usage == nil || msg.Model == "<synthetic>" {
		return
	}
	u := msg.Usage
	s.mu.Lock()
	s.context.used = u.Input + u.Output + u.CacheRead + u.CacheCreate
	s.context.model = msg.Model
	s.mu.Unlock()
}

// usage is the usage_update for a result: the cost so far, and how full the context is once
// the result names the model's window.
func (s *session) usage(m streamMessage) (acp.SessionUpdate, bool) {
	u := acp.SessionUpdate{Kind: acp.UpdateUsage}
	if m.TotalCostUSD != nil {
		if cost, err := json.Marshal(map[string]any{"amount": *m.TotalCostUSD, "currency": "USD"}); err == nil {
			u.Cost = cost
		}
	}
	s.mu.Lock()
	if w := m.ModelUsage[s.context.model].ContextWindow; w > 0 {
		s.context.window = w
	} else if len(m.ModelUsage) == 1 {
		for _, mu := range m.ModelUsage {
			if mu.ContextWindow > 0 {
				s.context.window = mu.ContextWindow
			}
		}
	}
	if s.context.window > 0 {
		used, window := s.context.used, s.context.window
		u.Used, u.Size = &used, &window
	}
	s.mu.Unlock()
	return u, u.Cost != nil || u.Size != nil
}

// result ends the running turn with what Claude Code reported, unless a message steered into
// the turn hasn't been answered yet: then it is the result of the cycle that message
// interrupted, and the turn goes on. The result of a cycle Claude Code started on its own ends
// that cycle, and the turn only if the cycle took one of its messages in.
func (s *session) result(m streamMessage) {
	s.mu.Lock()
	t, c := s.turn, s.cycle
	cycleCancelled := c != nil && c.cancelled
	if c != nil {
		s.cycle = nil
		if t != nil && !t.cancelled && !t.names(m) {
			t = nil
		}
	}
	if t != nil && !t.cancelled && len(t.steers) > 0 {
		for _, id := range m.answered() {
			delete(t.steers, id)
		}
		if len(t.steers) > 0 {
			t = nil
		}
	}
	if t != nil {
		s.turn = nil
	}
	cancelled := t != nil && t.cancelled
	s.mu.Unlock()
	if u, ok := s.usage(m); ok {
		s.updates([]acp.SessionUpdate{u})
	}
	if c != nil {
		switch {
		case cycleCancelled:
			s.updates([]acp.SessionUpdate{cycleEnded(c, acp.TaskStopped, "")})
		case m.IsError || strings.HasPrefix(m.Subtype, "error"):
			s.updates([]acp.SessionUpdate{cycleEnded(c, acp.TaskFailed, resultError(m))})
		default:
			s.updates([]acp.SessionUpdate{cycleEnded(c, acp.TaskCompleted, "")})
		}
	}
	if t != nil {
		t.done <- finishTurn(m, cancelled)
	}
}

// finishTurn is the prompt's outcome for a result message.
func finishTurn(m streamMessage, cancelled bool) turnResult {
	switch {
	case cancelled:
		return turnResult{resp: acp.PromptResponse{StopReason: acp.StopCancelled}}
	case m.Subtype == "error_max_turns":
		return turnResult{resp: acp.PromptResponse{StopReason: acp.StopMaxTurnRequests, Usage: m.Usage}}
	case m.IsError || strings.HasPrefix(m.Subtype, "error"):
		return turnResult{err: errors.New(resultError(m))}
	}
	stop := acp.StopEndTurn
	switch m.StopReason {
	case "max_tokens":
		stop = acp.StopMaxTokens
	case "refusal":
		stop = acp.StopRefusal
	}
	return turnResult{resp: acp.PromptResponse{StopReason: stop, Usage: m.Usage}}
}

// resultError is what a failed result says.
func resultError(m streamMessage) string {
	var text string
	if json.Unmarshal(m.Result, &text) == nil && text != "" {
		return text
	}
	var errs []string
	if json.Unmarshal(m.Errors, &errs) == nil && len(errs) > 0 {
		return strings.Join(errs, "; ")
	}
	if m.Subtype != "" {
		return "claude reported " + m.Subtype
	}
	return "claude reported an error"
}

// exited ends the turn and the cycle of a process that exited. A cancelled one ends
// cancelled or stopped.
func (s *session) exited(p *process, err error) {
	s.mu.Lock()
	if s.proc == p {
		s.proc = nil
	}
	current := s.proc == nil // no newer process runs, whose tasks these would be
	t, c := s.turn, s.cycle
	s.turn, s.cycle = nil, nil
	s.mu.Unlock()
	if current {
		// The process took its background tasks with it.
		s.backgroundTasks(nil)
	}
	s.mu.Lock()
	turnCancelled := t != nil && t.cancelled
	cycleCancelled := c != nil && c.cancelled
	s.mu.Unlock()
	msg := "claude stopped before the turn ended"
	if err != nil {
		msg += ": " + err.Error()
	}
	switch {
	case cycleCancelled:
		s.updates([]acp.SessionUpdate{cycleEnded(c, acp.TaskStopped, "")})
	case c != nil:
		s.updates([]acp.SessionUpdate{cycleEnded(c, acp.TaskFailed, msg)})
	}
	switch {
	case t == nil:
	case turnCancelled:
		t.done <- turnResult{resp: acp.PromptResponse{StopReason: acp.StopCancelled}}
	default:
		t.done <- turnResult{err: errors.New(msg)}
	}
}

// updates sends session updates for the session.
func (s *session) updates(us []acp.SessionUpdate) {
	for _, u := range us {
		params, err := json.Marshal(acp.SessionNotification{SessionID: s.id, Update: u})
		if err != nil {
			continue
		}
		_ = s.a.write(rpcMessage{JSONRPC: "2.0", Method: acp.MethodSessionUpdate, Params: params})
	}
}

// process is one running Claude Code process of the session.
type process struct {
	cmd    *exec.Cmd
	stdin  io.WriteCloser
	wmu    sync.Mutex
	exited chan struct{} // closed once the process is reaped and its turn ended
	mapper *mapper       // maps this process's output; only its reader uses it
}

// write sends one user message, a line of stream-json, to the process.
func (p *process) write(line []byte) error {
	p.wmu.Lock()
	defer p.wmu.Unlock()
	_, err := p.stdin.Write(append(line, '\n'))
	return err
}

// terminate asks the process to stop, and kills it if it hasn't exited after stopGrace.
// Where SIGTERM isn't available, the process is killed at once.
func (p *process) terminate() {
	if err := p.cmd.Process.Signal(syscall.SIGTERM); err != nil {
		p.cmd.Process.Kill()
	}
	go func() {
		t := time.NewTimer(stopGrace)
		defer t.Stop()
		select {
		case <-p.exited:
		case <-t.C:
			p.cmd.Process.Kill()
		}
	}()
}

// userMessage is one user message in Claude Code's stream-json input, as the Agent SDK writes
// it. Priority is set on a message steered into a running turn.
type userMessage struct {
	Type            string         `json:"type"`
	Message         userBody       `json:"message"`
	SessionID       string         `json:"session_id"`
	ParentToolUseID *string        `json:"parent_tool_use_id"`
	UUID            string         `json:"uuid,omitempty"`
	Priority        string         `json:"priority,omitempty"`
	Origin          *messageOrigin `json:"origin,omitempty"`
}

// messageOrigin says who wrote a message: the user's own, relayed by Studio.
type messageOrigin struct {
	Kind string `json:"kind"`
}

type userBody struct {
	Role    string `json:"role"`
	Content []any  `json:"content"`
}

var sessionIDPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9-]{0,63}$`)

func validSessionID(id string) bool { return sessionIDPattern.MatchString(id) }

// newSessionID returns a random version 4 UUID, which Claude Code takes as a session ID.
func newSessionID() (string, error) {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	b[6] = b[6]&0x0f | 0x40
	b[8] = b[8]&0x3f | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:]), nil
}

// transcriptExists reports whether Claude Code has a transcript of the session, which is
// where --resume finds it: <config dir>/projects/<project>/<session>.jsonl.
func transcriptExists(id string) bool {
	dir := os.Getenv("CLAUDE_CONFIG_DIR")
	if dir == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return false
		}
		dir = filepath.Join(home, ".claude")
	}
	projects, err := os.ReadDir(filepath.Join(dir, "projects"))
	if err != nil {
		return false
	}
	for _, p := range projects {
		if _, err := os.Stat(filepath.Join(dir, "projects", p.Name(), id+".jsonl")); err == nil {
			return true
		}
	}
	return false
}

func parseID(raw json.RawMessage) (int64, error) {
	var id int64
	err := json.Unmarshal(raw, &id)
	return id, err
}
