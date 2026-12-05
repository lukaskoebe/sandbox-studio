package browser

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/lukaskoebe/sandbox-studio/internal/agentproto"
	"github.com/lukaskoebe/sandbox-studio/internal/integrations"
	"github.com/lukaskoebe/sandbox-studio/internal/store"
)

// A password field the user focuses while driving reaches the view, with its box, and keeps
// the agents from screenshots and field values of the page once the user hands back, until
// the top frame loads another document. While the agent drives, the page's report counts for
// nothing.
func TestPasswordFieldWhileDriving(t *testing.T) {
	v := newWatchedView(t)
	f, ctx := v.f, v.ctx
	// The binding is added before the script that calls it.
	for {
		select {
		case c := <-v.lists:
			var p map[string]any
			_ = json.Unmarshal(c.Params, &p)
			if c.Method == "Page.addScriptToEvaluateOnNewDocument" {
				t.Fatal("the script came before the password binding")
			}
			if c.Method != "Runtime.addBinding" || p["name"] != passwordBinding {
				continue
			}
		case <-ctx.Done():
			t.Fatal("the page's socket got no password binding")
		}
		break
	}
	event := func(method string, params any) {
		t.Helper()
		b, _ := json.Marshal(map[string]any{"method": method, "params": params})
		if err := v.page.Write(ctx, websocket.MessageText, b); err != nil {
			t.Fatal(err)
		}
	}
	st := f.state(f.ada.ID)
	flagged := func() bool {
		f.svc.mu.Lock()
		defer f.svc.mu.Unlock()
		return st.hasPassword
	}
	waitFlag := func(want bool, what string) {
		t.Helper()
		deadline := time.Now().Add(5 * time.Second)
		for flagged() != want {
			if time.Now().After(deadline) {
				t.Fatalf("%s: the page's password mark is %v", what, !want)
			}
			time.Sleep(10 * time.Millisecond)
		}
	}
	report := map[string]any{"name": passwordBinding, "payload": `{"rect":{"x":40,"y":166,"width":560,"height":36}}`, "executionContextId": 3}

	// While the agent drives, the page's report goes nowhere.
	f.svc.mu.Lock()
	vm, session := st.vm, st.session
	f.svc.mu.Unlock()
	raw, _ := json.Marshal(report)
	f.svc.pageEvent(ctx, st, &st.page, f.env, vm, session, nil, &pageWatch{}, "Runtime.bindingCalled", raw)
	if flagged() {
		t.Fatal("a report while the agent drives marked the page")
	}

	if err := f.svc.SetTakeover(f.ctx, f.env, f.ada.ID, "", true); err != nil {
		t.Fatal(err)
	}
	event("Runtime.bindingCalled", report)
	told := v.studio()
	if told["type"] != "studio_password_field" {
		t.Fatalf("the view was told %v", told)
	}
	if r, _ := told["rect"].(map[string]any); r["y"] != float64(166) || r["width"] != float64(560) {
		t.Fatalf("rect %v", told["rect"])
	}
	waitFlag(true, "focused while driving")
	// A box out of bounds is left out; the report still counts.
	event("Runtime.bindingCalled", map[string]any{"name": passwordBinding, "payload": `{"rect":{"x":1e9,"y":0,"width":1,"height":1}}`})
	if told := v.studio(); told["type"] != "studio_password_field" || told["rect"] != nil {
		t.Fatalf("the view was told %v", told)
	}
	if err := f.svc.SetTakeover(f.ctx, f.env, f.ada.ID, "", false); err != nil {
		t.Fatal(err)
	}

	// Handed back, the page stays out of screenshots and its fields are blank.
	if _, err := f.call(f.sbAda, agentproto.MethodBrowserScreenshot, `{}`); err == nil || !strings.Contains(err.Error(), passwordShot) {
		t.Fatalf("screenshot after a typed password: %v", err)
	}
	snap := f.mustCall(f.sbAda, agentproto.MethodBrowserSnapshot, `{}`).(string)
	if strings.Contains(snap, "ada@example.com") || !strings.Contains(snap, RedactedValue) || !strings.Contains(snap, passwordNote) {
		t.Fatalf("snapshot after a typed password:\n%s", snap)
	}

	// A frame inside the page loading changes nothing; the page itself loading does.
	event("Page.frameNavigated", map[string]any{"frame": map[string]any{"id": "F2", "parentId": "F1", "url": "https://ads.example/"}})
	time.Sleep(100 * time.Millisecond)
	if !flagged() {
		t.Fatal("a frame's navigation forgot the password")
	}
	event("Page.frameNavigated", map[string]any{"frame": map[string]any{"id": "F1", "url": "https://example.com/login"}})
	waitFlag(false, "the page loaded again")
	if _, err := f.call(f.sbAda, agentproto.MethodBrowserScreenshot, `{}`); err != nil {
		t.Fatalf("screenshot once the page changed: %v", err)
	}
	if snap := f.mustCall(f.sbAda, agentproto.MethodBrowserSnapshot, `{}`).(string); !strings.Contains(snap, "ada@example.com") || strings.Contains(snap, passwordNote) {
		t.Fatalf("snapshot once the page changed:\n%s", snap)
	}
}

// The mark goes with the page's address, as a sign-in page of a single-page app moves on
// without loading another document, and with a page the agent finds elsewhere.
func TestPasswordMarkGoesWithTheAddress(t *testing.T) {
	f := newFixture(t)
	f.mustCall(f.sbAda, agentproto.MethodBrowserSnapshot, `{}`)
	st := f.state(f.ada.ID)
	mark := func() {
		f.svc.mu.Lock()
		st.hasPassword = true
		f.svc.mu.Unlock()
	}
	marked := func() bool {
		f.svc.mu.Lock()
		defer f.svc.mu.Unlock()
		return st.hasPassword
	}

	mark()
	f.svc.mu.Lock()
	st.observedURL("https://example.com/login")
	f.svc.mu.Unlock()
	if !marked() {
		t.Fatal("the same address forgot the password")
	}
	f.svc.mu.Lock()
	st.observedURL("https://example.com/app")
	f.svc.mu.Unlock()
	if marked() {
		t.Fatal("another address kept the password")
	}

	// The agent finding the page elsewhere is a page without the password.
	mark()
	f.fb.mu.Lock()
	f.fb.url = "https://example.com/welcome"
	f.fb.mu.Unlock()
	if _, err := f.call(f.sbAda, agentproto.MethodBrowserScreenshot, `{}`); err != nil {
		t.Fatalf("screenshot of another page: %v", err)
	}
	if marked() {
		t.Fatal("the agent's look at another page kept the password")
	}
}

// A credential Studio fills into a password field marks its page too: the page's "Show
// password" button would turn the field into text, so the agent gets no screenshot of the page
// and no value of its fields, and the action log no screenshot either, until it moves on.
func TestCredentialFillMarksThePage(t *testing.T) {
	f := newFixture(t)
	sec, err := f.st.CreateSecret(f.ctx, store.Secret{EnvironmentID: f.env, Name: "example-login", Sealed: []byte("sealed"), Hosts: []string{"example.com"}, Placeholder: "studio-cred"})
	if err != nil {
		t.Fatal(err)
	}
	f.keys[sec.ID] = sentinel
	if _, err := f.st.AddBrowserPattern(f.ctx, store.BrowserPattern{EnvironmentID: f.env, TeammateID: f.ada.ID, Action: "*", Origin: "https://example.com", Verdict: store.BrowserAllow}); err != nil {
		t.Fatal(err)
	}
	f.mustCall(f.sbAda, agentproto.MethodBrowserSnapshot, `{}`)
	go func() {
		a := f.pending(KindCredential)
		for _, k := range f.svc.ApprovalKinds() {
			if k.Kind == KindCredential {
				if err := k.Decide(f.ctx, a, integrations.Decision{Action: integrations.Allow}); err != nil {
					t.Error(err)
				}
			}
		}
	}()
	f.mustCall(f.sbAda, agentproto.MethodBrowserFillCredential, `{"ref":"e2","name":"example-login"}`)
	// The page shows the password, as its button does once pressed.
	f.fb.mu.Lock()
	f.fb.fields[1].typ, f.fb.fields[1].autocomplete = "text", ""
	f.fb.mu.Unlock()

	if _, err := f.call(f.sbAda, agentproto.MethodBrowserScreenshot, `{}`); err == nil || err.Error() != passwordShot {
		t.Fatalf("a screenshot of the page: %v", err)
	}
	snap := f.mustCall(f.sbAda, agentproto.MethodBrowserSnapshot, `{}`).(string)
	if strings.Contains(snap, sentinel) || strings.Contains(snap, "ada@example.com") || !strings.Contains(snap, passwordNote) {
		t.Fatalf("snapshot of the page:\n%s", snap)
	}
	f.mustCall(f.sbAda, agentproto.MethodBrowserClick, `{"ref":"e4"}`)
	acts, _ := f.st.BrowserActions(f.ctx, f.env, f.ada.ID, "", 100)
	for _, a := range acts {
		if a.Action == "click" && a.Screenshot != "" {
			t.Fatalf("the click on the marked page kept a screenshot: %+v", a)
		}
	}

	// Another page has screenshots again.
	f.mustCall(f.sbAda, agentproto.MethodBrowserOpen, `{"url":"https://example.com/account"}`)
	if _, err := f.call(f.sbAda, agentproto.MethodBrowserScreenshot, `{}`); err != nil {
		t.Fatalf("a screenshot of another page: %v", err)
	}
}
