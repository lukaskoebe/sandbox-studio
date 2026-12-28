package claudeacp

// The tests drive the shim as an ACP client (acp.Conn) and run Claude Code as a fake: the
// test binary re-executed with roleEnv=claude. The fake prints the stream-json of the
// fixtures in testdata, which are written from Claude Code's documentation, not recorded
// from a live run, and it asks the real permissions server about the tool calls a prompt
// asks for. No real claude runs, and no model is called.

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/lukaskoebe/sandbox-studio/internal/acp"
)

const (
	roleEnv = "CLAUDEACP_TEST_ROLE" // "claude" for the fake, "permission" for the permissions server
	argvEnv = "CLAUDEACP_TEST_ARGV" // the file the fake records each start's arguments in
	dataEnv = "CLAUDEACP_TEST_DATA" // the directory of the fixtures
	// testToolID and testBashInput are what doc-tool-use.jsonl's tool call carries.
	testToolID    = "toolu_doc_1"
	testBashInput = `{"command":"echo hi","description":"Say hi"}`
	testTimeout   = 20 * time.Second
)

func TestMain(m *testing.M) {
	switch os.Getenv(roleEnv) {
	case "claude":
		fakeClaude()
		os.Exit(0)
	case "permission":
		if err := ServePermission(context.Background(), os.Stdin, os.Stdout, os.Getenv(SocketEnv)); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		os.Exit(0)
	}
	os.Exit(m.Run())
}

// fakeClaude is Claude Code for the tests. A prompt starting with "say" gets the text
// fixture, "run" asks about a Bash call and "ask" about a question, "wait" streams until it
// is stopped, and "hold" streams until a message is steered in, which interrupts it. "later"
// is answered, and then Claude Code starts a cycle of its own, as when a command a steered
// message moved to the background finishes: the cycle writes, waits for the next message, and
// ends before that message is answered; "later, wait" leaves the cycle running instead. Every
// result of a prompt names the messages it answers by their uuids, and each line read is
// recorded in the argv file + ".in".
func fakeClaude() {
	args := os.Args[1:]
	if path := os.Getenv(argvEnv); path != "" {
		if f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600); err == nil {
			exitOn(json.NewEncoder(f).Encode(args))
			f.Close()
		}
	}
	session := flagOf(args, "--session-id")
	if session == "" {
		session = flagOf(args, "--resume")
	}
	servers := pluginServers(flagOf(args, "--plugin-dir"))
	emit := func(fixture string, replace ...string) {
		b := readFixture(fixture)
		b = bytes.ReplaceAll(b, []byte("SESSION"), []byte(session))
		for i := 0; i+1 < len(replace); i += 2 {
			b = bytes.ReplaceAll(b, []byte(replace[i]), []byte(replace[i+1]))
		}
		os.Stdout.Write(b)
	}
	emit("doc-init.jsonl")
	sc := bufio.NewScanner(os.Stdin)
	sc.Buffer(nil, 1<<20)
	read := func() bool {
		if !sc.Scan() {
			return false
		}
		if path := os.Getenv(argvEnv); path != "" {
			if f, err := os.OpenFile(path+".in", os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600); err == nil {
				_, _ = f.Write(append(append([]byte{}, sc.Bytes()...), '\n'))
				f.Close()
			}
		}
		return true
	}
	for read() {
		line := sc.Bytes()
		// A set_model control request is taken, but for a model that names itself refused.
		var control struct {
			Type      string `json:"type"`
			RequestID string `json:"request_id"`
			Request   struct {
				Subtype string  `json:"subtype"`
				Model   *string `json:"model"`
			} `json:"request"`
		}
		if json.Unmarshal(line, &control) == nil && control.Type == "control_request" {
			if control.Request.Subtype == "apply_flag_settings" || control.Request.Subtype == "set_model" && (control.Request.Model == nil || !strings.Contains(*control.Request.Model, "refused")) {
				fmt.Printf(`{"type":"control_response","response":{"subtype":"success","request_id":%q}}`+"\n", control.RequestID)
			} else {
				fmt.Printf(`{"type":"control_response","response":{"subtype":"error","request_id":%q,"error":"not here"}}`+"\n", control.RequestID)
			}
			continue
		}
		text, answers := promptText(line), stdinMessage(line).UUID
		// Results name what they answer, as Claude Code's do.
		emit := func(fixture string, replace ...string) {
			emit(fixture, append([]string{`"type":"result",`,
				`"type":"result","user_message_uuid":"` + answers + `","user_message_uuids":["` + answers + `"],`}, replace...)...)
		}
		writeTranscript(session)
		switch {
		case strings.HasPrefix(text, "serve"):
			// A server goes on in the background after the turn, until "stop serving".
			// Its call comes first, then the task's start, which names the call.
			fmt.Println(`{"type":"assistant","message":{"id":"msg_serve","content":[{"type":"tool_use","id":"toolu_serve","name":"Bash","input":{"command":"npm run dev -- --port 3000","run_in_background":true}}]}}`)
			started := func(task, call string) {
				fmt.Printf(`{"type":"system","subtype":"task_started","task_id":%q,"tool_use_id":%q,"task_type":"local_bash","description":"npm run dev","session_id":%q}`+"\n", task, call, session)
			}
			if !strings.Contains(text, "listed first") {
				started("b1", "toolu_serve")
			}
			fmt.Printf(`{"type":"system","subtype":"background_tasks_changed","tasks":[{"task_id":"b1","task_type":"local_bash","description":"npm run dev"}],"session_id":%q}`+"\n", session)
			if strings.Contains(text, "listed first") {
				started("b1", "toolu_serve")
			}
			emit("doc-text.jsonl")
		case strings.HasPrefix(text, "stop serving"):
			fmt.Printf(`{"type":"system","subtype":"background_tasks_changed","tasks":[],"session_id":%q}`+"\n", session)
			emit("doc-text.jsonl")
		case strings.HasPrefix(text, "say"):
			emit("doc-text.jsonl", `"total_cost_usd":0.0021`,
				`"total_cost_usd":0.0021,"modelUsage":{"claude-sonnet-5":{"inputTokens":12,"outputTokens":2,"contextWindow":200000}}`)
		case text == "/compact":
			fmt.Printf(`{"type":"system","subtype":"compact_boundary","compact_metadata":{"trigger":"manual","pre_tokens":14,"post_tokens":5},"session_id":%q}`+"\n", session)
			fmt.Printf(`{"type":"result","subtype":"success","is_error":false,"result":"","stop_reason":"end_turn","session_id":%q,"total_cost_usd":0.0021,"usage":{}}`+"\n", session)
		case strings.HasPrefix(text, "run"):
			emit("doc-tool-use.jsonl")
			if ans := askPermission(servers, PermissionTool, "Bash", testBashInput); ans.Behavior == "allow" {
				emit("doc-tool-result.jsonl")
			} else {
				emit("doc-tool-denied.jsonl")
			}
		case strings.HasPrefix(text, "ask"):
			emit("doc-tool-use.jsonl", `"name":"Bash"`, `"name":"AskUserQuestion"`)
			ans := askPermission(servers, PermissionTool, "AskUserQuestion", testQuestions)
			b, _ := json.Marshal(ans)
			exitOn(os.WriteFile(os.Getenv(argvEnv)+".ask", b, 0o600))
			if ans.Behavior == "allow" {
				emit("doc-tool-result.jsonl")
			} else {
				emit("doc-tool-denied.jsonl")
			}
		case strings.HasPrefix(text, "wait"):
			emit("doc-wait.jsonl")
			time.Sleep(time.Hour) // until the shim stops it
		case strings.HasPrefix(text, "later"):
			emit("doc-text.jsonl")
			// The cycle's init and result name no message.
			fmt.Printf(`{"type":"system","subtype":"init","session_id":%q}`+"\n", session)
			fmt.Printf(`{"type":"assistant","message":{"id":"msg_own","type":"message","role":"assistant","model":"claude-sonnet-5","content":[{"type":"text","text":"The tests passed."}],"stop_reason":null,"usage":{"input_tokens":1,"output_tokens":1}},"session_id":%q,"parent_tool_use_id":null}`+"\n", session)
			if strings.Contains(text, "wait") {
				time.Sleep(time.Hour) // until the shim stops it
			}
			if !read() {
				return
			}
			next := stdinMessage(sc.Bytes())
			fmt.Printf(`{"type":"result","subtype":"success","is_error":false,"result":"The tests passed.","stop_reason":"end_turn","session_id":%q,"usage":{}}`+"\n", session)
			time.Sleep(200 * time.Millisecond) // a result that ended the turn would come first
			b := readFixture("doc-text.jsonl")
			b = bytes.ReplaceAll(b, []byte("SESSION"), []byte(session))
			b = bytes.ReplaceAll(b, []byte(`"type":"result",`), []byte(`"type":"result","user_message_uuid":"`+next.UUID+`","user_message_uuids":["`+next.UUID+`"],`))
			os.Stdout.Write(b)
		case strings.HasPrefix(text, "hold"):
			first := answers
			emit("doc-wait.jsonl")
			if !read() {
				return
			}
			steer := stdinMessage(sc.Bytes())
			// The interrupted cycle ends with an error result that names only the prompt; the
			// steered message runs next, and its result names both.
			fmt.Printf(`{"type":"result","subtype":"error_during_execution","is_error":true,"session_id":%q,"user_message_uuid":%q,"user_message_uuids":[%q]}`+"\n", session, first, first)
			b := readFixture("doc-text.jsonl")
			b = bytes.ReplaceAll(b, []byte("SESSION"), []byte(session))
			b = bytes.ReplaceAll(b, []byte(`"Hel"`), []byte(`"took "`))
			b = bytes.ReplaceAll(b, []byte(`"lo"`), []byte(`"`+promptText(sc.Bytes())+" at "+steer.Priority+`"`))
			b = bytes.ReplaceAll(b, []byte(`"type":"result",`), []byte(`"type":"result","user_message_uuid":"`+steer.UUID+`","user_message_uuids":["`+first+`","`+steer.UUID+`"],`))
			os.Stdout.Write(b)
		}
	}
}

func readFixture(name string) []byte {
	b, err := os.ReadFile(filepath.Join(os.Getenv(dataEnv), name))
	exitOn(err)
	return b
}

// exitOn ends the fake on an error, which the test sees as Claude Code failing.
func exitOn(err error) {
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

// flagOf is the value of flag in args, or "".
func flagOf(args []string, flag string) string {
	for i := 0; i+1 < len(args); i++ {
		if args[i] == flag {
			return args[i+1]
		}
	}
	return ""
}

// stdinMessage is what the shim stamps on a stream-json user message.
func stdinMessage(line []byte) (m struct {
	UUID     string `json:"uuid"`
	Priority string `json:"priority"`
	Origin   struct {
		Kind string `json:"kind"`
	} `json:"origin"`
}) {
	_ = json.Unmarshal(line, &m)
	return m
}

// promptText is the text of a stream-json user message.
func promptText(line []byte) string {
	var m struct {
		Message struct {
			Content []struct {
				Type string `json:"type"`
				Text string `json:"text"`
			} `json:"content"`
		} `json:"message"`
	}
	if json.Unmarshal(line, &m) != nil {
		return ""
	}
	for _, b := range m.Message.Content {
		if b.Type == "text" {
			return b.Text
		}
	}
	return ""
}

// writeTranscript writes the session's transcript where Claude Code keeps it, as the first
// turn does.
func writeTranscript(session string) {
	dir := os.Getenv("CLAUDE_CONFIG_DIR")
	if dir == "" {
		home, _ := os.UserHomeDir()
		dir = filepath.Join(home, ".claude")
	}
	p := filepath.Join(dir, "projects", "test-project")
	exitOn(os.MkdirAll(p, 0o700))
	exitOn(os.WriteFile(filepath.Join(p, session+".jsonl"), []byte("{}\n"), 0o600))
}

type pluginServer struct {
	Command string            `json:"command"`
	Args    []string          `json:"args"`
	Env     map[string]string `json:"env"`
}

// pluginServers reads the MCP servers of a plugin directory.
func pluginServers(dir string) map[string]pluginServer {
	var cfg struct {
		MCPServers map[string]pluginServer `json:"mcpServers"`
	}
	b, err := os.ReadFile(filepath.Join(dir, ".mcp.json"))
	if err != nil || json.Unmarshal(b, &cfg) != nil {
		fmt.Fprintln(os.Stderr, "plugin:", err)
		os.Exit(1)
	}
	return cfg.MCPServers
}

// askPermission asks the permissions server of the plugin, over MCP as Claude Code does,
// about one tool call, and returns its answer.
func askPermission(servers map[string]pluginServer, tool, name, input string) permissionAnswer {
	rest, _ := strings.CutPrefix(tool, "mcp__plugin_studio_")
	server, toolName, _ := strings.Cut(rest, "__")
	s := servers[server]
	cmd := exec.Command(s.Command, s.Args...)
	cmd.Env = os.Environ()
	for k, v := range s.Env {
		cmd.Env = append(cmd.Env, k+"="+v)
	}
	cmd.Env = append(cmd.Env, roleEnv+"=permission")
	cmd.Stderr = os.Stderr
	stdin, err := cmd.StdinPipe()
	if err != nil {
		os.Exit(1)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil || cmd.Start() != nil {
		os.Exit(1)
	}
	enc := json.NewEncoder(stdin)
	exitOn(enc.Encode(map[string]any{"jsonrpc": "2.0", "id": 1, "method": "initialize",
		"params": map[string]any{"protocolVersion": "2025-06-18"}}))
	exitOn(enc.Encode(map[string]any{"jsonrpc": "2.0", "method": "notifications/initialized"}))
	exitOn(enc.Encode(map[string]any{"jsonrpc": "2.0", "id": 2, "method": "tools/call", "params": map[string]any{
		"name": toolName,
		"arguments": map[string]any{"tool_name": name, "input": json.RawMessage(input),
			"tool_use_id": testToolID},
	}}))
	var ans permissionAnswer
	sc := bufio.NewScanner(stdout)
	for sc.Scan() {
		var r struct {
			ID     int `json:"id"`
			Result struct {
				Content []struct {
					Text string `json:"text"`
				} `json:"content"`
			} `json:"result"`
		}
		if json.Unmarshal(sc.Bytes(), &r) != nil || r.ID != 2 {
			continue
		}
		if len(r.Result.Content) > 0 {
			exitOn(json.Unmarshal([]byte(r.Result.Content[0].Text), &ans))
		}
		break
	}
	stdin.Close()
	exitOn(cmd.Wait())
	return ans
}

// testClient is Studio's side of the stream: it records updates and gives permission
// requests to the test, which answers them through answer.
type testClient struct {
	updates chan acp.SessionNotification
	perms   chan acp.RequestPermissionRequest
	answer  chan acp.RequestPermissionResponse
	// elicits are the questions the agent asks, which the test answers through elicited.
	elicits  chan acp.ElicitationRequest
	elicited chan acp.ElicitationResponse
}

func (c *testClient) SessionUpdate(n acp.SessionNotification) { c.updates <- n }

func (c *testClient) RequestPermission(ctx context.Context, req acp.RequestPermissionRequest) (acp.RequestPermissionResponse, error) {
	c.perms <- req
	select {
	case ans := <-c.answer:
		return ans, nil
	case <-ctx.Done():
		return acp.Cancelled(), nil
	}
}

func (c *testClient) CreateElicitation(ctx context.Context, req acp.ElicitationRequest) (acp.ElicitationResponse, error) {
	c.elicits <- req
	select {
	case ans := <-c.elicited:
		return ans, nil
	case <-ctx.Done():
		return acp.ElicitationResponse{Action: acp.ElicitCancel}, nil
	}
}

// testQuestions is an AskUserQuestion input as Claude Code's SDK documents it.
const testQuestions = `{"questions":[` +
	`{"question":"How should I format the output?","header":"Format","options":[{"label":"Summary","description":"Brief overview"},{"label":"Detailed","description":"Full explanation"}],"multiSelect":false},` +
	`{"question":"Which sections should I include?","header":"Sections","options":[{"label":"Introduction","description":"Opening context"},{"label":"Conclusion","description":"Final summary"}],"multiSelect":true}]}`

// shim is one Serve on a pipe, with its client.
type shim struct {
	conn   *acp.Conn
	client *testClient
	argv   string // the file where the fake records the starts of Claude Code
}

// startShim serves an agent on a pipe; the test's end is the client.
func startShim(t *testing.T) *shim {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	argv := filepath.Join(t.TempDir(), "argv")
	data, err := filepath.Abs("testdata")
	if err != nil {
		t.Fatal(err)
	}
	serverEnd, clientEnd := net.Pipe()
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	// Serve ends with the test, when its error has no one left to report to.
	go func() {
		_ = Serve(ctx, serverEnd, serverEnd, Options{
			Claude:    exe,
			ClaudeEnv: []string{roleEnv + "=claude", argvEnv + "=" + argv, dataEnv + "=" + data},
			Self:      exe,
			Log:       os.Stderr,
		})
	}()
	cl := &testClient{
		updates:  make(chan acp.SessionNotification, 256),
		perms:    make(chan acp.RequestPermissionRequest, 16),
		answer:   make(chan acp.RequestPermissionResponse, 16),
		elicits:  make(chan acp.ElicitationRequest, 16),
		elicited: make(chan acp.ElicitationResponse, 16),
	}
	conn := acp.NewConn(clientEnd, cl)
	t.Cleanup(func() { conn.Close() })
	return &shim{conn: conn, client: cl, argv: argv}
}

// setHome points the home directory at a temporary one, where transcripts are kept.
func setHome(t *testing.T) string {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("CLAUDE_CONFIG_DIR", "")
	return home
}

// testServers are the MCP servers Studio sends with a session.
func testServers() []acp.MCPServer {
	return []acp.MCPServer{{Name: "studio", Command: "/opt/studio/bin/studio-agent", Args: []string{"mcp"},
		Env: []acp.EnvVariable{{Name: "STUDIO_TEST", Value: "1"}}}}
}

// open initializes the agent and creates a session in a temporary workspace.
func (s *shim) open(t *testing.T) string {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), testTimeout)
	defer cancel()
	init, err := s.conn.Initialize(ctx, acp.Implementation{Name: "test", Version: "1"}, acp.Offers{})
	if err != nil {
		t.Fatal(err)
	}
	if !init.AgentCapabilities.CanResume() || init.AgentCapabilities.LoadSession {
		t.Fatalf("capabilities: %+v", init.AgentCapabilities)
	}
	id, err := s.conn.NewSession(ctx, t.TempDir(), testServers())
	if err != nil {
		t.Fatal(err)
	}
	return id
}

// promptAsync starts a prompt and returns the channel of its result.
func (s *shim) promptAsync(t *testing.T, id, text string) <-chan acp.PromptResult {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), testTimeout)
	t.Cleanup(cancel)
	done, err := s.conn.StartPrompt(ctx, id, []acp.ContentBlock{{Type: "text", Text: text}})
	if err != nil {
		t.Fatal(err)
	}
	return done
}

// await waits for a prompt's result.
func await(t *testing.T, done <-chan acp.PromptResult) acp.PromptResponse {
	t.Helper()
	select {
	case r := <-done:
		if r.Err != nil {
			t.Fatalf("prompt: %v", r.Err)
		}
		return r.Response
	case <-time.After(testTimeout):
		t.Fatal("the prompt never ended")
	}
	return acp.PromptResponse{}
}

func (s *shim) prompt(t *testing.T, id, text string) acp.PromptResponse {
	t.Helper()
	return await(t, s.promptAsync(t, id, text))
}

// drain returns the updates received so far. A prompt's updates arrive before its result.
func (s *shim) drain() []acp.SessionNotification {
	var out []acp.SessionNotification
	for {
		select {
		case n := <-s.client.updates:
			out = append(out, n)
		default:
			return out
		}
	}
}

// nextPermission waits for the agent to ask Studio's user.
func (s *shim) nextPermission(t *testing.T) acp.RequestPermissionRequest {
	t.Helper()
	select {
	case req := <-s.client.perms:
		return req
	case <-time.After(testTimeout):
		t.Fatal("the agent never asked for a permission")
	}
	return acp.RequestPermissionRequest{}
}

// argvs are the arguments of each start of the fake Claude Code.
// stdin is every line the fake Claude Code read, over all its runs.
func (s *shim) stdin(t *testing.T) string {
	t.Helper()
	b, err := os.ReadFile(s.argv + ".in")
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func (s *shim) argvs(t *testing.T) [][]string {
	t.Helper()
	b, err := os.ReadFile(s.argv)
	if err != nil {
		t.Fatal(err)
	}
	var out [][]string
	for _, line := range bytes.Split(bytes.TrimSpace(b), []byte("\n")) {
		var args []string
		if err := json.Unmarshal(line, &args); err != nil {
			t.Fatal(err)
		}
		out = append(out, args)
	}
	return out
}

func agentText(updates []acp.SessionNotification) string {
	var b strings.Builder
	for _, n := range updates {
		if n.Update.Kind == acp.UpdateAgentMessageChunk {
			c, _ := n.Update.Chunk()
			b.WriteString(c.Text)
		}
	}
	return b.String()
}

func TestServeStreamsTextAndRunsClaudeForTheSession(t *testing.T) {
	setHome(t)
	s := startShim(t)
	id := s.open(t)
	resp := s.prompt(t, id, "say hello")
	if resp.StopReason != acp.StopEndTurn || string(resp.Usage) == "" {
		t.Fatalf("response: %+v", resp)
	}
	// The deltas are shown once: the complete message's text was streamed already.
	if got := agentText(s.drain()); got != "Hello" {
		t.Fatalf("text %q", got)
	}

	argv := s.argvs(t)
	if len(argv) != 1 || flagOf(argv[0], "--session-id") != id || slices.Contains(argv[0], "--resume") {
		t.Fatalf("first start: %q", argv)
	}
	for _, want := range []string{"--input-format", "stream-json", "--include-partial-messages", "--verbose"} {
		if !slices.Contains(argv[0], want) {
			t.Errorf("start without %s: %q", want, argv[0])
		}
	}
	if flagOf(argv[0], "--permission-mode") != "bypassPermissions" || flagOf(argv[0], "--permission-prompt-tool") != PermissionTool {
		t.Errorf("permissions: %q", argv[0])
	}
	// Studio's own tools run without asking; the permissions server's tools are asked about.
	if i := slices.Index(argv[0], "--allowedTools"); i < 0 || !slices.Equal(argv[0][i+1:], []string{"mcp__plugin_studio_studio__*"}) {
		t.Errorf("allowed tools: %q", argv[0])
	}

	// The plugin: Studio's servers and the permissions server, with the socket.
	dir := flagOf(argv[0], "--plugin-dir")
	var manifest struct {
		Name string `json:"name"`
	}
	b, err := os.ReadFile(filepath.Join(dir, ".claude-plugin", "plugin.json"))
	if err != nil || json.Unmarshal(b, &manifest) != nil || manifest.Name != pluginName {
		t.Fatalf("manifest: %v %s", err, b)
	}
	servers := pluginServers(dir)
	if servers["studio"].Command != "/opt/studio/bin/studio-agent" || servers["studio"].Env["STUDIO_TEST"] != "1" {
		t.Errorf("studio server: %+v", servers["studio"])
	}
	perm := servers[permissionServer]
	if len(perm.Args) != 1 || perm.Args[0] != "claude-permission" || perm.Env[SocketEnv] == "" {
		t.Errorf("permissions server: %+v", perm)
	}
}

// The shim says how full the context is, as claude-agent-acp does: the last message's tokens
// in the window the result names, and what a compaction left.
func TestUsageSaysHowFullTheContextIs(t *testing.T) {
	setHome(t)
	s := startShim(t)
	id := s.open(t)
	usage := func() (used, size int64) {
		t.Helper()
		var last *acp.SessionUpdate
		for _, n := range s.drain() {
			if n.Update.Kind == acp.UpdateUsage {
				last = &n.Update
			}
		}
		if last == nil || last.Used == nil || last.Size == nil || len(last.Cost) == 0 {
			t.Fatalf("usage update: %+v", last)
		}
		return *last.Used, *last.Size
	}
	s.prompt(t, id, "say hello")
	if used, size := usage(); used != 14 || size != 200000 {
		t.Fatalf("after a message: %d of %d", used, size)
	}
	s.prompt(t, id, "/compact")
	if used, size := usage(); used != 5 || size != 200000 {
		t.Fatalf("after compacting: %d of %d", used, size)
	}
}

func TestPermissionAllowRunsTheToolCall(t *testing.T) {
	setHome(t)
	s := startShim(t)
	id := s.open(t)
	done := s.promptAsync(t, id, "run the command")

	req := s.nextPermission(t)
	if req.SessionID != id || req.ToolCall.ToolCallID != testToolID || req.ToolCall.Title != "Run Say hi" ||
		req.ToolCall.Kind != "execute" || !strings.Contains(string(req.ToolCall.RawInput), "echo hi") {
		t.Fatalf("permission request: %+v", req)
	}
	// Studio offers allow once and deny; "don't ask again" needs a rule the shim doesn't write.
	var kinds []string
	for _, o := range req.Options {
		kinds = append(kinds, o.Kind)
	}
	if !slices.Equal(kinds, []string{acp.AllowOnce, acp.RejectOnce}) {
		t.Fatalf("options: %v", kinds)
	}
	s.client.answer <- acp.Selected("allow")

	if resp := await(t, done); resp.StopReason != acp.StopEndTurn {
		t.Fatalf("response: %+v", resp)
	}
	var started, completed, text bool
	for _, n := range s.drain() {
		switch {
		case n.Update.ToolCallID == testToolID && n.Update.Status == "in_progress":
			// Shown pending as its block started, the call runs once its input is complete.
			started = true
		case n.Update.Kind == acp.UpdateToolCallUpdate && n.Update.ToolCallID == testToolID && n.Update.Status == "completed":
			completed = true
		case n.Update.Kind == acp.UpdateAgentMessageChunk:
			c, _ := n.Update.Chunk()
			text = text || c.Text == "Done."
		}
	}
	if !started || !completed || !text {
		t.Fatalf("started %v completed %v text %v", started, completed, text)
	}
}

func TestPermissionDenyFailsTheToolCall(t *testing.T) {
	setHome(t)
	s := startShim(t)
	id := s.open(t)
	done := s.promptAsync(t, id, "run the command")
	s.nextPermission(t)
	s.client.answer <- acp.Selected("deny")

	if resp := await(t, done); resp.StopReason != acp.StopEndTurn {
		t.Fatalf("response: %+v", resp)
	}
	var failed bool
	var said string
	for _, n := range s.drain() {
		if n.Update.Kind == acp.UpdateToolCallUpdate && n.Update.ToolCallID == testToolID && n.Update.Status == "failed" {
			failed = true
		}
		if n.Update.Kind == acp.UpdateAgentMessageChunk {
			c, _ := n.Update.Chunk()
			said += c.Text
		}
	}
	if !failed || said != "Okay, I won't run it." {
		t.Fatalf("failed %v said %q", failed, said)
	}
}

func TestIgnoredPermissionIsDenied(t *testing.T) {
	setHome(t)
	s := startShim(t)
	id := s.open(t)
	done := s.promptAsync(t, id, "run the command")
	s.nextPermission(t)
	s.client.answer <- acp.Cancelled() // Studio's Ignore

	if resp := await(t, done); resp.StopReason != acp.StopEndTurn {
		t.Fatalf("response: %+v", resp)
	}
}

// AskUserQuestion's questions become a form in Studio, and the answers go back as the tool's
// input, keyed by question text, a multi-select's labels joined with ", ". A skipped question
// denies the tool. The form of the real Claude Code's answer is the SDK's documented one; a
// recording of it is still to be made.
func TestQuestionsAreAskedAsAForm(t *testing.T) {
	setHome(t)
	s := startShim(t)
	id := s.open(t)
	done := s.promptAsync(t, id, "ask me something")
	var req acp.ElicitationRequest
	select {
	case req = <-s.client.elicits:
	case <-time.After(testTimeout):
		t.Fatal("the question never reached Studio")
	}
	if req.SessionID != id || req.Mode != "form" || req.Message != "Format · Sections" {
		t.Fatalf("elicitation %+v", req)
	}
	var schema struct {
		Properties map[string]struct {
			Type  string `json:"type"`
			Title string `json:"title"`
			OneOf []struct {
				Const       string `json:"const"`
				Title       string `json:"title"`
				Description string `json:"description"`
			} `json:"oneOf"`
			Items struct {
				AnyOf []struct {
					Const string `json:"const"`
				} `json:"anyOf"`
			} `json:"items"`
		} `json:"properties"`
	}
	if err := json.Unmarshal(req.RequestedSchema, &schema); err != nil {
		t.Fatal(err)
	}
	q1, q2 := schema.Properties["q1"], schema.Properties["q2"]
	if q1.Type != "string" || q1.Title != "How should I format the output?" || len(q1.OneOf) != 2 || q1.OneOf[1].Const != "Detailed" ||
		q1.OneOf[1].Description != "Full explanation" || q2.Type != "array" || len(q2.Items.AnyOf) != 2 || schema.Properties["q1_other"].Type != "string" {
		t.Fatalf("schema %s", req.RequestedSchema)
	}
	s.client.elicited <- acp.ElicitationResponse{Action: acp.ElicitAccept, Content: json.RawMessage(`{"q1":"Summary","q2":["Introduction"],"q2_other":"An appendix"}`)}
	if resp := await(t, done); resp.StopReason != acp.StopEndTurn {
		t.Fatalf("response: %+v", resp)
	}
	var ans struct {
		Behavior     string `json:"behavior"`
		UpdatedInput struct {
			Questions []json.RawMessage `json:"questions"`
			Answers   map[string]string `json:"answers"`
		} `json:"updatedInput"`
	}
	b, err := os.ReadFile(s.argv + ".ask")
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(b, &ans); err != nil {
		t.Fatal(err)
	}
	if ans.Behavior != "allow" || len(ans.UpdatedInput.Questions) != 2 ||
		ans.UpdatedInput.Answers["How should I format the output?"] != "Summary" ||
		ans.UpdatedInput.Answers["Which sections should I include?"] != "Introduction, An appendix" {
		t.Fatalf("answer %s", b)
	}
	select {
	case req := <-s.client.perms:
		t.Fatalf("Studio was asked a permission for a question: %+v", req)
	default:
	}

	// Skipped: the tool is denied, and Claude hears why.
	done = s.promptAsync(t, id, "ask me again")
	<-s.client.elicits
	s.client.elicited <- acp.ElicitationResponse{Action: acp.ElicitDecline}
	await(t, done)
	b, _ = os.ReadFile(s.argv + ".ask")
	if err := json.Unmarshal(b, &ans); err != nil || ans.Behavior != "deny" || !strings.Contains(string(b), "skipped") {
		t.Fatalf("skipped: %s", b)
	}
}

func TestCancelStopsTheTurnAndTheNextPromptResumes(t *testing.T) {
	setHome(t)
	s := startShim(t)
	id := s.open(t)
	done := s.promptAsync(t, id, "wait for it")
	// Wait until the turn has streamed its first text, so Claude Code is running.
	deadline := time.After(testTimeout)
	for seen := false; !seen; {
		select {
		case n := <-s.client.updates:
			seen = n.Update.Kind == acp.UpdateAgentMessageChunk
		case <-deadline:
			t.Fatal("no text before the cancel")
		}
	}
	if err := s.conn.Cancel(id); err != nil {
		t.Fatal(err)
	}
	if resp := await(t, done); resp.StopReason != acp.StopCancelled {
		t.Fatalf("response: %+v", resp)
	}

	if resp := s.prompt(t, id, "say again"); resp.StopReason != acp.StopEndTurn {
		t.Fatalf("after the cancel: %+v", resp)
	}
	argv := s.argvs(t)
	if len(argv) != 2 || flagOf(argv[1], "--resume") != id || slices.Contains(argv[1], "--session-id") {
		t.Fatalf("starts: %q", argv)
	}
}

// steer steers text into the session's running turn.
func (s *shim) steer(t *testing.T, id, text string) acp.SteerResponse {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), testTimeout)
	defer cancel()
	resp, err := s.conn.Steer(ctx, id, []acp.ContentBlock{{Type: "text", Text: text}})
	if err != nil {
		t.Fatal(err)
	}
	return resp
}

// inputs are the stream-json lines the fake Claude Code read, in order.
func (s *shim) inputs(t *testing.T) [][]byte {
	t.Helper()
	b, err := os.ReadFile(s.argv + ".in")
	if err != nil {
		t.Fatal(err)
	}
	return bytes.Split(bytes.TrimSpace(b), []byte("\n"))
}

// A message steered into a running turn goes to Claude Code at priority "now", as
// claude-agent-acp sends it; the result of the cycle it interrupted doesn't end the turn, and
// the one that answers it does.
func TestSteeringJoinsTheRunningTurn(t *testing.T) {
	setHome(t)
	s := startShim(t)
	ctx, cancel := context.WithTimeout(context.Background(), testTimeout)
	defer cancel()
	init, err := s.conn.Initialize(ctx, acp.Implementation{Name: "test", Version: "1"}, acp.Offers{})
	if err != nil || !init.CanSteer() {
		t.Fatalf("initialize: %+v %v", init, err)
	}
	id := s.open(t)
	done := s.promptAsync(t, id, "hold on")
	deadline := time.After(testTimeout)
	for seen := false; !seen; {
		select {
		case n := <-s.client.updates:
			seen = n.Update.Kind == acp.UpdateAgentMessageChunk
		case <-deadline:
			t.Fatal("no text before the steer")
		}
	}
	if r := s.steer(t, id, "hurry up"); r.Outcome != acp.SteerInjected {
		t.Fatalf("steer: %+v", r)
	}
	if resp := await(t, done); resp.StopReason != acp.StopEndTurn {
		t.Fatalf("response: %+v", resp)
	}
	if got := agentText(s.drain()); !strings.HasSuffix(got, "took hurry up at now") {
		t.Fatalf("text %q", got)
	}
	in := s.inputs(t)
	if len(in) != 2 {
		t.Fatalf("lines: %q", in)
	}
	prompt, steer := stdinMessage(in[0]), stdinMessage(in[1])
	if prompt.UUID == "" || steer.UUID == "" || prompt.UUID == steer.UUID || prompt.Priority != "" ||
		prompt.Origin.Kind != "human" {
		t.Fatalf("messages: %s", in)
	}
}

// While Studio is asked about a tool call, a steered message goes at priority "later", so it
// doesn't interrupt the request; the turn ends once it is answered.
func TestSteeringWaitsForAnOpenPermission(t *testing.T) {
	setHome(t)
	s := startShim(t)
	id := s.open(t)
	done := s.promptAsync(t, id, "run the tests")
	s.nextPermission(t)
	if r := s.steer(t, id, "say it after"); r.Outcome != acp.SteerInjected {
		t.Fatalf("steer: %+v", r)
	}
	s.client.answer <- acp.RequestPermissionResponse{Outcome: acp.PermissionOutcome{Outcome: "selected", OptionID: optionAllow}}
	if resp := await(t, done); resp.StopReason != acp.StopEndTurn {
		t.Fatalf("response: %+v", resp)
	}
	if got := agentText(s.drain()); !strings.HasSuffix(got, "Hello") {
		t.Fatalf("text %q", got)
	}
	in := s.inputs(t)
	if len(in) != 2 || stdinMessage(in[1]).Priority != "later" {
		t.Fatalf("lines: %s", in)
	}
}

// next waits for the first update that ok takes, and returns it with the updates before it.
func (s *shim) next(t *testing.T, what string, ok func(acp.SessionUpdate) bool) (acp.SessionUpdate, []acp.SessionNotification) {
	t.Helper()
	var seen []acp.SessionNotification
	deadline := time.After(testTimeout)
	for {
		select {
		case n := <-s.client.updates:
			if ok(n.Update) {
				return n.Update, seen
			}
			seen = append(seen, n)
		case <-deadline:
			t.Fatalf("never: %s", what)
		}
	}
}

func isKind(kind string) func(acp.SessionUpdate) bool {
	return func(u acp.SessionUpdate) bool { return u.Kind == kind }
}

// A cycle Claude Code starts on its own, with no turn running, is an async task of the turn
// type, which the cycle's result ends. A prompt sent meanwhile waits for the cycle, and the
// cycle's result doesn't end its turn: the result that answers the prompt does.
func TestACycleOfClaudeCodesOwnEndsNoTurn(t *testing.T) {
	setHome(t)
	s := startShim(t)
	id := s.open(t)
	if resp := s.prompt(t, id, "later"); resp.StopReason != acp.StopEndTurn {
		t.Fatalf("response: %+v", resp)
	}
	started, _ := s.next(t, "the cycle's task", isKind(acp.UpdateAsyncTaskSpawned))
	if started.TaskType != acp.TaskTurn || started.AsyncTaskID == "" {
		t.Fatalf("task: %+v", started)
	}
	if _, before := s.next(t, "the cycle's text", isKind(acp.UpdateAgentMessageChunk)); len(before) != 0 {
		t.Fatalf("updates before the cycle's text: %+v", before)
	}
	if r := s.steer(t, id, "anything"); r.Outcome != acp.SteerPromptRequired {
		t.Fatalf("steer during the cycle: %+v", r)
	}
	done := s.promptAsync(t, id, "say it")
	ended, _ := s.next(t, "the cycle's end", isKind(acp.UpdateAsyncTaskState))
	if ended.AsyncTaskID != started.AsyncTaskID || ended.State != acp.TaskCompleted {
		t.Fatalf("end: %+v", ended)
	}
	if resp := await(t, done); resp.StopReason != acp.StopEndTurn {
		t.Fatalf("response: %+v", resp)
	}
	if got := agentText(s.drain()); got != "Hello" {
		t.Fatalf("the turn ended before its answer: text %q", got)
	}
}

// A cancel with no turn running stops the cycle Claude Code runs on its own.
func TestCancelStopsACycleOfClaudeCodesOwn(t *testing.T) {
	setHome(t)
	s := startShim(t)
	id := s.open(t)
	s.prompt(t, id, "later, wait")
	started, _ := s.next(t, "the cycle's task", isKind(acp.UpdateAsyncTaskSpawned))
	s.next(t, "the cycle's text", isKind(acp.UpdateAgentMessageChunk))
	if err := s.conn.Cancel(id); err != nil {
		t.Fatal(err)
	}
	ended, _ := s.next(t, "the cycle's end", isKind(acp.UpdateAsyncTaskState))
	if ended.AsyncTaskID != started.AsyncTaskID || ended.State != acp.TaskStopped {
		t.Fatalf("end: %+v", ended)
	}
	if resp := s.prompt(t, id, "say again"); resp.StopReason != acp.StopEndTurn {
		t.Fatalf("after the cancel: %+v", resp)
	}
}

// With no turn running, a steered message is left to Studio, which sends it as a prompt.
func TestSteeringWithoutATurnLeavesTheMessage(t *testing.T) {
	setHome(t)
	s := startShim(t)
	id := s.open(t)
	if r := s.steer(t, id, "anything"); r.Outcome != acp.SteerPromptRequired {
		t.Fatalf("steer: %+v", r)
	}
	s.prompt(t, id, "say hi")
	if r := s.steer(t, id, "anything"); r.Outcome != acp.SteerPromptRequired {
		t.Fatalf("after a turn: %+v", r)
	}
}

// TestSetModelRestartsClaudeOnIt: a switch stops the waiting process, and the next prompt
// takes the model with set_model, without a restart; "default" goes back to the settings'
// model. Claude Code that refuses the request is restarted on the model.
func TestSetModelSwitchesTheRunningClaude(t *testing.T) {
	setHome(t)
	s := startShim(t)
	id := s.open(t)
	if resp := s.prompt(t, id, "say hi"); resp.StopReason != acp.StopEndTurn {
		t.Fatalf("response: %+v", resp)
	}
	ctx, cancel := context.WithTimeout(context.Background(), testTimeout)
	defer cancel()
	for _, model := range []string{"claude-opus-5-5", "default"} {
		if err := s.conn.SetModel(ctx, id, model); err != nil {
			t.Fatal(err)
		}
		if resp := s.prompt(t, id, "say again"); resp.StopReason != acp.StopEndTurn {
			t.Fatalf("on %s: %+v", model, resp)
		}
	}
	if n := len(s.argvs(t)); n != 1 {
		t.Fatalf("%d starts", n)
	}
	in := s.stdin(t)
	if !strings.Contains(in, `{"model":"claude-opus-5-5","subtype":"set_model"}`) || !strings.Contains(in, `{"model":null,"subtype":"set_model"}`) {
		t.Fatalf("stdin: %s", in)
	}
	if err := s.conn.SetModel(ctx, id, "claude-refused-5"); err != nil {
		t.Fatal(err)
	}
	if resp := s.prompt(t, id, "say again"); resp.StopReason != acp.StopEndTurn {
		t.Fatalf("refused: %+v", resp)
	}
	argv := s.argvs(t)
	if last := argv[len(argv)-1]; len(argv) != 2 || flagOf(last, "--resume") != id || flagOf(last, "--model") != "claude-refused-5" {
		t.Fatalf("restart: %q", argv)
	}
	var ae *acp.Error
	if err := s.conn.SetModel(ctx, id, "--evil"); !errors.As(err, &ae) {
		t.Fatalf("a flag as the model: %v", err)
	}
}

// A session resumed on the settings' model is told so: Claude Code keeps it on the model it ran on
// last otherwise.
func TestResumeNamesTheDefaultModel(t *testing.T) {
	setHome(t)
	s := startShim(t)
	id := s.open(t)
	ctx, cancel := context.WithTimeout(context.Background(), testTimeout)
	defer cancel()
	if err := s.conn.SetModel(ctx, id, "default"); err != nil {
		t.Fatal(err)
	}
	if resp := s.prompt(t, id, "say hi"); resp.StopReason != acp.StopEndTurn {
		t.Fatalf("response: %+v", resp)
	}
	if first := s.argvs(t)[0]; flagOf(first, "--model") != "" {
		t.Fatalf("a new session: %q", first)
	}
	if err := s.conn.SetModel(ctx, id, "claude-refused-5"); err != nil { // starts Claude Code again
		t.Fatal(err)
	}
	if err := s.conn.SetModel(ctx, id, "default"); err != nil {
		t.Fatal(err)
	}
	if resp := s.prompt(t, id, "say again"); resp.StopReason != acp.StopEndTurn {
		t.Fatalf("response: %+v", resp)
	}
	argv := s.argvs(t)
	if last := argv[len(argv)-1]; len(argv) != 2 || flagOf(last, "--resume") != id || flagOf(last, "--model") != "default" {
		t.Fatalf("resumed: %q", argv)
	}
}

// The thinking level goes to the running Claude Code as a setting, and to a new one as --effort,
// which only starting again takes back.
func TestSetEffortReachesTheRunningClaude(t *testing.T) {
	setHome(t)
	s := startShim(t)
	id := s.open(t)
	ctx, cancel := context.WithTimeout(context.Background(), testTimeout)
	defer cancel()
	set := func(level string) {
		t.Helper()
		if err := s.conn.SetOption(ctx, id, "effort", level); err != nil {
			t.Fatal(err)
		}
		if resp := s.prompt(t, id, "say hi"); resp.StopReason != acp.StopEndTurn {
			t.Fatalf("on %s: %+v", level, resp)
		}
	}
	set("high") // before the first start
	set("max")
	argv := s.argvs(t)
	if len(argv) != 1 || flagOf(argv[0], "--effort") != "high" {
		t.Fatalf("starts: %q", argv)
	}
	if in := s.stdin(t); !strings.Contains(in, `{"settings":{"effortLevel":"max"},"subtype":"apply_flag_settings"}`) {
		t.Fatalf("stdin: %s", in)
	}
	set("default")
	argv = s.argvs(t)
	if last := argv[len(argv)-1]; len(argv) != 2 || flagOf(last, "--resume") != id || flagOf(last, "--effort") != "" {
		t.Fatalf("restart: %q", argv)
	}
	var ae *acp.Error
	if err := s.conn.SetOption(ctx, id, "effort", "--evil"); !errors.As(err, &ae) {
		t.Fatalf("an unknown level: %v", err)
	}
}

// Claude Code's background tasks reach Studio as async tasks of the background type, which
// end when the list no longer has them.
func TestBackgroundTasksAreReported(t *testing.T) {
	setHome(t)
	s := startShim(t)
	id := s.open(t)
	s.prompt(t, id, "serve the app")
	var spawned bool
	for _, n := range s.drain() {
		u := n.Update
		spawned = spawned || u.Kind == acp.UpdateAsyncTaskSpawned && u.AsyncTaskID == "b1" && u.TaskType == acp.TaskBackground && u.Name == "npm run dev"
	}
	if !spawned {
		t.Fatal("no background task")
	}
	s.prompt(t, id, "stop serving")
	var ended bool
	for _, n := range s.drain() {
		u := n.Update
		ended = ended || u.Kind == acp.UpdateAsyncTaskState && u.AsyncTaskID == "b1" && u.State == acp.TaskCompleted
	}
	if !ended {
		t.Fatal("the task didn't end")
	}
}

// What a background task runs comes with it, whichever of the two messages Claude Code sends first.
func TestBackgroundTasksSayWhatTheyRun(t *testing.T) {
	for _, prompt := range []string{"serve the app", "serve the app, listed first"} {
		setHome(t)
		s := startShim(t)
		s.prompt(t, s.open(t), prompt)
		runs := ""
		for _, n := range s.drain() {
			if u := n.Update; u.AsyncTaskID == "b1" && u.TaskType == acp.TaskBackground && u.State != acp.TaskCompleted && u.Description != "" {
				runs = u.Description
			}
		}
		if runs != "npm run dev -- --port 3000" {
			t.Errorf("%q: runs %q", prompt, runs)
		}
	}
}

func TestResumeUsesTheTranscript(t *testing.T) {
	home := setHome(t)
	const id = "3f1c2b9a-7d4e-4f10-8a6b-5c2d1e0f9a8b"
	dir := filepath.Join(home, ".claude", "projects", "work")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, id+".jsonl"), []byte("{}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	s := startShim(t)
	ctx, cancel := context.WithTimeout(context.Background(), testTimeout)
	defer cancel()
	if _, err := s.conn.Initialize(ctx, acp.Implementation{Name: "test", Version: "1"}, acp.Offers{}); err != nil {
		t.Fatal(err)
	}
	if err := s.conn.ResumeSession(ctx, id, t.TempDir(), testServers()); err != nil {
		t.Fatal(err)
	}
	if resp := s.prompt(t, id, "say hi"); resp.StopReason != acp.StopEndTurn {
		t.Fatalf("response: %+v", resp)
	}
	argv := s.argvs(t)
	if len(argv) != 1 || flagOf(argv[0], "--resume") != id || slices.Contains(argv[0], "--session-id") {
		t.Fatalf("start: %q", argv)
	}
}

func TestResumeWithoutTranscriptIsNotFound(t *testing.T) {
	setHome(t)
	s := startShim(t)
	ctx, cancel := context.WithTimeout(context.Background(), testTimeout)
	defer cancel()
	if _, err := s.conn.Initialize(ctx, acp.Implementation{Name: "test", Version: "1"}, acp.Offers{}); err != nil {
		t.Fatal(err)
	}
	err := s.conn.ResumeSession(ctx, "3f1c2b9a-7d4e-4f10-8a6b-5c2d1e0f9a8b", t.TempDir(), testServers())
	var ae *acp.Error
	if !errors.As(err, &ae) || ae.Code != codeResourceNotFound {
		t.Fatalf("resume: %v", err)
	}
}

func TestSessionIDsAreUUIDs(t *testing.T) {
	seen := map[string]bool{}
	for range 50 {
		id, err := newSessionID()
		if err != nil || len(id) != 36 || seen[id] || id[14] != '4' || !strings.ContainsRune("89ab", rune(id[19])) {
			t.Fatalf("id %q: %v", id, err)
		}
		seen[id] = true
	}
}

func TestClaudeContentMapsAttachments(t *testing.T) {
	raw := json.RawMessage(`{"uri":"file:///attachments/notes.txt","mimeType":"text/plain","text":"hi"}`)
	blocks := []acp.ContentBlock{
		{Type: "text", Text: "look"},
		{Type: "image", MimeType: "image/png", Data: "AAAA"},
		{Type: "image", MimeType: "image/svg+xml", Data: "AAAA"},
		{Type: "resource", Resource: raw},
		{Type: "resource_link", URI: "file:///workspace/web/coupon%20code.ts?start=20&end=28#L20-L28", Name: "coupon code.ts"},
		{Type: "resource_link", URI: "file:///workspace/README.md", Name: "README.md"},
	}
	out, err := claudeContent(blocks)
	if err != nil {
		t.Fatal(err)
	}
	b, _ := json.Marshal(out)
	s := string(b)
	for _, want := range []string{`"type":"image"`, `"media_type":"image/png"`, "isn't shown", "Attached file file:///attachments/notes.txt",
		"Mentioned file: /workspace/web/coupon code.ts, lines 20 to 28", "Mentioned file: /workspace/README.md\""} {
		if !strings.Contains(s, want) {
			t.Errorf("content %s lacks %s", s, want)
		}
	}
	if strings.Count(s, `"type":"image"`) != 1 {
		t.Errorf("an SVG went to the API as an image: %s", s)
	}
}

// A prompt with attachments near the API's limit gets through, and a line over maxLine is
// skipped without losing the lines after it.
func TestEachLineTakesLargePromptsAndSkipsHugeLines(t *testing.T) {
	big := strings.Repeat("a", 15<<20)
	huge := strings.Repeat("b", maxLine+1)
	var got []int
	err := eachLine(strings.NewReader("one\n"+big+"\n"+huge+"\nlast\n"), func(line []byte) {
		got = append(got, len(line))
	})
	if err != nil || len(got) != 3 || got[0] != 4 || got[1] != len(big)+1 || got[2] != 5 {
		t.Fatalf("lines %v, err %v; want one, the big one and last", got, err)
	}
}
