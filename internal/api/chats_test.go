package api

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/lukaskoebe/sandbox-studio/internal/acp/acptest"
	"github.com/lukaskoebe/sandbox-studio/internal/agentproto"
	"github.com/lukaskoebe/sandbox-studio/internal/chat"
	"github.com/lukaskoebe/sandbox-studio/internal/harness"
	"github.com/lukaskoebe/sandbox-studio/internal/store"
	"github.com/lukaskoebe/sandbox-studio/internal/teammates"
)

// rangeFiles are the files chatGuest's read-range reads: one of several parts and a picture.
var rangeFiles = map[string][]byte{
	"big.bin":       bytes.Repeat([]byte("0123456789abcdef"), 20<<10), // 320 KiB, three parts
	"shots/a b.png": []byte("\x89PNG\r\n\x1a\n0000"),
	"shrinks.bin":   bytes.Repeat([]byte("0123456789abcdef"), 20<<10), // cut to 200 KiB after its first part
}

// chatGuest serves chats' ACP streams with a scripted agent.
type chatGuest struct {
	fakeGuest
	agent    *acptest.Agent
	agentFor func(req agentproto.StartACP) *acptest.Agent // each stream's own agent, when set
	acp      []agentproto.StartACP
	snaps    []agentproto.SnapshotRequest
	uploads  []agentproto.UploadRequest
	uploaded map[string]string // the contents of the uploads, by path; see Upload
	openErr  error             // OpenACP fails with it when set
	conns    []io.Closer       // the agents' streams, for killAgent
}

func (g *chatGuest) OpenACP(_ context.Context, _ string, req agentproto.StartACP) (io.ReadWriteCloser, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.openErr != nil {
		return nil, g.openErr
	}
	g.acp = append(g.acp, req)
	agent := g.agent
	if g.agentFor != nil {
		agent = g.agentFor(req)
	}
	c := agent.Pipe()
	g.conns = append(g.conns, c)
	return c, nil
}

// killAgent ends every agent's stream, as when the sandbox stops under them.
func (g *chatGuest) killAgent() {
	g.mu.Lock()
	conns := g.conns
	g.conns = nil
	g.mu.Unlock()
	for _, c := range conns {
		c.Close()
	}
}

func (g *chatGuest) TaskLog(context.Context, string, agentproto.TaskLogRequest) (agentproto.TaskLog, error) {
	return agentproto.TaskLog{Missing: true}, nil
}

func (g *chatGuest) Disks(context.Context, string) ([]agentproto.Disk, error) {
	return nil, nil
}

func (g *chatGuest) Snapshot(_ context.Context, _ string, req agentproto.SnapshotRequest) (agentproto.SnapshotReply, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.snaps = append(g.snaps, req)
	change := agentproto.FileChange{Path: "a.txt", Status: "modified", Added: 1, Removed: 1}
	switch {
	case req.Op == agentproto.SnapshotTake && req.Base != "":
		return agentproto.SnapshotReply{Changes: []agentproto.FileChange{change}}, nil
	case req.Op == agentproto.SnapshotChanges:
		change.Diff = "--- a/a.txt\n+++ b/a.txt\n@@ -1 +1 @@\n-1\n+2\n"
		return agentproto.SnapshotReply{Changes: []agentproto.FileChange{change}}, nil
	}
	return agentproto.SnapshotReply{}, nil
}

func (g *chatGuest) Files(_ context.Context, _ string, req agentproto.FilesRequest) (agentproto.FilesReply, error) {
	switch {
	case req.Root == agentproto.FilesRootFS:
		// A guest from before the whole computer's root.
		return agentproto.FilesReply{}, errors.New("unknown files root")
	case req.Op == agentproto.FilesList && req.Path == "":
		return agentproto.FilesReply{Entries: []agentproto.FileEntry{{Name: "src", Type: "dir"}, {Name: "a.txt", Type: "file", Size: 2}}}, nil
	case req.Op == agentproto.FilesSpace && req.Path == "old":
		// A guest from before the free space, which takes uploads of at most 100 MiB.
		return agentproto.FilesReply{}, errors.New("unknown files op")
	case req.Op == agentproto.FilesSpace:
		return agentproto.FilesReply{Free: 1 << 30}, nil
	case req.Op == agentproto.FilesRead && req.Path == "a.txt":
		return agentproto.FilesReply{Size: 2, MimeType: "text/plain; charset=utf-8", Data: []byte("2\n")}, nil
	case req.Op == agentproto.FilesReadRange && rangeFiles[req.Path] != nil:
		data := rangeFiles[req.Path]
		if req.Path == "shrinks.bin" && req.Offset > 0 {
			data = data[:200<<10]
		}
		from := min(req.Offset, int64(len(data)))
		to := min(from+min(req.Limit, agentproto.MaxRangeBytes), int64(len(data)))
		return agentproto.FilesReply{Size: int64(len(data)), Data: data[from:to]}, nil
	case req.Op == agentproto.FilesReadRange && req.Path == "locked.bin":
		return agentproto.FilesReply{Size: 9, Unreadable: true}, nil
	}
	return agentproto.FilesReply{}, errors.New("the path goes through a symlink")
}

func newChatServer(t *testing.T, agent *acptest.Agent) (http.Handler, *Server, *chatGuest, store.Environment) {
	t.Helper()
	h, s := newTestServer(t)
	g := &chatGuest{agent: agent}
	s.Chats = &chat.Service{Store: s.Store, Guest: g, Bus: s.Bus}
	t.Cleanup(s.Chats.Close)
	return h, s, g, newEnvironment(t, s, "work")
}

func newChatSandbox(t *testing.T, h http.Handler, s *Server, env store.Environment, providerID, harnessName string) store.Sandbox {
	t.Helper()
	rec := do(h, "POST", testOrigin+"/api/environments/"+env.ID+"/teammates",
		`{"name":"Ada `+harnessName+`","soul":"Careful.","harness":"`+harnessName+`","providerId":"`+providerID+`","model":"claude-sonnet-4-5"}`)
	if rec.Code != http.StatusCreated {
		t.Fatalf("teammate: %d %s", rec.Code, rec.Body)
	}
	tm := decode[store.Teammate](t, rec)
	sb, err := s.Store.CreateSandbox(context.Background(), store.Sandbox{EnvironmentID: env.ID, Name: "dev-" + harnessName, CPUs: 1, TeammateID: tm.ID})
	if err != nil {
		t.Fatal(err)
	}
	return sb
}

// waitIdle waits until the chat's last turn ended.
func waitIdle(t *testing.T, h http.Handler, base string) chat.Log {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		log := decode[chat.Log](t, do(h, "GET", base, ""))
		if log.Chat.State == store.ChatIdle && len(log.Turns) > 0 && log.Turns[len(log.Turns)-1].EndedAt != nil {
			return log
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("the turn never ended")
	return chat.Log{}
}

func TestChats(t *testing.T) {
	agent := &acptest.Agent{SessionID: "ses_1", Turns: []acptest.Turn{
		{Steps: []acptest.Step{{Update: json.RawMessage(`{"sessionUpdate":"agent_message_chunk","content":{"type":"text","text":"Hello"}}`)}}},
	}}
	h, s, g, env := newChatServer(t, agent)
	prov := createProvider(t, h, env, `{"name":"Anthropic","kind":"anthropic_api","apiKey":"`+providerKey+`"}`)
	sb := newChatSandbox(t, h, s, env, prov.ID, "claude")
	envBase := testOrigin + "/api/environments/" + env.ID

	rec := do(h, "POST", envBase+"/sandboxes/"+sb.ID+"/chats", `{"text":"Say hello","attachments":[{"name":"notes.txt","data":"aGk="}]}`)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create: %d %s", rec.Code, rec.Body)
	}
	c := decode[store.Chat](t, rec)
	base := envBase + "/chats/" + c.ID
	log := waitIdle(t, h, base)
	if log.Chat.Harness != "claude" || log.Chat.Title != "Say hello" || len(log.Items) != 2 ||
		log.Items[0].User.Attachments[0].Name != "notes.txt" || log.Items[1].Text.Text != "Hello" {
		t.Fatalf("log: %+v", log)
	}

	// The agent got the placeholder, never the key, and its ACP command.
	sent, _ := json.Marshal(struct {
		F []agentproto.HomeFile
		A []agentproto.StartACP
	}{g.files, g.acp})
	if strings.Contains(string(sent), providerKey) {
		t.Fatalf("the key reached the guest: %s", sent)
	}
	if len(g.acp) != 1 || g.acp[0].Env["ANTHROPIC_API_KEY"] != prov.Placeholder || g.acp[0].Chat != c.ID ||
		strings.Join(g.acp[0].Command, " ") != strings.Join(harness.Claude{}.ACPCommand(harness.Provider{Kind: teammates.KindAnthropicAPI}), " ") {
		t.Fatalf("acp: %+v", g.acp)
	}

	if list := decode[[]store.Chat](t, do(h, "GET", envBase+"/chats", "")); len(list) != 1 || list[0].ID != c.ID {
		t.Fatalf("list: %+v", list)
	}
	if list := decode[[]store.Chat](t, do(h, "GET", envBase+"/sandboxes/"+sb.ID+"/chats", "")); len(list) != 1 {
		t.Fatalf("sandbox list: %+v", list)
	}
	if rec := do(h, "POST", base+"/prompt", `{"text":"  "}`); rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("empty prompt: %d %s", rec.Code, rec.Body)
	}
	rec = do(h, "POST", base+"/prompt", `{"text":"Again"}`)
	if rec.Code != http.StatusAccepted || decode[chat.Turn](t, rec).Seq != 2 {
		t.Fatalf("prompt: %d %s", rec.Code, rec.Body)
	}
	waitIdle(t, h, base)
	if rec := do(h, "POST", base+"/cancel", ""); rec.Code != http.StatusNoContent {
		t.Fatalf("cancel: %d %s", rec.Code, rec.Body)
	}

	// Chat to terminal and back.
	rec = do(h, "POST", base+"/terminal", "")
	if rec.Code != http.StatusOK || decode[ChatTerminal](t, rec).Session != "chat-"+c.ID {
		t.Fatalf("terminal: %d %s", rec.Code, rec.Body)
	}
	if len(g.started) != 1 || g.started[0].Chat != c.ID || g.started[0].Command[1] != "--resume" ||
		g.started[0].Env["ANTHROPIC_API_KEY"] != prov.Placeholder {
		t.Fatalf("started %+v", g.started)
	}
	if rec := do(h, "POST", base+"/prompt", `{"text":"x"}`); rec.Code != http.StatusConflict {
		t.Fatalf("prompt in terminal: %d %s", rec.Code, rec.Body)
	}
	if rec := do(h, "POST", base+"/return", ""); rec.Code != http.StatusNoContent {
		t.Fatalf("return: %d %s", rec.Code, rec.Body)
	}
	if log := decode[chat.Log](t, do(h, "GET", base, "")); log.Chat.State != store.ChatIdle || len(g.killed) != 1 {
		t.Fatalf("returned: %+v killed %v", log.Chat, g.killed)
	}

	if rec := do(h, "DELETE", base, ""); rec.Code != http.StatusNoContent {
		t.Fatalf("delete: %d %s", rec.Code, rec.Body)
	}
	if rec := do(h, "GET", base, ""); rec.Code != http.StatusNotFound {
		t.Fatalf("deleted: %d", rec.Code)
	}
}

// A prompt's mentions are stored on its user item and reach the agent as links to the files,
// as the terminal UI's @ and the browser's composer send them.
func TestChatPromptMentionsFiles(t *testing.T) {
	agent := &acptest.Agent{SessionID: "ses_1", Turns: []acptest.Turn{{}, {}}}
	h, s, _, env := newChatServer(t, agent)
	prov := createProvider(t, h, env, `{"name":"Anthropic","kind":"anthropic_api","apiKey":"`+providerKey+`"}`)
	sb := newChatSandbox(t, h, s, env, prov.ID, "claude")
	envBase := testOrigin + "/api/environments/" + env.ID

	rec := do(h, "POST", envBase+"/sandboxes/"+sb.ID+"/chats", `{"text":"Fix @web/src/login.tsx:13 "}`)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create: %d %s", rec.Code, rec.Body)
	}
	base := envBase + "/chats/" + decode[store.Chat](t, rec).ID
	waitIdle(t, h, base)
	rec = do(h, "POST", base+"/prompt", `{"text":"And @docs/logging.md","mentions":[{"path":"docs/logging.md"},{"path":"web/src/login.tsx","start":13,"end":20}]}`)
	if rec.Code != http.StatusAccepted {
		t.Fatalf("prompt: %d %s", rec.Code, rec.Body)
	}
	log := waitIdle(t, h, base)
	want := []chat.Mention{{Path: "docs/logging.md"}, {Path: "web/src/login.tsx", Start: 13, End: 20}}
	var got []chat.Mention
	for _, it := range log.Items {
		if it.User != nil && it.User.Text == "And @docs/logging.md" {
			got = it.User.Mentions
		}
	}
	if len(got) != 2 || got[0] != want[0] || got[1] != want[1] {
		t.Fatalf("stored mentions %+v", got)
	}
	prompts, _, _ := agent.Snapshot()
	last := string(prompts[len(prompts)-1])
	for _, uri := range []string{`"uri":"file:///workspace/docs/logging.md"`, `"uri":"file:///workspace/web/src/login.tsx?start=13\u0026end=20#L13-L20"`} {
		if !strings.Contains(last, uri) && !strings.Contains(last, strings.ReplaceAll(uri, `\u0026`, "&")) {
			t.Errorf("the agent's prompt lacks %s: %s", uri, last)
		}
	}
	if rec := do(h, "POST", base+"/prompt", `{"text":"x","mentions":[{"path":"../etc/passwd"}]}`); rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("a path out of /workspace: %d %s", rec.Code, rec.Body)
	}
}

// An image an agent can't take is refused with the attachments as the error's location, which
// the browser notes read to send their text alone; a new chat whose first prompt was refused
// goes again.
func TestChatRefusesImagesTheAgentCantTake(t *testing.T) {
	agent := &acptest.Agent{SessionID: "ses_1", Init: json.RawMessage(`{"protocolVersion":1,"agentCapabilities":{"loadSession":true,` +
		`"promptCapabilities":{"image":false,"embeddedContext":true},"sessionCapabilities":{"resume":{}}},"authMethods":[],"agentInfo":{"name":"fake","version":"1"}}`)}
	h, s, _, env := newChatServer(t, agent)
	prov := createProvider(t, h, env, `{"name":"Anthropic","kind":"anthropic_api","apiKey":"`+providerKey+`"}`)
	sb := newChatSandbox(t, h, s, env, prov.ID, "claude")
	envBase := testOrigin + "/api/environments/" + env.ID
	const shot = `{"text":"1. At [10, 20]: this","attachments":[{"name":"notes.jpg","mimeType":"image/jpeg","data":"/9j/4A=="}]}`

	refused := func(rec *httptest.ResponseRecorder, what string) {
		t.Helper()
		var body struct {
			Errors []struct{ Location, Message string }
		}
		if rec.Code != http.StatusUnprocessableEntity || json.Unmarshal(rec.Body.Bytes(), &body) != nil ||
			len(body.Errors) != 1 || body.Errors[0].Location != "body.attachments" {
			t.Fatalf("%s: %d %s", what, rec.Code, rec.Body)
		}
	}
	refused(do(h, "POST", envBase+"/sandboxes/"+sb.ID+"/chats", shot), "a new chat")
	if list := decode[[]store.Chat](t, do(h, "GET", envBase+"/chats", "")); len(list) != 0 {
		t.Fatalf("the refused chat stayed: %+v", list)
	}
	rec := do(h, "POST", envBase+"/sandboxes/"+sb.ID+"/chats", `{"text":"1. At [10, 20]: this"}`)
	if rec.Code != http.StatusCreated {
		t.Fatalf("the text alone: %d %s", rec.Code, rec.Body)
	}
	base := envBase + "/chats/" + decode[store.Chat](t, rec).ID
	waitIdle(t, h, base)
	refused(do(h, "POST", base+"/queue", shot), "the queue")
}

func TestChatUndoAndFiles(t *testing.T) {
	h, s, g, env := newChatServer(t, &acptest.Agent{SessionID: "ses_1"})
	prov := createProvider(t, h, env, `{"name":"Anthropic","kind":"anthropic_api","apiKey":"`+providerKey+`"}`)
	sb := newChatSandbox(t, h, s, env, prov.ID, "claude")
	envBase := testOrigin + "/api/environments/" + env.ID
	rec := do(h, "POST", envBase+"/sandboxes/"+sb.ID+"/chats", `{"text":"Edit a.txt"}`)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create: %d %s", rec.Code, rec.Body)
	}
	base := envBase + "/chats/" + decode[store.Chat](t, rec).ID
	log := waitIdle(t, h, base)
	turn := log.Turns[0]
	if !turn.Undoable || turn.Changes == nil || len(turn.Changes.Files) != 1 || turn.Changes.Files[0].Path != "a.txt" {
		t.Fatalf("turn %+v", turn)
	}
	ch := decode[chat.TurnChanges](t, do(h, "GET", base+"/turns/"+turn.ID+"/changes", ""))
	if len(ch.Files) != 1 || !strings.Contains(ch.Files[0].Diff, "+2") {
		t.Fatalf("changes %+v", ch)
	}
	if rec := do(h, "POST", base+"/turns/"+turn.ID+"/undo", ""); rec.Code != http.StatusNoContent {
		t.Fatalf("undo: %d %s", rec.Code, rec.Body)
	}
	g.mu.Lock()
	last := g.snaps[len(g.snaps)-1]
	g.mu.Unlock()
	if last.Op != agentproto.SnapshotRestore || last.ID != turn.ID {
		t.Fatalf("restore %+v", last)
	}
	if log := decode[chat.Log](t, do(h, "GET", base, "")); log.Turns[0].UndoneAt == nil || log.Turns[0].Undoable {
		t.Fatalf("undone %+v", log.Turns[0])
	}
	if rec := do(h, "POST", base+"/turns/"+turn.ID+"/undo", ""); rec.Code != http.StatusConflict {
		t.Fatalf("undo again: %d %s", rec.Code, rec.Body)
	}
	if rec := do(h, "POST", base+"/turns/nope/undo", ""); rec.Code != http.StatusNotFound {
		t.Fatalf("undo a missing turn: %d", rec.Code)
	}

	files := envBase + "/sandboxes/" + sb.ID + "/files"
	if list := decode[FileList](t, do(h, "GET", files, "")); len(list.Entries) != 2 || list.Entries[0].Type != "dir" {
		t.Fatalf("list %+v", list)
	}
	if f := decode[FileContent](t, do(h, "GET", files+"/content?path=a.txt", "")); string(f.Data) != "2\n" || f.Size != 2 {
		t.Fatalf("read %+v", f)
	}
	for _, q := range []string{"/content", "/content?path=link/x", "?path=link"} {
		if rec := do(h, "GET", files+q, ""); rec.Code != http.StatusUnprocessableEntity {
			t.Fatalf("%s: %d %s", q, rec.Code, rec.Body)
		}
	}
	if rec := do(h, "GET", files+"?root=fs", ""); rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), "restart the sandbox") {
		t.Fatalf("older guest: %d %s", rec.Code, rec.Body)
	}
	if rec := do(h, "GET", envBase+"/sandboxes/nope/files", ""); rec.Code != http.StatusNotFound {
		t.Fatalf("missing sandbox: %d", rec.Code)
	}
}

func TestAnswerQuestionAPIValidation(t *testing.T) {
	agent := &acptest.Agent{SessionID: "ses_question", Turns: []acptest.Turn{{Steps: []acptest.Step{{Elicit: json.RawMessage(
		`{"mode":"form","message":"Which database?","requestedSchema":{"type":"object","properties":{"db":{"type":"string","enum":["sqlite","postgres"]}},"required":["db"]}}`)}}}}}
	h, s, _, env := newChatServer(t, agent)
	prov := createProvider(t, h, env, `{"name":"Anthropic","kind":"anthropic_api","apiKey":"`+providerKey+`"}`)
	sb := newChatSandbox(t, h, s, env, prov.ID, "claude")
	envBase := testOrigin + "/api/environments/" + env.ID
	c := decode[store.Chat](t, do(h, "POST", envBase+"/sandboxes/"+sb.ID+"/chats", `{"text":"set up"}`))
	base := envBase + "/chats/" + c.ID
	var question chat.Item
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) && question.ID == "" {
		log := decode[chat.Log](t, do(h, "GET", base, ""))
		for _, item := range log.Items {
			if item.Kind == chat.KindQuestion {
				question = item
				break
			}
		}
		time.Sleep(10 * time.Millisecond)
	}
	if question.ID == "" {
		t.Fatal("no question item")
	}
	answerURL := base + "/items/" + question.ID + "/answer"
	if rec := do(h, "POST", answerURL, `{"action":"accept","content":{"db":"mysql"}}`); rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("invalid answer: %d %s", rec.Code, rec.Body)
	}
	if rec := do(h, "POST", answerURL, `{"action":"accept","content":{"db":"sqlite"}}`); rec.Code != http.StatusNoContent {
		t.Fatalf("valid answer: %d %s", rec.Code, rec.Body)
	}
	waitIdle(t, h, base)
	if rec := do(h, "POST", answerURL, `{"action":"decline"}`); rec.Code != http.StatusConflict {
		t.Fatalf("answer after turn: %d %s", rec.Code, rec.Body)
	}
}

func TestChatPermissionDecisionAPIValidation(t *testing.T) {
	permission := `{"toolCall":{"toolCallId":"t1","title":"Run","kind":"execute"},"options":[{"optionId":"allow","name":"Allow","kind":"allow_always"}]}`
	agent := &acptest.Agent{SessionID: "ses_permission", Turns: []acptest.Turn{{Steps: []acptest.Step{{Permission: json.RawMessage(permission)}, {WaitCancel: true}}}}}
	h, s, _, env := newChatServer(t, agent)
	s.Integrations = append(s.Integrations, s.Chats)
	prov := createProvider(t, h, env, `{"name":"Anthropic","kind":"anthropic_api","apiKey":"`+providerKey+`"}`)
	sb := newChatSandbox(t, h, s, env, prov.ID, "claude")
	envBase := testOrigin + "/api/environments/" + env.ID
	created := do(h, "POST", envBase+"/sandboxes/"+sb.ID+"/chats", `{"text":"run"}`)
	if created.Code != http.StatusCreated {
		t.Fatalf("create chat: %d %s", created.Code, created.Body)
	}
	c := decode[store.Chat](t, created)
	var approval store.Approval
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) && approval.ID == "" {
		list, err := s.Store.Approvals(context.Background(), env.ID, store.StatusPending, 10)
		if err != nil {
			t.Fatal(err)
		}
		for _, item := range list {
			if item.Kind == chat.ApprovalKind {
				approval = item
				break
			}
		}
		time.Sleep(10 * time.Millisecond)
	}
	if approval.ID == "" {
		t.Fatal("no permission approval")
	}
	decideURL := envBase + "/approvals/" + approval.ID + "/decide"
	if rec := do(h, "POST", decideURL, `{"action":"deny"}`); rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("unavailable deny option: %d %s", rec.Code, rec.Body)
	}
	if got, _ := s.Store.Approval(context.Background(), env.ID, approval.ID); got.Status != store.StatusPending {
		t.Fatalf("invalid decision consumed approval: %s", got.Status)
	}
	base := envBase + "/chats/" + c.ID
	if rec := do(h, "POST", base+"/cancel", ""); rec.Code != http.StatusNoContent {
		t.Fatalf("cancel: %d %s", rec.Code, rec.Body)
	}
	waitIdle(t, h, base)
}

// A Claude subscription's chats run `studio-agent claude-acp`, which runs Claude Code itself.
// Until the provider is signed in, a chat needs the sign-in first.
func TestChatsClaudeSubscription(t *testing.T) {
	h, s, g, env := newChatServer(t, &acptest.Agent{SessionID: "ses_1"})
	ctx := context.Background()
	prov, err := s.Store.CreateProvider(ctx, store.Provider{ID: store.NewID(), EnvironmentID: env.ID, Name: "Max", Kind: "claude_subscription"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	sb := newChatSandbox(t, h, s, env, prov.ID, "claude")
	envBase := testOrigin + "/api/environments/" + env.ID
	url := envBase + "/sandboxes/" + sb.ID + "/chats"
	if rec := do(h, "POST", url, `{"text":"Hi"}`); rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), "needs a sign-in first") {
		t.Fatalf("a chat before the sign-in: %d %s", rec.Code, rec.Body)
	}
	const token = "sk-ant-oat01-AbCdEfGhIjKlMnOpQrStUvWx_-123456"
	sec, err := s.Vault.Prepare(env.ID, "PROVIDER_MAX_KEY", token, []string{"api.anthropic.com"}, "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Store.AttachProviderSecret(ctx, env.ID, prov.ID, sec); err != nil {
		t.Fatal(err)
	}
	s.Vault.Changed(env.ID)
	rec := do(h, "POST", url, `{"text":"Hi"}`)
	if rec.Code != http.StatusCreated {
		t.Fatalf("a chat after the sign-in: %d %s", rec.Code, rec.Body)
	}
	waitIdle(t, h, envBase+"/chats/"+decode[store.Chat](t, rec).ID)

	// The agent is the shim, and it gets the placeholder, never the token.
	if len(g.acp) != 1 || strings.Join(g.acp[0].Command, " ") != harness.AgentPath+" claude-acp" ||
		!strings.HasPrefix(g.acp[0].Env["CLAUDE_CODE_OAUTH_TOKEN"], "studio-") {
		t.Fatalf("acp: %+v", g.acp)
	}
	sent, _ := json.Marshal(g.acp)
	if strings.Contains(string(sent), token) {
		t.Fatalf("the token reached the guest: %s", sent)
	}
}

type sseEvent struct {
	event string
	id    int64
	data  string
}

// readEvents reads SSE events from r into a channel until it closes.
func readEvents(r io.Reader) <-chan sseEvent {
	ch := make(chan sseEvent, 64)
	go func() {
		defer close(ch)
		sc := bufio.NewScanner(r)
		sc.Buffer(nil, 1<<20)
		var e sseEvent
		for sc.Scan() {
			line := sc.Text()
			switch {
			case line == "":
				if e.event != "" {
					ch <- e
				}
				e = sseEvent{}
			case strings.HasPrefix(line, "event: "):
				e.event = line[7:]
			case strings.HasPrefix(line, "id: "):
				e.id, _ = strconv.ParseInt(line[4:], 10, 64)
			case strings.HasPrefix(line, "data: "):
				e.data = line[6:]
			}
		}
	}()
	return ch
}

func next(t *testing.T, ch <-chan sseEvent, event string, match func(string) bool) sseEvent {
	t.Helper()
	timeout := time.After(5 * time.Second)
	for {
		select {
		case e, ok := <-ch:
			if !ok {
				t.Fatalf("the stream ended waiting for %s", event)
			}
			if e.event == event && match(e.data) {
				return e
			}
		case <-timeout:
			t.Fatalf("no %s event", event)
		}
	}
}

func TestChatStream(t *testing.T) {
	agent := &acptest.Agent{SessionID: "ses_1", Turns: []acptest.Turn{
		{Steps: []acptest.Step{{Update: json.RawMessage(`{"sessionUpdate":"agent_message_chunk","content":{"type":"text","text":"One"}}`)}}},
		{Steps: []acptest.Step{{Update: json.RawMessage(`{"sessionUpdate":"agent_message_chunk","content":{"type":"text","text":"Two"}}`)}}},
	}}
	h, s, _, env := newChatServer(t, agent)
	prov := createProvider(t, h, env, `{"name":"Anthropic","kind":"anthropic_api","apiKey":"`+providerKey+`"}`)
	sb := newChatSandbox(t, h, s, env, prov.ID, "claude")
	srv := httptest.NewServer(h)
	defer srv.Close()
	envBase := testOrigin + "/api/environments/" + env.ID
	c := decode[store.Chat](t, do(h, "POST", envBase+"/sandboxes/"+sb.ID+"/chats", `{"text":"First"}`))
	base := envBase + "/chats/" + c.ID
	waitIdle(t, h, base)

	open := func(header ...string) (<-chan sseEvent, func()) {
		ctx, cancel := context.WithCancel(context.Background())
		req, _ := http.NewRequestWithContext(ctx, "GET", srv.URL+"/api/environments/"+env.ID+"/chats/"+c.ID+"/stream", nil)
		for i := 0; i+1 < len(header); i += 2 {
			req.Header.Set(header[i], header[i+1])
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil || resp.StatusCode != http.StatusOK {
			t.Fatalf("stream: %v %v", resp, err)
		}
		return readEvents(resp.Body), func() { cancel(); resp.Body.Close() }
	}

	// From the start: the first turn's items, then the chat.
	ch, stop := open()
	last := next(t, ch, "item", func(d string) bool { return strings.Contains(d, `"One"`) })
	chatEvent := next(t, ch, "chat", func(d string) bool { return strings.Contains(d, `"state":"idle"`) })
	if chatEvent.id < last.id {
		t.Fatalf("chat rev %d before item rev %d", chatEvent.id, last.id)
	}
	stop()

	// Resuming after the last ID sends only what changed since: the second turn.
	ch, stop = open("Last-Event-ID", strconv.FormatInt(chatEvent.id, 10))
	defer stop()
	next(t, ch, "chat", func(string) bool { return true })
	if rec := do(h, "POST", base+"/prompt", `{"text":"Second"}`); rec.Code != http.StatusAccepted {
		t.Fatalf("prompt: %d %s", rec.Code, rec.Body)
	}
	// The open stream follows the chat's state too: running while the turn works, idle again
	// once it ends. A stream that wakes only after the turn ended finds the chat idle, as it
	// last sent it, and sends no chat event: its client has missed nothing then.
	var seen []string
	idle, two := true, false
	timeout := time.After(10 * time.Second)
	for !two || !idle {
		select {
		case e, ok := <-ch:
			if !ok {
				t.Fatal("the stream ended during the turn")
			}
			switch e.event {
			case "item":
				if e.id <= chatEvent.id {
					t.Fatalf("resent %s %d", e.data, e.id)
				}
				seen = append(seen, e.data)
				two = two || strings.Contains(e.data, `"Two"`)
			case "chat":
				idle = strings.Contains(e.data, `"state":"idle"`)
			}
		case <-timeout:
			t.Fatalf("items %v, idle %v", seen, idle)
		}
	}
	if !strings.Contains(seen[0], `"Second"`) {
		t.Fatalf("items: %v", seen)
	}

	// Deleting the chat ends its stream.
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		for range ch {
		}
	}()
	if rec := do(h, "DELETE", base, ""); rec.Code != http.StatusNoContent {
		t.Fatalf("delete: %d", rec.Code)
	}
	wg.Wait()
}

// TestChatStreamQueueError: a waiting prompt that can't go when the turn before it ends keeps its
// ID, and the chat's stream sends the queue again with the reason.
func TestChatStreamQueueError(t *testing.T) {
	release := make(chan struct{})
	var prompts atomic.Int32
	agent := &acptest.Agent{SessionID: "ses_1", BeforePrompt: func() {
		if prompts.Add(1) == 1 {
			<-release
		}
	}}
	h, s, g, env := newChatServer(t, agent)
	prov := createProvider(t, h, env, `{"name":"Anthropic","kind":"anthropic_api","apiKey":"`+providerKey+`"}`)
	sb := newChatSandbox(t, h, s, env, prov.ID, "claude")
	srv := httptest.NewServer(h)
	defer srv.Close()
	envBase := testOrigin + "/api/environments/" + env.ID
	c := decode[store.Chat](t, do(h, "POST", envBase+"/sandboxes/"+sb.ID+"/chats", `{"text":"work"}`))
	base := envBase + "/chats/" + c.ID

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, "GET", srv.URL+"/api/environments/"+env.ID+"/chats/"+c.ID+"/stream", nil)
	resp, err := http.DefaultClient.Do(req)
	if err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("stream: %v %v", resp, err)
	}
	defer resp.Body.Close()
	ch := readEvents(resp.Body)
	next(t, ch, "queue", func(d string) bool { return d == "[]" })

	rec := do(h, "POST", base+"/queue?after=true", `{"text":"next"}`)
	if rec.Code != http.StatusAccepted || !strings.Contains(rec.Body.String(), `"queued":true`) {
		t.Fatalf("queue: %d %s", rec.Code, rec.Body)
	}
	next(t, ch, "queue", func(d string) bool { return strings.Contains(d, `"next"`) && !strings.Contains(d, `"error"`) })

	// The sandbox stops: the turn ends, and the agent can't start again for the waiting prompt.
	g.mu.Lock()
	g.openErr = errors.New("the sandbox is stopped")
	g.mu.Unlock()
	g.killAgent()
	close(release)
	next(t, ch, "queue", func(d string) bool {
		return strings.Contains(d, `"next"`) && strings.Contains(d, "the sandbox is stopped")
	})
}

// TestChatModel: a teammate offers models besides its default, a chat picks one of them, and the
// agent switches its session to it with the next message; back on the default the chat's model is
// empty again, and a model the teammate doesn't offer is refused.
func TestChatModel(t *testing.T) {
	agent := &acptest.Agent{SessionID: "ses_1", Turns: make([]acptest.Turn, 3)}
	h, s, _, env := newChatServer(t, agent)
	prov := createProvider(t, h, env, `{"name":"Anthropic","kind":"anthropic_api","apiKey":"`+providerKey+`"}`)
	sb := newChatSandbox(t, h, s, env, prov.ID, "claude")
	envBase := testOrigin + "/api/environments/" + env.ID

	rec := do(h, "PUT", envBase+"/teammates/"+sb.TeammateID, `{"name":"Ada claude","harness":"claude","providerId":"`+prov.ID+
		`","model":"claude-sonnet-4-5","models":[" claude-opus-5-5 ","claude-sonnet-4-5","claude-opus-5-5",""]}`)
	if tm := decode[store.Teammate](t, rec); rec.Code != http.StatusOK || strings.Join(tm.Models, ",") != "claude-opus-5-5" {
		t.Fatalf("teammate: %d %s", rec.Code, rec.Body)
	}
	if rec := do(h, "PUT", envBase+"/teammates/"+sb.TeammateID, `{"name":"Ada claude","harness":"claude","providerId":"`+prov.ID+
		`","model":"claude-sonnet-4-5","models":["bad model"]}`); rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("a model with a space: %d %s", rec.Code, rec.Body)
	}

	rec = do(h, "POST", envBase+"/sandboxes/"+sb.ID+"/chats", `{"text":"Hi"}`)
	c := decode[store.Chat](t, rec)
	base := envBase + "/chats/" + c.ID
	if log := waitIdle(t, h, base); log.Turns[0].Model != "claude-sonnet-4-5" || log.Chat.Model != "" {
		t.Fatalf("first turn: %+v", log.Turns[0])
	}
	if rec := do(h, "PUT", base+"/model", `{"model":"gpt-5"}`); rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("a model not offered: %d %s", rec.Code, rec.Body)
	}
	if rec := do(h, "PUT", base+"/model", `{"model":"claude-opus-5-5"}`); rec.Code != http.StatusOK || decode[store.Chat](t, rec).Model != "claude-opus-5-5" {
		t.Fatalf("pick: %d %s", rec.Code, rec.Body)
	}
	if rec := do(h, "POST", base+"/prompt", `{"text":"Again"}`); rec.Code != http.StatusAccepted {
		t.Fatalf("prompt: %d %s", rec.Code, rec.Body)
	}
	if log := waitIdle(t, h, base); log.Turns[1].Model != "claude-opus-5-5" {
		t.Fatalf("second turn: %+v", log.Turns[1])
	}
	if rec := do(h, "PUT", base+"/model", `{"model":"claude-sonnet-4-5"}`); rec.Code != http.StatusOK || decode[store.Chat](t, rec).Model != "" {
		t.Fatalf("back to the default: %d %s", rec.Code, rec.Body)
	}
	do(h, "POST", base+"/prompt", `{"text":"Once more"}`)
	waitIdle(t, h, base)
	if got := agent.SwitchedModels(); strings.Join(got, ",") != "claude-opus-5-5,claude-sonnet-4-5" {
		t.Fatalf("switched to %q", got)
	}
}

// A chat thinks as long as its teammate says, until it has a level of its own.
func TestChatEffort(t *testing.T) {
	agent := &acptest.Agent{SessionID: "ses_1", Turns: make([]acptest.Turn, 3)}
	h, s, _, env := newChatServer(t, agent)
	prov := createProvider(t, h, env, `{"name":"Anthropic","kind":"anthropic_api","apiKey":"`+providerKey+`"}`)
	sb := newChatSandbox(t, h, s, env, prov.ID, "claude")
	envBase := testOrigin + "/api/environments/" + env.ID
	if rec := do(h, "PUT", envBase+"/teammates/"+sb.TeammateID+"/effort", `{"effort":"endless"}`); rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("an unknown level: %d %s", rec.Code, rec.Body)
	}
	rec := do(h, "PUT", envBase+"/teammates/"+sb.TeammateID+"/effort", `{"effort":"medium"}`)
	if tm := decode[store.Teammate](t, rec); rec.Code != http.StatusOK || tm.Effort != "medium" {
		t.Fatalf("teammate: %d %s", rec.Code, rec.Body)
	}
	c := decode[store.Chat](t, do(h, "POST", envBase+"/sandboxes/"+sb.ID+"/chats", `{"text":"Hi"}`))
	base := envBase + "/chats/" + c.ID
	waitIdle(t, h, base)
	if rec := do(h, "PUT", base+"/effort", `{"effort":"max"}`); rec.Code != http.StatusOK || decode[store.Chat](t, rec).Effort != "max" {
		t.Fatalf("chat: %d %s", rec.Code, rec.Body)
	}
	do(h, "POST", base+"/prompt", `{"text":"Again"}`)
	waitIdle(t, h, base)
	if rec := do(h, "PUT", base+"/effort", `{"effort":""}`); rec.Code != http.StatusOK || decode[store.Chat](t, rec).Effort != "" {
		t.Fatalf("back to the teammate's: %d %s", rec.Code, rec.Body)
	}
	do(h, "POST", base+"/prompt", `{"text":"Once more"}`)
	waitIdle(t, h, base)
	if got := agent.SetEfforts(); strings.Join(got, ",") != "medium,max,medium" {
		t.Fatalf("set %q", got)
	}
	if rec := do(h, "PUT", envBase+"/chats/nope/effort", `{"effort":"low"}`); rec.Code != http.StatusNotFound {
		t.Fatalf("missing chat: %d %s", rec.Code, rec.Body)
	}
}

// A chat the user renamed keeps its title when the agent names the chat again.
func TestRenameChat(t *testing.T) {
	agent := &acptest.Agent{SessionID: "ses_1", Turns: []acptest.Turn{{}, {Steps: []acptest.Step{
		{Update: json.RawMessage(`{"sessionUpdate":"session_info_update","title":"The agent's title"}`)},
	}}}}
	h, s, _, env := newChatServer(t, agent)
	prov := createProvider(t, h, env, `{"name":"Anthropic","kind":"anthropic_api","apiKey":"`+providerKey+`"}`)
	sb := newChatSandbox(t, h, s, env, prov.ID, "claude")
	envBase := testOrigin + "/api/environments/" + env.ID
	c := decode[store.Chat](t, do(h, "POST", envBase+"/sandboxes/"+sb.ID+"/chats", `{"text":"Fix the build"}`))
	base := envBase + "/chats/" + c.ID
	if log := waitIdle(t, h, base); log.Chat.Title != "Fix the build" {
		t.Fatalf("first title: %q", log.Chat.Title)
	}
	if rec := do(h, "PUT", base+"/title", `{"title":"   "}`); rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("blank: %d %s", rec.Code, rec.Body)
	}
	rec := do(h, "PUT", base+"/title", `{"title":"  Build   fix "}`)
	if got := decode[store.Chat](t, rec); rec.Code != http.StatusOK || got.Title != "Build fix" || !got.TitleSet {
		t.Fatalf("rename: %d %s", rec.Code, rec.Body)
	}
	do(h, "POST", base+"/prompt", `{"text":"Again"}`)
	if log := waitIdle(t, h, base); log.Chat.Title != "Build fix" {
		t.Fatalf("after the agent's title: %q", log.Chat.Title)
	}
	if rec := do(h, "PUT", envBase+"/chats/nope/title", `{"title":"x"}`); rec.Code != http.StatusNotFound {
		t.Fatalf("missing chat: %d %s", rec.Code, rec.Body)
	}
}

// A picture an agent's message shows is served from its copy; one that couldn't be copied
// says why, and a path the message doesn't show is no picture.
func TestChatImage(t *testing.T) {
	agent := &acptest.Agent{SessionID: "ses_1", Turns: []acptest.Turn{
		{Steps: []acptest.Step{{Update: json.RawMessage(`{"sessionUpdate":"agent_message_chunk","content":{"type":"text","text":"See ![the page](/tmp/shot.png)"}}`)}}},
	}}
	h, s, _, env := newChatServer(t, agent)
	s.Chats.Images = t.TempDir()
	prov := createProvider(t, h, env, `{"name":"Anthropic","kind":"anthropic_api","apiKey":"`+providerKey+`"}`)
	sb := newChatSandbox(t, h, s, env, prov.ID, "claude")
	envBase := testOrigin + "/api/environments/" + env.ID
	rec := do(h, "POST", envBase+"/sandboxes/"+sb.ID+"/chats", `{"text":"Show me"}`)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create: %d %s", rec.Code, rec.Body)
	}
	c := decode[store.Chat](t, rec)
	log := waitIdle(t, h, envBase+"/chats/"+c.ID)
	image := envBase + "/chats/" + c.ID + "/items/" + log.Items[1].ID + "/image?src="
	// This guest is from before the whole computer's root, so it can't send the picture.
	if rec := do(h, "GET", image+"/tmp/shot.png", ""); rec.Code != http.StatusNotFound || !strings.Contains(rec.Body.String(), "Restart the computer") {
		t.Fatalf("older guest: %d %s", rec.Code, rec.Body)
	}
	if rec := do(h, "GET", image+"/etc/passwd", ""); rec.Code != http.StatusNotFound || !strings.Contains(rec.Body.String(), "no such picture") {
		t.Fatalf("not shown: %d %s", rec.Code, rec.Body)
	}
	if err := os.WriteFile(filepath.Join(s.Chats.Images, "a.png"), []byte("\x89PNG\r\n\x1a\n0000"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := s.Store.PutChatImage(context.Background(), store.ChatImage{ItemID: log.Items[1].ID, Src: "/tmp/shot.png", ChatID: c.ID,
		File: "a.png", MimeType: "image/png", Size: 12}); err != nil {
		t.Fatal(err)
	}
	rec = do(h, "GET", image+"/tmp/shot.png", "")
	if rec.Code != http.StatusOK || rec.Header().Get("Content-Type") != "image/png" || rec.Header().Get("X-Content-Type-Options") != "nosniff" || rec.Body.Len() != 12 {
		t.Fatalf("copied picture: %d %v %d", rec.Code, rec.Header(), rec.Body.Len())
	}
}
