package api

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/lukaskoebe/sandbox-studio/internal/remote"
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
		"allowRemotePairing": remote.Local, "getRemotePairing": remote.Local, "createRemoteCA": remote.Local,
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
	} {
		if got := tier(httptest.NewRequest(c.method, c.path, nil)); got != c.want {
			t.Errorf("%s %s: %s, want %s", c.method, c.path, got, c.want)
		}
	}
}

func TestDeviceMayDecide(t *testing.T) {
	network := func(scope string) ApprovalView {
		a := ApprovalView{}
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
	cases := []struct {
		name     string
		a        ApprovalView
		action   string
		host     string
		scope    string
		remember bool
		ok       bool
	}{
		{"allow once", network("teammate"), "allow_once", "", "", false, true},
		{"deny with a wildcard", network(""), "deny", "*.example.com", "environment", false, true},
		{"allow the exact host in the usual scope", network("teammate"), "allow", "api.example.com", "teammate", false, true},
		{"allow narrower than usual", network("environment"), "allow", "api.example.com", "sandbox", false, true},
		{"allow without a teammate, environment", network(""), "allow", "api.example.com", "environment", false, true},
		{"allow a wildcard", network("teammate"), "allow", "*.example.com", "teammate", false, false},
		{"allow wider than usual", network("sandbox"), "allow", "api.example.com", "environment", false, false},
		{"remember", network("teammate"), "allow_once", "", "", true, false},
		{"allow the browser session", network("teammate"), "allow_session", "*.example.com", "", false, true},
		{"a browser click", kind("browser.action"), "allow", "", "", false, true},
		{"a browser click, remembered", kind("browser.action"), "allow", "", "", true, false},
		{"a push", kind("git.push"), "allow", "", "", false, false},
		{"a pull request", kind("git.pr"), "allow", "", "", false, false},
		{"a credential", kind("browser.credential"), "allow", "", "", false, false},
		{"an MCP call", kind("mcp.call"), "allow", "", "", false, false},
		{"a soul", kind("teammate.soul"), "allow", "", "", false, false},
		{"a kind nobody knows yet", kind("future.thing"), "allow", "", "", false, false},
		{"deny a push", kind("git.push"), "deny", "", "", false, true},
		{"dismiss a credential", kind("browser.credential"), "dismiss", "", "", false, true},
	}
	for _, c := range cases {
		err := deviceMayDecide(c.a, c.action, c.host, c.scope, c.remember)
		if (err == nil) != c.ok {
			t.Errorf("%s: err = %v, want ok %v", c.name, err, c.ok)
		}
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
