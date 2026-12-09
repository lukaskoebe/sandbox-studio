package api

import (
	"context"
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/lukaskoebe/sandbox-studio/internal/approvals"
	"github.com/lukaskoebe/sandbox-studio/internal/gitreview"
	"github.com/lukaskoebe/sandbox-studio/internal/integrations"
	"github.com/lukaskoebe/sandbox-studio/internal/mcp"
	"github.com/lukaskoebe/sandbox-studio/internal/policy"
	"github.com/lukaskoebe/sandbox-studio/internal/souls"
	"github.com/lukaskoebe/sandbox-studio/internal/store"
)

// TestDecideWithALifetime: a network request is answered in the words every kind shares. A
// time makes a rule that Studio expires itself, once makes none, and the rule's shape comes
// under options.
func TestDecideWithALifetime(t *testing.T) {
	ctx := context.Background()
	h, s := newTestServer(t)
	env := newEnvironment(t, s, "work")
	if err := s.Store.SetSecurityLevel(ctx, env.ID, store.LevelLocked); err != nil {
		t.Fatal(err)
	}
	sb := newSandbox(t, s, env, "dev")
	base := testOrigin + "/api/environments/" + env.ID + "/approvals/"

	type held struct {
		rule store.Rule
		err  error
	}
	ask := func(host string, port int) <-chan held {
		ch := make(chan held, 1)
		go func() {
			r, err := s.Policy.Decide(ctx, policy.Request{EnvironmentID: env.ID, SandboxID: sb.ID, SandboxName: sb.Name, Host: host, Port: port})
			ch <- held{r, err}
		}()
		return ch
	}

	hour := ask("api.example.com", 443)
	pending := awaitApproval(t, h, "api.example.com", 443)
	if want := []string{"once", "time", "always"}; !slices.Equal(pending.Lifetimes, want) {
		t.Fatalf("a connection's lifetimes: %v, want %v", pending.Lifetimes, want)
	}
	// What can't be a decision is refused, and leaves the request waiting.
	for body, says := range map[string]string{
		`{"action":"allow","lifetime":"forever"}`:                                    "unknown lifetime",
		`{"action":"allow","lifetime":"10s"}`:                                        "a minute at least",
		`{"action":"allow","lifetime":"session"}`:                                    "only a browser's request",
		`{"action":"deny","lifetime":"session"}`:                                     "only allow holds",
		`{"action":"allow_once","lifetime":"1h"}`:                                    "says how long it holds itself",
		`{"action":"allow","lifetime":"1h","expiresAt":"2999-01-01T00:00:00Z"}`:      "not both",
		`{"action":"allow","host":"*.example.com","options":{"host":"example.com"}}`: "host is given twice",
		`{"action":"allow","options":{"hosts":"*.example.com"}}`:                     "not options of a network",
		`{"action":"allow","options":{"ports":[0]}}`:                                 "not options of a network",
		`{"action":"allow","options":{"soul":"x"}}`:                                  "not options of a network",
	} {
		rec := do(h, "POST", base+pending.ID+"/decide", body)
		if rec.Code != http.StatusUnprocessableEntity || !strings.Contains(rec.Body.String(), says) {
			t.Errorf("%s: %d %s, want a 422 that says %q", body, rec.Code, rec.Body, says)
		}
	}
	before := time.Now()
	rec := do(h, "POST", base+pending.ID+"/decide", `{"action":"allow","lifetime":"1h","scope":"sandbox","options":{"host":"*.example.com","ports":[]}}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("allow for an hour: %d %s", rec.Code, rec.Body)
	}
	got := <-hour
	if got.err != nil || got.rule.Host != "*.example.com" || len(got.rule.Ports) != 0 || got.rule.SandboxID != sb.ID {
		t.Fatalf("the hour's rule: %+v %v", got.rule, got.err)
	}
	if e := got.rule.ExpiresAt; e == nil || e.Before(before.Add(59*time.Minute)) || e.After(time.Now().Add(61*time.Minute)) {
		t.Fatalf("the hour's rule expires at %v", e)
	}

	once := ask("cdn.example.net", 443)
	pending = awaitApproval(t, h, "cdn.example.net", 443)
	rec = do(h, "POST", base+pending.ID+"/decide", `{"action":"allow","lifetime":"once"}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("allow once: %d %s", rec.Code, rec.Body)
	}
	if v := decode[ApprovalView](t, rec); v.Status != store.StatusApproved || v.RuleID != "" {
		t.Fatalf("allowed once: %+v", v.Approval)
	}
	if got := <-once; got.err != nil {
		t.Fatalf("the connection allowed once: %v", got.err)
	}

	always := ask("registry.example.org", 443)
	pending = awaitApproval(t, h, "registry.example.org", 443)
	rec = do(h, "POST", base+pending.ID+"/decide", `{"action":"deny","lifetime":"always"}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("deny always: %d %s", rec.Code, rec.Body)
	}
	if got := <-always; got.rule.Action != store.ActionDeny || got.rule.ExpiresAt != nil {
		t.Fatalf("the rule of deny always: %+v %v", got.rule, got.err)
	}
}

// TestCheckOptions: a decision's options are checked against the kind's own type, with the
// tags the API's types have, so every kind bounds what it is handed without code of its own.
func TestCheckOptions(t *testing.T) {
	for _, c := range []struct {
		name  string
		proto any
		opts  string
		ok    bool
	}{
		{"a push with its pull request", gitreview.PushOptions{}, `{"pullRequest":{"open":true,"title":"Better"},"force":true,"updateCheckedOut":false}`, true},
		{"a title too long", gitreview.PushOptions{}, `{"pullRequest":{"open":true,"title":"` + strings.Repeat("x", 201) + `"}}`, false},
		{"a pull request without open", gitreview.PROptions{}, `{"pullRequest":{"title":"x"}}`, false},
		{"a push with a review", gitreview.PushOptions{}, `{"review":{"verdict":"approve","summary":"","comments":[]}}`, false},
		{"an edited review", gitreview.ReviewOptions{}, `{"review":{"verdict":"approve","summary":"Fine.","comments":[{"path":"a.go","line":3,"body":"here"}]}}`, true},
		{"a verdict nobody knows", gitreview.ReviewOptions{}, `{"review":{"verdict":"merge","summary":"","comments":[]}}`, false},
		{"a comment on line 0", gitreview.ReviewOptions{}, `{"review":{"verdict":"comment","summary":"","comments":[{"path":"a.go","line":0,"body":"x"}]}}`, false},
		{"an empty comment", gitreview.CommentOptions{}, `{"comment":{"body":""}}`, false},
		{"a soul", souls.Options{}, `{"soul":"Kind, and brief."}`, true},
		{"a soul that is a number", souls.Options{}, `{"soul":5}`, false},
		{"an edited call", mcp.CallOptions{}, `{"argsPatch":[{"op":"replace","path":"/title","value":{"any":["json"]}},{"op":"remove","path":"/draft"}]}`, true},
		{"a patch operation nobody knows", mcp.CallOptions{}, `{"argsPatch":[{"op":"move","path":"/title"}]}`, false},
		{"a server", mcp.ConnectOptions{}, `{"mcpId":"m1"}`, true},
		{"a rule's shape", NetworkOptions{}, `{"host":"*.example.com","ports":[],"method":"GET","pathPrefix":"/repos/*","browserOnly":true}`, true},
		{"a port that is none", NetworkOptions{}, `{"ports":[70000]}`, false},
		{"a kind without options", nil, `{"force":true}`, false},
		{"no options", nil, `{}`, true},
	} {
		var opts map[string]any
		if err := json.Unmarshal([]byte(c.opts), &opts); err != nil {
			t.Fatal(err)
		}
		if err := checkOptions("thing", c.proto, opts); (err == nil) != c.ok {
			t.Errorf("%s: err = %v, want ok %v", c.name, err, c.ok)
		}
	}
}

// TestDecideBodyOlderSpelling: the older fields and actions make the same decision as the new
// ones, and remember says nothing to a kind that keeps no answer, as before.
func TestDecideBodyOlderSpelling(t *testing.T) {
	keeps := &integrations.ApprovalKind{Kind: "browser.action", Lifetimes: []string{approvals.Once, approvals.Always}}
	keepsNothing := &integrations.ApprovalKind{Kind: "git.push"}
	always, once := approvals.Lifetime{Kind: approvals.Always}, approvals.Lifetime{Kind: approvals.Once}
	yes := true
	for _, c := range []struct {
		name     string
		kind     *integrations.ApprovalKind
		body     DecideBody
		action   string
		lifetime approvals.Lifetime
		options  string
	}{
		{"remember", keeps, DecideBody{Action: "allow", Remember: true}, "allow", always, ""},
		{"remember, and nothing to keep", keepsNothing, DecideBody{Action: "allow", Remember: true, Force: true}, "allow", approvals.Lifetime{}, `{"force":true}`},
		{"allow_once", keeps, DecideBody{Action: "allow_once"}, "allow", once, ""},
		{"deny_once", keeps, DecideBody{Action: "deny_once", Lifetime: "once"}, "deny", once, ""},
		{"a network request keeps its action", nil, DecideBody{Action: "allow_once", Host: "example.com", Ports: []int{}}, "allow_once", approvals.Lifetime{}, `{"host":"example.com","ports":[]}`},
		{"options both ways", keepsNothing, DecideBody{Action: "allow", UpdateCheckedOut: &yes, Options: map[string]any{"force": true}}, "allow", approvals.Lifetime{}, `{"force":true,"updateCheckedOut":true}`},
	} {
		d, err := c.body.decision(c.kind)
		if err != nil || d.Action != c.action || d.Lifetime != c.lifetime || string(d.Options) != c.options {
			t.Errorf("%s: %s for %q with %s, %v", c.name, d.Action, d.Lifetime, d.Options, err)
		}
	}
	for name, body := range map[string]DecideBody{
		"remember, but once":      {Action: "allow", Remember: true, Lifetime: "once"},
		"allow_once, but always":  {Action: "allow_once", Lifetime: "always"},
		"an option given twice":   {Action: "allow", MCPID: "m1", Options: map[string]any{"mcpId": "m2"}},
		"a lifetime nobody knows": {Action: "allow", Lifetime: "a while"},
	} {
		if _, err := body.decision(keeps); err == nil {
			t.Errorf("%s: no error", name)
		}
	}
}
