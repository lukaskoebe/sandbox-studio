package mcp

import (
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/lukaskoebe/sandbox-studio/internal/approvals"
	"github.com/lukaskoebe/sandbox-studio/internal/store"
)

func cond(arg, op string, values ...string) store.MCPCondition {
	c := store.MCPCondition{Arg: arg, Op: op}
	for _, v := range values {
		c.Values = append(c.Values, json.RawMessage(v))
	}
	return c
}

func optional(c store.MCPCondition) store.MCPCondition { c.Optional = true; return c }

func TestRuleCovers(t *testing.T) {
	to := cond("to", "is", `"a@example.com"`, `"b@example.com"`)
	for _, c := range []struct {
		name   string
		effect string
		conds  []store.MCPCondition
		args   string
		want   bool
	}{
		// An allow is strict.
		{"the value", "allow", []store.MCPCondition{to}, `{"to":"a@example.com"}`, true},
		{"every item", "allow", []store.MCPCondition{to}, `{"to":["a@example.com","b@example.com"]}`, true},
		{"one other item", "allow", []store.MCPCondition{to}, `{"to":["a@example.com","x@example.org"]}`, false},
		{"an item in an item", "allow", []store.MCPCondition{to}, `{"to":[["a@example.com"]]}`, false},
		{"another case", "allow", []store.MCPCondition{to}, `{"to":"A@example.com"}`, false},
		{"left out", "allow", []store.MCPCondition{to}, `{}`, false},
		{"an empty list", "allow", []store.MCPCondition{to}, `{"to":[]}`, false},
		{"optional, left out", "allow", []store.MCPCondition{optional(to)}, `{}`, true},
		{"optional, an empty list", "allow", []store.MCPCondition{optional(to)}, `{"to":[]}`, true},
		{"optional, another", "allow", []store.MCPCondition{optional(to)}, `{"to":"x@example.org"}`, false},
		{"an argument it doesn't name", "allow", []store.MCPCondition{to}, `{"to":"a@example.com","bcc":"x@example.org"}`, false},
		{"one it doesn't name, null", "allow", []store.MCPCondition{to}, `{"to":"a@example.com","bcc":null}`, false},
		{"anything", "allow", []store.MCPCondition{to, cond("body", "any")}, `{"to":"a@example.com","body":"x"}`, true},
		{"empty", "allow", []store.MCPCondition{to, cond("files", "empty")}, `{"to":"a@example.com","files":[]}`, true},
		{"empty, not given", "allow", []store.MCPCondition{to, cond("files", "empty")}, `{"to":"a@example.com"}`, true},
		{"empty, given", "allow", []store.MCPCondition{to, cond("files", "empty")}, `{"to":"a@example.com","files":["a"]}`, false},
		{"a name twice", "allow", []store.MCPCondition{to}, `{"to":"a@example.com","to":"x@example.org"}`, false},
		{"no conditions", "allow", nil, `{}`, false},
		{"a number is no text", "allow", []store.MCPCondition{cond("n", "is", `"5"`)}, `{"n":5}`, false},
		{"5 and 5.0", "allow", []store.MCPCondition{cond("n", "is", `5`)}, `{"n":5.0}`, true},
		{"long numbers apart", "allow", []store.MCPCondition{cond("n", "is", `9007199254740993`)}, `{"n":9007199254740992}`, false},
		{"long numbers apart, one as a float", "allow", []store.MCPCondition{cond("n", "is", `9007199254740993`)}, `{"n":9007199254740992.0}`, false},
		{"true", "allow", []store.MCPCondition{cond("b", "is", `true`)}, `{"b":true}`, true},
		{"a whole list", "allow", []store.MCPCondition{cond("l", "is", `["a","b"]`)}, `{"l":["a","b"]}`, true},
		{"an object, its keys in another order", "allow", []store.MCPCondition{cond("o", "is", `{"a":1,"b":2}`)}, `{"o":{"b":2,"a":1}}`, true},
		{"at most", "allow", []store.MCPCondition{cond("n", "atMost", `100`)}, `{"n":100}`, true},
		{"more", "allow", []store.MCPCondition{cond("n", "atMost", `100`)}, `{"n":100.5}`, false},
		{"at most, a text", "allow", []store.MCPCondition{cond("n", "atMost", `100`)}, `{"n":"5"}`, false},
		{"at most, no number", "allow", []store.MCPCondition{cond("n", "atMost", `100`)}, `{"n":1e999999999}`, false},

		// An ask or a deny is broad.
		{"deny any item", "deny", []store.MCPCondition{to}, `{"to":["x@example.org","a@example.com"],"bcc":"y"}`, true},
		{"deny another case", "deny", []store.MCPCondition{to}, `{"to":" A@Example.com "}`, true},
		{"deny in an object", "deny", []store.MCPCondition{to}, `{"to":[{"address":"a@example.com"}]}`, true},
		{"deny others", "deny", []store.MCPCondition{to}, `{"to":"x@example.org"}`, false},
		{"deny, left out", "deny", []store.MCPCondition{to}, `{}`, false},
		{"ask when set", "ask", []store.MCPCondition{cond("files", "set")}, `{"files":["a"]}`, true},
		{"ask when set, empty", "ask", []store.MCPCondition{cond("files", "set")}, `{"files":[]}`, false},
		{"ask over", "ask", []store.MCPCondition{cond("n", "moreThan", `100`)}, `{"n":101}`, true},
		{"ask over, under", "ask", []store.MCPCondition{cond("n", "moreThan", `100`)}, `{"n":100}`, false},
		{"ask over, a text", "ask", []store.MCPCondition{cond("n", "moreThan", `100`)}, `{"n":"500"}`, true},
		{"ask over, no number", "ask", []store.MCPCondition{cond("n", "moreThan", `100`)}, `{"n":"lots"}`, true},
	} {
		args, err := decodeArgs(json.RawMessage(c.args))
		if err != nil {
			t.Fatal(err)
		}
		if got := covers(c.effect, c.conds, args); got != c.want {
			t.Errorf("%s: %s covers %s: %v", c.name, c.effect, c.args, got)
		}
	}
}

func TestRulePatterns(t *testing.T) {
	for _, c := range []struct {
		pattern, text string
		strict, want  bool
	}{
		{"*@example.com", "a.b+c@example.com", true, true},
		{"*@example.com", "x@example.org,a@example.com", true, false},
		{"*@example.com", "x@example.org a@example.com", true, false},
		{"*@example.com", "a@example.com\n", true, false},
		{"*@example.com", "a@example.com.evil.org", true, false},
		{"https://*.example.com/**", "https://a.example.com/b/c?d=e", true, true},
		{"https://*.example.com/**", "https://evil.org/.example.com/", true, false},
		{"https://*.example.com/**", "https://evil.org#.example.com/", true, false},
		{"docs/**", "docs/a/b.md", true, true},
		{"docs/**", "docs/../secret", true, false},
		{"docs/*", "docs/a/b.md", true, false},
		{"a.c", "abc", true, false},
		{"*@Example.com", "a@EXAMPLE.com", true, false},
		{"*@Example.com", "b@x.org, a@EXAMPLE.com", false, true},
		{"*secret*", "a\nSecret\nb", false, true},
	} {
		if got := matchesText(c.text, c.pattern, c.strict); got != c.want {
			t.Errorf("%q matches %q (strict %v): %v", c.pattern, c.text, c.strict, got)
		}
	}
}

func TestCheckRule(t *testing.T) {
	tool := store.MCPTool{Name: "send", Def: json.RawMessage(`{"inputSchema":{"type":"object","properties":{"to":{},"body":{}}}}`)}
	for _, c := range []struct {
		effect, says string
		conds        []store.MCPCondition
	}{
		{"allow", "needs a condition", nil},
		{"allow", "needs a condition", []store.MCPCondition{cond("to", "any")}},
		{"deny", "anything is no condition", []store.MCPCondition{cond("to", "any")}},
		{"deny", `no argument "too"`, []store.MCPCondition{cond("too", "set")}},
		{"allow", "twice", []store.MCPCondition{cond("to", "set"), cond("to", "set")}},
		{"allow", "give a value", []store.MCPCondition{cond("to", "is")}},
		{"allow", "a pattern is a text", []store.MCPCondition{cond("to", "matches", `5`)}},
		{"allow", "give a number", []store.MCPCondition{cond("to", "atMost", `"5"`)}},
		{"allow", "out of range", []store.MCPCondition{cond("to", "atMost", `1e999`)}},
		{"allow", "null is no value", []store.MCPCondition{cond("to", "is", `null`)}},
		{"maybe", "allow, ask or deny", []store.MCPCondition{cond("to", "set")}},
	} {
		if _, err := checkRule(tool, c.effect, c.conds); !errors.Is(err, ErrInvalid) || !strings.Contains(err.Error(), c.says) {
			t.Errorf("%s %+v: %v, want %q", c.effect, c.conds, err, c.says)
		}
	}
}

// The user's rules decide before the tool's policy: a deny, then an ask, then an allow. An
// allow rests once the tool's definition changed, and a deny holds on.
func TestRulesAtTheGate(t *testing.T) {
	up := newFakeUpstream(t, "new")
	f := newFixture(t, up)
	m := f.create(up)
	cs := f.connect("fake", "")
	f.svc.Hold = 50 * time.Millisecond
	add := func(effect string, conds ...store.MCPCondition) ToolRule {
		t.Helper()
		r, err := f.svc.AddRule(f.ctx, m, "create_issue", effect, conds)
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	create := func(args map[string]any) string {
		t.Helper()
		return text(call(t, cs, "create_issue", args))
	}
	reached := func(what string) bool {
		return slices.ContainsFunc(up.callLog(), func(c string) bool { return strings.Contains(c, what) })
	}

	allow := add("allow", cond("text", "matches", `"note *"`))
	if got := create(map[string]any{"text": "note one"}); got != "created: note one" {
		t.Fatalf("a call the rule allows: %q", got)
	}
	if got := create(map[string]any{"text": "other"}); !queued.MatchString(got) {
		t.Fatalf("a call no rule covers: %q", got)
	}
	if got := create(map[string]any{"text": "note two", "extra": "x"}); !queued.MatchString(got) {
		t.Fatalf("a call with an argument the rule doesn't name: %q", got)
	}
	deny := add("deny", cond("text", "matches", `"*secret*"`))
	if got := create(map[string]any{"text": "note Secret"}); !strings.Contains(got, "rule of the user's") || reached("Secret") {
		t.Fatalf("a call the rule denies: %q", got)
	}
	// An ask holds also while the tool is at allow.
	add("ask", cond("text", "is", `"ask me"`))
	if err := f.st.SetMCPToolPolicy(f.ctx, m.ID, "create_issue", store.MCPAllow); err != nil {
		t.Fatal(err)
	}
	if got := create(map[string]any{"text": "ask me"}); !queued.MatchString(got) {
		t.Fatalf("a call the rule asks about: %q", got)
	}
	if got := create(map[string]any{"text": "free"}); got != "created: free" {
		t.Fatalf("a call of the allowed tool: %q", got)
	}
	// An off tool is off whatever its rules.
	if err := f.st.SetMCPToolPolicy(f.ctx, m.ID, "create_issue", store.MCPOff); err != nil {
		t.Fatal(err)
	}
	if got := create(map[string]any{"text": "note three"}); !strings.Contains(got, "turned create_issue off") {
		t.Fatalf("a call of an off tool: %q", got)
	}
	if err := f.st.SetMCPToolPolicy(f.ctx, m.ID, "create_issue", store.MCPReview); err != nil {
		t.Fatal(err)
	}

	calls, err := f.st.MCPCalls(f.ctx, m.ID, 50)
	if err != nil {
		t.Fatal(err)
	}
	for _, status := range []string{"ok", "denied"} {
		if !slices.ContainsFunc(calls, func(c store.MCPCall) bool { return c.DecidedBy == "rule" && c.Status == status }) {
			t.Errorf("no call logged as %s by a rule: %+v", status, calls)
		}
	}
	if r, err := f.st.MCPRule(f.ctx, m.ID, allow.ID); err != nil || r.Hits != 1 || r.LastHitAt == nil {
		t.Errorf("the allow's calls: %+v %v", r, err)
	}

	grants := approvals.Sources(f.svc.GrantSources())
	list, err := grants.List(f.ctx, f.sb.EnvironmentID)
	if err != nil || len(list) != 2 || list[0].Source != "mcp-rule" {
		t.Fatalf("grants: %+v %v", list, err)
	}

	// The tool changes: the allow rests, the deny holds.
	tool, err := f.st.MCPTool(f.ctx, m.ID, "create_issue")
	if err != nil {
		t.Fatal(err)
	}
	tool.Hash = "another"
	for _, c := range []struct {
		args, policy string
		denied       bool
	}{{`{"text":"note one"}`, store.MCPReview, false}, {`{"text":"secret"}`, store.MCPReview, true}} {
		if d, err := f.svc.decide(f.ctx, tool, json.RawMessage(c.args)); err != nil || d.policy != c.policy || d.denied != c.denied {
			t.Errorf("%s of the changed tool: %+v %v", c.args, d, err)
		}
	}

	if err := grants.Revoke(f.ctx, f.sb.EnvironmentID, "mcp-rule:"+deny.ID); err != nil {
		t.Fatal(err)
	}
	if err := grants.Revoke(f.ctx, f.sb.EnvironmentID, "mcp-rule:"+deny.ID); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("revoking it again: %v", err)
	}
	if got := create(map[string]any{"text": "note Secret"}); got != "created: note Secret" {
		t.Fatalf("after the deny went: %q", got)
	}
}

// Always allow calls like this, on a card, runs the call and makes the rule.
func TestRuleFromCard(t *testing.T) {
	up := newFakeUpstream(t, "new")
	f := newFixture(t, up)
	m := f.create(up)
	cs := f.connect("fake", "")
	f.svc.Hold = 5 * time.Second
	done := make(chan *sdk.CallToolResult)
	go func() {
		res, _ := cs.CallTool(t.Context(), &sdk.CallToolParams{Name: "create_issue", Arguments: map[string]any{"text": "daily"}})
		done <- res
	}()
	a := f.pending(KindCall)
	answer := func(conds ...store.MCPCondition) Decision {
		raw, _ := json.Marshal(CallOptions{Rule: conds})
		return Decision{Action: Allow, Options: raw}
	}
	// A rule that doesn't cover the card's own call is refused, and the card stays.
	if err := f.svc.decideCall(f.ctx, a, answer(cond("text", "is", `"weekly"`))); !errors.Is(err, ErrInvalid) {
		t.Fatalf("a rule for other calls: %v", err)
	}
	d := answer(cond("text", "is", `"daily"`))
	d.Lifetime = approvals.Lifetime{For: time.Hour}
	if err := f.svc.decideCall(f.ctx, a, d); !errors.Is(err, ErrAction) {
		t.Fatalf("a rule and an hour: %v", err)
	}
	if rules, _ := f.svc.Rules(f.ctx, m); len(rules) != 0 {
		t.Fatalf("a refused answer left a rule: %+v", rules)
	}
	f.decide(KindCall, f.pending(KindCall), answer(cond("text", "is", `"daily"`)))
	if res := <-done; res == nil || res.IsError {
		t.Fatalf("the allowed call: %+v", res)
	}
	rules, err := f.svc.Rules(f.ctx, m)
	if err != nil || len(rules) != 1 || rules[0].Origin != store.MCPPolicyApproval || rules[0].Stale || rules[0].Words != "text is daily" {
		t.Fatalf("the rule: %+v %v", rules, err)
	}
	if got := text(call(t, cs, "create_issue", map[string]any{"text": "daily"})); got != "created: daily" {
		t.Fatalf("the same call again: %q", got)
	}
	if tool, _ := f.st.MCPTool(f.ctx, m.ID, "create_issue"); tool.Policy != store.MCPReview {
		t.Fatalf("the tool is at %s", tool.Policy)
	}
	// A second answer of a decided card leaves no rule of its own.
	if err := f.svc.decideCall(f.ctx, a, answer(cond("text", "is", `"daily"`))); err == nil {
		t.Fatal("a decided card was decided again")
	}
	if rules, _ := f.svc.Rules(f.ctx, m); len(rules) != 1 {
		t.Fatalf("rules after it: %+v", rules)
	}
}

// A rule that denies a call refuses a watch of it, and ends one that runs.
func TestRuleAndWatch(t *testing.T) {
	w := newWatchFixture(t)
	w.mustStart("chat-1", `{"server":"fake","tool":"echo","arguments":{"text":"a"}}`)
	r, err := w.svc.AddRule(w.ctx, w.m, "echo", "deny", []store.MCPCondition{cond("text", "is", `"a"`)})
	if err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(5 * time.Second)
	for {
		list, err := w.st.MCPWatches(w.ctx, w.sb.EnvironmentID, store.WatchFilter{}, 10)
		if err != nil || len(list) != 1 {
			t.Fatalf("watches: %+v %v", list, err)
		}
		if list[0].State == store.WatchStopped && list[0].Cause == store.CauseToolOff {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("the watch still runs: %+v", list[0])
		}
		time.Sleep(20 * time.Millisecond)
	}
	if _, err := w.start(w.sb, "chat-1", `{"server":"fake","tool":"echo","arguments":{"text":"a"}}`); err == nil || !strings.Contains(err.Error(), "rule of the user's") {
		t.Fatalf("a watch the rule denies: %v", err)
	}
	if err := w.svc.DeleteRule(w.ctx, w.m, r.ID); err != nil {
		t.Fatal(err)
	}
	w.mustStart("chat-1", `{"server":"fake","tool":"echo","arguments":{"text":"a"}}`)
}
