package chat

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net"
	"path"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/lukaskoebe/sandbox-studio/internal/acp"
	"github.com/lukaskoebe/sandbox-studio/internal/acp/acptest"
	"github.com/lukaskoebe/sandbox-studio/internal/agentchan"
	"github.com/lukaskoebe/sandbox-studio/internal/agentproto"
	"github.com/lukaskoebe/sandbox-studio/internal/approvals"
	"github.com/lukaskoebe/sandbox-studio/internal/events"
	"github.com/lukaskoebe/sandbox-studio/internal/harness"
	"github.com/lukaskoebe/sandbox-studio/internal/store"
)

// fakeGuest serves every ACP stream with one scripted agent and keeps tmux sessions as a
// list.
type fakeGuest struct {
	agent    *acptest.Agent
	mu       sync.Mutex
	opens    []agentproto.StartACP
	files    int
	conns    []io.ReadWriteCloser
	sessions []agentproto.Session
	started  []agentproto.StartSession
	startErr error // returned by StartSession when set
	killed   []string
	kept     int // files a restore says stayed
	// The workspace as path → content, and its snapshots by ID.
	ws    map[string]string
	snaps map[string]map[string]string
	// turnEdits are what the next turns change, applied as each turn ends.
	turnEdits []map[string]string
	snapErr   error
	noRoom    bool // snapshots are taken but not kept, as on a full disk
	disks     []agentproto.Disk
	// slots, when set, is how many agents run at once, as the guest's MaxACPProcesses;
	// running holds the chats whose stream is open.
	slots    int
	running  map[string]bool
	openErr  error         // returned by OpenACP when set
	openHold chan struct{} // OpenACP waits for it to close, when set
	// newAgent, when set, serves each stream with an agent of its own, for chats that run
	// side by side; an acptest.Agent serves one stream at a time.
	newAgent func() *acptest.Agent
	// agentFor, when set, picks the agent of a stream, such as by its harness.
	agentFor func(agentproto.StartACP) *acptest.Agent
	repos    []agentproto.GitRepo // what FilesGit lists
	// pics are files anywhere on the computer by absolute path, read through the root "fs";
	// older answers their range reads as a guest from before them does.
	pics  map[string][]byte
	older bool
	// taskLog and taskLogErr answer TaskLog, whose requests taskLogs keeps.
	taskLog    agentproto.TaskLog
	taskLogErr error
	taskLogs   []agentproto.TaskLogRequest
}

func (g *fakeGuest) TaskLog(_ context.Context, _ string, req agentproto.TaskLogRequest) (agentproto.TaskLog, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.taskLogs = append(g.taskLogs, req)
	return g.taskLog, g.taskLogErr
}

func (g *fakeGuest) Disks(context.Context, string) ([]agentproto.Disk, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.disks, nil
}

func (g *fakeGuest) Snapshot(_ context.Context, _ string, req agentproto.SnapshotRequest) (agentproto.SnapshotReply, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.snapErr != nil {
		return agentproto.SnapshotReply{}, g.snapErr
	}
	if g.snaps == nil {
		g.snaps = map[string]map[string]string{}
	}
	diff := func(a, b map[string]string, diffs bool) []agentproto.FileChange {
		var out []agentproto.FileChange
		for p, x := range a {
			if y, ok := b[p]; !ok {
				out = append(out, agentproto.FileChange{Path: p, Status: "deleted", Removed: 1})
			} else if x != y {
				c := agentproto.FileChange{Path: p, Status: "modified", Added: 1, Removed: 1}
				if diffs {
					c.Diff = "-" + x + "\n+" + y + "\n"
				}
				out = append(out, c)
			}
		}
		for p := range b {
			if _, ok := a[p]; !ok {
				out = append(out, agentproto.FileChange{Path: p, Status: "added", Added: 1})
			}
		}
		slices.SortFunc(out, func(x, y agentproto.FileChange) int { return strings.Compare(x.Path, y.Path) })
		return out
	}
	switch req.Op {
	case agentproto.SnapshotTake:
		if strings.HasSuffix(req.ID, "-after") && len(g.turnEdits) > 0 {
			g.apply(g.turnEdits[0])
			g.turnEdits = g.turnEdits[1:]
		}
		g.snaps[req.ID] = maps.Clone(g.ws)
		var r agentproto.SnapshotReply
		if base, ok := g.snaps[req.Base]; ok {
			r.Changes = diff(base, g.ws, false)
		}
		if g.noRoom {
			delete(g.snaps, req.ID)
			r.NoRoom = true
		}
		return r, nil
	case agentproto.SnapshotChanges:
		a, ok1 := g.snaps[req.Base]
		b, ok2 := g.snaps[req.ID]
		if !ok1 || !ok2 {
			return agentproto.SnapshotReply{}, errors.New("no such snapshot")
		}
		return agentproto.SnapshotReply{Changes: diff(a, b, true)}, nil
	case agentproto.SnapshotRestore:
		snap, ok := g.snaps[req.ID]
		if !ok {
			return agentproto.SnapshotReply{}, errors.New("no such snapshot")
		}
		g.ws = maps.Clone(snap)
		return agentproto.SnapshotReply{Restored: len(snap), Kept: g.kept}, nil
	case agentproto.SnapshotGC:
		for id := range g.snaps {
			if !slices.Contains(req.Keep, id) {
				delete(g.snaps, id)
			}
		}
		return agentproto.SnapshotReply{}, nil
	}
	return agentproto.SnapshotReply{}, errors.New("bad op")
}

func (g *fakeGuest) Upload(_ context.Context, _ string, _ agentproto.UploadRequest, _ io.Reader) (agentproto.UploadReply, error) {
	return agentproto.UploadReply{}, errors.New("uploads are not faked")
}

func (g *fakeGuest) Files(_ context.Context, _ string, req agentproto.FilesRequest) (agentproto.FilesReply, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if req.Root == agentproto.FilesRootFS {
		return g.fsFiles(req)
	}
	if req.Op == agentproto.FilesGit {
		return agentproto.FilesReply{Repos: g.repos}, nil
	}
	if req.Op == agentproto.FilesRead {
		if c, ok := g.ws[req.Path]; ok {
			return agentproto.FilesReply{Size: int64(len(c)), MimeType: "text/plain; charset=utf-8", Data: []byte(c)}, nil
		}
		return agentproto.FilesReply{}, errors.New("no such file or directory")
	}
	var r agentproto.FilesReply
	for p, c := range g.ws {
		if !strings.Contains(p, "/") {
			r.Entries = append(r.Entries, agentproto.FileEntry{Name: p, Type: "file", Size: int64(len(c))})
		}
	}
	return r, nil
}

// fsFiles answers for the whole computer, from pics.
func (g *fakeGuest) fsFiles(req agentproto.FilesRequest) (agentproto.FilesReply, error) {
	g.files++
	r := agentproto.FilesReply{Root: req.Root}
	switch req.Op {
	case agentproto.FilesReadRange:
		if g.older {
			return r, errors.New("unknown files op")
		}
		b, ok := g.pics["/"+req.Path]
		if !ok {
			return r, errors.New("no such file or directory")
		}
		from := min(int(req.Offset), len(b))
		r.Size, r.Data = int64(len(b)), b[from:min(from+int(min(req.Limit, agentproto.MaxRangeBytes)), len(b))]
	case agentproto.FilesList:
		for p, b := range g.pics {
			if path.Dir(p) == "/"+req.Path {
				r.Entries = append(r.Entries, agentproto.FileEntry{Name: path.Base(p), Type: "file", Size: int64(len(b))})
			}
		}
	case agentproto.FilesRead:
		b, ok := g.pics["/"+req.Path]
		if !ok {
			return r, errors.New("no such file or directory")
		}
		r.Size, r.Data = int64(len(b)), b
	}
	return r, nil
}

// apply changes the fake workspace; an empty content deletes.
func (g *fakeGuest) apply(files map[string]string) {
	if g.ws == nil {
		g.ws = map[string]string{}
	}
	for p, c := range files {
		if c == "" {
			delete(g.ws, p)
		} else {
			g.ws[p] = c
		}
	}
}

func (g *fakeGuest) Sessions(context.Context, string) ([]agentproto.Session, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	return append([]agentproto.Session(nil), g.sessions...), nil
}

func (g *fakeGuest) StartSession(_ context.Context, _ string, req agentproto.StartSession) error {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.startErr != nil {
		return g.startErr
	}
	g.started = append(g.started, req)
	g.sessions = append(g.sessions, agentproto.Session{Name: req.Name, Harness: req.Harness, Chat: req.Chat, Windows: 1})
	return nil
}

func (g *fakeGuest) KillSession(_ context.Context, _, name string) error {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.killed = append(g.killed, name)
	g.sessions = slices.DeleteFunc(g.sessions, func(x agentproto.Session) bool { return x.Name == name })
	return nil
}

func (g *fakeGuest) OpenACP(_ context.Context, _ string, req agentproto.StartACP) (io.ReadWriteCloser, error) {
	g.mu.Lock()
	hold := g.openHold
	g.mu.Unlock()
	if hold != nil {
		<-hold
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	g.opens = append(g.opens, req)
	if g.openErr != nil {
		return nil, g.openErr
	}
	if g.slots > 0 && len(g.running) >= g.slots {
		return nil, agentchan.ErrACPFull
	}
	if g.running == nil {
		g.running = map[string]bool{}
	}
	g.running[req.Chat] = true
	agent := g.agent
	if g.newAgent != nil {
		agent = g.newAgent()
	}
	if g.agentFor != nil {
		agent = g.agentFor(req)
	}
	c := &slotConn{Conn: agent.Pipe(), g: g, chat: req.Chat}
	g.conns = append(g.conns, c)
	return c, nil
}

// slotConn frees its chat's slot when it closes.
type slotConn struct {
	net.Conn
	g    *fakeGuest
	chat string
	once sync.Once
}

func (c *slotConn) Close() error {
	c.once.Do(func() {
		c.g.mu.Lock()
		delete(c.g.running, c.chat)
		c.g.mu.Unlock()
	})
	return c.Conn.Close()
}

func (g *fakeGuest) WriteHomeFiles(_ context.Context, _ string, files []agentproto.HomeFile) error {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.files += len(files)
	return nil
}

// killAgent ends the agent's stream as a stopping sandbox would.
func (g *fakeGuest) killAgent() {
	g.mu.Lock()
	conns := slices.Clone(g.conns)
	g.mu.Unlock()
	for _, c := range conns {
		c.Close()
	}
}

type fixture struct {
	s     *Service
	g     *fakeGuest
	sb    store.Sandbox
	chat  store.Chat
	agent *acptest.Agent
}

func newFixture(t *testing.T, agent *acptest.Agent) *fixture {
	t.Helper()
	ctx := context.Background()
	st, err := store.Open(ctx, ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	env, err := st.CreateEnvironment(ctx, "work")
	if err != nil {
		t.Fatal(err)
	}
	prov, err := st.CreateProvider(ctx, store.Provider{ID: store.NewID(), EnvironmentID: env.ID, Name: "p", Kind: "chatgpt_subscription"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	tm, err := st.CreateTeammate(ctx, store.Teammate{EnvironmentID: env.ID, Name: "Ada", Harness: "opencode", ProviderID: prov.ID})
	if err != nil {
		t.Fatal(err)
	}
	sb, err := st.CreateSandbox(ctx, store.Sandbox{EnvironmentID: env.ID, Name: "ada-dev", CPUs: 1, TeammateID: tm.ID})
	if err != nil {
		t.Fatal(err)
	}
	if agent.SessionID == "" {
		agent.SessionID = "ses_1"
	}
	g := &fakeGuest{agent: agent}
	s := &Service{Store: st, Guest: g, Bus: &events.Bus{}, Waiters: &approvals.Waiters{}}
	t.Cleanup(s.Close)
	c, err := s.Create(ctx, sb, "opencode")
	if err != nil {
		t.Fatal(err)
	}
	return &fixture{s: s, g: g, sb: sb, chat: c, agent: agent}
}

func (f *fixture) launch() Launch {
	return Launch{Harness: harness.OpenCode{}, Files: []agentproto.HomeFile{{Path: ".config/opencode/opencode.json"}},
		Command: harness.OpenCode{}.ACPCommand(harness.Provider{}), Env: map[string]string{"OPENAI_API_KEY": "studio-x"}}
}

func (f *fixture) send(t *testing.T, text string) store.ChatTurn {
	t.Helper()
	turn, err := f.s.Send(context.Background(), f.sb.EnvironmentID, f.chat.ID, f.launch(), Prompt{Text: text})
	if err != nil {
		t.Fatal(err)
	}
	return turn
}

// wait waits until the turn ended and the chat is idle again.
func (f *fixture) wait(t *testing.T, turnID string) (store.ChatTurn, Log) {
	t.Helper()
	ctx := context.Background()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		turn, err := f.s.Store.ChatTurn(ctx, f.chat.ID, turnID)
		c, _ := f.s.Store.Chat(ctx, f.sb.EnvironmentID, f.chat.ID)
		if err == nil && turn.EndedAt != nil && c.State != store.ChatRunning {
			log, err := f.s.Get(ctx, f.sb.EnvironmentID, f.chat.ID)
			if err != nil {
				t.Fatal(err)
			}
			return turn, log
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("the turn never ended")
	return store.ChatTurn{}, Log{}
}

func kinds(items []Item) string {
	var k []string
	for _, it := range items {
		s := it.Kind
		if it.Marker != nil {
			s += ":" + it.Marker.Kind
		}
		k = append(k, s)
	}
	return strings.Join(k, ",")
}

func steps(updates ...string) []acptest.Step {
	var out []acptest.Step
	for _, u := range updates {
		out = append(out, acptest.Step{Update: json.RawMessage(u)})
	}
	return out
}

// A note on a denied call, the first message of its chat, doesn't name the chat.
func TestANoteDoesNotNameTheChat(t *testing.T) {
	f := newFixture(t, &acptest.Agent{Turns: []acptest.Turn{{
		Steps: steps(`{"sessionUpdate":"agent_message_chunk","content":{"type":"text","text":"Noted"}}`),
	}}})
	turn, err := f.s.Send(context.Background(), f.sb.EnvironmentID, f.chat.ID, f.launch(), Prompt{
		Text:       "Use the board instead.",
		Suggestion: &FromSuggestion{ID: "a1", Title: "create_issue on Tracker", Call: true},
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, log := f.wait(t, turn.ID); log.Chat.Title != "" {
		t.Fatalf("title %q", log.Chat.Title)
	}
}

func TestChatTurn(t *testing.T) {
	f := newFixture(t, &acptest.Agent{Turns: []acptest.Turn{{
		Steps: steps(`{"sessionUpdate":"agent_message_chunk","content":{"type":"text","text":"Hello"}}`,
			`{"sessionUpdate":"tool_call","toolCallId":"t1","title":"ls","kind":"execute","status":"in_progress"}`,
			`{"sessionUpdate":"tool_call_update","toolCallId":"t1","status":"completed","content":[{"type":"content","content":{"type":"text","text":"a.go"}}]}`,
			`{"sessionUpdate":"usage_update","used":10,"size":100}`),
		Usage: json.RawMessage(`{"inputTokens":5,"outputTokens":7}`),
	}}})
	turn := f.send(t, "List the files\nplease")
	if turn.Seq != 1 || turn.Origin != store.OriginChat {
		t.Fatalf("turn %+v", turn)
	}
	turn, log := f.wait(t, turn.ID)
	if turn.StopReason != "end_turn" {
		t.Fatalf("stop %q", turn.StopReason)
	}
	if got := kinds(log.Items); got != "user,agent,tool" {
		t.Fatalf("items %s", got)
	}
	if log.Items[0].User.Text != "List the files\nplease" || log.Items[1].Text.Text != "Hello" || log.Items[2].Tool.Status != "completed" {
		t.Fatalf("bodies %+v %+v %+v", log.Items[0].User, log.Items[1].Text, log.Items[2].Tool)
	}
	if u := log.Turns[0].Usage; u == nil || string(u.Tokens) != `{"inputTokens":5,"outputTokens":7}` || *u.ContextUsed != 10 {
		t.Fatalf("usage %+v", log.Turns[0].Usage)
	}
	if log.Chat.Title != "List the files" || log.Chat.ACPSessionID != "ses_1" || log.Chat.State != store.ChatIdle {
		t.Fatalf("chat %+v", log.Chat)
	}
	// The agent ran as planned, with Studio's client info and the workspace as cwd.
	if len(f.g.opens) != 1 || f.g.opens[0].Chat != f.chat.ID || f.g.opens[0].Command[0] != "opencode" || f.g.opens[0].Env["OPENAI_API_KEY"] != "studio-x" || f.g.files != 1 {
		t.Fatalf("opens %+v files %d", f.g.opens, f.g.files)
	}
	var init struct {
		ClientInfo struct{ Name, Version string }
	}
	if err := json.Unmarshal(f.agent.Initial, &init); err != nil {
		t.Fatal(err)
	}
	if init.ClientInfo.Name != "sandbox-studio" || init.ClientInfo.Version == "" {
		t.Fatalf("initialize %s", f.agent.Initial)
	}
	if !strings.Contains(string(f.agent.NewReq), `"cwd":"/workspace"`) {
		t.Fatalf("session/new %s", f.agent.NewReq)
	}

	// The second prompt reuses the agent; after the agent went away, the next one
	// resumes the session.
	turn = f.send(t, "again")
	f.wait(t, turn.ID)
	f.g.killAgent()
	deadline := time.Now().Add(5 * time.Second)
	for f.s.get(f.chat.ID) != nil && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	turn = f.send(t, "third")
	if turn.Seq != 3 {
		t.Fatalf("seq %d", turn.Seq)
	}
	f.wait(t, turn.ID)
	calls := strings.Join(f.agent.Called(), ",")
	if strings.Count(calls, "session/new") != 1 || strings.Count(calls, "session/resume") != 1 || len(f.g.opens) != 2 {
		t.Fatalf("calls %s", calls)
	}

	// A page of the log has every turn's header with its message, and the items of the last.
	page, err := f.s.Page(context.Background(), f.chat.EnvironmentID, f.chat.ID, 1, 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(page.Turns) != 3 || page.From != 3 || page.Turns[0].Prompt != "List the files\nplease" || page.Turns[2].Prompt != "third" {
		t.Fatalf("page: from %d, turns %+v", page.From, page.Turns)
	}
	for _, it := range page.Items {
		if it.TurnID != page.Turns[2].ID {
			t.Fatalf("an item of another turn: %+v", it)
		}
	}
	if full, err := f.s.Page(context.Background(), f.chat.EnvironmentID, f.chat.ID, 0, 0); err != nil || full.From != 0 || len(full.Items) <= len(page.Items) || full.Turns[1].Prompt != "again" {
		t.Fatalf("every item: from %d, %d items (%v)", full.From, len(full.Items), err)
	}
}

func TestChatBusyAndEmpty(t *testing.T) {
	promptStarted := make(chan struct{})
	releasePrompt := make(chan struct{})
	var releaseOnce sync.Once
	release := func() { releaseOnce.Do(func() { close(releasePrompt) }) }
	defer release()
	f := newFixture(t, &acptest.Agent{
		Turns:        []acptest.Turn{{Steps: []acptest.Step{{WaitCancel: true}}}},
		BeforePrompt: func() { close(promptStarted); <-releasePrompt },
	})
	ctx := context.Background()
	if _, err := f.s.Send(ctx, f.sb.EnvironmentID, f.chat.ID, f.launch(), Prompt{Text: "  "}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("empty prompt: %v", err)
	}
	turn := f.send(t, "work")
	if err := f.s.Cancel(ctx, f.sb.EnvironmentID, f.chat.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := f.s.Send(ctx, f.sb.EnvironmentID, f.chat.ID, f.launch(), Prompt{Text: "more"}); !errors.Is(err, ErrBusy) || !errors.Is(err, store.ErrConflict) {
		t.Fatalf("second prompt: %v", err)
	}
	select {
	case <-promptStarted:
	case <-time.After(5 * time.Second):
		t.Fatal("the agent did not receive the prompt")
	}
	waitCtx, cancelWait := context.WithTimeout(ctx, 5*time.Second)
	defer cancelWait()
	if err := f.agent.WaitForCall(waitCtx, "session/cancel"); err != nil {
		t.Fatal(err)
	}
	release()
	turn, log := f.wait(t, turn.ID)
	if turn.StopReason != "cancelled" || kinds(log.Items) != "user,marker:stopped" {
		t.Fatalf("stop %q items %s", turn.StopReason, kinds(log.Items))
	}
	promptAt, cancelAt := -1, -1
	for i, method := range f.agent.Called() {
		if method == "session/prompt" && promptAt < 0 {
			promptAt = i
		}
		if method == "session/cancel" && cancelAt < 0 {
			cancelAt = i
		}
	}
	if promptAt < 0 || cancelAt <= promptAt {
		t.Fatalf("ACP calls did not put prompt before cancel: %v", f.agent.Called())
	}
}

// An agent that ignores session/cancel is stopped after the grace period.
func TestChatCancelGrace(t *testing.T) {
	old := cancelGrace
	cancelGrace = 50 * time.Millisecond
	defer func() { cancelGrace = old }()
	f := newFixture(t, &acptest.Agent{Turns: []acptest.Turn{{Steps: []acptest.Step{{Hang: true}}}}})
	turn := f.send(t, "work")
	time.Sleep(20 * time.Millisecond)
	if err := f.s.Cancel(context.Background(), f.sb.EnvironmentID, f.chat.ID); err != nil {
		t.Fatal(err)
	}
	turn, log := f.wait(t, turn.ID)
	if turn.StopReason != StopInterrupted || kinds(log.Items) != "user,marker:interrupted" {
		t.Fatalf("stop %q items %s", turn.StopReason, kinds(log.Items))
	}
}

// A chat whose agent says it has lost the session is orphaned, as ACP words it and as
// OpenCode does.
func TestChatOrphaned(t *testing.T) {
	t.Run("resource not found", func(t *testing.T) { chatOrphaned(t, false) })
	t.Run("OpenCode's session not found", func(t *testing.T) { chatOrphaned(t, true) })
}

func chatOrphaned(t *testing.T, invalidParams bool) {
	defer func(d time.Duration) { lateSessions = d }(lateSessions)
	lateSessions = 450 * time.Millisecond
	f := newFixture(t, &acptest.Agent{MissingSessions: true, MissingAsInvalidParams: invalidParams, Turns: []acptest.Turn{{Steps: steps(chunk(agentChunk, "Hi"))}}})
	ctx := context.Background()
	f.wait(t, f.send(t, "hello").ID)
	f.g.killAgent()
	if err := f.s.Store.SetChatSession(ctx, f.chat.ID, "ses_gone"); err != nil {
		t.Fatal(err)
	}
	waitGone(t, f)
	_, err := f.s.Send(ctx, f.sb.EnvironmentID, f.chat.ID, f.launch(), Prompt{Text: "hi"})
	if !errors.Is(err, store.ErrConflict) || !strings.Contains(err.Error(), "session of this chat is gone") {
		t.Fatalf("send: %v", err)
	}
	c, _ := f.s.Store.Chat(ctx, f.sb.EnvironmentID, f.chat.ID)
	if c.State != store.ChatOrphaned {
		t.Fatalf("state %s", c.State)
	}
	if _, err := f.s.Send(ctx, f.sb.EnvironmentID, f.chat.ID, f.launch(), Prompt{Text: "hi"}); !strings.Contains(fmt_(err), "start a new chat") {
		t.Fatalf("again: %v", err)
	}
}

// OpenCode 2 doesn't know a 1.x session until it has copied it, which it does in the background
// after it starts: the chat asks again rather than close.
func TestChatLateSession(t *testing.T) {
	defer func(d time.Duration) { lateSessions = d }(lateSessions)
	lateSessions = 4500 * time.Millisecond
	f := newFixture(t, &acptest.Agent{Turns: []acptest.Turn{{Steps: steps(chunk(agentChunk, "Hi"))}, {Steps: steps(chunk(agentChunk, "Again"))}}})
	ctx := context.Background()
	f.wait(t, f.send(t, "hello").ID)
	f.g.killAgent()
	waitGone(t, f)
	f.agent.LateSessions = 3
	turn, log := f.wait(t, f.send(t, "hi").ID)
	if turn.StopReason != "end_turn" || !strings.Contains(kinds(log.Items), "agent") {
		t.Fatalf("stop %q items %s", turn.StopReason, kinds(log.Items))
	}
	if c, _ := f.s.Store.Chat(ctx, f.sb.EnvironmentID, f.chat.ID); c.State == store.ChatOrphaned {
		t.Fatal("the chat was closed")
	}
}

// An agent that fails to reopen a session for another reason, such as a store it couldn't
// read for a moment, leaves the chat as it was: the next message tries again.
func TestChatReopenFailureKeepsTheChat(t *testing.T) {
	f := newFixture(t, &acptest.Agent{Turns: []acptest.Turn{{Steps: steps(chunk(agentChunk, "Hi"))}, {Steps: steps(chunk(agentChunk, "Again"))}}})
	ctx := context.Background()
	f.wait(t, f.send(t, "hello").ID)
	f.g.killAgent()
	waitGone(t, f)
	f.agent.ReopenFails = "database is locked"
	_, err := f.s.Send(ctx, f.sb.EnvironmentID, f.chat.ID, f.launch(), Prompt{Text: "hi"})
	if !errors.Is(err, store.ErrConflict) || !strings.Contains(err.Error(), "could not reopen this chat (database is locked); try again") {
		t.Fatalf("send: %v", err)
	}
	if c, _ := f.s.Store.Chat(ctx, f.sb.EnvironmentID, f.chat.ID); c.State != store.ChatIdle || c.ACPSessionID == "" {
		t.Fatalf("state %s, session %q", c.State, c.ACPSessionID)
	}
	f.agent.ReopenFails = ""
	turn, log := f.wait(t, f.send(t, "hi").ID)
	if turn.StopReason != "end_turn" || !strings.Contains(kinds(log.Items), "agent") {
		t.Fatalf("again: stop %q items %s", turn.StopReason, kinds(log.Items))
	}
}

func fmt_(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}

func TestChatAuthRequired(t *testing.T) {
	f := newFixture(t, &acptest.Agent{AuthRequired: true})
	_, err := f.s.Send(context.Background(), f.sb.EnvironmentID, f.chat.ID, f.launch(), Prompt{Text: "hi"})
	if !errors.Is(err, store.ErrConflict) || !strings.Contains(err.Error(), "login") {
		t.Fatalf("send: %v", err)
	}
	c, _ := f.s.Store.Chat(context.Background(), f.sb.EnvironmentID, f.chat.ID)
	if c.State != store.ChatIdle {
		t.Fatalf("state %s", c.State)
	}
}

// A restart marks running turns interrupted and their chats idle.
func TestRecoverInterruptsRunningTurns(t *testing.T) {
	f := newFixture(t, &acptest.Agent{Turns: []acptest.Turn{{}}})
	ctx := context.Background()
	turn, err := f.s.Store.StartChatTurn(ctx, f.chat.ID, store.OriginChat, "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.s.Store.SetChatState(ctx, f.sb.EnvironmentID, f.chat.ID, store.ChatRunning); err != nil {
		t.Fatal(err)
	}
	// A tool call that was running.
	if _, err := f.s.Store.AddChatItem(ctx, store.ChatItem{ChatID: f.chat.ID, TurnID: turn.ID, Kind: KindTool, Status: "in_progress",
		Body: encodeBody(&ToolBody{Title: "make test", Status: "in_progress"})}); err != nil {
		t.Fatal(err)
	}
	ch, unsubscribe := f.s.Bus.Subscribe()
	defer unsubscribe()
	if err := f.s.Recover(ctx); err != nil {
		t.Fatal(err)
	}
	turn, log := f.wait(t, turn.ID)
	if turn.StopReason != StopInterrupted || kinds(log.Items) != "tool,marker:interrupted" || log.Chat.State != store.ChatIdle {
		t.Fatalf("turn %+v items %s chat %s", turn, kinds(log.Items), log.Chat.State)
	}
	if tool := log.Items[0]; tool.Status != ToolStopped || tool.Tool.Status != ToolStopped {
		t.Fatalf("tool %+v %+v; want it stopped", tool.ChatItem, tool.Tool)
	}
	if e := <-ch; e.Topic != events.TopicChats || e.ID != f.chat.ID {
		t.Fatalf("event %+v", e)
	}
}

// Streaming text is written at most every flushEvery, not once per chunk.
func TestChatCoalescesWrites(t *testing.T) {
	var updates []string
	for i := 0; i < 200; i++ {
		updates = append(updates, `{"sessionUpdate":"agent_message_chunk","content":{"type":"text","text":"x"}}`)
	}
	f := newFixture(t, &acptest.Agent{Turns: []acptest.Turn{{Steps: steps(updates...)}}})
	turn := f.send(t, "write")
	_, log := f.wait(t, turn.ID)
	if got := log.Items[1].Text.Text; len(got) != 200 {
		t.Fatalf("text %d", len(got))
	}
	if log.Chat.Rev > 40 {
		t.Fatalf("%d writes for 200 chunks", log.Chat.Rev)
	}
}

func TestChatDelete(t *testing.T) {
	f := newFixture(t, &acptest.Agent{Turns: []acptest.Turn{{Steps: []acptest.Step{{WaitCancel: true}}}}})
	f.send(t, "work")
	if err := f.s.Delete(context.Background(), f.sb.EnvironmentID, f.chat.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := f.s.Store.Chat(context.Background(), f.sb.EnvironmentID, f.chat.ID); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("chat: %v", err)
	}
	if !strings.Contains(strings.Join(f.agent.Called(), ","), "session/close") {
		t.Fatalf("calls %v", f.agent.Called())
	}
}

// An integration's note starts the next prompt only, and is marked given once that prompt went out.
func TestPromptNoteGoesWithTheNextPromptOnce(t *testing.T) {
	f := newFixture(t, &acptest.Agent{Turns: []acptest.Turn{{}}})
	pending, told := 1, 0
	f.s.PromptNote = func(_ context.Context, envID, sandboxID, _ string) (string, func(), error) {
		if envID != f.sb.EnvironmentID || sandboxID != f.sb.ID {
			t.Errorf("the note was asked for %s/%s", envID, sandboxID)
		}
		if pending == 0 {
			return "", nil, nil
		}
		return "[Studio] your push was rejected", func() { pending--; told++ }, nil
	}
	f.wait(t, f.send(t, "/compact").ID)
	f.wait(t, f.send(t, "one").ID)
	f.wait(t, f.send(t, "two").ID)
	prompts, _, _ := f.agent.Snapshot()
	// A slash command is the whole prompt, or the agent doesn't take it as one.
	if strings.Contains(string(prompts[0]), "[Studio]") || !strings.Contains(string(prompts[0]), "/compact") {
		t.Fatalf("command prompt %s", prompts[0])
	}
	if !strings.Contains(string(prompts[1]), "[Studio] your push was rejected") || strings.Contains(string(prompts[2]), "[Studio]") || told != 1 {
		t.Fatalf("prompts %s / %s, told %d", prompts[1], prompts[2], told)
	}
}

// After a turn that its model's limit ended, the next message says that the user didn't stop it,
// also a reminder's and with the line on Studio's next try after the failure.
func TestTheMessageAfterAFailureSaysTheUserDidntStopIt(t *testing.T) {
	f := newFixture(t, &acptest.Agent{Turns: []acptest.Turn{{Fail: "You've hit your session limit"}, {}, {}}})
	f.wait(t, f.send(t, "one").ID)
	if err := f.s.AddRetryMarker(t.Context(), f.sb.EnvironmentID, f.chat.ID, "Studio tries this again at 11:12, unless you write here first."); err != nil {
		t.Fatal(err)
	}
	turn, err := f.s.Send(t.Context(), f.sb.EnvironmentID, f.chat.ID, f.launch(), Prompt{Text: "Reminder: check the deploy", Reminder: &FromReminder{ID: "r1"}})
	if err != nil {
		t.Fatal(err)
	}
	f.wait(t, turn.ID)
	f.wait(t, f.send(t, "three").ID)
	prompts, _, _ := f.agent.Snapshot()
	const says = "The user didn't stop it and refused nothing"
	if len(prompts) != 3 || strings.Contains(string(prompts[0]), says) || !strings.Contains(string(prompts[1]), says) || strings.Contains(string(prompts[2]), says) {
		t.Fatalf("prompts %s", prompts)
	}
}

// A prompt queued while a turn runs goes out once the chat is idle again.
func TestQueueWaitsForTheRunningTurn(t *testing.T) {
	release := make(chan struct{})
	var prompts atomic.Int32
	f := newFixture(t, &acptest.Agent{
		Turns: []acptest.Turn{{}, {}},
		BeforePrompt: func() {
			if prompts.Add(1) == 1 {
				<-release
			}
		},
	})
	ctx := context.Background()
	first := f.send(t, "work")
	var sent atomic.Bool
	queued, err := f.s.Queue(ctx, f.sb.EnvironmentID, f.chat.ID, f.launch(), Prompt{Text: "review feedback"}, func() { sent.Store(true) })
	if err != nil || !queued {
		t.Fatalf("Queue = %v, %v; want queued", queued, err)
	}
	if sent.Load() {
		t.Fatal("the queued prompt went out while the turn ran")
	}
	close(release)
	f.wait(t, first.ID)
	deadline := time.Now().Add(5 * time.Second)
	for !sent.Load() && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if !sent.Load() {
		t.Fatal("the queued prompt was never sent")
	}
	log, err := f.s.Get(ctx, f.sb.EnvironmentID, f.chat.ID)
	if err != nil {
		t.Fatal(err)
	}
	var prompts2 []string
	for _, it := range log.Items {
		if it.User != nil {
			prompts2 = append(prompts2, it.User.Text)
		}
	}
	if len(log.Turns) != 2 || strings.Join(prompts2, "|") != "work|review feedback" {
		t.Fatalf("prompts %q in %d turns; want the queued one second", prompts2, len(log.Turns))
	}

	// An idle chat takes it at once.
	f.wait(t, log.Turns[1].ID)
	if queued, err := f.s.Queue(ctx, f.sb.EnvironmentID, f.chat.ID, f.launch(), Prompt{Text: "more"}, nil); err != nil || queued {
		t.Fatalf("Queue on an idle chat = %v, %v; want sent", queued, err)
	}
}

// An image for an agent that can't take images is refused as ErrNoImages, so the user can
// send the text alone: at once on an idle chat, and while a turn runs too, rather than once
// the queued prompt's turn comes.
func TestImageForAnAgentWithoutImagesIsRefused(t *testing.T) {
	release := make(chan struct{})
	var prompts atomic.Int32
	f := newFixture(t, &acptest.Agent{
		Init: json.RawMessage(`{"protocolVersion":1,"agentCapabilities":{"loadSession":true,"promptCapabilities":{"image":false,"embeddedContext":true},` +
			`"sessionCapabilities":{"resume":{}}},"authMethods":[],"agentInfo":{"name":"fake","version":"1"}}`),
		BeforePrompt: func() {
			if prompts.Add(1) == 1 {
				<-release
			}
		},
	})
	ctx := context.Background()
	env := f.sb.EnvironmentID
	shot := Prompt{Text: "1. button \"Sign in\" (#sign-in) at [120, 306]: does nothing", Attachments: []File{{Name: "notes.jpg", MimeType: "image/jpeg", Data: []byte("\xff\xd8jpeg")}}}
	first := f.send(t, "work")
	if _, queued, err := f.s.Enqueue(ctx, env, f.chat.ID, f.launch(), shot, nil); !errors.Is(err, ErrNoImages) || !errors.Is(err, ErrInvalid) || queued {
		t.Fatalf("Enqueue with an image while a turn runs = %v, %v; want ErrNoImages", queued, err)
	}
	if q := f.s.Queued(f.chat.ID); len(q) != 0 {
		t.Fatalf("queued %+v", q)
	}
	text := Prompt{Text: shot.Text}
	if _, queued, err := f.s.Enqueue(ctx, env, f.chat.ID, f.launch(), text, nil); err != nil || !queued {
		t.Fatalf("Enqueue of the text alone = %v, %v; want queued", queued, err)
	}
	close(release)
	f.wait(t, first.ID)
	deadline := time.Now().Add(5 * time.Second)
	for len(f.s.Queued(f.chat.ID)) > 0 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	log, err := f.s.Get(ctx, env, f.chat.ID)
	if err != nil {
		t.Fatal(err)
	}
	f.wait(t, log.Turns[len(log.Turns)-1].ID)
	if _, err := f.s.Send(ctx, env, f.chat.ID, f.launch(), shot); !errors.Is(err, ErrNoImages) {
		t.Fatalf("Send with an image to an idle chat = %v; want ErrNoImages", err)
	}
}

// A model that reads text only is sent no images, even by an agent that takes them: the image
// is refused as ErrModelNoImages, which says why, and the text alone goes.
func TestImageForATextOnlyModelIsRefused(t *testing.T) {
	f := newFixture(t, &acptest.Agent{Turns: []acptest.Turn{{}, {}}})
	ctx := context.Background()
	env := f.sb.EnvironmentID
	launch := f.launch()
	launch.NoImages = true
	shot := Prompt{Text: "1. button \"Sign in\" (#sign-in) at [120, 306]: does nothing", Attachments: []File{{Name: "notes.jpg", MimeType: "image/jpeg", Data: []byte("\xff\xd8jpeg")}}}
	_, err := f.s.Send(ctx, env, f.chat.ID, launch, shot)
	if !errors.Is(err, ErrModelNoImages) || !errors.Is(err, ErrNoImages) || !errors.Is(err, ErrInvalid) {
		t.Fatalf("Send with an image for a text-only model = %v; want ErrModelNoImages", err)
	}
	turn, err := f.s.Send(ctx, env, f.chat.ID, launch, Prompt{Text: shot.Text})
	if err != nil {
		t.Fatalf("Send of the text alone = %v", err)
	}
	f.wait(t, turn.ID)
	prompts, _, _ := f.agent.Snapshot()
	if len(prompts) != 1 || strings.Contains(string(prompts[0]), `"image"`) {
		t.Fatalf("the agent got %s; want the text alone", prompts)
	}
}

// Prompts queued while a turn runs show in the chat in order, one taken off never goes, and the
// rest go one turn after another.
func TestQueuedPromptsShowAndCanBeTakenOff(t *testing.T) {
	release := make(chan struct{})
	var prompts atomic.Int32
	f := newFixture(t, &acptest.Agent{
		Turns: []acptest.Turn{{}, {}, {}},
		BeforePrompt: func() {
			if prompts.Add(1) == 1 {
				<-release
			}
		},
	})
	ctx := context.Background()
	env := f.sb.EnvironmentID
	first := f.send(t, "work")
	wake, stop := f.s.Watch(f.chat.ID)
	defer stop()
	var views []QueuedPrompt
	for _, text := range []string{"steer one", "steer two", "steer three"} {
		q, queued, err := f.s.Enqueue(ctx, env, f.chat.ID, f.launch(), Prompt{Text: text}, nil)
		if err != nil || !queued || q.ID == "" || q.Text != text {
			t.Fatalf("Enqueue(%s) = %+v, %v, %v", text, q, queued, err)
		}
		views = append(views, q)
	}
	select {
	case <-wake:
	case <-time.After(time.Second):
		t.Fatal("queueing didn't wake the chat's streams")
	}
	if log, _ := f.s.Get(ctx, env, f.chat.ID); len(log.Queued) != 3 || log.Queued[0].Text != "steer one" || log.Queued[2].Text != "steer three" {
		t.Fatalf("queued: %+v", log.Queued)
	}
	if err := f.s.Unqueue(env, f.chat.ID, views[1].ID); err != nil {
		t.Fatal(err)
	}
	if err := f.s.Unqueue(env, f.chat.ID, views[1].ID); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("taking off twice: %v", err)
	}
	if err := f.s.Unqueue("other", f.chat.ID, views[0].ID); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("another environment took a prompt off: %v", err)
	}
	close(release)
	f.wait(t, first.ID)
	deadline := time.Now().Add(5 * time.Second)
	var log Log
	for time.Now().Before(deadline) {
		log, _ = f.s.Get(ctx, env, f.chat.ID)
		if len(log.Turns) == 3 && log.Turns[2].EndedAt != nil {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	var texts []string
	for _, it := range log.Items {
		if it.User != nil {
			texts = append(texts, it.User.Text)
		}
	}
	if got := strings.Join(texts, "|"); got != "work|steer one|steer three" || len(log.Queued) != 0 {
		t.Fatalf("prompts %q, still queued %+v", got, log.Queued)
	}
}

// A sandbox with no room for another chat's agent retires the agent that sat idle longest; its
// chat resumes its session with the next message. With every agent busy, a start is refused.
func TestFullSandboxRetiresTheIdlestAgent(t *testing.T) {
	release := make(chan struct{})
	var hold atomic.Bool
	f := newFixture(t, &acptest.Agent{BeforePrompt: func() {
		if hold.Load() {
			<-release
		}
	}})
	f.g.slots = 2
	var agents []*acptest.Agent
	f.g.newAgent = func() *acptest.Agent {
		a := &acptest.Agent{SessionID: "ses_1", BeforePrompt: f.agent.BeforePrompt}
		agents = append(agents, a)
		return a
	}
	ctx := context.Background()
	env := f.sb.EnvironmentID
	chats := []store.Chat{f.chat}
	for range 2 {
		c, err := f.s.Create(ctx, f.sb, "opencode")
		if err != nil {
			t.Fatal(err)
		}
		chats = append(chats, c)
	}
	sendTo := func(c store.Chat) error {
		turn, err := f.s.Send(ctx, env, c.ID, f.launch(), Prompt{Text: "hi"})
		if err == nil {
			f.chat = c
			f.wait(t, turn.ID)
		}
		return err
	}
	for _, c := range chats {
		if err := sendTo(c); err != nil {
			t.Fatalf("send to %s: %v", c.ID, err)
		}
	}
	if f.s.get(chats[0].ID) != nil || f.s.get(chats[1].ID) == nil || f.s.get(chats[2].ID) == nil {
		t.Fatal("the first chat's agent, idle longest, should have made room")
	}
	if c, _ := f.s.Store.Chat(ctx, env, chats[0].ID); c.State != store.ChatIdle {
		t.Fatalf("the retired agent's chat is %s", c.State)
	}
	// It comes back, in place of the second.
	if err := sendTo(chats[0]); err != nil {
		t.Fatal(err)
	}
	if f.s.get(chats[1].ID) != nil || f.s.get(chats[0].ID) == nil {
		t.Fatal("the second chat's agent should have made room")
	}
	f.g.mu.Lock()
	back := agents[len(agents)-1]
	f.g.mu.Unlock()
	if calls := back.Calls; !slices.Contains(calls, "session/resume") {
		t.Fatalf("calls %v; want the session resumed", calls)
	}

	// Both agents busy: the third chat is told so, and no agent stops.
	hold.Store(true)
	defer close(release)
	for _, c := range []store.Chat{chats[0], chats[2]} {
		if _, err := f.s.Send(ctx, env, c.ID, f.launch(), Prompt{Text: "work"}); err != nil {
			t.Fatal(err)
		}
	}
	_, err := f.s.Send(ctx, env, chats[1].ID, f.launch(), Prompt{Text: "hi"})
	if !errors.Is(err, store.ErrConflict) || !strings.Contains(err.Error(), "busy") {
		t.Fatalf("Send with every agent busy = %v; want a conflict", err)
	}
	if f.s.get(chats[0].ID) == nil || f.s.get(chats[2].ID) == nil {
		t.Fatal("a busy agent was stopped")
	}
}

// A queued prompt that can't go stays queued with the reason, and nothing retries it in a
// loop; the user's next message tries again, and the queue goes on after it.
func TestQueuedPromptThatFailsStaysWithItsReason(t *testing.T) {
	release := make(chan struct{})
	var prompts atomic.Int32
	f := newFixture(t, &acptest.Agent{BeforePrompt: func() {
		if prompts.Add(1) == 1 {
			<-release
		}
	}})
	ctx := context.Background()
	env := f.sb.EnvironmentID
	first := f.send(t, "work")
	if _, queued, err := f.s.Enqueue(ctx, env, f.chat.ID, f.launch(), Prompt{Text: "next"}, nil); err != nil || !queued {
		t.Fatalf("Enqueue = %v, %v", queued, err)
	}
	// The sandbox stops: the turn ends, and the agent can't start again.
	f.g.mu.Lock()
	f.g.openErr = errors.New("the sandbox is stopped")
	f.g.mu.Unlock()
	f.g.killAgent()
	close(release)
	f.wait(t, first.ID)
	deadline := time.Now().Add(5 * time.Second)
	for {
		q := f.s.Queued(f.chat.ID)
		if len(q) == 1 && strings.Contains(q[0].Error, "the sandbox is stopped") {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("queued %+v; want the prompt kept with the reason", q)
		}
		time.Sleep(10 * time.Millisecond)
	}
	time.Sleep(100 * time.Millisecond)
	f.g.mu.Lock()
	opens := len(f.g.opens)
	f.g.openErr = nil
	f.g.mu.Unlock()
	if opens != 2 {
		t.Fatalf("%d agent starts; want the failed prompt tried once", opens)
	}

	queued, err := f.s.Queue(ctx, env, f.chat.ID, f.launch(), Prompt{Text: "again"}, nil)
	if err != nil || queued {
		t.Fatalf("Queue on an idle chat = %v, %v; want sent", queued, err)
	}
	deadline = time.Now().Add(5 * time.Second)
	for len(f.s.Queued(f.chat.ID)) > 0 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	log, err := f.s.Get(ctx, env, f.chat.ID)
	if err != nil {
		t.Fatal(err)
	}
	f.wait(t, log.Turns[len(log.Turns)-1].ID)
	log, _ = f.s.Get(ctx, env, f.chat.ID)
	var texts []string
	for _, it := range log.Items {
		if it.User != nil {
			texts = append(texts, it.User.Text)
		}
	}
	if got := strings.Join(texts, "|"); got != "work|again|next" {
		t.Fatalf("prompts %q; want the queued one after the retry", got)
	}
}

// A chat deleted while its agent starts doesn't keep the agent.
func TestDeleteWhileTheAgentStarts(t *testing.T) {
	f := newFixture(t, &acptest.Agent{Turns: []acptest.Turn{{}}})
	ctx := context.Background()
	c, err := f.s.Store.Chat(ctx, f.sb.EnvironmentID, f.chat.ID)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.s.Store.DeleteChat(ctx, f.sb.EnvironmentID, f.chat.ID); err != nil {
		t.Fatal(err)
	}
	if _, _, err := f.s.startAgent(ctx, c, f.launch(), false); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("startAgent for a deleted chat = %v", err)
	}
	if f.s.get(c.ID) != nil {
		t.Fatal("the deleted chat's agent kept running")
	}
	f.g.mu.Lock()
	defer f.g.mu.Unlock()
	if len(f.g.running) != 0 {
		t.Fatalf("running %v", f.g.running)
	}
}

// Stop while the agent starts stops the message before it goes: no turn, the chat idle again.
func TestStopWhileTheAgentStarts(t *testing.T) {
	f := newFixture(t, &acptest.Agent{Turns: []acptest.Turn{{}}})
	ctx := context.Background()
	env := f.sb.EnvironmentID
	hold := make(chan struct{})
	f.g.openHold = hold
	sent := make(chan error, 1)
	go func() {
		_, err := f.s.Send(ctx, env, f.chat.ID, f.launch(), Prompt{Text: "hi"})
		sent <- err
	}()
	deadline := time.Now().Add(5 * time.Second)
	for {
		f.s.mu.Lock()
		_, starting := f.s.stops[f.chat.ID]
		f.s.mu.Unlock()
		if starting {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("Send never started the agent")
		}
		time.Sleep(5 * time.Millisecond)
	}
	if err := f.s.Cancel(ctx, env, f.chat.ID); err != nil {
		t.Fatal(err)
	}
	close(hold)
	if err := <-sent; !errors.Is(err, ErrStopped) {
		t.Fatalf("Send = %v; want ErrStopped", err)
	}
	log, err := f.s.Get(ctx, env, f.chat.ID)
	if err != nil || len(log.Turns) != 0 || log.Chat.State != store.ChatIdle {
		t.Fatalf("turns %d, state %s, err %v", len(log.Turns), log.Chat.State, err)
	}
	// A stop with nothing starting doesn't stop the next message.
	if err := f.s.Cancel(ctx, env, f.chat.ID); err != nil {
		t.Fatal(err)
	}
	f.wait(t, f.send(t, "again").ID)
}

// waitGone waits until the chat's agent is gone.
func waitGone(t *testing.T, f *fixture) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for f.s.get(f.chat.ID) != nil {
		if time.Now().After(deadline) {
			t.Fatal("the agent kept running")
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// A chat whose agent never answered starts a new session when the agent lost the old one, as
// Claude Code does when a first message is stopped before it wrote its transcript.
func TestUnansweredChatStartsOverWhenTheSessionIsGone(t *testing.T) {
	f := newFixture(t, &acptest.Agent{MissingSessions: true})
	ctx := context.Background()
	if err := f.s.Store.SetChatSession(ctx, f.chat.ID, "ses_gone"); err != nil {
		t.Fatal(err)
	}
	f.wait(t, f.send(t, "hi").ID)
	c, _ := f.s.Store.Chat(ctx, f.sb.EnvironmentID, f.chat.ID)
	if c.State != store.ChatIdle || c.ACPSessionID != "ses_1" {
		t.Fatalf("chat %s with session %q; want idle in a new session", c.State, c.ACPSessionID)
	}
}

// TestModelSwitchGoesWithTheNextPrompt: a chat on another model switches its session before the
// prompt, once; back on the default it switches back, or, with a default that has no name, the
// agent starts again on it. A model the agent refuses refuses the prompt, and each turn keeps
// the model it went with.
func TestModelSwitchGoesWithTheNextPrompt(t *testing.T) {
	f := newFixture(t, &acptest.Agent{Turns: make([]acptest.Turn, 6), RefuseModel: []string{"studio/nope"}})
	ctx := context.Background()
	env := f.sb.EnvironmentID
	on := func(model, name, def string) Launch {
		l := f.launch()
		l.Model, l.ModelName, l.DefaultModel = model, name, def
		return l
	}
	send := func(l Launch) store.ChatTurn {
		t.Helper()
		turn, err := f.s.Send(ctx, env, f.chat.ID, l, Prompt{Text: "go"})
		if err != nil {
			t.Fatal(err)
		}
		turn, _ = f.wait(t, turn.ID)
		return turn
	}
	switched := func(want ...string) {
		t.Helper()
		if got := f.agent.SwitchedModels(); strings.Join(got, ",") != strings.Join(want, ",") {
			t.Fatalf("switched to %q; want %q", got, want)
		}
	}
	if turn := send(on("", "big", "studio/big")); turn.Model != "big" {
		t.Fatalf("first turn on %q", turn.Model)
	}
	switched()
	if turn := send(on("studio/small", "small", "studio/big")); turn.Model != "small" {
		t.Fatalf("second turn on %q", turn.Model)
	}
	send(on("studio/small", "small", "studio/big"))
	switched("studio/small")
	if turn := send(on("", "big", "studio/big")); turn.Model != "big" {
		t.Fatalf("back on %q", turn.Model)
	}
	switched("studio/small", "studio/big")

	_, err := f.s.Send(ctx, env, f.chat.ID, on("studio/nope", "nope", "studio/big"), Prompt{Text: "go"})
	if !errors.Is(err, store.ErrConflict) || !strings.Contains(err.Error(), "can't switch this chat to nope") {
		t.Fatalf("a refused model: %v", err)
	}
	turns, _ := f.s.Store.ChatTurns(ctx, f.chat.ID)
	if len(turns) != 4 {
		t.Fatalf("%d turns after the refusal", len(turns))
	}

	// A default the harness picks has no name: the agent starts again on it.
	send(on("studio/small", "small", ""))
	f.g.mu.Lock()
	opens := len(f.g.opens)
	f.g.mu.Unlock()
	send(on("", "", ""))
	f.g.mu.Lock()
	defer f.g.mu.Unlock()
	if len(f.g.opens) != opens+1 {
		t.Fatalf("%d agent starts going back to an unnamed default; want %d", len(f.g.opens), opens+1)
	}
}

// TestDefaultModelReachesAnExistingChat: a chat on the teammate's model follows it to another one,
// while its agent runs and when the session is reopened, which the agent would leave on the model
// it ran on last. A new session has it from the settings.
func TestDefaultModelReachesAnExistingChat(t *testing.T) {
	f := newFixture(t, &acptest.Agent{Turns: make([]acptest.Turn, 6), RefuseModel: []string{"gone"}})
	send := func(def string, want ...string) {
		t.Helper()
		l := f.launch()
		l.ModelName, l.DefaultModel = def, def
		turn, err := f.s.Send(context.Background(), f.sb.EnvironmentID, f.chat.ID, l, Prompt{Text: "go"})
		if err != nil {
			t.Fatal(err)
		}
		f.wait(t, turn.ID)
		if got := f.agent.SwitchedModels(); strings.Join(got, " ") != strings.Join(want, " ") {
			t.Fatalf("on %s: switched to %q; want %q", def, got, want)
		}
	}
	reopen := func() {
		t.Helper()
		f.s.get(f.chat.ID).conn.Close()
		waitGone(t, f)
	}
	send("small")
	send("big", "big")
	send("big", "big")
	reopen()
	send("small", "big", "small")
	send("small", "big", "small")
	// An agent that doesn't know the default by that name goes on with what it has.
	reopen()
	send("gone", "big", "small")
}

// The chat's thinking level goes to the agent before the prompt, once: one the model lacks becomes
// the next lower one, a new model gets it again, and one without levels answers all the same.
func TestEffortGoesWithTheNextPrompt(t *testing.T) {
	f := newFixture(t, &acptest.Agent{Turns: make([]acptest.Turn, 6), RefuseEffort: []string{"max", "xhigh"}})
	send := func(effort, model string) {
		t.Helper()
		l := f.launch()
		l.Effort, l.Model, l.ModelName, l.DefaultModel = effort, model, model, "studio/big"
		turn, err := f.s.Send(context.Background(), f.sb.EnvironmentID, f.chat.ID, l, Prompt{Text: "go"})
		if err != nil {
			t.Fatal(err)
		}
		f.wait(t, turn.ID)
	}
	set := func(want ...string) {
		t.Helper()
		if got := f.agent.SetEfforts(); strings.Join(got, ",") != strings.Join(want, ",") {
			t.Fatalf("set %q; want %q", got, want)
		}
	}
	send("", "")
	set()
	send("max", "")
	set("high")
	send("max", "")
	set("high")
	send("max", "studio/small")
	set("high", "high")
	f.g.mu.Lock()
	opens := len(f.g.opens)
	f.g.mu.Unlock()
	send("", "studio/small")
	id, def := harness.EffortOption(f.launch().Harness)
	if id == "" {
		t.Fatal("no option")
	}
	f.g.mu.Lock()
	again := len(f.g.opens) - opens
	f.g.mu.Unlock()
	if def != "" {
		set("high", "high", def)
	} else if again != 1 {
		t.Fatalf("%d agent starts going back to the model's own level; want 1", again)
	}
}

// A job that was stopped is no news in its chat; one that ended by itself is.
func TestJobMarkerStopped(t *testing.T) {
	for _, c := range []struct {
		m    JobMarker
		want bool
	}{
		{JobMarker{State: store.JobStopped, StoppedBy: store.JobByUser}, true},
		{JobMarker{State: store.JobEnded, EndReason: store.JobEndComputer}, true},
		{JobMarker{State: store.JobEnded, EndReason: EndAgent}, true},
		{JobMarker{State: store.JobExited, Code: 1}, false},
		{JobMarker{State: store.JobEnded, EndReason: store.JobEndUnexpected}, false},
	} {
		if got := c.m.stopped(); got != c.want {
			t.Errorf("%+v: stopped %v; want %v", c.m, got, c.want)
		}
	}
}

// An agent that runs something in the background, such as a server, isn't retired: its
// process would take the server with it. Once the task ends, it rests again.
func TestAgentWithBackgroundTasksIsNotRetired(t *testing.T) {
	f := newFixture(t, &acptest.Agent{SessionID: "ses_1", Turns: []acptest.Turn{
		{Steps: steps(`{"sessionUpdate":"agent_message_chunk","content":{"type":"text","text":"The app runs."}}`,
			`{"sessionUpdate":"async_task_spawned","asyncTaskId":"b1","taskType":"background","name":"npm run dev"}`)},
		{Steps: steps(`{"sessionUpdate":"async_task_state_update","asyncTaskId":"b1","taskType":"background","state":"completed"}`,
			`{"sessionUpdate":"agent_message_chunk","content":{"type":"text","text":"Stopped it."}}`)},
	}})
	f.wait(t, f.send(t, "Start the app").ID)
	l := f.s.get(f.chat.ID)
	if l == nil {
		t.Fatal("no agent")
	}
	if f.s.retire(l, "test") {
		t.Fatal("an agent with a server in the background was retired")
	}
	_, log := f.wait(t, f.send(t, "Stop it").ID)
	if n := len(log.Items); n != 4 {
		t.Fatalf("%d items: the task's updates aren't the turn's", n)
	}
	if !f.s.retire(l, "test") {
		t.Fatal("the agent wasn't retired once its task ended")
	}
}

// A check-in's or a scheduled run's agent is retired soon after its turn, not after
// idleTimeout, so it doesn't hold one of the sandbox's agent slots; a chat's agent rests on.
func TestUnattendedAgentIsReleasedAfterItsTurn(t *testing.T) {
	defer func(d time.Duration) { runIdle = d }(runIdle)
	runIdle = 50 * time.Millisecond
	f := newFixture(t, &acptest.Agent{SessionID: "ses_1", Turns: []acptest.Turn{
		{Steps: steps(`{"sessionUpdate":"agent_message_chunk","content":{"type":"text","text":"Done."}}`)},
		{Steps: steps(`{"sessionUpdate":"agent_message_chunk","content":{"type":"text","text":"Done."}}`)},
	}})
	f.wait(t, f.send(t, "Hello").ID)
	ctx := context.Background()
	beat, err := f.s.CreateHeartbeat(ctx, f.sb, "opencode", "", "")
	if err != nil {
		t.Fatal(err)
	}
	chat := f.chat
	f.chat = beat
	turn, err := f.s.Send(ctx, f.sb.EnvironmentID, beat.ID, f.launch(), Prompt{Text: "Check in", Run: &FromRun{CheckIn: true, RunID: "b1", At: time.Now()}})
	if err != nil {
		t.Fatal(err)
	}
	f.wait(t, turn.ID)
	deadline := time.Now().Add(5 * time.Second)
	for f.s.get(beat.ID) != nil {
		if time.Now().After(deadline) {
			t.Fatal("the check-in's agent still runs after its turn")
		}
		time.Sleep(10 * time.Millisecond)
	}
	if f.s.get(chat.ID) == nil {
		t.Fatal("the chat's agent was retired too")
	}
}

// An update of a computer's harness stops its chats' agents, so they start again on the new version:
// a resting one at once, and one at work once its turn ended, or with the next message. Another
// harness's update leaves them.
func TestHarnessUpdatedStartsTheAgentAgain(t *testing.T) {
	defer func(d time.Duration) { updateIdle = d }(updateIdle)
	updateIdle = 20 * time.Millisecond
	release := make(chan struct{})
	var prompts atomic.Int32
	f := newFixture(t, &acptest.Agent{SessionID: "ses_1", Turns: []acptest.Turn{{}, {}, {}}, BeforePrompt: func() {
		if prompts.Add(1) == 2 {
			<-release
		}
	}})
	f.wait(t, f.send(t, "one").ID)
	first := f.s.get(f.chat.ID)
	if f.s.HarnessUpdated(f.sb.ID, "codex") || f.s.get(f.chat.ID) != first {
		t.Fatal("another harness's update stopped the agent")
	}
	if !f.s.HarnessUpdated(f.sb.ID, "opencode") || f.s.get(f.chat.ID) != nil {
		t.Fatal("the resting agent still runs")
	}

	turn := f.send(t, "two")
	second := f.s.get(f.chat.ID)
	if second == nil || f.s.HarnessUpdated(f.sb.ID, "opencode") || isClosed(second.conn) {
		t.Fatal("the update stopped an agent at work")
	}
	close(release)
	f.wait(t, turn.ID)
	for end := time.Now().Add(5 * time.Second); f.s.get(f.chat.ID) != nil; time.Sleep(5 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatal("the agent still runs after its turn")
		}
	}

	f.wait(t, f.send(t, "three").ID)
	third := f.s.get(f.chat.ID)
	third.mu.Lock()
	third.outdated = true // as when the update came while its chat was held
	third.mu.Unlock()
	f.send(t, "four")
	if f.s.get(f.chat.ID) == third || !isClosed(third.conn) {
		t.Fatal("the next message went to the old agent")
	}
}

// In a task's thread, or the check-in thread, each run's message makes its agent unattended
// again, though the chat has a session, and NewSession starts the next run's agent without it; a
// message of the user's lets the agent rest as a chat's.
func TestThreadRunsReleaseTheirAgent(t *testing.T) {
	t.Run("a task's thread", func(t *testing.T) { testThreadRunsReleaseTheirAgent(t, false) })
	t.Run("the check-in thread", func(t *testing.T) { testThreadRunsReleaseTheirAgent(t, true) })
}

func testThreadRunsReleaseTheirAgent(t *testing.T, checkIn bool) {
	defer func(d time.Duration) { runIdle = d }(runIdle)
	runIdle = 50 * time.Millisecond
	done := `{"sessionUpdate":"agent_message_chunk","content":{"type":"text","text":"Done."}}`
	f := newFixture(t, &acptest.Agent{SessionID: "ses_1", Turns: []acptest.Turn{{Steps: steps(done)}, {Steps: steps(done)}, {Steps: steps(done)}}})
	ctx := context.Background()
	thread, err := f.s.CreateRun(ctx, f.sb, "opencode", "task1", "Inbox", "", true)
	from := FromRun{TaskID: "task1"}
	if checkIn {
		thread, err = f.s.CreateHeartbeat(ctx, f.sb, "opencode", "Check-ins", "")
		from = FromRun{CheckIn: true}
	}
	if err != nil {
		t.Fatal(err)
	}
	f.chat = thread
	gone := func(what string) {
		t.Helper()
		deadline := time.Now().Add(5 * time.Second)
		// The chat is held while its agent is retired.
		for c, _ := f.s.Store.Chat(ctx, f.sb.EnvironmentID, thread.ID); f.s.get(thread.ID) != nil || c.State != store.ChatIdle; c, _ = f.s.Store.Chat(ctx, f.sb.EnvironmentID, thread.ID) {
			if time.Now().After(deadline) {
				t.Fatalf("the agent still runs after %s", what)
			}
			time.Sleep(10 * time.Millisecond)
		}
	}
	run := func(id string) {
		t.Helper()
		run := from
		run.RunID, run.At = id, time.Now()
		turn, err := f.s.Send(ctx, f.sb.EnvironmentID, thread.ID, f.launch(), Prompt{Text: "Scheduled run", Run: &run})
		if err != nil {
			t.Fatal(err)
		}
		_, log := f.wait(t, turn.ID)
		if u := log.Items[len(log.Items)-2].User; u == nil || u.Run == nil || u.Run.RunID != id {
			t.Fatalf("the run's message: %+v", log.Items)
		}
	}
	run("r1")
	gone("the first run")
	if c, _ := f.s.Store.Chat(ctx, f.sb.EnvironmentID, thread.ID); c.ACPSessionID == "" {
		t.Fatal("the thread has no session")
	}
	run("r2") // resumes the session
	gone("a run in a thread with a session")
	if err := f.s.NewSession(ctx, f.sb.EnvironmentID, thread.ID); err != nil {
		t.Fatal(err)
	}
	if c, _ := f.s.Store.Chat(ctx, f.sb.EnvironmentID, thread.ID); c.ACPSessionID != "" {
		t.Fatalf("the session stayed: %q", c.ACPSessionID)
	}
	f.wait(t, f.send(t, "What did you find?").ID)
	time.Sleep(200 * time.Millisecond)
	if f.s.get(thread.ID) == nil {
		t.Fatal("the agent was released after the user's message")
	}
}

// NewSession leaves an agent that still runs something in the background: its session stays,
// and the run goes on in it.
func TestNewSessionLeavesABusyAgent(t *testing.T) {
	done := `{"sessionUpdate":"agent_message_chunk","content":{"type":"text","text":"Done."}}`
	f := newFixture(t, &acptest.Agent{SessionID: "ses_1", Turns: []acptest.Turn{{Steps: steps(done)}}})
	ctx := context.Background()
	f.wait(t, f.send(t, "Start the long build").ID)
	l := f.s.get(f.chat.ID)
	if l == nil {
		t.Fatal("no agent")
	}
	l.mu.Lock()
	l.background = map[string]HarnessTask{"t1": {ID: "t1"}}
	l.mu.Unlock()
	if err := f.s.NewSession(ctx, f.sb.EnvironmentID, f.chat.ID); !errors.Is(err, ErrBusy) {
		t.Fatalf("new session of a busy agent: %v", err)
	}
	c, _ := f.s.Store.Chat(ctx, f.sb.EnvironmentID, f.chat.ID)
	if c.ACPSessionID == "" || c.State != store.ChatIdle || f.s.get(f.chat.ID) == nil {
		t.Fatalf("after: %+v", c)
	}
	l.mu.Lock()
	l.background = nil
	l.mu.Unlock()
}

// A harness's background tasks are listed while its agent runs. One that ends between turns
// leaves a line, and End background work shuts an idle agent down, ending the rest; it is
// refused while a turn runs.
// Tasks spawned in the same clock tick, as Windows' coarse clock makes them, list in the order
// they were spawned.
func TestBackgroundTasksInSpawnOrder(t *testing.T) {
	s := &Service{live: map[string]*live{}}
	l := &live{s: s}
	s.live["c1"] = l
	var want []string
	for i := range 30 {
		id := fmt.Sprintf("t%02d", i)
		want = append(want, id)
		l.backgroundTask(acp.SessionUpdate{Kind: acp.UpdateAsyncTaskSpawned, AsyncTaskID: id, Name: id})
	}
	tick := time.Now().UTC()
	for id, task := range l.background {
		task.Since = tick
		l.background[id] = task
	}
	for range 5 {
		var got []string
		for _, task := range s.BackgroundTasks("c1") {
			got = append(got, task.ID)
		}
		if !slices.Equal(got, want) {
			t.Fatalf("tasks %v", got)
		}
	}
}

func TestEndBackground(t *testing.T) {
	ctx := context.Background()
	promptStarted := make(chan struct{})
	releasePrompt := make(chan struct{})
	var releaseOnce sync.Once
	release := func() { releaseOnce.Do(func() { close(releasePrompt) }) }
	defer release()
	held := 0
	f := newFixture(t, &acptest.Agent{SessionID: "ses_1", Turns: []acptest.Turn{
		{Steps: steps(`{"sessionUpdate":"async_task_spawned","asyncTaskId":"b1","taskType":"background","name":"npm run dev"}`,
			`{"sessionUpdate":"async_task_spawned","asyncTaskId":"b2","taskType":"background","description":"Watch the tests"}`)},
		{},
	}, BeforePrompt: func() {
		held++
		if held == 2 {
			close(promptStarted)
			<-releasePrompt
		}
	}})
	env := f.sb.EnvironmentID
	f.wait(t, f.send(t, "Start the app").ID)
	tasks := f.s.BackgroundTasks(f.chat.ID)
	if len(tasks) != 2 || tasks[0].Name != "npm run dev" || tasks[1].Name != "Watch the tests" || tasks[0].Harness != "opencode" {
		t.Fatalf("tasks %+v", tasks)
	}

	// Between turns, one ends: a line in the chat.
	f.agent.Notify(json.RawMessage(`{"sessionUpdate":"async_task_state_update","asyncTaskId":"b1","taskType":"background","state":"completed"}`))
	deadline := time.Now().Add(5 * time.Second)
	var log Log
	for {
		log, _ = f.s.Get(ctx, env, f.chat.ID)
		if strings.HasSuffix(kinds(log.Items), "marker:job") || time.Now().After(deadline) {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	last := log.Items[len(log.Items)-1]
	if last.Marker == nil || last.Marker.Job == nil || last.Marker.Job.Harness != "opencode" || last.Marker.Job.Name != "npm run dev" || last.Marker.Job.EndReason != "" {
		t.Fatalf("items %s, last %+v", kinds(log.Items), last.Marker)
	}
	if tasks := f.s.BackgroundTasks(f.chat.ID); len(tasks) != 1 {
		t.Fatalf("tasks after the end %+v", tasks)
	}

	// While a turn runs, End background work is refused.
	turn := f.send(t, "more")
	<-promptStarted
	if err := f.s.EndBackground(ctx, env, f.chat.ID); !errors.Is(err, store.ErrConflict) {
		t.Fatalf("during a turn: %v", err)
	}
	release()
	f.wait(t, turn.ID)

	// Idle: the agent goes, and the task it had ends with it.
	if err := f.s.EndBackground(ctx, env, f.chat.ID); err != nil {
		t.Fatal(err)
	}
	if f.s.get(f.chat.ID) != nil {
		t.Fatal("the agent still runs")
	}
	deadline = time.Now().Add(5 * time.Second)
	for {
		log, _ = f.s.Get(ctx, env, f.chat.ID)
		last = log.Items[len(log.Items)-1]
		if (last.Marker != nil && last.Marker.Job != nil && last.Marker.Job.EndReason == EndAgent) || time.Now().After(deadline) {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if last.Marker == nil || last.Marker.Job == nil || last.Marker.Job.Name != "Watch the tests" || last.Marker.Job.EndReason != EndAgent {
		t.Fatalf("items %s, last %+v", kinds(log.Items), last.Marker)
	}
	if tasks := f.s.BackgroundTasks(f.chat.ID); len(tasks) != 0 {
		t.Fatalf("tasks after ending %+v", tasks)
	}
	c, _ := f.s.Store.Chat(ctx, env, f.chat.ID)
	if c.State != store.ChatIdle {
		t.Fatalf("chat %s", c.State)
	}
	// With no agent, there is nothing to end.
	if err := f.s.EndBackground(ctx, env, f.chat.ID); err != nil {
		t.Fatal(err)
	}
	// And the chat goes on with a new agent.
	f.wait(t, f.send(t, "again").ID)
}

// A background task's output is read from its computer by the IDs the agent gave, while the agent
// runs, also once the task ended; where there is none, a note says why.
func TestTaskOutput(t *testing.T) {
	f := newFixture(t, &acptest.Agent{Turns: []acptest.Turn{{}}})
	ctx, env := context.Background(), f.sb.EnvironmentID
	f.wait(t, f.send(t, "hi").ID)
	l := f.s.get(f.chat.ID)
	update := func(kind, state, runs string) {
		l.mu.Lock()
		defer l.mu.Unlock()
		l.backgroundTask(acp.SessionUpdate{Kind: kind, AsyncTaskID: "b1", Name: "Serve the app", State: state, Description: runs})
	}
	l.mu.Lock()
	l.harness = "claude"
	l.mu.Unlock()
	update(acp.UpdateAsyncTaskSpawned, "", "")
	update(acp.UpdateAsyncTaskState, acp.TaskRunning, "npm run dev")

	f.g.mu.Lock()
	f.g.taskLog = agentproto.TaskLog{Output: "Ready\n", Cut: true}
	f.g.mu.Unlock()
	out, err := f.s.TaskOutput(ctx, env, f.chat.ID, "b1")
	if err != nil || !out.Running || out.Output != "Ready\n" || !out.Cut || out.Note != "" || out.Task.Runs != "npm run dev" || out.Task.Name != "Serve the app" {
		t.Fatalf("%+v %v", out, err)
	}
	if got := f.g.taskLogs; len(got) != 1 || got[0] != (agentproto.TaskLogRequest{Harness: "claude", Session: l.session, Task: "b1"}) {
		t.Fatalf("asked %+v", got)
	}

	update(acp.UpdateAsyncTaskState, acp.TaskCompleted, "")
	if out, err := f.s.TaskOutput(ctx, env, f.chat.ID, "b1"); err != nil || out.Running || out.Output != "Ready\n" {
		t.Fatalf("ended: %+v %v", out, err)
	}
	f.g.mu.Lock()
	f.g.taskLog = agentproto.TaskLog{Missing: true}
	f.g.mu.Unlock()
	if out, err := f.s.TaskOutput(ctx, env, f.chat.ID, "b1"); err != nil || out.Note != "Claude Code keeps no output of this task." {
		t.Fatalf("missing: %+v %v", out, err)
	}
	f.g.mu.Lock()
	f.g.taskLogErr = errors.New(`unknown stream kind "task-log"`)
	f.g.mu.Unlock()
	if out, err := f.s.TaskOutput(ctx, env, f.chat.ID, "b1"); err != nil || !strings.Contains(out.Note, "Restart the computer") {
		t.Fatalf("an older guest: %+v %v", out, err)
	}
	// One the agent never named, another environment's chat, and any once the agent is gone.
	if _, err := f.s.TaskOutput(ctx, env, f.chat.ID, "../b1"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("an unknown task: %v", err)
	}
	if _, err := f.s.TaskOutput(ctx, "other", f.chat.ID, "b1"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("another environment: %v", err)
	}
	if err := f.s.EndBackground(ctx, env, f.chat.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := f.s.TaskOutput(ctx, env, f.chat.ID, "b1"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("without its agent: %v", err)
	}
}

// Another harness's tasks are only named.
func TestTaskOutputOfAnotherHarness(t *testing.T) {
	f := newFixture(t, &acptest.Agent{Turns: []acptest.Turn{{}}})
	f.wait(t, f.send(t, "hi").ID)
	l := f.s.get(f.chat.ID)
	l.mu.Lock()
	l.backgroundTask(acp.SessionUpdate{Kind: acp.UpdateAsyncTaskSpawned, AsyncTaskID: "b1", Name: "watch"})
	l.mu.Unlock()
	out, err := f.s.TaskOutput(context.Background(), f.sb.EnvironmentID, f.chat.ID, "b1")
	if err != nil || out.Note != "OpenCode doesn't show Studio what its background tasks write." || len(f.g.taskLogs) != 0 {
		t.Fatalf("%+v %v", out, err)
	}
}

// A harness's tasks that end with their agent say whether its computer stopped, and how; so do
// jobs.
func TestEndsWithTheComputer(t *testing.T) {
	for cause, want := range map[string]string{"studio": store.JobEndComputer, "unexpected": store.JobEndUnexpected, "memory": store.JobEndMemory, "": EndAgent} {
		s := &Service{StopCause: func(context.Context, string, time.Duration) string { return cause }}
		if got := s.agentEnd("sb1"); got != want {
			t.Errorf("cause %q: %q, want %q", cause, got, want)
		}
	}
	if got := (&Service{}).agentEnd("sb1"); got != EndAgent {
		t.Errorf("no StopCause: %q", got)
	}
	for m, want := range map[JobMarker]string{
		{Name: "npm run dev", Harness: "claude", State: "ended", EndReason: store.JobEndUnexpected, Seconds: 60}: `Claude Code's task "npm run dev" ended because its computer stopped unexpectedly, after 1 min`,
		{Name: "npm run dev", Harness: "claude", State: "ended", EndReason: store.JobEndComputer, Seconds: 60}:   `Claude Code's task "npm run dev" ended as its computer stopped, after 1 min`,
		{Name: "web", State: store.JobEnded, EndReason: store.JobEndUnexpected, Seconds: 60}:                     "Job web ended because its computer stopped unexpectedly, after 1 min",
		{Name: "npm run dev", Harness: "claude", State: "ended", EndReason: store.JobEndMemory, Seconds: 60}:     `Claude Code's task "npm run dev" ended because this machine ran out of memory and ended its computer, after 1 min`,
		{Name: "web", State: store.JobEnded, EndReason: store.JobEndMemory, Seconds: 60}:                         "Job web ended because this machine ran out of memory and ended its computer, after 1 min",
	} {
		if got := m.Text(); got != want {
			t.Errorf("%+v: %q", m, got)
		}
	}
}
