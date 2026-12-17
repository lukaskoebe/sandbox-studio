package main

import (
	"context"
	"encoding/json"
	"log/slog"
	"strings"
	"testing"

	"github.com/lukaskoebe/sandbox-studio/internal/agentproto"
	"github.com/lukaskoebe/sandbox-studio/internal/store"
	"github.com/lukaskoebe/sandbox-studio/internal/tasks"
	"github.com/lukaskoebe/sandbox-studio/internal/version"
)

func TestBrowserImage(t *testing.T) {
	for base, want := range map[string]string{
		"sandbox-studio-base:dev":                           "sandbox-studio-browser:dev",
		"ghcr.io/lukaskoebe/sandbox-studio-base:1.2.3":      "ghcr.io/lukaskoebe/sandbox-studio-browser:1.2.3",
		"ghcr.io/lukaskoebe/sandbox-studio-base@sha256:abc": "ghcr.io/lukaskoebe/sandbox-studio-browser:dev",
	} {
		if got := browserImage(base); got != want {
			t.Errorf("browserImage(%q) = %q, want %q", base, got, want)
		}
	}
}

func TestBrowserImagePinned(t *testing.T) {
	base, brw := version.BaseImage, version.BrowserImage
	t.Cleanup(func() { version.BaseImage, version.BrowserImage = base, brw })
	version.BaseImage = "ghcr.io/lukaskoebe/sandbox-studio-base@sha256:abc"
	version.BrowserImage = "ghcr.io/lukaskoebe/sandbox-studio-browser@sha256:def"
	if got := browserImage(version.BaseImage); got != version.BrowserImage {
		t.Errorf("own base: got %q", got)
	}
	if got := browserImage("sandbox-studio-base:dev"); got != "sandbox-studio-browser:dev" {
		t.Errorf("other base: got %q", got)
	}
}

// Task tools go to the task service and the other tools to the memory service.
func TestRouteCallsSendsTaskToolsToTheTaskService(t *testing.T) {
	st, err := store.Open(context.Background(), ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	tsk := &tasks.Service{Store: st}
	var next []string
	route := routeCalls(st, nil, nil, tsk, nil, slog.New(slog.DiscardHandler), func(_ context.Context, _, method string, _ json.RawMessage) (any, error) {
		next = append(next, method)
		return nil, nil
	})
	// The sandbox is unknown, so the task service answers with its own refusal.
	if _, err := route(context.Background(), "no-such-sandbox", "task_create", json.RawMessage(`{"title":"x"}`)); err == nil {
		t.Fatal("a task call from an unknown sandbox was accepted")
	}
	if _, err := route(context.Background(), "no-such-sandbox", "remember", json.RawMessage(`{}`)); err != nil {
		t.Fatal(err)
	}
	if len(next) != 1 || next[0] != "remember" {
		t.Fatalf("the memory service got %v", next)
	}
}

// A chat a guest names for a call stays only if it is the calling sandbox's.
func TestCallerChatIsTheSandboxs(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(ctx, ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	env, err := st.CreateEnvironment(ctx, "work")
	if err != nil {
		t.Fatal(err)
	}
	sandbox := func(name string) store.Sandbox {
		sb, err := st.CreateSandbox(ctx, store.Sandbox{EnvironmentID: env.ID, Name: name, CPUs: 1})
		if err != nil {
			t.Fatal(err)
		}
		return sb
	}
	mine, other := sandbox("mine"), sandbox("other")
	chat, err := st.CreateChat(ctx, store.Chat{EnvironmentID: env.ID, SandboxID: other.ID, Harness: "claude"})
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct{ sandbox, chat, want string }{
		{other.ID, chat.ID, chat.ID},
		{mine.ID, chat.ID, ""},
		{other.ID, "no-such-chat", ""},
		{"no-such-sandbox", chat.ID, ""},
		{mine.ID, "", ""},
	} {
		got := agentproto.CallerChat(callerChat(agentproto.WithCallerChat(ctx, c.chat), st, c.sandbox))
		if got != c.want {
			t.Errorf("chat %q from sandbox %q: %q; want %q", c.chat, c.sandbox, got, c.want)
		}
	}
}

// An MCP broker VM's only call is open-url, which goes to the MCP service with the process the
// guest agent named; every other call of it is refused, and nobody else's open-url gets there:
// a computer's is refused with what to do instead.
func TestRouteCallsFromABroker(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(ctx, ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	env, err := st.CreateEnvironment(ctx, "work")
	if err != nil {
		t.Fatal(err)
	}
	m, err := st.CreateMCPServer(ctx, store.MCPServer{EnvironmentID: env.ID, Slug: "jira", Title: "Jira", Source: "custom",
		ServerJSON: json.RawMessage(`{"name":"x"}`), Target: "package:0", Auth: "none", Status: "ready"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	broker, err := st.CreateBrokerSandbox(ctx, store.Sandbox{EnvironmentID: env.ID, Name: "mcp-jira", CPUs: 1}, m.ID)
	if err != nil {
		t.Fatal(err)
	}
	plain, err := st.CreateSandbox(ctx, store.Sandbox{EnvironmentID: env.ID, Name: "plain", CPUs: 1})
	if err != nil {
		t.Fatal(err)
	}
	var opened []string
	open := func(_ context.Context, sb store.Sandbox, process string, _ json.RawMessage) (any, error) {
		opened = append(opened, sb.ID+" "+process)
		return nil, nil
	}
	var next []string
	route := routeCalls(st, nil, nil, nil, open, slog.New(slog.DiscardHandler), func(_ context.Context, id, method string, _ json.RawMessage) (any, error) {
		next = append(next, id+" "+method)
		return nil, nil
	})
	call := agentproto.WithCallerMCP(ctx, "jira/abc")
	if _, err := route(call, broker.ID, agentproto.MCPOpenURLMethod, json.RawMessage(`{"url":"https://a.example/"}`)); err != nil {
		t.Fatal(err)
	}
	if _, err := route(call, broker.ID, "remember", json.RawMessage(`{}`)); err == nil {
		t.Fatal("a broker VM's memory call went through")
	}
	if _, err := route(call, plain.ID, agentproto.MCPOpenURLMethod, json.RawMessage(`{}`)); err == nil || !strings.Contains(err.Error(), "browser_show") {
		t.Fatalf("a computer's open-url: %v; want a hint to show the page instead", err)
	}
	if len(opened) != 1 || opened[0] != broker.ID+" jira/abc" {
		t.Fatalf("open-url got %q", opened)
	}
	if len(next) != 0 {
		t.Fatalf("next got %q", next)
	}
	// A login window's VM makes no call at all.
	login, err := st.CreateLoginSandbox(ctx, store.Sandbox{EnvironmentID: env.ID, CPUs: 1})
	if err != nil {
		t.Fatal(err)
	}
	for _, method := range []string{agentproto.MCPOpenURLMethod, "remember", agentproto.BrowserMethodPrefix + "open"} {
		if _, err := route(call, login.ID, method, json.RawMessage(`{}`)); err == nil {
			t.Errorf("a login window's %s call went through", method)
		}
	}
	if len(opened) != 1 || len(next) != 0 {
		t.Fatalf("a login window's call got somewhere: %q %q", opened, next)
	}
}
