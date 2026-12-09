package mcp

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/lukaskoebe/sandbox-studio/internal/approvals"
	"github.com/lukaskoebe/sandbox-studio/internal/store"
)

const issueSchema = `{"type":"object","properties":{
	"id":{"type":"integer"},
	"title":{"type":"string","title":"Title"},
	"priority":{"type":"string","enum":["low","high"]},
	"labels":{"type":"array","items":{"type":"string"}},
	"assignee":{"type":"object","properties":{"name":{"type":"string"}}},
	"api_token":{"type":"string"},
	"pin":{"type":"string","format":"password"},
	"notify":{"type":"boolean"}
},"required":["title"],"additionalProperties":false}`

func ops(t *testing.T, s string) []PatchOp {
	t.Helper()
	var out []PatchOp
	if err := json.Unmarshal([]byte(s), &out); err != nil {
		t.Fatal(err)
	}
	return out
}

func TestApplyPatch(t *testing.T) {
	var schema map[string]any
	if err := json.Unmarshal([]byte(issueSchema), &schema); err != nil {
		t.Fatal(err)
	}
	args := json.RawMessage(`{"assignee":{"name":"Sam"},"id":12345678901234567890,"labels":["bug","ui"],"title":"Fix login"}`)
	for _, c := range []struct {
		name, patch, want, changes string
	}{
		{"replace", `[{"op":"replace","path":"/title","value":"Fix sign-in"}]`,
			`{"assignee":{"name":"Sam"},"id":12345678901234567890,"labels":["bug","ui"],"title":"Fix sign-in"}`,
			`/title: "Fix login" → "Fix sign-in"`},
		{"add declared", `[{"op":"add","path":"/priority","value":"high"}]`,
			`{"assignee":{"name":"Sam"},"id":12345678901234567890,"labels":["bug","ui"],"priority":"high","title":"Fix login"}`,
			`/priority: added "high"`},
		{"remove", `[{"op":"remove","path":"/assignee"}]`,
			`{"id":12345678901234567890,"labels":["bug","ui"],"title":"Fix login"}`,
			`/assignee: removed (was {"name":"Sam"})`},
		{"nested", `[{"op":"replace","path":"/assignee/name","value":"Atlas"}]`,
			`{"assignee":{"name":"Atlas"},"id":12345678901234567890,"labels":["bug","ui"],"title":"Fix login"}`,
			`/assignee/name: "Sam" → "Atlas"`},
		{"list", `[{"op":"remove","path":"/labels/0"},{"op":"add","path":"/labels/-","value":"auth"}]`,
			`{"assignee":{"name":"Sam"},"id":12345678901234567890,"labels":["ui","auth"],"title":"Fix login"}`,
			`/labels/0: removed (was "bug")|/labels/1: added "auth"`},
		{"same value", `[{"op":"replace","path":"/title","value":"Fix login"}]`, string(args), ``},
	} {
		t.Run(c.name, func(t *testing.T) {
			got, changes, err := applyPatch(args, ops(t, c.patch), schema)
			if err != nil {
				t.Fatal(err)
			}
			if string(got) != c.want {
				t.Fatalf("got %s, want %s", got, c.want)
			}
			var said []string
			for _, ch := range changes {
				said = append(said, ch.String())
			}
			if strings.Join(said, "|") != c.changes {
				t.Fatalf("changes %q, want %q", said, c.changes)
			}
		})
	}

	for _, c := range []struct{ name, patch, says string }{
		{"unknown path", `[{"op":"replace","path":"/nope","value":"x"}]`, "no /nope"},
		{"undeclared add", `[{"op":"add","path":"/nope","value":"x"}]`, "no argument the tool's schema has"},
		{"deep unknown", `[{"op":"replace","path":"/assignee/team/name","value":"x"}]`, "no /assignee/team"},
		{"whole", `[{"op":"replace","path":"","value":{}}]`, "not the whole"},
		{"not a pointer", `[{"op":"replace","path":"title","value":"x"}]`, "no JSON Pointer"},
		{"move", `[{"op":"move","path":"/title","from":"/id"}]`, "not \"move\""},
		{"index", `[{"op":"replace","path":"/labels/5","value":"x"}]`, "the list has 2 items"},
		{"secret name", `[{"op":"add","path":"/api_token","value":"x"}]`, "looks like a secret"},
		{"secret format", `[{"op":"add","path":"/pin","value":"1234"}]`, "secret field"},
		{"secret in value", `[{"op":"replace","path":"/assignee","value":{"name":"Sam","apiKey":"x"}}]`, "looks like a secret"},
		{"no value", `[{"op":"replace","path":"/title"}]`, "needs a value"},
	} {
		t.Run(c.name, func(t *testing.T) {
			_, _, err := applyPatch(args, ops(t, c.patch), schema)
			if err == nil || !errors.Is(err, ErrAction) || !strings.Contains(err.Error(), c.says) {
				t.Fatalf("got %v, want a refusal saying %q", err, c.says)
			}
		})
	}
}

// A value an edit sets may hold no field the schema marks a secret, at any depth: one the
// property declares, through a local $ref, an anyOf branch or a list's items. A $ref Studio
// can't follow leaves the field names to tell, and an ordinary $ref edits as before.
func TestApplyPatchNestedSecrets(t *testing.T) {
	var schema map[string]any
	if err := json.Unmarshal([]byte(`{"type":"object","properties":{
		"conn":{"type":"object","properties":{"host":{"type":"string"},"pass":{"type":"string","format":"password"}}},
		"proxy":{"$ref":"#/$defs/Proxy"},
		"backup":{"anyOf":[{"$ref":"#/$defs/Proxy"},{"type":"null"}]},
		"hosts":{"type":"array","items":{"$ref":"#/$defs/Host"}},
		"remote":{"$ref":"https://schemas.example/remote.json"},
		"loop":{"$ref":"#"}
	},"$defs":{
		"Proxy":{"type":"object","properties":{"url":{"type":"string"},"auth":{"$ref":"#/$defs/Hidden"}}},
		"Hidden":{"type":"string","writeOnly":true},
		"Host":{"type":"object","properties":{"name":{"type":"string"},"pin":{"type":"string","format":"password"}}}
	}}`), &schema); err != nil {
		t.Fatal(err)
	}
	args := json.RawMessage(`{"conn":{"host":"db.example"},"hosts":[{"name":"a"}],"proxy":{"url":"http://proxy.example"},"remote":{"url":"x"}}`)
	for _, c := range []struct{ name, patch, says string }{
		{"nested", `[{"op":"replace","path":"/conn","value":{"host":"db2.example","pass":"p"}}]`, "/conn/pass is a secret field"},
		{"ref", `[{"op":"replace","path":"/proxy","value":{"url":"u","auth":"a"}}]`, "/proxy/auth is a secret field"},
		{"ref leaf", `[{"op":"add","path":"/proxy/auth","value":"a"}]`, "/proxy/auth is a secret field"},
		{"anyOf", `[{"op":"add","path":"/backup","value":{"url":"u","auth":"a"}}]`, "/backup/auth is a secret field"},
		{"item", `[{"op":"add","path":"/hosts/-","value":{"name":"b","pin":"1"}}]`, "/hosts/1/pin is a secret field"},
		{"item replaced", `[{"op":"replace","path":"/hosts/0","value":{"name":"b","pin":"1"}}]`, "/hosts/0/pin is a secret field"},
		{"list", `[{"op":"replace","path":"/hosts","value":[{"name":"b"},{"pin":"1"}]}]`, "/hosts/1/pin is a secret field"},
		{"recursive", `[{"op":"add","path":"/loop","value":{"loop":{"conn":{"pass":"p"}}}}]`, "/loop/loop/conn/pass is a secret field"},
		{"unknown ref, secret name", `[{"op":"replace","path":"/remote","value":{"url":"y","token":"t"}}]`, "looks like a secret"},
	} {
		t.Run(c.name, func(t *testing.T) {
			_, _, err := applyPatch(args, ops(t, c.patch), schema)
			if err == nil || !errors.Is(err, ErrAction) || !strings.Contains(err.Error(), c.says) {
				t.Fatalf("got %v, want a refusal saying %q", err, c.says)
			}
		})
	}
	for _, c := range []struct{ name, patch string }{
		{"nested", `[{"op":"replace","path":"/conn","value":{"host":"db2.example"}}]`},
		{"ref", `[{"op":"replace","path":"/proxy","value":{"url":"http://other.example"}}]`},
		{"ref leaf", `[{"op":"replace","path":"/proxy/url","value":"http://other.example"}]`},
		{"anyOf", `[{"op":"add","path":"/backup","value":null}]`},
		{"item", `[{"op":"add","path":"/hosts/-","value":{"name":"b"}}]`},
		{"unknown ref", `[{"op":"replace","path":"/remote","value":{"url":"y","pass":"p"}}]`},
	} {
		t.Run(c.name, func(t *testing.T) {
			if _, _, err := applyPatch(args, ops(t, c.patch), schema); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestValidateArgs(t *testing.T) {
	def := json.RawMessage(`{"name":"create_issue","inputSchema":` + issueSchema + `}`)
	for _, ok := range []string{`{"title":"x"}`, `{"title":"x","priority":"low","id":12345678901234567890,"notify":true}`} {
		if err := validateArgs(def, json.RawMessage(ok)); err != nil {
			t.Fatalf("%s: %v", ok, err)
		}
	}
	for _, bad := range []string{`{"title":5}`, `{"title":"x","priority":"urgent"}`, `{"priority":"low"}`, `{"title":"x","other":1}`, `{"title":"x","id":1.5}`} {
		if err := validateArgs(def, json.RawMessage(bad)); err == nil || !errors.Is(err, ErrAction) {
			t.Fatalf("%s: got %v, want a refusal", bad, err)
		}
	}
	// A tool without a schema takes any object.
	if err := validateArgs(json.RawMessage(`{"name":"x"}`), json.RawMessage(`{"a":1}`)); err != nil {
		t.Fatal(err)
	}
}

func TestSecretLike(t *testing.T) {
	for _, name := range []string{"api_key", "apiKey", "APIKey", "accessToken", "client_secret", "password", "db-password", "token", "key", "privateKey", "passphrase"} {
		if !secretLike(name) {
			t.Errorf("%s isn't secret-like", name)
		}
	}
	for _, name := range []string{"title", "monkey", "keyboard", "max_tokens", "tokenizer", "description", "author"} {
		if secretLike(name) {
			t.Errorf("%s is secret-like", name)
		}
	}
}

// An edit on the card runs the call as edited, and the agent hears what changed.
func TestCallEdit(t *testing.T) {
	up := newFakeUpstream(t, "new")
	f := newFixture(t, up)
	m := f.create(up)
	cs := f.connect("fake", "")
	f.svc.Hold = 5 * time.Second

	done := make(chan *sdk.CallToolResult)
	go func() {
		res, _ := cs.CallTool(t.Context(), &sdk.CallToolParams{Name: "create_issue", Arguments: map[string]any{"text": "Fix login"}})
		done <- res
	}()
	a := f.pending(KindCall)
	var p CallPayload
	_ = json.Unmarshal(a.Payload, &p)
	if len(p.Schema) == 0 || !strings.Contains(string(p.Schema), `"text"`) || p.Draft {
		t.Fatalf("card %+v", p)
	}
	kind := func() func(Decision) error {
		for _, k := range f.svc.ApprovalKinds() {
			if k.Kind == KindCall {
				return func(d Decision) error { return k.Decide(f.ctx, a, d) }
			}
		}
		t.Fatal("no mcp.call kind")
		return nil
	}()
	for _, c := range []struct{ name, patch, says string }{
		{"schema", `[{"op":"replace","path":"/text","value":5}]`, "don't fit the tool's schema"},
		{"unknown", `[{"op":"replace","path":"/title","value":"x"}]`, "no /title"},
		{"secret", `[{"op":"replace","path":"/text","value":"secret-value-123"}]`, "is the secret"},
	} {
		err := kind(Decision{Action: Allow, Options: argsPatch(c.patch)})
		if err == nil || !errors.Is(err, ErrAction) || !strings.Contains(err.Error(), c.says) {
			t.Fatalf("%s: got %v", c.name, err)
		}
		if strings.Contains(err.Error(), "secret-value-123") {
			t.Fatalf("%s: the refusal says the secret: %v", c.name, err)
		}
	}
	if err := kind(Decision{Action: Allow, Lifetime: approvals.Lifetime{Kind: approvals.Always}, Options: argsPatch(`[{"op":"replace","path":"/text","value":"x"}]`)}); !errors.Is(err, ErrAction) {
		t.Fatalf("remember with an edit: %v", err)
	}
	if got, _ := f.st.Approval(f.ctx, a.EnvironmentID, a.ID); got.Status != store.StatusPending {
		t.Fatalf("a refused edit decided the card: %s", got.Status)
	}

	f.decide(KindCall, a, Decision{Action: Allow, Note: "Shorter title", Options: argsPatch(`[{"op":"replace","path":"/text","value":"Fix sign-in"}]`)})
	res := <-done
	got := text(res)
	if res.IsError || !strings.Contains(got, "the user edited this call before it ran") || !strings.Contains(got, `/text: "Fix login" → "Fix sign-in"`) ||
		!strings.Contains(got, "Their note: Shorter title") || !strings.HasSuffix(got, "created: Fix sign-in") {
		t.Fatalf("held call answered %q", got)
	}
	if log := up.callLog(); log[len(log)-1] != `create_issue {"text":"Fix sign-in"}` {
		t.Fatalf("upstream got %q", log[len(log)-1])
	}
	out := f.outcome(a.ID)
	if out["edited"] != true || out["note"] != "Shorter title" || string(out["arguments"].(json.RawMessage)) != `{"text":"Fix sign-in"}` {
		t.Fatalf("outcome %v", out)
	}
	decided, _ := f.st.Approval(f.ctx, a.EnvironmentID, a.ID)
	_ = json.Unmarshal(decided.Payload, &p)
	if string(p.Asked) != `{"text":"Fix login"}` || len(p.Changes) != 1 || !p.Edited {
		t.Fatalf("stored %+v", p)
	}
	calls, err := f.st.MCPCalls(f.ctx, m.ID, 10)
	if err != nil || len(calls) == 0 || !calls[0].Edited {
		t.Fatalf("call log %+v %v", calls, err)
	}
	hash, _, _ := argsHash(json.RawMessage(`{"text":"Fix sign-in"}`))
	if calls[0].ArgsHash != hash {
		t.Fatalf("logged %s, want the run arguments' hash", calls[0].ArgsHash)
	}

	// A card whose tool changed since can't be edited: its schema may differ.
	p.ToolHash = "other"
	if err := f.svc.editCall(f.ctx, a.EnvironmentID, &p, []PatchOp{{Op: "replace", Path: "/text", Value: json.RawMessage(`"y"`)}}, ""); err == nil ||
		!strings.Contains(err.Error(), "changed since") {
		t.Fatalf("changed tool: %v", err)
	}
}

// A draft waits for the user even for a tool at Allow, and Send runs it as they left it.
func TestDraft(t *testing.T) {
	up := newFakeUpstream(t, "new")
	f := newFixture(t, up)
	m := f.create(up)
	m = f.setLimits(m, true, store.MCPLimits{})
	if tool, _ := f.st.MCPTool(f.ctx, m.ID, "echo"); tool.Policy != store.MCPAllow {
		t.Fatalf("echo is at %s", tool.Policy)
	}
	draft := func() (ScriptAnswer, error) {
		out, err := f.svc.scriptCall(f.ctx, f.sb, json.RawMessage(`{"server":"fake","tool":"echo","arguments":{"text":"hello"},"draft":true}`))
		if err != nil {
			return ScriptAnswer{}, err
		}
		return out.(ScriptAnswer), nil
	}

	f.svc.Hold = 5 * time.Second
	answer := make(chan ScriptAnswer)
	go func() {
		a, err := draft()
		if err != nil {
			t.Error(err)
		}
		answer <- a
	}()
	a := f.pending(KindCall)
	var p CallPayload
	_ = json.Unmarshal(a.Payload, &p)
	if !p.Draft || !strings.HasSuffix(a.Subject, "/draft") {
		t.Fatalf("card %+v %s", p, a.Subject)
	}
	f.decide(KindCall, a, Decision{Action: Allow, Options: argsPatch(`[{"op":"replace","path":"/text","value":"hello, Sam"}]`)})
	got := <-answer
	if got.Status != "done" || got.Edited == nil || len(got.Edited.Changes) != 1 || string(got.Edited.Arguments) != `{"text":"hello, Sam"}` ||
		text(got.Result) != "echo: hello, Sam" {
		t.Fatalf("answer %+v", got)
	}

	// Not decided in time: the agent waits on it, and hears it was declined.
	f.svc.Hold = 50 * time.Millisecond
	got, err := draft()
	if err != nil || got.Status != "awaiting approval" || !strings.Contains(got.Message, "Your draft of echo waits") {
		t.Fatalf("queued draft %+v %v", got, err)
	}
	a = f.pending(KindCall)
	f.decide(KindCall, a, Decision{Action: Deny, Note: "not now"})
	out := f.outcome(a.ID)
	if out["status"] != CallDenied || out["draft"] != true || out["note"] != "not now" || !strings.Contains(out["message"].(string), "declined your draft") {
		t.Fatalf("outcome %v", out)
	}
	// A draft is never remembered.
	f.svc.Hold = 50 * time.Millisecond
	if _, err := draft(); err != nil {
		t.Fatal(err)
	}
	a = f.pending(KindCall)
	for _, k := range f.svc.ApprovalKinds() {
		if k.Kind == KindCall {
			if err := k.Decide(f.ctx, a, Decision{Action: Allow, Lifetime: approvals.Lifetime{Kind: approvals.Always}}); !errors.Is(err, ErrAction) {
				t.Fatalf("remembered a draft: %v", err)
			}
		}
	}
	f.decide(KindCall, a, Decision{Action: Allow})
	if out := f.outcome(a.ID); out["status"] != CallDone || out["message"] != "The user sent your draft as you wrote it." {
		t.Fatalf("sent as is: %v", out)
	}
}

// argsPatch are an mcp.call decision's options with the edit a card sent, as the API hands
// them on.
func argsPatch(patch string) json.RawMessage {
	return json.RawMessage(`{"argsPatch":` + patch + `}`)
}
