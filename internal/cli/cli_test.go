package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/lukaskoebe/sandbox-studio/internal/api"
	"github.com/lukaskoebe/sandbox-studio/internal/approvals"
	"github.com/lukaskoebe/sandbox-studio/internal/chat"
	"github.com/lukaskoebe/sandbox-studio/internal/gitreview"
	"github.com/lukaskoebe/sandbox-studio/internal/policy"
	"github.com/lukaskoebe/sandbox-studio/internal/runtime"
	"github.com/lukaskoebe/sandbox-studio/internal/sandboxes"
	"github.com/lukaskoebe/sandbox-studio/internal/store"
	"github.com/lukaskoebe/sandbox-studio/internal/tui"
	"github.com/lukaskoebe/sandbox-studio/internal/webauth"
)

// fakeStudio answers the API calls the commands make, from fixed data. It records the bodies
// of the calls that change something.
type fakeStudio struct {
	mu          sync.Mutex
	calls       []string           // "METHOD path" of every API call after the sign-in
	bodies      map[string]any     // the decoded body of each changing call, by "METHOD path"
	polls       int                // GET calls of the chat so far
	answers     []string           // the agent's text at each poll of the chat
	marker      *chat.MarkerBody   // how the turn ends
	checkpoints []store.Checkpoint // the sandbox's checkpoints
	revoked     []string           // the IDs of the standing answers taken back
}

var (
	policyRequest  = policy.NetworkRequest{}
	browserRequest = policy.NetworkRequest{Host: "cdn.example.com", Port: 443, HTTPRequest: policy.HTTPRequest{Method: "GET", Path: "/app.js", Site: "example.com"}}
	// A sandbox's write to a host of the curated list, which allows only its reads.
	writeRequest = policy.NetworkRequest{Host: "api.github.com", Port: 443, HTTPRequest: policy.HTTPRequest{Method: "POST", Path: "/repos/a/b/pulls"},
		PathPattern: "/repos/*", Write: true}
)

const (
	envID = "env1"
	sbID  = "sb1"
)

func (f *fakeStudio) handler(t *testing.T) http.Handler {
	mux := http.NewServeMux()
	reply := func(w http.ResponseWriter, v any) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(v)
	}
	mux.HandleFunc("GET /api/auth/status", func(w http.ResponseWriter, r *http.Request) {
		reply(w, map[string]bool{"authenticated": false})
	})
	mux.HandleFunc("POST /api/auth/launch", func(w http.ResponseWriter, r *http.Request) {
		reply(w, map[string]string{"token": "ticket"})
	})
	mux.HandleFunc("POST /api/auth/exchange", func(w http.ResponseWriter, r *http.Request) {
		http.SetCookie(w, &http.Cookie{Name: webauth.SessionCookie, Value: "session"})
		w.WriteHeader(http.StatusNoContent)
	})
	mux.HandleFunc("POST /api/auth/logout", func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusNoContent) })
	started := time.Now().Add(-90 * time.Minute)
	finn := sandboxes.View{Sandbox: store.Sandbox{ID: sbID, EnvironmentID: envID, Name: "finn", TeammateID: "tm1", CPUs: 2, MemoryMiB: 4096, WorkspaceMiB: 20480, StartedAt: &started}, Status: runtime.StatusRunning}
	mux.HandleFunc("/api/", func(w http.ResponseWriter, r *http.Request) {
		key := r.Method + " " + r.URL.Path
		f.mu.Lock()
		f.calls = append(f.calls, key)
		if r.Method != http.MethodGet {
			var body any
			_ = json.NewDecoder(r.Body).Decode(&body)
			f.bodies[key] = body
		}
		f.mu.Unlock()
		switch key {
		case "GET /api/environments":
			reply(w, []store.Environment{{ID: envID, Name: "Default", Unknown: "ask"}, {ID: "env2", Name: "Other", Unknown: "deny"}})
		case "GET /api/environments/env1/sandboxes":
			reply(w, []sandboxes.View{finn})
		case "GET /api/environments/env2/sandboxes":
			reply(w, []sandboxes.View{})
		case "GET /api/environments/env1/sandboxes/sb1":
			reply(w, finn)
		case "GET /api/environments/env1/teammates":
			reply(w, []store.Teammate{{ID: "tm1", Name: "Finn"}})
		case "POST /api/environments/env1/sandboxes/sb1/stop":
			stopped := finn
			stopped.Status = runtime.StatusStopped
			reply(w, stopped)
		case "DELETE /api/environments/env1/sandboxes/sb1":
			w.WriteHeader(http.StatusNoContent)
		case "POST /api/environments/env1/rules":
			f.mu.Lock()
			body, _ := f.bodies[key].(map[string]any)
			f.mu.Unlock()
			r := store.Rule{ID: "r9", EnvironmentID: envID, Host: fmt.Sprint(body["host"]), Action: "allow"}
			if body["lifetime"] != nil {
				until := time.Now().Add(2 * time.Hour)
				r.ExpiresAt = &until
			}
			w.WriteHeader(http.StatusCreated)
			reply(w, r)
		case "PUT /api/environments/env1/unknown":
			f.mu.Lock()
			body, _ := f.bodies[key].(map[string]any)
			f.mu.Unlock()
			reply(w, store.Environment{ID: envID, Name: "Default", Unknown: fmt.Sprint(body["unknown"])})
		case "GET /api/environments/env1/grants":
			// Half a minute short of 50, so a coarse clock (Windows) still reads 49 minutes.
			soon := time.Now().Add(50*time.Minute - 30*time.Second)
			reply(w, []approvals.Grant{
				{ID: "mcp-tool:m1/create_issue", Source: "mcp-tool", Kind: "mcp.call", Effect: "allow", What: "Tracker: create_issue", Scope: "environment", Lifetime: "time", ExpiresAt: &soon, Origin: "approval"},
				{ID: "rule:r1", Source: "rule", Kind: "network", Effect: "deny", What: "*.example.com:443", Scope: "teammate", TeammateID: "tm1", Teammate: "Finn", Lifetime: "always", Origin: "manual"},
				{ID: "credential-run:s1.sb1.0", Source: "credential-run", Kind: "credential.issue", Effect: "allow", What: "credentials from CLOUD", Scope: "sandbox", SandboxID: sbID, Sandbox: "finn", Lifetime: "session", Origin: "approval"},
			})
		case "GET /api/environments/env2/grants":
			reply(w, []approvals.Grant{})
		case "DELETE /api/environments/env1/grants":
			id := r.URL.Query().Get("id")
			if id == "rule:nope" {
				w.Header().Set("Content-Type", "application/problem+json")
				w.WriteHeader(http.StatusNotFound)
				_ = json.NewEncoder(w).Encode(map[string]any{"status": 404, "title": "Not Found", "detail": "not found"})
				return
			}
			f.mu.Lock()
			f.revoked = append(f.revoked, id)
			f.mu.Unlock()
			w.WriteHeader(http.StatusNoContent)
		case "GET /api/approvals":
			reply(w, []api.ApprovalView{{
				Approval:  store.Approval{ID: "ap1", EnvironmentID: envID, SandboxID: sbID, Kind: "network", Subject: "registry.npmjs.org:443", Status: "pending", CreatedAt: time.Now()},
				Network:   &policyRequest,
				Teammate:  &api.ApprovalTeammate{ID: "tm1", Name: "Finn", ApprovalScope: "teammate"},
				Lifetimes: []string{"once", "time", "always"},
			}, {
				Approval:  store.Approval{ID: "ap2", EnvironmentID: envID, SandboxID: sbID, Kind: "network.request", Subject: "cdn.example.com:443 example.com", Status: "pending", CreatedAt: time.Now()},
				Network:   &browserRequest,
				Teammate:  &api.ApprovalTeammate{ID: "tm1", Name: "Finn", ApprovalScope: "teammate"},
				Lifetimes: []string{"once", "session", "time", "always"},
			}, {
				Approval:  store.Approval{ID: "ap3", EnvironmentID: envID, SandboxID: sbID, Kind: "network.request", Subject: "api.github.com:443", Status: "pending", CreatedAt: time.Now()},
				Network:   &writeRequest,
				Teammate:  &api.ApprovalTeammate{ID: "tm1", Name: "Finn", ApprovalScope: "teammate"},
				Lifetimes: []string{"once", "time", "always"},
			}, {
				Approval: store.Approval{ID: "ap4", EnvironmentID: envID, SandboxID: sbID, Kind: "git.push", Subject: "acme/api feature", Status: "pending", CreatedAt: time.Now()},
				Git: &gitreview.GitDetail{Review: &gitreview.PushReview{
					Teammate: "Finn", Sandbox: "finn", Forge: "GitHub", Owner: "acme", Repo: "api", Branch: "feature",
					Commits: []gitreview.Commit{{SHA: "0123456789abcdef", Author: "Finn", Subject: "Add the login page"}},
					Files:   2, Additions: 30, Deletions: 4,
				}},
			}, {
				Approval: store.Approval{ID: "ap5", EnvironmentID: envID, SandboxID: sbID, Kind: "git.push", Subject: "acme/api rebased", Status: "pending", CreatedAt: time.Now()},
				Git: &gitreview.GitDetail{Review: &gitreview.PushReview{
					Teammate: "Finn", Sandbox: "finn", Forge: "GitHub", Owner: "acme", Repo: "api", Branch: "rebased", Old: "fedcba9876543210", Forced: true,
					Dropped: []gitreview.Commit{{SHA: "fedcba9876543210", Author: "Ada", Subject: "Old work"}},
					Commits: []gitreview.Commit{{SHA: "0123456789abcdef", Author: "Finn", Subject: "Rebased work"}},
					Files:   1, Additions: 3, Deletions: 1,
				}},
			}})
		case "POST /api/environments/env1/approvals/ap5/decide":
			reply(w, api.ApprovalView{Approval: store.Approval{ID: "ap5", Status: "approved", Subject: "acme/api rebased"}})
		case "POST /api/environments/env1/approvals/ap4/decide":
			reply(w, api.ApprovalView{Approval: store.Approval{ID: "ap4", Status: "approved", Subject: "acme/api feature"}})
		case "POST /api/environments/env1/approvals/ap1/decide":
			reply(w, api.ApprovalView{Approval: store.Approval{ID: "ap1", Status: "approved", Subject: "registry.npmjs.org:443"}})
		case "POST /api/environments/env1/approvals/ap2/decide":
			reply(w, api.ApprovalView{Approval: store.Approval{ID: "ap2", Status: "approved", Subject: "cdn.example.com:443 example.com"}})
		case "POST /api/environments/env1/approvals/ap3/decide":
			reply(w, api.ApprovalView{Approval: store.Approval{ID: "ap3", Status: "approved", Subject: "api.github.com:443"}})
		case "POST /api/environments/env1/sandboxes/sb1/chats":
			w.WriteHeader(http.StatusCreated)
			reply(w, store.Chat{ID: "ch1", EnvironmentID: envID, SandboxID: sbID, State: store.ChatRunning})
		case "GET /api/environments/env1/chats/ch1":
			reply(w, f.chatLog())
		case "GET /api/environments/env1/sandboxes/sb1/checkpoints":
			reply(w, f.checkpoints)
		case "POST /api/environments/env1/sandboxes/sb1/checkpoints":
			f.mu.Lock()
			name, _ := f.bodies[key].(map[string]any)["name"].(string)
			f.mu.Unlock()
			if name == "" { // The API requires a name.
				w.WriteHeader(http.StatusUnprocessableEntity)
				return
			}
			reply(w, store.Checkpoint{ID: "cp1", Name: name, State: store.CheckpointStateReady})
		default:
			t.Errorf("unexpected call %s", key)
			w.WriteHeader(http.StatusNotFound)
		}
	})
	return mux
}

// chatLog is the chat as the next poll sees it: the agent's text grows with each poll, then
// the turn ends.
func (f *fakeStudio) chatLog() chat.Log {
	f.mu.Lock()
	defer f.mu.Unlock()
	i := min(f.polls, len(f.answers)-1)
	f.polls++
	turn := chat.Turn{ChatTurn: store.ChatTurn{ID: "tu1", ChatID: "ch1", Seq: 1}}
	items := []chat.Item{
		{ChatItem: store.ChatItem{ID: "i1", TurnID: "tu1", Kind: chat.KindUser}, User: &chat.UserBody{Text: "run the tests"}},
		{ChatItem: store.ChatItem{ID: "i2", TurnID: "tu1", Kind: chat.KindTool}, Tool: &chat.ToolBody{Title: "pnpm test"}},
		{ChatItem: store.ChatItem{ID: "i3", TurnID: "tu1", Kind: chat.KindAgent}, Text: &chat.TextBody{Text: f.answers[i]}},
	}
	state := store.ChatRunning
	if i == len(f.answers)-1 {
		now := time.Now()
		turn.EndedAt = &now
		state = store.ChatIdle
		if f.marker != nil {
			items = append(items, chat.Item{ChatItem: store.ChatItem{ID: "i4", TurnID: "tu1", Kind: chat.KindMarker}, Marker: f.marker})
		}
	}
	return chat.Log{Chat: store.Chat{ID: "ch1", State: state}, Turns: []chat.Turn{turn}, Items: items}
}

// run runs a command against a fake Studio and returns its status, stdout and stderr.
func (f *fakeStudio) run(t *testing.T, stdin string, interactive bool, args ...string) (int, string, string) {
	t.Helper()
	if f.bodies == nil {
		f.bodies = map[string]any{}
	}
	srv := httptest.NewServer(f.handler(t))
	t.Cleanup(srv.Close)
	var stdout, stderr bytes.Buffer
	opts := Options{
		Addr: strings.TrimPrefix(srv.URL, "http://"),
		Connect: func(ctx context.Context, addr, _ string) (*tui.Client, error) {
			return tui.Connect(ctx, addr, "control")
		},
		Stdin:       strings.NewReader(stdin),
		Stdout:      &stdout,
		Stderr:      &stderr,
		Getenv:      func(string) string { return "" },
		Interactive: interactive,
	}
	status := Run(context.Background(), opts, args)
	return status, stdout.String(), stderr.String()
}

func TestListShowsTheSandboxesWithTheirTeammates(t *testing.T) {
	f := &fakeStudio{}
	status, out, errOut := f.run(t, "", false, "ls")
	if status != ExitOK || !strings.Contains(out, "finn") || !strings.Contains(out, "Finn") || !strings.Contains(out, "1h 30m") {
		t.Fatalf("ls: %d\n%s\n%s", status, out, errOut)
	}
	status, out, _ = f.run(t, "", false, "ls", "--json")
	var views []sandboxes.View
	if status != ExitOK || json.Unmarshal([]byte(out), &views) != nil || len(views) != 1 || views[0].ID != sbID {
		t.Fatalf("ls --json: %d %s", status, out)
	}
	// --env picks an environment by name, after the arguments too.
	status, _, errOut = f.run(t, "", false, "ls", "--env", "other")
	if status != ExitOK || !strings.Contains(errOut, "No computers yet") {
		t.Fatalf("ls --env other: %d %s", status, errOut)
	}
	if status, _, errOut = f.run(t, "", false, "ls", "--env", "nope"); status != ExitFailed || !strings.Contains(errOut, `no environment "nope"`) {
		t.Fatalf("ls --env nope: %d %s", status, errOut)
	}
}

// main's flags after the command, which Go's flag package never reads there, are explained.
func TestMainFlagAfterTheCommand(t *testing.T) {
	main := flag.NewFlagSet("studio", flag.ContinueOnError)
	main.String("connect", "", "")
	var stderr bytes.Buffer
	opts := Options{Stdout: io.Discard, Stderr: &stderr, Flags: main,
		Connect: func(context.Context, string, string) (*tui.Client, error) { return nil, errors.New("not reached") }}
	if status := Run(context.Background(), opts, []string{"ls", "-connect", "studio-host"}); status != ExitUsage ||
		!strings.Contains(stderr.String(), "put it before the command, as in `studio -connect <value> ls …`") {
		t.Fatalf("ls -connect: %d %q", status, stderr.String())
	}
	stderr.Reset()
	if status := Run(context.Background(), opts, []string{"ls", "-nope"}); status != ExitUsage || strings.Contains(stderr.String(), "before the command") {
		t.Fatalf("ls -nope: %d %q", status, stderr.String())
	}
}

func TestLifecycleFindsTheSandboxByName(t *testing.T) {
	f := &fakeStudio{}
	status, out, errOut := f.run(t, "", false, "stop", "finn")
	if status != ExitOK || out != "finn is stopped\n" {
		t.Fatalf("stop: %d %q %q", status, out, errOut)
	}
	if status, _, errOut = f.run(t, "", false, "stop", "nope"); status != ExitFailed || !strings.Contains(errOut, `no computer "nope"`) {
		t.Fatalf("stop nope: %d %s", status, errOut)
	}
	if status, _, _ = f.run(t, "", false, "stop"); status != ExitUsage {
		t.Fatalf("stop without a sandbox: %d", status)
	}
}

// Deleting asks for the sandbox's name in a terminal and needs --yes elsewhere.
func TestCheckpointWithoutANameIsNamedAfterTheTime(t *testing.T) {
	f := &fakeStudio{}
	status, out, errOut := f.run(t, "", false, "checkpoint", "finn", "before the upgrade")
	if status != ExitOK || out != "Checkpoint \"before the upgrade\" of finn is ready\n" {
		t.Fatalf("checkpoint with a name: %d %q %q", status, out, errOut)
	}
	status, out, errOut = f.run(t, "", false, "checkpoint", "finn")
	if status != ExitOK || !strings.HasPrefix(out, "Checkpoint \"Checkpoint 20") || !strings.HasSuffix(out, " UTC\" of finn is ready\n") {
		t.Fatalf("checkpoint without a name: %d %q %q", status, out, errOut)
	}
}

func TestSuggestedCheckpointNameSkipsTakenNames(t *testing.T) {
	now := time.Date(2026, 10, 17, 16, 10, 5, 0, time.FixedZone("CEST", 2*3600))
	if got := suggestedCheckpointName(now, nil); got != "Checkpoint 2026-10-17 14:10:05 UTC" {
		t.Fatalf("name: %q", got)
	}
	taken := []store.Checkpoint{{Name: "Checkpoint 2026-10-17 14:10:05 UTC"}, {Name: "Checkpoint 2026-10-17 14:10:05 UTC (2)"}}
	if got := suggestedCheckpointName(now, taken); got != "Checkpoint 2026-10-17 14:10:05 UTC (3)" {
		t.Fatalf("name with two taken: %q", got)
	}
}

func TestRemoveAsksFirst(t *testing.T) {
	f := &fakeStudio{}
	if status, _, errOut := f.run(t, "", false, "rm", "finn"); status != ExitUsage || !strings.Contains(errOut, "--yes") {
		t.Fatalf("rm in a script: %d %s", status, errOut)
	}
	if status, _, _ := f.run(t, "fin\n", true, "rm", "finn"); status != ExitFailed {
		t.Fatalf("rm with the wrong name typed: %d", status)
	}
	if slicesContain(f.calls, "DELETE /api/environments/env1/sandboxes/sb1") {
		t.Fatal("deleted without the confirmation")
	}
	if status, out, _ := f.run(t, "finn\n", true, "rm", "finn"); status != ExitOK || out != "Deleted finn\n" {
		t.Fatalf("rm confirmed: %d %q", status, out)
	}
	if status, _, _ := f.run(t, "", false, "rm", "--yes", "finn"); status != ExitOK {
		t.Fatalf("rm --yes: %d", status)
	}
}

// Allowing a push shows its commits and asks first; a script says --yes. Denying it doesn't ask.
func TestApprovePushShowsItsCommitsAndAsks(t *testing.T) {
	f := &fakeStudio{}
	const decide = "POST /api/environments/env1/approvals/ap4/decide"
	if status, _, errOut := f.run(t, "", false, "approve", "ap4"); status != ExitUsage || !strings.Contains(errOut, "--yes") || f.bodies[decide] != nil {
		t.Fatalf("approve without a terminal: %d %s", status, errOut)
	}
	status, _, errOut := f.run(t, "n\n", true, "approve", "ap4")
	if status != ExitFailed || f.bodies[decide] != nil {
		t.Fatalf("approve answered no: %d %s", status, errOut)
	}
	for _, want := range []string{"Finn on finn pushes to feature on acme/api (GitHub)", "1 commit, 2 files changed, +30 -4", "0123456 Add the login page (Finn)", "Push it?"} {
		if !strings.Contains(errOut, want) {
			t.Fatalf("approve shows no %q:\n%s", want, errOut)
		}
	}
	if status, out, errOut := f.run(t, "y\n", true, "approve", "ap4"); status != ExitOK || !strings.Contains(out, "approved") || !jsonEqual(f.bodies[decide], map[string]any{"action": "allow"}) {
		t.Fatalf("approve answered yes: %d %s %s %v", status, out, errOut, f.bodies[decide])
	}
	delete(f.bodies, decide)
	if status, _, errOut := f.run(t, "", false, "approve", "--yes", "ap4"); status != ExitOK || f.bodies[decide] == nil {
		t.Fatalf("approve --yes: %d %s", status, errOut)
	}
	if status, _, errOut := f.run(t, "", false, "deny", "ap4"); status != ExitOK || !jsonEqual(f.bodies[decide], map[string]any{"action": "deny"}) {
		t.Fatalf("deny: %d %s", status, errOut)
	}
}

// A push that rewrites its branch is allowed with force, as the card's Force-push: a yes to
// its question, or --yes with --force.
func TestApproveForcedPushSendsForce(t *testing.T) {
	f := &fakeStudio{}
	const decide = "POST /api/environments/env1/approvals/ap5/decide"
	status, out, errOut := f.run(t, "y\n", true, "approve", "ap5")
	if status != ExitOK || !strings.Contains(out, "approved") || !jsonEqual(f.bodies[decide], map[string]any{"action": "allow", "force": true}) {
		t.Fatalf("approve answered yes: %d %s %s %v", status, out, errOut, f.bodies[decide])
	}
	for _, want := range []string{"rewrites the branch, dropping 1 commit", "Force-push it?"} {
		if !strings.Contains(errOut, want) {
			t.Fatalf("approve shows no %q:\n%s", want, errOut)
		}
	}
	delete(f.bodies, decide)
	if status, _, errOut := f.run(t, "", false, "approve", "--yes", "ap5"); status != ExitUsage || !strings.Contains(errOut, "--force") || f.bodies[decide] != nil {
		t.Fatalf("approve --yes without --force: %d %s", status, errOut)
	}
	if status, _, errOut := f.run(t, "", false, "approve", "ap5"); status != ExitUsage || !strings.Contains(errOut, "--yes --force") || f.bodies[decide] != nil {
		t.Fatalf("approve without a terminal: %d %s", status, errOut)
	}
	if status, _, errOut := f.run(t, "", false, "approve", "--yes", "--force", "ap5"); status != ExitOK || !jsonEqual(f.bodies[decide], map[string]any{"action": "allow", "force": true}) {
		t.Fatalf("approve --yes --force: %d %s %v", status, errOut, f.bodies[decide])
	}
	if status, _, errOut := f.run(t, "", false, "deny", "ap5"); status != ExitOK || !jsonEqual(f.bodies[decide], map[string]any{"action": "deny"}) {
		t.Fatalf("deny: %d %s", status, errOut)
	}
	if status, _, _ := f.run(t, "", false, "approve", "--force", "ap1"); status != ExitUsage {
		t.Fatalf("--force on a network request: %d", status)
	}
}

// approve finds the approval in any environment, and a network rule takes the teammate's usual
// scope unless --scope says otherwise; --once makes no rule.
func TestApproveDecidesWithTheTeammatesScope(t *testing.T) {
	f := &fakeStudio{}
	const decide = "POST /api/environments/env1/approvals/ap1/decide"
	if status, out, errOut := f.run(t, "", false, "approve", "ap1"); status != ExitOK || !strings.Contains(out, "approved") {
		t.Fatalf("approve: %d %s %s", status, out, errOut)
	}
	if got := f.bodies[decide]; !jsonEqual(got, map[string]any{"action": "allow", "scope": "teammate"}) {
		t.Fatalf("decide body %v", got)
	}
	f.run(t, "", false, "deny", "ap1", "--once")
	if got := f.bodies[decide]; !jsonEqual(got, map[string]any{"action": "deny", "lifetime": "once"}) {
		t.Fatalf("deny --once body %v", got)
	}
	// A rule for a time: Studio counts it, so the body names the time and not when it ends.
	f.run(t, "", false, "approve", "--for", "1h", "ap1")
	if got := f.bodies[decide]; !jsonEqual(got, map[string]any{"action": "allow", "scope": "teammate", "lifetime": "1h"}) {
		t.Fatalf("approve --for 1h body %v", got)
	}
	for _, c := range [][]string{
		{"approve", "--for", "session", "ap1"},      // only a browser has a session
		{"approve", "--for", "tomorrow", "ap1"},     // not a lifetime
		{"approve", "--once", "--for", "1h", "ap1"}, // said twice
		{"approve", "--once", "ap4"},                // a push keeps no answer
		{"deny", "--for", "session", "ap2"},         // a session is allowed, not denied
	} {
		if status, _, errOut := f.run(t, "", false, c...); status != ExitUsage {
			t.Fatalf("%v: %d %s", c, status, errOut)
		}
	}
	f.run(t, "", false, "approve", "--scope", "sandbox", "ap1")
	if got := f.bodies[decide]; !jsonEqual(got, map[string]any{"action": "allow", "scope": "sandbox"}) {
		t.Fatalf("approve --scope body %v", got)
	}
	if status, _, errOut := f.run(t, "", false, "approve", "nope"); status != ExitFailed || !strings.Contains(errOut, "no pending approval") {
		t.Fatalf("approve nope: %d %s", status, errOut)
	}
}

// A browser request's rule covers only the browsers, with the scope the web card starts with,
// unless --sandboxes; --scope still picks the scope.
func TestApproveBrowserRequestCoversTheBrowsers(t *testing.T) {
	f := &fakeStudio{}
	const decide = "POST /api/environments/env1/approvals/ap2/decide"
	if status, out, errOut := f.run(t, "", false, "approve", "ap2"); status != ExitOK || !strings.Contains(out, "approved") {
		t.Fatalf("approve: %d %s %s", status, out, errOut)
	}
	if got := f.bodies[decide]; !jsonEqual(got, map[string]any{"action": "allow", "scope": "teammate", "browserOnly": true}) {
		t.Fatalf("decide body %v", got)
	}
	f.run(t, "", false, "approve", "--sandboxes", "ap2")
	if got := f.bodies[decide]; !jsonEqual(got, map[string]any{"action": "allow", "scope": "environment"}) {
		t.Fatalf("approve --sandboxes body %v", got)
	}
	f.run(t, "", false, "deny", "--scope", "sandbox", "ap2")
	if got := f.bodies[decide]; !jsonEqual(got, map[string]any{"action": "deny", "scope": "sandbox", "browserOnly": true}) {
		t.Fatalf("deny --scope body %v", got)
	}
	f.run(t, "", false, "approve", "--once", "ap2")
	if got := f.bodies[decide]; !jsonEqual(got, map[string]any{"action": "allow", "lifetime": "once"}) {
		t.Fatalf("approve --once body %v", got)
	}
	f.run(t, "", false, "approve", "--for", "session", "ap2")
	if got := f.bodies[decide]; !jsonEqual(got, map[string]any{"action": "allow", "lifetime": "session"}) {
		t.Fatalf("approve --for session body %v", got)
	}
	if status, _, errOut := f.run(t, "", false, "approve", "--sandboxes", "ap1"); status != ExitUsage || !strings.Contains(errOut, "--sandboxes") {
		t.Fatalf("approve --sandboxes of a sandbox's request: %d %s", status, errOut)
	}
}

// A sandbox's write to a host of the curated list names its method, as a browser's request does,
// but is decided like a connection: its rule covers the sandboxes, with the teammate's scope, and
// writes like it, as the web card starts.
func TestApproveWriteIsNotABrowserRequest(t *testing.T) {
	f := &fakeStudio{}
	const decide = "POST /api/environments/env1/approvals/ap3/decide"
	if status, out, errOut := f.run(t, "", false, "approve", "ap3"); status != ExitOK || !strings.Contains(out, "approved") {
		t.Fatalf("approve: %d %s %s", status, out, errOut)
	}
	if got := f.bodies[decide]; !jsonEqual(got, map[string]any{"action": "allow", "scope": "teammate", "method": "POST", "pathPrefix": "/repos/*"}) {
		t.Fatalf("decide body %v", got)
	}
	f.run(t, "", false, "deny", "--scope", "environment", "ap3")
	if got := f.bodies[decide]; !jsonEqual(got, map[string]any{"action": "deny", "scope": "environment", "method": "POST", "pathPrefix": "/repos/*"}) {
		t.Fatalf("deny --scope body %v", got)
	}
	f.run(t, "", false, "approve", "--once", "ap3")
	if got := f.bodies[decide]; !jsonEqual(got, map[string]any{"action": "allow", "lifetime": "once"}) {
		t.Fatalf("approve --once body %v", got)
	}
	if status, _, errOut := f.run(t, "", false, "approve", "--sandboxes", "ap3"); status != ExitUsage || !strings.Contains(errOut, "--sandboxes") {
		t.Fatalf("approve --sandboxes of a write: %d %s", status, errOut)
	}

	// A write whose headers name another method could be any method upstream, which a rule of
	// its own method doesn't cover: Studio refuses that allow, so the rule covers the host.
	writeRequest.Override = true
	t.Cleanup(func() { writeRequest.Override = false })
	f.run(t, "", false, "approve", "ap3")
	if got := f.bodies[decide]; !jsonEqual(got, map[string]any{"action": "allow", "scope": "teammate"}) {
		t.Fatalf("approve of a write with a method override: %v", got)
	}
}

// ask prints the answer as it grows, names tool calls on stderr, and exits 1 when the turn failed.
func TestAskStreamsTheAnswer(t *testing.T) {
	f := &fakeStudio{answers: []string{"", "All 12 ", "All 12 tests pass.", "All 12 tests pass."}}
	status, out, errOut := f.run(t, "", false, "ask", "finn", "run", "the", "tests")
	if status != ExitOK || out != "All 12 tests pass.\n" {
		t.Fatalf("ask: %d %q %q", status, out, errOut)
	}
	if !strings.Contains(errOut, "chat ch1") || !strings.Contains(errOut, "› pnpm test") {
		t.Fatalf("stderr %q", errOut)
	}
	if got := f.bodies["POST /api/environments/env1/sandboxes/sb1/chats"]; !jsonEqual(got, map[string]any{"text": "run the tests"}) {
		t.Fatalf("prompt %v", got)
	}

	f = &fakeStudio{answers: []string{"Hm"}, marker: &chat.MarkerBody{Kind: chat.MarkerError, Text: "the model is down"}}
	status, out, errOut = f.run(t, "fix it", false, "ask", "finn", "-", "--json")
	var res map[string]any
	if status != ExitFailed || json.Unmarshal([]byte(out), &res) != nil || res["answer"] != "Hm" || !strings.Contains(errOut, "the model is down") {
		t.Fatalf("ask that fails: %d %q %q", status, out, errOut)
	}
	if got := f.bodies["POST /api/environments/env1/sandboxes/sb1/chats"]; !jsonEqual(got, map[string]any{"text": "fix it"}) {
		t.Fatalf("prompt from stdin %v", got)
	}
}

func TestParseTakesFlagsAnywhere(t *testing.T) {
	fs := flag.NewFlagSet("x", flag.ContinueOnError)
	env := fs.String("env", "", "")
	js := fs.Bool("json", false, "")
	rest, err := parse(fs, []string{"finn", "--json", "--env", "Other", "--", "--not-a-flag"})
	if err != nil || *env != "Other" || !*js || strings.Join(rest, " ") != "finn --not-a-flag" {
		t.Fatalf("parse: %v %q %v %v", rest, *env, *js, err)
	}
}

func TestCleanEscapesControlCharacters(t *testing.T) {
	if got := clean("ok\n\x1b]0;pwned\x07\tend"); got != "ok\n\\x1b]0;pwned\\x07\tend" {
		t.Fatalf("clean: %q", got)
	}
}

func TestCompletion(t *testing.T) {
	f := &fakeStudio{}
	if _, out, _ := f.run(t, "", false, "__complete", "st"); out != "start\nstop\n" {
		t.Fatalf("commands: %q", out)
	}
	if _, out, _ := f.run(t, "", false, "__complete", "re"); out != "resume\nrevoke\n" {
		t.Fatalf("hidden restore: %q", out)
	}
	if _, out, _ := f.run(t, "", false, "__complete", "show", "f"); out != "finn\n" {
		t.Fatalf("sandboxes: %q", out)
	}
	if _, out, _ := f.run(t, "", false, "__complete", "ls", "--env", ""); out != "Default\nOther\n" {
		t.Fatalf("environments: %q", out)
	}
	if _, out, _ := f.run(t, "", false, "__complete", "fork", "finn", ""); out != "" {
		t.Fatalf("a new name gets no suggestions: %q", out)
	}
	for _, shell := range []string{"bash", "zsh", "fish"} {
		if status, out, _ := f.run(t, "", false, "completion", shell); status != ExitOK || !strings.Contains(out, "__complete") {
			t.Fatalf("completion %s: %d", shell, status)
		}
	}
}

func jsonEqual(a, b any) bool {
	x, _ := json.Marshal(a)
	y, _ := json.Marshal(b)
	return bytes.Equal(x, y)
}

func slicesContain(list []string, s string) bool {
	for _, v := range list {
		if v == s {
			return true
		}
	}
	return false
}

func TestHelpCoversEveryCommand(t *testing.T) {
	var b strings.Builder
	server := []ServerCommand{{Name: "doctor", Summary: "Check the machine.", Detail: "It checks KVM."}}
	global := flag.NewFlagSet("studio", flag.ContinueOnError)
	global.String("addr", "127.0.0.1:7878", "listen address")
	if !Help(&b, "", server, global) {
		t.Fatal("no help")
	}
	for _, want := range []string{"doctor       Check the machine.", "ls ", "completion", "-addr string", `"studio <command> -h"`} {
		if !strings.Contains(b.String(), want) {
			t.Errorf("the help lacks %q:\n%s", want, b.String())
		}
	}
	b.Reset()
	if !Help(&b, "doctor", server, global) || !strings.Contains(b.String(), "Usage: studio doctor\n\nCheck the machine.\n\nIt checks KVM.") {
		t.Errorf("doctor's help: %q", b.String())
	}
	// Restoring a checkpoint isn't available yet: the list leaves restore out, its own help stays.
	if strings.Contains(b.String(), "restore ") {
		t.Errorf("the help lists restore:\n%s", b.String())
	}
	b.Reset()
	if !Help(&b, "restore", nil, nil) || !strings.Contains(b.String(), "Not available yet") {
		t.Errorf("restore's help: %q", b.String())
	}
	b.Reset()
	if !Help(&b, "fork", nil, nil) || !strings.Contains(b.String(), "Usage: studio fork <computer> <name>") {
		t.Errorf("fork's help: %q", b.String())
	}
	if Help(&b, "nope", server, global) {
		t.Error("an unknown topic had help")
	}
}

// answers lists what stands in the environment across kinds, and revoke takes one back by
// the ID the list gives, whatever is in it.
func TestAnswersAndRevoke(t *testing.T) {
	f := &fakeStudio{}
	status, out, errOut := f.run(t, "", false, "answers")
	if status != ExitOK {
		t.Fatalf("answers: %d %s", status, errOut)
	}
	lines := strings.Split(strings.TrimSpace(out), "\n")
	if len(lines) != 4 {
		t.Fatalf("answers:\n%s", out)
	}
	for i, want := range [][]string{
		{"ID", "KIND", "ANSWER", "WHAT", "FOR", "UNTIL", "BY"},
		{"mcp-tool:m1/create_issue", "mcp.call", "allow", "Tracker: create_issue", "everyone", "in 49m", "approval"},
		{"rule:r1", "network", "deny", "*.example.com:443", "Finn", "removed", "manual"},
		{"credential-run:s1.sb1.0", "credential.issue", "allow", "credentials from CLOUD", "finn", "it stops", "approval"},
	} {
		at := 0
		for _, cell := range want {
			j := strings.Index(lines[i][at:], cell)
			if j < 0 {
				t.Fatalf("line %d has no %q after column %d:\n%s", i, cell, at, out)
			}
			at += j + len(cell)
		}
	}
	if status, out, _ := f.run(t, "", false, "answers", "--json"); status != ExitOK || !strings.Contains(out, `"id": "rule:r1"`) {
		t.Fatalf("answers --json: %d %s", status, out)
	}
	if status, out, errOut := f.run(t, "", false, "answers", "--env", "Other"); status != ExitOK || out != "" || !strings.Contains(errOut, "No answer stands") {
		t.Fatalf("answers of an environment without any: %d %q %q", status, out, errOut)
	}

	status, out, errOut = f.run(t, "", false, "revoke", "mcp-tool:m1/create_issue")
	if status != ExitOK || !strings.Contains(out, "revoked: mcp-tool:m1/create_issue") || len(f.revoked) != 1 || f.revoked[0] != "mcp-tool:m1/create_issue" {
		t.Fatalf("revoke: %d %s %s %v", status, out, errOut, f.revoked)
	}
	if status, _, errOut := f.run(t, "", false, "revoke", "rule:nope"); status == ExitOK || len(f.revoked) != 1 {
		t.Fatalf("revoke of what isn't there: %d %s", status, errOut)
	}
	if status, _, _ := f.run(t, "", false, "revoke"); status != ExitUsage {
		t.Fatalf("revoke without an ID: %d", status)
	}
}

// allow makes a rule ahead of any request: for everyone and for good, or for one sandbox or
// teammate, some requests, and a time that Studio counts.
func TestAllow(t *testing.T) {
	f := &fakeStudio{}
	const rules = "POST /api/environments/env1/rules"
	status, out, errOut := f.run(t, "", false, "allow", "api.example.com")
	if status != ExitOK || !strings.Contains(out, "allowed: api.example.com for every computer, until revoked (rule:r9)") ||
		!jsonEqual(f.bodies[rules], map[string]any{"host": "api.example.com", "action": "allow"}) {
		t.Fatalf("allow: %d %q %s %v", status, out, errOut, f.bodies[rules])
	}
	status, out, errOut = f.run(t, "", false, "allow", "--for", "2h", "--sandbox", "finn", "--method", "get", "--path", "/repos/*", "--note", "the release job", "api.example.com:80,443")
	want := map[string]any{"host": "api.example.com", "ports": []any{80.0, 443.0}, "action": "allow", "lifetime": "2h", "sandboxId": "sb1",
		"method": "GET", "pathPrefix": "/repos/*", "note": "the release job"}
	if status != ExitOK || !strings.Contains(out, "allowed: api.example.com:80,443 for finn, for 2h 0m (rule:r9)") || !jsonEqual(f.bodies[rules], want) {
		t.Fatalf("allow for a sandbox and a time: %d %q %s %v", status, out, errOut, f.bodies[rules])
	}
	if status, out, errOut = f.run(t, "", false, "allow", "--teammate", "finn", "--browser", "cdn.example.com"); status != ExitOK ||
		!strings.Contains(out, "for Finn's computers") ||
		!jsonEqual(f.bodies[rules], map[string]any{"host": "cdn.example.com", "action": "allow", "teammateId": "tm1", "browserOnly": true}) {
		t.Fatalf("allow for a teammate: %d %q %s %v", status, out, errOut, f.bodies[rules])
	}
	delete(f.bodies, rules)
	for _, bad := range [][]string{
		{"allow"},
		{"allow", "api.example.com:https"},
		{"allow", "api.example.com:0"},
		{"allow", "--sandbox", "finn", "--teammate", "finn", "api.example.com"},
	} {
		if status, _, _ := f.run(t, "", false, bad...); status != ExitUsage || f.bodies[rules] != nil {
			t.Errorf("%v: %d %v", bad, status, f.bodies[rules])
		}
	}
	if status, _, errOut := f.run(t, "", false, "allow", "--sandbox", "nobody", "api.example.com"); status == ExitOK || !strings.Contains(errOut, "no computer") {
		t.Errorf("allow for a sandbox that isn't there: %d %s", status, errOut)
	}
}

// unknown shows what the environment does with a request nothing has answered, and sets it.
func TestUnknown(t *testing.T) {
	f := &fakeStudio{}
	if status, out, errOut := f.run(t, "", false, "unknown"); status != ExitOK || !strings.HasPrefix(out, "ask: Default asks you") {
		t.Fatalf("unknown: %d %q %s", status, out, errOut)
	}
	if status, out, _ := f.run(t, "", false, "unknown", "--env", "Other"); status != ExitOK || !strings.HasPrefix(out, "deny: Other asks nobody") {
		t.Fatalf("unknown of another environment: %d %q", status, out)
	}
	const set = "PUT /api/environments/env1/unknown"
	status, out, errOut := f.run(t, "", false, "unknown", "deny")
	if status != ExitOK || !strings.HasPrefix(out, "deny: Default asks nobody") || !jsonEqual(f.bodies[set], map[string]any{"unknown": "deny"}) {
		t.Fatalf("unknown deny: %d %q %s %v", status, out, errOut, f.bodies[set])
	}
	if status, out, _ := f.run(t, "", false, "unknown", "ask", "--json"); status != ExitOK || !strings.Contains(out, `"unknown": "ask"`) {
		t.Fatalf("unknown ask --json: %d %q", status, out)
	}
	delete(f.bodies, set)
	for _, bad := range [][]string{{"unknown", "allow"}, {"unknown", "ask", "deny"}} {
		if status, _, _ := f.run(t, "", false, bad...); status != ExitUsage || f.bodies[set] != nil {
			t.Errorf("%v: %d", bad, status)
		}
	}
}
