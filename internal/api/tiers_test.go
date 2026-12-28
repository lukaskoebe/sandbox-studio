package api

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/danielgtaylor/huma/v2"

	"github.com/lukaskoebe/sandbox-studio/internal/approvals"
	"github.com/lukaskoebe/sandbox-studio/internal/gitreview"
	"github.com/lukaskoebe/sandbox-studio/internal/integrations"
	"github.com/lukaskoebe/sandbox-studio/internal/policy"
	"github.com/lukaskoebe/sandbox-studio/internal/remote"
	"github.com/lukaskoebe/sandbox-studio/internal/suggest"
)

// TestEveryOperationHasATier fails for an operation tiers.go doesn't name: without one it is
// local only, which is safe, but it should be a choice.
func TestEveryOperationHasATier(t *testing.T) {
	doc := OpenAPI()
	seen := map[string]bool{}
	for path, item := range doc.Paths {
		for method, op := range operations(item) {
			if op == nil {
				continue
			}
			seen[op.OperationID] = true
			if _, ok := opTiers[op.OperationID]; !ok {
				t.Errorf("%s %s (%s) has no tier: add it to tierLists in tiers.go", method, path, op.OperationID)
			}
			if got := op.Extensions[tierExtension]; got != string(TierOf(op.OperationID)) {
				t.Errorf("%s: %s = %v, want %s", op.OperationID, tierExtension, got, TierOf(op.OperationID))
			}
		}
	}
	for id := range opTiers {
		if !seen[id] {
			t.Errorf("tierLists names %s, which isn't an operation", id)
		}
	}
	// What must never reach a device, whatever else changes.
	for id, want := range map[string]remote.Tier{
		"getSecretValue": remote.Local, "setHostPorts": remote.Local, "setPrivateHosts": remote.Local, "setGitSigning": remote.Local,
		"listHostFolders": remote.Local, "getHostLogins": remote.Local, "restart": remote.Local, "shutdown": remote.Local,
		"openBrowserDevTools": remote.Local, "openPreview": remote.Local, "updateRemoteAccess": remote.Local, "openRemotePairing": remote.Local,
		"allowRemotePairing": remote.Local, "getRemotePairing": remote.Local, "createRemoteCA": remote.Local, "setRemoteOffline": remote.Local, "setRemotePreviews": remote.Local, "openPreviewOnDevice": remote.Steer,
		"createSecret": remote.StepUp, "updateSecret": remote.StepUp, "openPullRequest": remote.StepUp, "pushAgain": remote.StepUp,
		"createRule": remote.StepUp, "deleteRule": remote.StepUp, "setSecurityLevel": remote.StepUp, "installUpdate": remote.StepUp,
		"deleteSandbox": remote.StepUp, "restoreCheckpoint": remote.StepUp, "exportEnvironment": remote.StepUp,
		"listEnvironments": remote.Read, "decideApproval": remote.Steer, "sendPrompt": remote.Steer, "revokeRemoteDevice": remote.Steer,
	} {
		if got := TierOf(id); got != want {
			t.Errorf("%s: tier %s, want %s", id, got, want)
		}
	}
}

// TestSuggestionKinds: a suggested change is applied with its settings operation, whose tier
// decides who may apply it. No operation in the Local tier can be one, nor what stays the user's
// alone: secrets, security levels, proxy rules, remote access, host folders and logins, commit
// signing, updates, teammates' settings and their turns of the day.
func TestSuggestionKinds(t *testing.T) {
	doc := OpenAPI()
	ops := map[string]bool{}
	for _, item := range doc.Paths {
		for _, op := range operations(item) {
			if op != nil {
				ops[op.OperationID] = true
			}
		}
	}
	never := []string{"createSecret", "updateSecret", "deleteSecret", "getSecretValue", "setSecurityLevel", "setTeammateSecurityLevel",
		"setPrivateHosts", "setHostPorts", "updateRemoteAccess", "createRemoteCA", "allowRemotePairing", "listHostFolders", "getHostLogins",
		"setGitSigning", "setSSHAccess", "installUpdate", "setUpdates", "setHarnessUpdates", "updateTeammate", "createTeammate", "deleteTeammate", "setTeammateTurns", "setTeammateFallback",
		"setTrackers", "setMCPAssignments"}
	for _, kind := range suggest.Kinds {
		op := suggest.Operation(kind)
		if !suggest.Is(kind) || !ops[op] {
			t.Errorf("%s: %s is no operation", kind, op)
		}
		switch tier := TierOf(op); tier {
		case remote.Steer, remote.StepUp:
		default:
			t.Errorf("%s: %s is in the %s tier, which no suggestion may be", kind, op, tier)
		}
		if slices.Contains(never, op) {
			t.Errorf("%s: %s is the user's alone", kind, op)
		}
	}
	for _, id := range tierLists[remote.Local] {
		if slices.Contains(suggest.Kinds, suggest.Prefix+id) {
			t.Errorf("%s is local only, so it can't be suggested", id)
		}
	}
}

// muxPattern matches a pattern string given to the mux directly, as in
// mux.HandleFunc("GET /api/events", …).
var muxPattern = regexp.MustCompile(`mux\.Handle(?:Func)?\("([^"]+)",`)

// TestPlainRoutesHaveTiers: every route registered on the mux without huma is documented, so
// it has its operation's tier, or is in plainTiers; and every plainTiers pattern routes.
func TestPlainRoutesHaveTiers(t *testing.T) {
	doc := OpenAPI()
	documented := map[string]bool{}
	for path, item := range doc.Paths {
		for method, op := range operations(item) {
			if op != nil {
				documented[method+" "+path] = true
			}
		}
	}
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range files {
		if strings.HasSuffix(f, "_test.go") {
			continue
		}
		src, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		for _, m := range muxPattern.FindAllStringSubmatch(string(src), -1) {
			if _, ok := plainTiers[m[1]]; !ok && !documented[m[1]] {
				t.Errorf("%s: %q has no tier: document it, or add it to plainTiers", f, m[1])
			}
		}
	}
	mux := http.NewServeMux()
	(&Server{}).Register(mux)
	for pattern := range plainTiers {
		if pattern == "/" {
			continue // the web UI, which cmd/studio registers
		}
		method, path, _ := strings.Cut(pattern, " ")
		r := httptest.NewRequest(method, regexp.MustCompile(`\{[^}]+\}`).ReplaceAllString(path, "x"), nil)
		if _, got := mux.Handler(r); got != pattern {
			t.Errorf("%s routes to %q", pattern, got)
		}
	}
}

func TestRouteTiers(t *testing.T) {
	mux := http.NewServeMux()
	doc := (&Server{}).Register(mux).OpenAPI()
	mux.Handle("/", http.NotFoundHandler())
	tier := RouteTiers(mux, doc)
	for _, c := range []struct {
		method, path string
		want         remote.Tier
	}{
		{"GET", "/api/environments", remote.Read},
		{"HEAD", "/api/environments", remote.Read},
		{"GET", "/api/events", remote.Read},
		{"GET", "/api/live", remote.Read},
		{"GET", "/api/environments/e/secrets/s/value", remote.Local},
		{"PUT", "/api/environments/e/host-ports", remote.Local},
		{"POST", "/api/environments/e/rules", remote.StepUp},
		{"POST", "/api/environments/e/approvals/a/decide", remote.Steer},
		{"GET", "/api/environments/e/sandboxes/s/terminals/main/attach", remote.Steer},
		{"GET", "/api/environments/e/providers/p/login/terminal", remote.StepUp},
		{"GET", "/oauth/mcp/callback", remote.Local},
		{"GET", "/api/e2e/anything", remote.Local},
		{"POST", "/api/openapi.json", remote.Local},
		{"GET", "/", remote.Read},
		{"GET", "/e/main/home", remote.Read},
		{"GET", "/a/token/one-time/2026-12-12/disk.html", remote.Read},
		{"GET", "/_studio/theme.v1.css", remote.Read},
	} {
		if got := tier(httptest.NewRequest(c.method, c.path, nil)); got != c.want {
			t.Errorf("%s %s: %s, want %s", c.method, c.path, got, c.want)
		}
	}
}

func TestDeviceMayDecide(t *testing.T) {
	network := func(scope string) ApprovalView {
		a := ApprovalView{Network: &policy.NetworkRequest{Host: "api.example.com", Port: 443}}
		a.Kind = "network.request"
		if scope != "" {
			a.Teammate = &ApprovalTeammate{ApprovalScope: scope}
		}
		return a
	}
	kind := func(k string) ApprovalView {
		a := ApprovalView{}
		a.Kind = k
		return a
	}
	proposal := func(files ...string) ApprovalView {
		a := ApprovalView{RepoProposal: &gitreview.ProposalPayload{Files: files}}
		a.Kind = gitreview.KindProposal
		return a
	}
	// steer: allowed with no passkey check; stepUp: allowed after one.
	cases := []struct {
		name          string
		a             ApprovalView
		action        string
		host          string
		ports         []int
		scope         string
		remember      bool
		steer, stepUp bool
	}{
		{"allow once", network("teammate"), "allow_once", "", nil, "", false, true, true},
		{"deny with a wildcard", network(""), "deny", "*.example.com", []int{}, "environment", false, true, true},
		{"allow the exact host in the usual scope", network("teammate"), "allow", "api.example.com", nil, "teammate", false, true, true},
		{"allow the request's host and port", network("teammate"), "allow", "", []int{443}, "teammate", false, true, true},
		{"allow narrower than usual", network("environment"), "allow", "API.example.com", nil, "sandbox", false, true, true},
		{"allow without a teammate, environment", network(""), "allow", "api.example.com", nil, "environment", false, true, true},
		{"allow a wildcard", network("teammate"), "allow", "*.example.com", nil, "teammate", false, false, true},
		{"allow another host", network("teammate"), "allow", "evil.example", nil, "teammate", false, false, true},
		{"allow any port", network("teammate"), "allow", "", []int{}, "teammate", false, false, true},
		{"allow another port", network("teammate"), "allow", "api.example.com", []int{22}, "teammate", false, false, true},
		{"allow more ports", network("teammate"), "allow", "", []int{443, 80}, "teammate", false, false, true},
		{"allow wider than usual", network("sandbox"), "allow", "api.example.com", nil, "environment", false, false, true},
		{"remember", network("teammate"), "allow_once", "", nil, "", true, false, true},
		{"allow the browser session", network("teammate"), "allow_session", "*.example.com", nil, "", false, true, true},
		{"a browser click", kind("browser.action"), "allow", "", nil, "", false, true, true},
		{"a browser click, remembered", kind("browser.action"), "allow", "", nil, "", true, false, true},
		{"a push", kind("git.push"), "allow", "", nil, "", false, false, true},
		{"a pull request", kind("git.pr"), "allow", "", nil, "", false, false, true},
		{"a credential", kind("browser.credential"), "allow", "", nil, "", false, false, true},
		{"an MCP call", kind("mcp.call"), "allow", "", nil, "", false, false, true},
		{"a soul", kind("teammate.soul"), "allow", "", nil, "", false, false, true},
		{"a proposed next step", kind("chat.next"), "allow", "", nil, "", false, true, true},
		{"a suggested rule", kind("suggest.createRule"), "allow", "", nil, "", false, false, true},
		{"a suggested tool policy", kind("suggest.setMCPToolPolicy"), "allow", "", nil, "", false, false, true},
		{"a suggested tool note", kind("suggest.setMCPToolNote"), "allow", "", nil, "", false, false, true},
		{"a suggestion of a local operation", kind("suggest.setGitSigning"), "allow", "", nil, "", false, false, false},
		{"decline a suggestion", kind("suggest.deleteRule"), "deny", "", nil, "", false, true, true},
		{"a signature with the host's key", kind("git.sign"), "allow", "", nil, "", false, false, false},
		{"a kind nobody knows yet", kind("future.thing"), "allow", "", nil, "", false, false, false},
		{"a proposed soul", proposal("soul.md"), "allow", "", nil, "", false, false, true},
		{"a proposed schedule and rules", proposal("tasks/report/schedule", "network/rules.yaml"), "allow", "", nil, "", false, false, true},
		{"a proposal of check-ins", proposal("tasks/check-ins/schedule"), "allow", "", nil, "", false, false, true},
		{"decline a proposal", proposal("soul.md"), "deny", "", nil, "", false, true, true},
		{"deny a push", kind("git.push"), "deny", "", nil, "", false, true, true},
		{"dismiss a credential", kind("browser.credential"), "dismiss", "", nil, "", false, true, true},
	}
	until := time.Now().Add(time.Minute)
	passkey := []remote.Passkey{{ID: "k"}}
	contexts := []struct {
		name  string
		ctx   context.Context
		check bool
		typ   string // the problem type a step-up refusal has
	}{
		{"no passkey", remote.WithDevice(context.Background(), remote.Device{}), false, remote.ProblemNoPasskey},
		{"no recent check", remote.WithDevice(context.Background(), remote.Device{Passkeys: passkey}), false, remote.ProblemStepUp},
		{"a recent check", remote.WithDevice(context.Background(), remote.Device{Passkeys: passkey, StepUpUntil: &until}), true, ""},
	}
	for _, c := range cases {
		for _, cx := range contexts {
			want := c.steer || (cx.check && c.stepUp)
			err := deviceMayDecide(cx.ctx, c.a, c.action, approvals.Lifetime{}, c.host, c.ports, c.scope, c.remember)
			if (err == nil) != want {
				t.Errorf("%s, %s: err = %v, want ok %v", c.name, cx.name, err, want)
				continue
			}
			var em *huma.ErrorModel
			if err != nil && c.stepUp && (!errors.As(err, &em) || em.Type != cx.typ || em.Status != 403) {
				t.Errorf("%s, %s: err = %#v, want a 403 of type %q", c.name, cx.name, err, cx.typ)
			}
		}
	}
}

// TestDeviceDecidesWithALifetime: a lifetime changes nothing about what a device may do. Once
// and session make no rule, as the older actions that say so, and a rule for a time is a rule.
func TestDeviceDecidesWithALifetime(t *testing.T) {
	a := ApprovalView{Network: &policy.NetworkRequest{Host: "api.example.com", Port: 443}, Teammate: &ApprovalTeammate{ApprovalScope: "teammate"}}
	a.Kind = "network.request"
	device := remote.WithDevice(context.Background(), remote.Device{})
	for _, c := range []struct {
		name     string
		lifetime approvals.Lifetime
		host     string
		ok       bool
	}{
		{"once, any pattern", approvals.Lifetime{Kind: approvals.Once}, "*.example.com", true},
		{"the session, any pattern", approvals.Lifetime{Kind: approvals.Session}, "*.example.com", true},
		{"an hour, the asked host", approvals.Lifetime{For: time.Hour}, "", true},
		{"an hour, a wildcard", approvals.Lifetime{For: time.Hour}, "*.example.com", false},
		{"always, a wildcard", approvals.Lifetime{Kind: approvals.Always}, "*.example.com", false},
	} {
		err := deviceMayDecide(device, a, "allow", c.lifetime, c.host, nil, "teammate", false)
		if (err == nil) != c.ok {
			t.Errorf("%s: err = %v, want ok %v", c.name, err, c.ok)
		}
	}
}

// TestDeviceKeepsAnAnswerOnlyAfterACheck: a device may allow a browser click, but an answer
// that stays, for good or for a time, takes a passkey check as any remembered one does.
func TestDeviceKeepsAnAnswerOnlyAfterACheck(t *testing.T) {
	a := ApprovalView{}
	a.Kind = "browser.action"
	device := remote.WithDevice(context.Background(), remote.Device{})
	for _, c := range []struct {
		name     string
		lifetime approvals.Lifetime
		ok       bool
	}{
		{"once", approvals.Lifetime{}, true},
		{"an hour", approvals.Lifetime{For: time.Hour}, false},
		{"always", approvals.Lifetime{Kind: approvals.Always}, false},
	} {
		d := integrations.Decision{Action: integrations.Allow, Lifetime: c.lifetime}
		err := deviceMayDecide(device, a, d.Action, d.Lifetime, "", nil, "", keeps(false, true, d))
		if (err == nil) != c.ok {
			t.Errorf("%s: err = %v, want ok %v", c.name, err, c.ok)
		}
	}
	// The network's rule for the asked host and an hour is the device's to make, as before.
	if keeps(false, false, integrations.Decision{Action: integrations.Allow, Lifetime: approvals.Lifetime{For: time.Hour}}) {
		t.Error("a network rule for a time counts as remembered")
	}
}

// TestRemoteErrorKeepsTheProblemType: removing a passkey can answer with a step-up problem
// from internal/remote. It reaches the web UI with its type, which runs a check and retries.
func TestRemoteErrorKeepsTheProblemType(t *testing.T) {
	device := remote.WithDevice(context.Background(), remote.Device{Passkeys: []remote.Passkey{{ID: "k"}}})
	err := remoteError(fmt.Errorf("remove: %w", remote.StepUpProblem(device)))
	var em *huma.ErrorModel
	if !errors.As(err, &em) || em.Type != remote.ProblemStepUp || em.Status != http.StatusForbidden {
		t.Fatalf("remoteError: %#v, want a 403 of type %q", err, remote.ProblemStepUp)
	}
}

// TestSocketOrigin: an upgrade's Origin must name this very origin, scheme included, which
// coder/websocket's own check doesn't look at.
func TestSocketOrigin(t *testing.T) {
	for origin, want := range map[string]bool{
		"":                       true, // not a browser page
		"http://127.0.0.1:7878":  true,
		"https://127.0.0.1:7878": false,
		"http://127.0.0.1:7879":  false,
		"http://evil.example":    false,
	} {
		r := httptest.NewRequest("GET", "http://127.0.0.1:7878/api/environments/e/sandboxes/s/terminals/main/attach", nil)
		r.Header.Set("Upgrade", "websocket")
		r.Header.Set("Connection", "Upgrade")
		if origin != "" {
			r.Header.Set("Origin", origin)
		}
		w := httptest.NewRecorder()
		if got := socketOrigin(w, r); got != want {
			t.Errorf("Origin %q: %v, want %v", origin, got, want)
		}
	}
}
