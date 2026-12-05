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
	// The field still has the focus when a script moves the page to another address: the
	// renewal reports it again, which marks the page anew and tells the view then only.
	f.svc.mu.Lock()
	st.observedURL("https://example.com/login/step-2")
	f.svc.mu.Unlock()
	waitFlag(false, "the address changed")
	again := map[string]any{"name": passwordBinding, "payload": `{"rect":{"x":40,"y":9,"width":560,"height":36},"again":true}`}
	event("Runtime.bindingCalled", again)
	waitFlag(true, "the field reported again")
	if told, _ := v.studio()["rect"].(map[string]any); told["y"] != float64(9) {
		t.Fatalf("the view was told of the field again at %v", told)
	}
	event("Runtime.bindingCalled", again)
	event("Runtime.bindingCalled", report)
	if told, _ := v.studio()["rect"].(map[string]any); told["y"] != float64(166) {
		t.Fatalf("a renewal of a marked page reached the view: %v", told)
	}
	f.svc.mu.Lock()
	st.url = "https://example.com/login" // where the fake's page is
	f.svc.mu.Unlock()
	if err := f.svc.SetTakeover(f.ctx, f.env, f.ada.ID, "", false); err != nil {
		t.Fatal(err)
	}

	// Handed back, the page stays out of screenshots and its fields are blank.
	if _, err := f.call(f.sbAda, agentproto.MethodBrowserScreenshot, `{}`); err == nil || !strings.HasSuffix(err.Error(), passwordShot("https://example.com/login")) {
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

	if _, err := f.call(f.sbAda, agentproto.MethodBrowserScreenshot, `{}`); err == nil || err.Error() != passwordShot("https://example.com/login") {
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

// fillPassword has Studio fill a credential into the password field of the fake's page, which
// then shows it as text, as the page's Show password button would.
func fillPassword(t *testing.T) *fixture {
	t.Helper()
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
	f.fb.mu.Lock()
	f.fb.fields[1].typ, f.fb.fields[1].autocomplete = "text", ""
	f.fb.mu.Unlock()
	return f
}

// shotRefused reports whether the agent's screenshot was refused for the page's password.
func shotRefused(t *testing.T, f *fixture) bool {
	t.Helper()
	_, err := f.call(f.sbAda, agentproto.MethodBrowserScreenshot, `{}`)
	if err != nil && !strings.Contains(err.Error(), "a password was typed or filled into this page") {
		t.Fatalf("screenshot: %v", err)
	}
	return err != nil
}

// A change of the fragment alone keeps the document, and with it what its fields hold: a link
// to #, a script's, an open of the address with a fragment or a step back to one. The mark
// stays until the page loads again, as an open of its address without a fragment does.
func TestPasswordMarkKeepsThroughTheFragment(t *testing.T) {
	f := fillPassword(t)
	st := f.state(f.ada.ID)

	// A click on a link to #.
	f.fb.mu.Lock()
	f.fb.url = "https://example.com/login#"
	f.fb.mu.Unlock()
	if !shotRefused(t, f) {
		t.Fatal("a screenshot after a link to #")
	}
	snap := f.mustCall(f.sbAda, agentproto.MethodBrowserSnapshot, `{}`).(string)
	if strings.Contains(snap, sentinel) || strings.Contains(snap, "ada@example.com") || !strings.Contains(snap, passwordNote) {
		t.Fatalf("snapshot after a link to #:\n%s", snap)
	}
	// The stream's report of another fragment.
	f.svc.mu.Lock()
	st.observedURL("https://example.com/login#top")
	f.svc.mu.Unlock()
	if !shotRefused(t, f) {
		t.Fatal("a screenshot after the stream saw another fragment")
	}
	// An open of the address with a fragment.
	f.mustCall(f.sbAda, agentproto.MethodBrowserOpen, `{"url":"https://example.com/login#show"}`)
	if _, err := f.call(f.sbAda, agentproto.MethodBrowserScreenshot, `{}`); err == nil || err.Error() != passwordShot("https://example.com/login") {
		t.Fatalf("a screenshot after an open of #show: %v", err)
	}
	// Back to the address without one.
	f.fb.mu.Lock()
	f.fb.url = "https://example.com/login"
	f.fb.mu.Unlock()
	f.mustCall(f.sbAda, agentproto.MethodBrowserBack, `{}`)
	if !shotRefused(t, f) {
		t.Fatal("a screenshot after a step back to the address")
	}
	acts, _ := f.st.BrowserActions(f.ctx, f.env, f.ada.ID, "", 100)
	for _, a := range acts {
		if a.Screenshot != "" && (a.Action == "open" || a.Action == "back") {
			t.Fatalf("the action log kept a screenshot of the marked page: %+v", a)
		}
	}

	// The address, opened again, loads the page anew.
	f.mustCall(f.sbAda, agentproto.MethodBrowserOpen, `{"url":"https://example.com/login"}`)
	if shotRefused(t, f) {
		t.Fatal("no screenshot after the page loaded again")
	}
	// So does another address.
	f = fillPassword(t)
	f.fb.mu.Lock()
	f.fb.url = "https://example.com/welcome#hi"
	f.fb.mu.Unlock()
	if shotRefused(t, f) {
		t.Fatal("no screenshot of another page")
	}
}

// While the user drives, an open of the page's address with a fragment, or a step between
// fragments, keeps the mark; a reload, an open of the address and a step to another page don't.
func TestDrivingThroughTheFragmentKeepsTheMark(t *testing.T) {
	f := fillPassword(t)
	st := f.state(f.ada.ID)
	marked := func() bool {
		f.svc.mu.Lock()
		defer f.svc.mu.Unlock()
		return st.hasPassword
	}
	mark := func() {
		f.svc.mu.Lock()
		st.hasPassword = true
		f.svc.mu.Unlock()
	}
	if err := f.svc.SetTakeover(f.ctx, f.env, f.ada.ID, "", true); err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.Navigate(f.ctx, f.env, f.ada.ID, "", "", "https://example.com/login#a"); err != nil || !marked() {
		t.Fatalf("an open of #a: marked %v, %v", marked(), err)
	}
	f.fb.mu.Lock()
	f.fb.url = "https://example.com/login"
	f.fb.mu.Unlock()
	if _, err := f.svc.Go(f.ctx, f.env, f.ada.ID, "", "", "back"); err != nil || !marked() {
		t.Fatalf("back to the address: marked %v, %v", marked(), err)
	}
	if _, err := f.svc.Go(f.ctx, f.env, f.ada.ID, "", "", "reload"); err != nil || marked() {
		t.Fatalf("reload: marked %v, %v", marked(), err)
	}
	mark()
	if _, err := f.svc.Navigate(f.ctx, f.env, f.ada.ID, "", "", "https://example.com/login"); err != nil || marked() {
		t.Fatalf("an open of the address: marked %v, %v", marked(), err)
	}
	mark()
	f.fb.mu.Lock()
	f.fb.url = "https://example.com/"
	f.fb.mu.Unlock()
	if _, err := f.svc.Go(f.ctx, f.env, f.ada.ID, "", "", "back"); err != nil || marked() {
		t.Fatalf("back to another page: marked %v, %v", marked(), err)
	}
}

// No action keeps a screenshot of a marked page in the log: not a scroll, not the user's
// handback, and not one whose shot was taken before the mark.
func TestActionLogKeepsNoShotOfAMarkedPage(t *testing.T) {
	f := fillPassword(t)
	st := f.state(f.ada.ID)
	f.mustCall(f.sbAda, agentproto.MethodBrowserScroll, `{"direction":"down"}`)
	f.svc.record(f.ctx, st, &st.page, entry{actor: "agent", action: "late", url: "https://example.com/login", outcome: "ok", shot: []byte("a shot from before the mark")})
	if err := f.svc.SetTakeover(f.ctx, f.env, f.ada.ID, "", true); err != nil {
		t.Fatal(err)
	}
	if err := f.svc.SetTakeover(f.ctx, f.env, f.ada.ID, "", false); err != nil {
		t.Fatal(err)
	}
	acts, _ := f.st.BrowserActions(f.ctx, f.env, f.ada.ID, "", 100)
	seen := map[string]bool{}
	for _, a := range acts {
		seen[a.Action] = true
		if a.Screenshot != "" {
			t.Fatalf("the action log kept a screenshot of the marked page: %+v", a)
		}
	}
	if !seen["scroll"] || !seen["late"] || !seen["handback"] {
		t.Fatalf("actions logged: %v", seen)
	}
	for _, cmd := range f.fb.allCommands() {
		if cmd.Screenshot && (cmd.Args[0] == "scroll" || strings.Join(cmd.Args, " ") == "get url") {
			t.Fatalf("a screenshot of the marked page was taken: %q", cmd.Args)
		}
	}

	// Once the page has loaded again, both keep theirs.
	f.mustCall(f.sbAda, agentproto.MethodBrowserOpen, `{"url":"https://example.com/login"}`)
	f.mustCall(f.sbAda, agentproto.MethodBrowserScroll, `{"direction":"down"}`)
	if err := f.svc.SetTakeover(f.ctx, f.env, f.ada.ID, "", true); err != nil {
		t.Fatal(err)
	}
	if err := f.svc.SetTakeover(f.ctx, f.env, f.ada.ID, "", false); err != nil {
		t.Fatal(err)
	}
	acts, _ = f.st.BrowserActions(f.ctx, f.env, f.ada.ID, "", 100)
	kept := map[string]bool{}
	for _, a := range acts {
		if a.Screenshot != "" {
			kept[a.Action] = true
		}
	}
	if !kept["scroll"] || !kept["handback"] {
		t.Fatalf("screenshots kept once the page loaded again: %v", kept)
	}
}

// The refusal says how to have screenshots again, with the address to open without its
// fragment and without a credential in it.
func TestShotRefusalSaysHowToGetThemBack(t *testing.T) {
	for url, want := range map[string]string{
		"https://example.com/login#x": "open it again with `studio browser open https://example.com/login`, or go on to another page",
		"":                            "open it again with `studio browser open` and its address",
	} {
		if got := passwordShot(url); !strings.Contains(got, want) || !strings.HasPrefix(got, "a password was typed or filled into this page, so screenshots are off until the page loads again") {
			t.Errorf("passwordShot(%q) = %q", url, got)
		}
	}
	f := newFixture(t)
	st := f.state(f.ada.ID)
	f.mustCall(f.sbAda, agentproto.MethodBrowserSnapshot, `{}`)
	f.svc.mu.Lock()
	st.visible, st.secrets = true, []string{"login"}
	f.svc.mu.Unlock()
	_, err := f.call(f.sbAda, agentproto.MethodBrowserScreenshot, `{}`)
	if err == nil || !strings.HasPrefix(err.Error(), "a credential Studio filled may be visible on this page, so screenshots are off until the page loads again") ||
		strings.Contains(err.Error(), "login") {
		t.Fatalf("screenshot of a page with a visible credential: %v", err)
	}
}
