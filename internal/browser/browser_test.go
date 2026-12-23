package browser

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/lukaskoebe/sandbox-studio/internal/agentproto"
	"github.com/lukaskoebe/sandbox-studio/internal/approvals"
	"github.com/lukaskoebe/sandbox-studio/internal/integrations"
	"github.com/lukaskoebe/sandbox-studio/internal/policy"
	"github.com/lukaskoebe/sandbox-studio/internal/store"
)

func TestPolicyTable(t *testing.T) {
	pat := func(verdict, action, origin, role, label string) store.BrowserPattern {
		return store.BrowserPattern{Verdict: verdict, Action: action, Origin: origin, Role: role, Label: label}
	}
	patterns := []store.BrowserPattern{
		pat(store.BrowserAllow, "click", "https://shop.example.com", "", ""),
		pat(store.BrowserAllow, "*", "https://*.docs.example.org", "", ""),
		pat(store.BrowserAllow, "fill", "app.example.net", "textbox", "search*"),
		pat(store.BrowserDeny, "click", "https://shop.example.com", "button", "*buy now*"),
		pat(store.BrowserDeny, "open", "https://evil.example", "", ""),
		pat(store.BrowserAllow, "upload", "https://shop.example.com", "", ""),
		pat(store.BrowserAllow, "eval", "*", "", ""),
		pat(store.BrowserSensitive, "*", "*", "textbox", "secret*"),
	}
	shop := "https://shop.example.com"
	cases := []struct {
		name string
		r    Request
		want Verdict
	}{
		{"eval never", Request{Action: "eval", Origin: shop}, Deny},
		{"addscript never", Request{Action: "addscript", Origin: shop}, Deny},
		{"setcontent never", Request{Action: "setcontent", Origin: shop}, Deny},
		{"network routes never", Request{Action: "route", Origin: shop}, Deny},
		{"har never", Request{Action: "har", Origin: shop}, Deny},
		{"cookies never", Request{Action: "cookies", Origin: shop}, Deny},
		{"storage never", Request{Action: "storage", Origin: shop}, Deny},
		{"get value of a password field", Request{Action: "get_value", Origin: shop, Role: "textbox", Label: "Password", Sensitive: true}, Deny},
		{"get value of a plain field", Request{Action: "get_value", Origin: shop, Role: "textbox", Label: "Name"}, Allow},
		{"snapshot", Request{Action: "snapshot", Origin: "https://new.example"}, Allow},
		{"scroll", Request{Action: "scroll", Origin: "https://new.example"}, Allow},
		{"get_text", Request{Action: "get_text", Origin: "https://new.example"}, Allow},
		{"click on a new origin", Request{Action: "click", Origin: "https://new.example", Role: "button", Label: "Go"}, Ask},
		{"fill on a new origin", Request{Action: "fill", Origin: "https://new.example", Role: "textbox", Label: "q"}, Ask},
		{"type on a new origin", Request{Action: "type", Origin: "https://new.example", Role: "textbox", Label: "q"}, Ask},
		{"click on an allowed origin", Request{Action: "click", Origin: shop, Role: "link", Label: "Shoes"}, Allow},
		{"allowed for click only", Request{Action: "fill", Origin: shop, Role: "textbox", Label: "Name"}, Ask},
		{"other scheme", Request{Action: "click", Origin: "http://shop.example.com", Role: "link", Label: "Shoes"}, Ask},
		{"deny pattern on label", Request{Action: "click", Origin: shop, Role: "button", Label: "Buy Now!"}, Deny},
		{"wildcard host and action", Request{Action: "fill", Origin: "https://api.docs.example.org", Role: "textbox", Label: "x"}, Allow},
		{"wildcard host covers the apex", Request{Action: "click", Origin: "https://docs.example.org"}, Allow},
		{"wildcard host, other domain", Request{Action: "click", Origin: "https://docs.example.org.evil.example"}, Ask},
		{"origin without scheme, role and label glob", Request{Action: "fill", Origin: "http://app.example.net:8080", Role: "textbox", Label: "Search products"}, Allow},
		{"role must match", Request{Action: "fill", Origin: "https://app.example.net", Role: "combobox", Label: "Search"}, Ask},
		{"upload always asks", Request{Action: "upload", Origin: shop}, Ask},
		{"download always asks", Request{Action: "download", Origin: "https://new.example"}, Ask},
		{"open is the gateway's", Request{Action: "open", Origin: "https://new.example"}, Allow},
		{"open denied by pattern", Request{Action: "open", Origin: "https://evil.example"}, Deny},
		{"unknown action", Request{Action: "frobnicate", Origin: shop}, Deny},
		{"credential fill asks", Request{Action: "fill_credential", Origin: shop}, Ask},
		{"sensitive patterns decide nothing", Request{Action: "click", Origin: "https://x.example", Role: "textbox", Label: "secret answer"}, Ask},
	}
	for _, c := range cases {
		if got, _ := Decide(c.r, patterns); got != c.want {
			t.Errorf("%s: %v, want %v", c.name, got, c.want)
		}
	}
}

func TestCheckPattern(t *testing.T) {
	good := []store.BrowserPattern{
		{Verdict: "allow", Action: "click", Origin: "https://example.com"},
		{Verdict: "deny", Action: "*", Origin: "*.example.com"},
		{Verdict: "sensitive", Action: "", Origin: "*", Label: "Security*"},
	}
	for _, p := range good {
		if _, err := CheckPattern(p); err != nil {
			t.Errorf("%+v refused: %v", p, err)
		}
	}
	bad := []store.BrowserPattern{
		{Verdict: "maybe", Action: "click", Origin: "https://example.com"},
		{Verdict: "allow", Action: "", Origin: "https://example.com"},
		{Verdict: "allow", Action: "click", Origin: "javascript://example.com"},
		{Verdict: "allow", Action: "click", Origin: "https://exa mple.com"},
		{Verdict: "sensitive", Action: "*", Origin: "*"},
		{Verdict: "allow", Action: "click", Origin: "javascript:alert(1)"},
		{Verdict: "allow", Action: "click", Origin: "https://example.com/path"},
		{Verdict: "allow", Action: "click", Origin: "https://user@example.com"},
	}
	for _, p := range bad {
		if _, err := CheckPattern(p); err == nil {
			t.Errorf("%+v allowed", p)
		}
	}
}

// Fixtures in agent-browser 0.39's snapshot format (render_tree in snapshot.rs).
const fixtureInteractive = `- textbox "Email" [ref=e1]: ada@example.com
- textbox "Password" [required, ref=e2]: hunter2hunter2
- textbox "One-time code" [ref=e3]: 492817
- textbox "Card number" [ref=e4]: 4111 1111 1111 1111
- textbox "Name on card" [ref=e5]: Ada Lovelace
- textbox "Security answer" [ref=e6]: fluffy the cat
- textbox "Notes" [ref=e7]: first line
second line
- textbox "Unprobed" [ref=e8]: unknown value
- checkbox "Remember me" [checked=true, ref=e9]
- button "Sign in" [ref=e10]
- link "Help: FAQ" [ref=e11, url=https://example.com/help]
- textbox "New password" [ref=e12]: correct horse
line two of a secret`

const fixtureFull = `- main
  - heading "Sign in" [level=1]
  - form "Login"
    - textbox "Password" [ref=e2]: hunter2hunter2
      - text: hunter2hunter2
    - textbox "Email" [ref=e1]: ada@example.com
      - text: ada@example.com
    - paragraph
      - text: Forgot your password?
  - text: Hello`

func fixtureFields() map[string]Field {
	return map[string]Field{
		"e1":  {Ref: "e1", Role: "textbox", Name: "Email", Type: "email", Autocomplete: "username", Probed: true},
		"e2":  {Ref: "e2", Role: "textbox", Name: "Password", Type: "password", Probed: true},
		"e3":  {Ref: "e3", Role: "textbox", Name: "One-time code", Type: "text", Autocomplete: "one-time-code", Probed: true},
		"e4":  {Ref: "e4", Role: "textbox", Name: "Card number", Type: "text", Autocomplete: "billing cc-number", Probed: true},
		"e5":  {Ref: "e5", Role: "textbox", Name: "Name on card", Type: "text", Autocomplete: "cc-name", Probed: true},
		"e6":  {Ref: "e6", Role: "textbox", Name: "Security answer", Type: "text", Probed: true},
		"e7":  {Ref: "e7", Role: "textbox", Name: "Notes", Probed: true},
		"e8":  {Ref: "e8", Role: "textbox", Name: "Unprobed"},
		"e12": {Ref: "e12", Role: "textbox", Name: "New password", Type: "text", Autocomplete: "new-password", Probed: true},
	}
}

func TestParseLine(t *testing.T) {
	l := ParseLine(`  - link "Help: FAQ" [ref=e11, url=https://example.com/help]`)
	if l.Role != "link" || l.Name != "Help: FAQ" || l.Ref != "e11" || l.Value != "" || l.Indent != 2 {
		t.Errorf("link: %+v", l)
	}
	l = ParseLine(`- textbox "Say \"hi\": now" [required, ref=e2]: a: b`)
	if l.Name != `Say "hi": now` || l.Ref != "e2" || l.Value != "a: b" {
		t.Errorf("textbox: %+v", l)
	}
	l = ParseLine(`- text: Hello`)
	if l.Role != "text" || l.Value != "Hello" || l.Ref != "" {
		t.Errorf("text: %+v", l)
	}
	l = ParseLine(`- checkbox "Remember me" [checked=false, ref=e1]`)
	if l.Ref != "e1" || l.Value != "" {
		t.Errorf("checkbox: %+v", l)
	}
	l = ParseLine(`- generic [ref=e5] clickable [cursor:pointer, onclick]: Open`)
	if l.Ref != "e5" || l.Value != "Open" {
		t.Errorf("cursor: %+v", l)
	}
	if l := ParseLine("second line"); l.Role != "" {
		t.Errorf("continuation parsed as a node: %+v", l)
	}
}

func TestRedactFixtures(t *testing.T) {
	patterns := []store.BrowserPattern{{Verdict: store.BrowserSensitive, Action: "*", Origin: "https://example.com", Label: "security*"}}
	got := Redact(fixtureInteractive, "https://example.com", fixtureFields(), patterns)
	for _, secret := range []string{"hunter2", "492817", "4111", "Ada Lovelace", "fluffy", "unknown value", "correct horse", "line two of a secret"} {
		if strings.Contains(got, secret) {
			t.Errorf("%q survived redaction:\n%s", secret, got)
		}
	}
	for _, keep := range []string{"ada@example.com", "first line\nsecond line", `- link "Help: FAQ" [ref=e11, url=https://example.com/help]`,
		`- textbox "Password" [required, ref=e2]: ` + RedactedValue, `- checkbox "Remember me" [checked=true, ref=e9]`} {
		if !strings.Contains(got, keep) {
			t.Errorf("%q missing:\n%s", keep, got)
		}
	}
	// The sensitive pattern is per origin.
	if other := Redact(fixtureInteractive, "https://other.example", fixtureFields(), patterns); !strings.Contains(other, "fluffy") {
		t.Error("a sensitive pattern applied on another origin")
	}

	full := Redact(fixtureFull, "https://example.com", fixtureFields(), nil)
	if strings.Contains(full, "hunter2") {
		t.Errorf("a password survived in a child node:\n%s", full)
	}
	for _, keep := range []string{"- text: ada@example.com", "Forgot your password?", "- text: Hello", `- heading "Sign in" [level=1]`} {
		if !strings.Contains(full, keep) {
			t.Errorf("%q missing:\n%s", keep, full)
		}
	}

	var refs []string
	for _, l := range Probes(fixtureFull) {
		refs = append(refs, l.Ref)
	}
	if strings.Join(refs, ",") != "e2,e1" {
		t.Errorf("probes %v", refs)
	}
}

func TestScrub(t *testing.T) {
	if got := Scrub("token abc and abcdef1234!", []string{"abcdef1234", "abc"}); got != "token abc and "+RedactedValue+"!" {
		t.Errorf("Scrub = %q", got)
	}
	// A secret a page put in its address, as a query, a path or a submitted form encode it.
	secret := "p@ss word*~/x"
	for _, s := range []string{
		"https://a.example/?pw=p%40ss+word%2A~%2Fx",        // url.QueryEscape
		"https://a.example/p@ss%20word%2A~%2Fx",            // url.PathEscape
		"https://a.example/?pw=p%40ss+word*%7E%2Fx",        // a browser's form encoding
		"https://a.example/?pw=p%40ss+word*%7e%2fx",        // lower-case hex
		"https://a.example/?pw=" + secret + "&next=/x%2Fy", // raw
	} {
		if got := Scrub(s, []string{secret}); strings.Contains(got, "ss") || !strings.Contains(got, RedactedValue) {
			t.Errorf("Scrub(%q) = %q", s, got)
		}
	}
	// Hex digits match in either case, the secret's own letters don't.
	if got := Scrub("P@SS WORD*~/X", []string{secret}); got != "P@SS WORD*~/X" {
		t.Errorf("another value in other case: %q", got)
	}
}

// The browser and teammate come from the channel: the payload cannot name another, browser
// VMs and sandboxes without a teammate get no browser.
func TestIdentityFromChannel(t *testing.T) {
	f := newFixture(t)
	f.mustCall(f.sbAda, agentproto.MethodBrowserSnapshot, `{}`)
	adaVM, err := f.st.BrowserSandbox(f.ctx, f.env, f.ada.ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.call(f.sbAda, agentproto.MethodBrowserSnapshot, `{"teammate":"`+f.bob.ID+`","sandbox":"`+f.sbBob.ID+`"}`); err == nil || !strings.Contains(err.Error(), "unknown field") {
		t.Errorf("identity in the payload: %v", err)
	}
	f.mustCall(f.sbBob, agentproto.MethodBrowserSnapshot, `{}`)
	bobVM, err := f.st.BrowserSandbox(f.ctx, f.env, f.bob.ID)
	if err != nil {
		t.Fatal(err)
	}
	f.fb.mu.Lock()
	vms := append([]string(nil), f.fb.vms...)
	f.fb.mu.Unlock()
	if vms[0] != adaVM.ID || vms[len(vms)-1] != bobVM.ID || adaVM.ID == bobVM.ID {
		t.Errorf("commands went to %v; ada %s, bob %s", vms, adaVM.ID, bobVM.ID)
	}
	if _, err := f.call(adaVM, agentproto.MethodBrowserSnapshot, `{}`); !errors.Is(err, ErrNoCalls) {
		t.Errorf("a call from the browser VM: %v", err)
	}
	if _, err := f.call(f.sbPlain, agentproto.MethodBrowserSnapshot, `{}`); !errors.Is(err, ErrNoTeammate) {
		t.Errorf("a call without teammate: %v", err)
	}
	if _, err := f.svc.HandleCall(f.ctx, "nope", agentproto.MethodBrowserSnapshot, nil); err == nil {
		t.Error("a call from an unknown sandbox")
	}

	// The gateway decides the browser's connections with the driving agent's sandbox, and
	// ends the ones another driver opened: the count changes with who drives, not each call.
	if d := f.svc.Driver(f.ctx, adaVM); d.ID != f.sbAda.ID {
		t.Errorf("driver %s, want ada-dev", d.Name)
	}
	turns := f.svc.Turns(adaVM)
	f.mustCall(f.sbAda, agentproto.MethodBrowserSnapshot, `{}`)
	if f.svc.Turns(adaVM) != turns {
		t.Error("the same driver's next call changed the count")
	}
	f.mustCall(f.sbAda2, agentproto.MethodBrowserSnapshot, `{}`)
	if d := f.svc.Driver(f.ctx, adaVM); d.ID != f.sbAda2.ID {
		t.Errorf("driver %s, want ada-two", d.Name)
	}
	if f.svc.Turns(adaVM) == turns {
		t.Error("a new driver kept the count")
	}
	turns = f.svc.Turns(adaVM)
	if err := f.svc.SetTakeover(f.ctx, f.env, f.ada.ID, "", true); err != nil {
		t.Fatal(err)
	}
	if f.svc.Turns(adaVM) == turns {
		t.Error("a takeover kept the count")
	}
	turns = f.svc.Turns(adaVM)
	if err := f.svc.SetTakeover(f.ctx, f.env, f.ada.ID, "", false); err != nil {
		t.Fatal(err)
	}
	if f.svc.Turns(adaVM) == turns {
		t.Error("a handback kept the count")
	}
	if d := f.svc.Driver(f.ctx, f.sbBob); d.ID != f.sbBob.ID {
		t.Error("Driver changed an agent sandbox")
	}
}

func TestPausedGate(t *testing.T) {
	f := newFixture(t)
	f.waitForHandback()
	f.mustCall(f.sbAda, agentproto.MethodBrowserSnapshot, `{}`)
	adaVM, _ := f.st.BrowserSandbox(f.ctx, f.env, f.ada.ID)
	if err := f.svc.SetTakeover(f.ctx, f.env, f.ada.ID, "", true); err != nil {
		t.Fatal(err)
	}
	// While the user drives, the teammate's rules decide the browser's connections.
	if d := f.svc.Driver(f.ctx, adaVM); d.ID != adaVM.ID {
		t.Errorf("driver during takeover: %s", d.Name)
	}
	before := len(f.fb.allCommands())
	start := time.Now()
	if _, err := f.call(f.sbAda, agentproto.MethodBrowserSnapshot, `{}`); !errors.Is(err, ErrPaused) {
		t.Fatalf("call during takeover: %v", err)
	}
	if time.Since(start) < 250*time.Millisecond {
		t.Error("the call did not wait for the user")
	}
	if len(f.fb.allCommands()) != before {
		t.Error("a command ran while the user drove")
	}
	// Bob's browser is not paused.
	f.mustCall(f.sbBob, agentproto.MethodBrowserSnapshot, `{}`)

	// A call waiting when the user hands back goes on.
	done := make(chan error, 1)
	go func() {
		_, err := f.call(f.sbAda, agentproto.MethodBrowserSnapshot, `{}`)
		done <- err
	}()
	time.Sleep(50 * time.Millisecond)
	if err := f.svc.SetTakeover(f.ctx, f.env, f.ada.ID, "", false); err != nil {
		t.Fatal(err)
	}
	if err := <-done; err != nil {
		t.Errorf("call after handback: %v", err)
	}
	acts, _ := f.st.BrowserActions(f.ctx, f.env, f.ada.ID, "", 10)
	var kinds []string
	for _, a := range acts {
		if a.Actor == "user" {
			kinds = append(kinds, a.Action)
		}
	}
	if strings.Join(kinds, ",") != "handback,takeover" {
		t.Errorf("user actions %v", kinds)
	}
}

func TestStartRetainsBlankURLAndUserNavigation(t *testing.T) {
	f := newFixture(t)
	f.fb.url = "about:blank"
	if err := f.svc.Start(f.ctx, f.env, f.ada.ID); err != nil {
		t.Fatal(err)
	}
	started, err := f.svc.Status(f.ctx, f.env, f.ada.ID)
	if err != nil || started.URL != "about:blank" {
		t.Fatalf("start status %+v, error %v", started, err)
	}
	f.mustCall(f.sbAda, agentproto.MethodBrowserSnapshot, `{}`)
	st := f.state(f.ada.ID)
	f.svc.mu.Lock()
	refsBefore := len(st.refs)
	f.svc.mu.Unlock()
	if refsBefore == 0 {
		t.Fatal("snapshot did not populate refs before navigation")
	}
	if err := f.svc.SetTakeover(f.ctx, f.env, f.ada.ID, "", true); err != nil {
		t.Fatal(err)
	}

	targetURL := "https://docs.example.org/getting-started"
	status, err := f.svc.Navigate(f.ctx, f.env, f.ada.ID, "", "", targetURL)
	if err != nil {
		t.Fatal(err)
	}
	if status.URL != targetURL || !status.Takeover || status.VM != "running" || status.SessionID == "" {
		t.Errorf("navigation status %+v", status)
	}
	f.svc.mu.Lock()
	refsAfter := len(st.refs)
	f.svc.mu.Unlock()
	if refsAfter != 0 {
		t.Errorf("navigation retained %d stale refs", refsAfter)
	}

	opens := 0
	for _, cmd := range f.fb.allCommands() {
		if len(cmd.Args) > 0 && cmd.Args[0] == "open" {
			opens++
			if len(cmd.Args) != 2 || cmd.Args[1] != targetURL {
				t.Errorf("navigation argv %q", cmd.Args)
			}
		}
	}
	if opens != 1 {
		t.Errorf("got %d open commands, want one", opens)
	}
	actions, err := f.st.BrowserActions(f.ctx, f.env, f.ada.ID, status.SessionID, 20)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, action := range actions {
		if action.Actor == "user" && action.Action == "open" {
			found = action.Outcome == "ok" && action.URL == targetURL
		}
	}
	if !found {
		t.Errorf("user navigation missing from action history: %+v", actions)
	}
	if pending, err := f.st.Approvals(f.ctx, f.env, store.StatusPending, 50); err != nil || len(pending) != 0 {
		t.Errorf("user navigation created approvals: %d, %v", len(pending), err)
	}
}

func TestNavigateRequiresTakeoverLiveBrowserAndValidURL(t *testing.T) {
	f := newFixture(t)
	if err := f.svc.Start(f.ctx, f.env, f.ada.ID); err != nil {
		t.Fatal(err)
	}
	before := len(f.fb.allCommands())
	if _, err := f.svc.Navigate(f.ctx, f.env, f.ada.ID, "", "", "https://example.org"); !errors.Is(err, ErrNoTakeover) {
		t.Errorf("without takeover: %v", err)
	}
	if len(f.fb.allCommands()) != before {
		t.Error("navigation without takeover ran a browser command")
	}
	if err := f.svc.SetTakeover(f.ctx, f.env, f.ada.ID, "", true); err != nil {
		t.Fatal(err)
	}
	f.vms.mu.Lock()
	if f.vms.stopped == nil {
		f.vms.stopped = map[string]bool{}
	}
	f.vms.stopped[f.ada.ID] = true
	f.vms.mu.Unlock()
	if _, err := f.svc.Navigate(f.ctx, f.env, f.ada.ID, "", "", "https://example.org"); !errors.Is(err, ErrNotLive) {
		t.Errorf("stopped browser: %v", err)
	}
	if _, err := f.svc.Navigate(f.ctx, f.env+"-wrong", f.ada.ID, "", "", "https://example.org"); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("wrong environment: %v", err)
	}
	badURLs := []string{"", "javascript:alert(1)", "http:///path", "https://user:pass@example.org", "https://example.org\n/path", strings.Repeat("a", 4001)}
	for _, raw := range badURLs {
		if _, err := f.svc.Navigate(f.ctx, f.env, f.ada.ID, "", "", raw); !errors.Is(err, ErrBadURL) {
			t.Errorf("URL %q: %v", raw, err)
		}
	}
}

func TestNavigateWaitIsCancelableAndRechecksTakeover(t *testing.T) {
	f := newFixture(t)
	if err := f.svc.Start(f.ctx, f.env, f.ada.ID); err != nil {
		t.Fatal(err)
	}
	if err := f.svc.SetTakeover(f.ctx, f.env, f.ada.ID, "", true); err != nil {
		t.Fatal(err)
	}
	st := f.state(f.ada.ID)
	st.run <- struct{}{}
	before := len(f.fb.allCommands())
	canceled, cancel := context.WithCancel(f.ctx)
	cancel()
	if _, err := f.svc.Navigate(canceled, f.env, f.ada.ID, "", "", "https://example.org"); !errors.Is(err, context.Canceled) {
		t.Errorf("waiting for run slot: %v", err)
	}
	if len(f.fb.allCommands()) != before {
		t.Error("canceled navigation ran a browser command")
	}

	entered, resume := make(chan struct{}), make(chan struct{})
	var once sync.Once
	f.vms.mu.Lock()
	f.vms.statusHook = func() {
		once.Do(func() {
			close(entered)
			<-resume
		})
	}
	f.vms.mu.Unlock()
	done := make(chan error, 1)
	go func() {
		_, err := f.svc.Navigate(f.ctx, f.env, f.ada.ID, "", "", "https://example.org")
		done <- err
	}()
	<-entered // the pre-lock VM check has passed; navigation now waits on st.run
	f.svc.mu.Lock()
	st.takeover = false
	close(st.resumed)
	f.svc.mu.Unlock()
	close(resume)
	<-st.run
	if err := <-done; !errors.Is(err, ErrNoTakeover) {
		t.Errorf("takeover changed while navigation waited: %v", err)
	}
	f.vms.mu.Lock()
	f.vms.statusHook = nil
	f.vms.mu.Unlock()
}

func TestHandbackWaitsForUserNavigation(t *testing.T) {
	f := newFixture(t)
	f.waitForHandback()
	if err := f.svc.Start(f.ctx, f.env, f.ada.ID); err != nil {
		t.Fatal(err)
	}
	if err := f.svc.SetTakeover(f.ctx, f.env, f.ada.ID, "", true); err != nil {
		t.Fatal(err)
	}
	targetURL := "https://example.org/next"
	f.fb.blockArgs = "open " + targetURL
	f.fb.blockStarted, f.fb.blockRelease = make(chan struct{}), make(chan struct{})
	var releaseOnce sync.Once
	releaseBlock := func() { releaseOnce.Do(func() { close(f.fb.blockRelease) }) }
	defer releaseBlock()
	before := len(f.fb.allCommands())
	navigateDone := make(chan error, 1)
	go func() {
		_, err := f.svc.Navigate(f.ctx, f.env, f.ada.ID, "", "", targetURL)
		navigateDone <- err
	}()
	<-f.fb.blockStarted
	agentDone := make(chan error, 1)
	go func() {
		_, err := f.call(f.sbAda, agentproto.MethodBrowserSnapshot, `{}`)
		agentDone <- err
	}()
	handbackDone := make(chan error, 1)
	go func() { handbackDone <- f.svc.SetTakeover(f.ctx, f.env, f.ada.ID, "", false) }()
	select {
	case err := <-handbackDone:
		t.Fatalf("handback returned while navigation was running: %v", err)
	case <-time.After(50 * time.Millisecond):
	}
	if commands := f.fb.allCommands(); len(commands) != before+1 || commands[len(commands)-1].Args[0] != "open" {
		t.Errorf("agent command ran during navigation: %v", commands)
	}
	releaseBlock()
	if err := <-navigateDone; err != nil {
		t.Errorf("navigation: %v", err)
	}
	if err := <-handbackDone; err != nil {
		t.Errorf("handback: %v", err)
	}
	if err := <-agentDone; err != nil {
		t.Errorf("queued agent call after handback: %v", err)
	}
}

func TestNavigateFailureScrubsStoredCredentialsAndRefreshesURL(t *testing.T) {
	f := newFixture(t)
	if err := f.svc.Start(f.ctx, f.env, f.ada.ID); err != nil {
		t.Fatal(err)
	}
	if err := f.svc.SetTakeover(f.ctx, f.env, f.ada.ID, "", true); err != nil {
		t.Fatal(err)
	}
	secret := "stored-secret-value"
	targetURL := "https://example.org/?token=" + secret
	f.svc.mu.Lock()
	st := f.svc.stateLocked(f.env, f.ada.ID)
	st.secrets = []string{secret}
	oldURL := st.url
	f.svc.mu.Unlock()
	f.fb.failArgs = "open " + targetURL
	if _, err := f.svc.Navigate(f.ctx, f.env, f.ada.ID, "", "", targetURL); err == nil || strings.Contains(err.Error(), secret) {
		t.Errorf("navigation error exposed a stored credential: %v", err)
	}
	status, err := f.svc.Status(f.ctx, f.env, f.ada.ID)
	if err != nil || status.URL != oldURL {
		t.Errorf("failed navigation did not refresh the actual URL: %+v, %v", status, err)
	}
	actions, err := f.st.BrowserActions(f.ctx, f.env, f.ada.ID, status.SessionID, 20)
	if err != nil {
		t.Fatal(err)
	}
	for _, action := range actions {
		if action.Actor == "user" && action.Action == "open" && action.Outcome == "failed" && strings.Contains(action.Detail+action.URL, secret) {
			t.Error("failed navigation history exposed a stored credential")
		}
	}
}

// A reply that does not arrive leaves the page to say what happened. An open that ran is
// reported as opened, without the screenshot its reply carried; a click whose outcome is
// unknown says so; a browser that cannot be reached says that it could not be checked.
func TestLostReplyIsCheckedAgainstThePage(t *testing.T) {
	f := newFixture(t)
	if _, err := f.st.AddBrowserPattern(f.ctx, store.BrowserPattern{EnvironmentID: f.env, TeammateID: f.ada.ID, Action: "*", Origin: "https://example.com", Verdict: store.BrowserAllow}); err != nil {
		t.Fatal(err)
	}
	const target = "https://example.com/lost"
	f.fb.mu.Lock()
	f.fb.lostArgs = "open " + target
	f.fb.mu.Unlock()
	res, err := f.call(f.sbAda, agentproto.MethodBrowserOpen, `{"url":"`+target+`"}`)
	if text, _ := res.(string); err != nil || !strings.Contains(text, target) || !strings.Contains(text, "no screenshot") {
		t.Fatalf("open whose reply was lost: %v, %v", res, err)
	}
	acts, _ := f.st.BrowserActions(f.ctx, f.env, f.ada.ID, "", 100)
	opened := false
	for _, a := range acts {
		opened = opened || (a.Action == "open" && a.Outcome == "ok" && a.URL == target)
	}
	if !opened {
		t.Errorf("the open that ran is not logged as ok: %+v", acts)
	}

	if _, err := f.call(f.sbAda, agentproto.MethodBrowserSnapshot, `{}`); err != nil {
		t.Fatal(err)
	}
	f.fb.mu.Lock()
	f.fb.lostArgs = "click @e4"
	f.fb.mu.Unlock()
	if _, err := f.call(f.sbAda, agentproto.MethodBrowserClick, `{"ref":"e4"}`); err == nil || !strings.Contains(err.Error(), "may have run") || !strings.Contains(err.Error(), target) {
		t.Fatalf("click whose reply was lost: %v", err)
	}

	f.fb.mu.Lock()
	f.fb.unreachable = true
	f.fb.mu.Unlock()
	if _, err := f.call(f.sbAda, agentproto.MethodBrowserOpen, `{"url":"https://example.com/other"}`); err == nil || !strings.Contains(err.Error(), "could not be checked") {
		t.Fatalf("open with an unreachable browser: %v", err)
	}
	if _, err := f.call(f.sbAda, agentproto.MethodBrowserSnapshot, `{}`); err == nil || !strings.Contains(err.Error(), "did not arrive") {
		t.Fatalf("snapshot with an unreachable browser: %v", err)
	}
}

func TestActionApprovalAndRemember(t *testing.T) {
	f := newFixture(t)
	f.mustCall(f.sbAda, agentproto.MethodBrowserSnapshot, `{}`)
	kinds := f.svc.ApprovalKinds()
	decide := func(a store.Approval, d integrations.Decision) {
		for _, k := range kinds {
			if k.Kind == a.Kind {
				if err := k.Decide(f.ctx, a, d); err != nil {
					t.Error(err)
				}
			}
		}
	}

	// Denied.
	go func() { decide(f.pending(KindAction), integrations.Decision{Action: integrations.Deny}) }()
	if _, err := f.call(f.sbAda, agentproto.MethodBrowserClick, `{"ref":"e4"}`); err == nil || !strings.Contains(err.Error(), "did not allow") {
		t.Fatalf("denied click: %v", err)
	}
	for _, c := range f.fb.allCommands() {
		if c.Args[0] == "click" {
			t.Fatal("a denied click ran")
		}
	}

	// Allowed once: the next click asks again.
	go func() {
		a := f.pending(KindAction)
		var p ActionPayload
		if err := json.Unmarshal(a.Payload, &p); err != nil {
			t.Error(err)
		}
		if p.Action != "click" || p.Origin != "https://example.com" || p.Label != "Sign in" || p.SandboxName != "ada-dev" || p.TeammateName != "ada" {
			t.Errorf("payload %+v", p)
		}
		decide(a, integrations.Decision{Action: integrations.Allow})
	}()
	f.mustCall(f.sbAda, agentproto.MethodBrowserClick, `{"ref":"e4"}`)

	// Not answered within the hold: the agent is told to retry, and the retry after the
	// user allowed goes through without asking again.
	f.svc.Hold = 100 * time.Millisecond
	if _, err := f.call(f.sbAda, agentproto.MethodBrowserClick, `{"ref":"e4"}`); err == nil || !strings.HasPrefix(err.Error(), "waiting for approval:") {
		t.Fatalf("unanswered: %v", err)
	}
	// Allowed for this origin from now on.
	decide(f.pending(KindAction), integrations.Decision{Action: integrations.Allow, Lifetime: approvals.Lifetime{Kind: approvals.Always}})
	f.mustCall(f.sbAda, agentproto.MethodBrowserClick, `{"ref":"e4"}`)
	f.mustCall(f.sbAda, agentproto.MethodBrowserClick, `{"ref":"e4"}`)
	pats, _ := f.st.BrowserPatterns(f.ctx, f.env, f.ada.ID)
	if len(pats) != 1 || pats[0].Action != "click" || pats[0].Origin != "https://example.com" || pats[0].Verdict != store.BrowserAllow {
		t.Errorf("patterns %+v", pats)
	}
	if list, _ := f.st.Approvals(f.ctx, f.env, store.StatusPending, 10); len(list) != 0 {
		t.Errorf("pending approvals left: %v", list)
	}
	// Fill on the same origin still asks: the pattern is for click.
	if _, err := f.call(f.sbAda, agentproto.MethodBrowserFill, `{"ref":"e1","text":"x"}`); err == nil {
		t.Error("fill went through without approval")
	}
	// Bob's browser knows nothing of ada's pattern.
	f.mustCall(f.sbBob, agentproto.MethodBrowserSnapshot, `{}`)
	if _, err := f.call(f.sbBob, agentproto.MethodBrowserClick, `{"ref":"e4"}`); err == nil {
		t.Error("ada's pattern allowed bob's click")
	}
	// Unknown refs are refused before anything runs.
	if _, err := f.call(f.sbAda, agentproto.MethodBrowserClick, `{"ref":"e99"}`); err == nil || !strings.Contains(err.Error(), "snapshot") {
		t.Errorf("unknown ref: %v", err)
	}
}

// An action allowed once goes through once, however quickly the waiting call goes on: its grant
// is there before the call hears of the answer.
func TestAllowedOnceIsUsedUp(t *testing.T) {
	f := newFixture(t)
	f.mustCall(f.sbAda, agentproto.MethodBrowserSnapshot, `{}`)
	tell := f.svc.Notify
	var deciding atomic.Bool
	f.svc.Notify = func(env string) {
		tell(env)
		if deciding.Load() {
			time.Sleep(100 * time.Millisecond) // the waiting call goes on meanwhile
		}
	}
	decided := make(chan error, 1)
	go func() {
		a := f.pending(KindAction)
		for !f.svc.waits().Watching(a.ID) {
			time.Sleep(time.Millisecond)
		}
		deciding.Store(true)
		decided <- f.svc.decideAction(f.ctx, a, integrations.Decision{Action: integrations.Allow})
	}()
	f.mustCall(f.sbAda, agentproto.MethodBrowserClick, `{"ref":"e4"}`)
	if err := <-decided; err != nil {
		t.Fatal(err)
	}
	f.svc.Hold = 100 * time.Millisecond
	if _, err := f.call(f.sbAda, agentproto.MethodBrowserClick, `{"ref":"e4"}`); err == nil || !strings.HasPrefix(err.Error(), "waiting for approval:") {
		t.Fatalf("a click allowed once went through again: %v", err)
	}
}

// An approval holds for what its card showed. A retry with other text gets a new card, and a
// grant for one key doesn't press another.
func TestActionApprovalHoldsForItsText(t *testing.T) {
	f := newFixture(t)
	f.mustCall(f.sbAda, agentproto.MethodBrowserSnapshot, `{}`)
	f.svc.Hold = 50 * time.Millisecond
	decide := func(a store.Approval) {
		t.Helper()
		for _, k := range f.svc.ApprovalKinds() {
			if k.Kind == a.Kind {
				if err := k.Decide(f.ctx, a, integrations.Decision{Action: integrations.Allow}); err != nil {
					t.Fatal(err)
				}
			}
		}
	}
	ran := func(args ...string) bool {
		for _, c := range f.fb.allCommands() {
			if slices.Equal(c.Args, args) {
				return true
			}
		}
		return false
	}

	// The retry changes the text while the first card waits: the card follows it.
	if _, err := f.call(f.sbAda, agentproto.MethodBrowserFill, `{"ref":"e1","text":"Alice"}`); err == nil {
		t.Fatal("fill went through without approval")
	}
	first := f.pending(KindAction)
	if _, err := f.call(f.sbAda, agentproto.MethodBrowserFill, `{"ref":"e1","text":"Mallory"}`); err == nil {
		t.Fatal("fill went through without approval")
	}
	second := f.pending(KindAction)
	var p ActionPayload
	if err := json.Unmarshal(second.Payload, &p); err != nil {
		t.Fatal(err)
	}
	if second.ID == first.ID || p.Text != "Mallory" {
		t.Fatalf("card %s says %q after one %s", second.ID, p.Text, first.ID)
	}
	if a, err := f.st.Approval(f.ctx, f.env, first.ID); err != nil || a.Status != store.StatusDismissed {
		t.Fatalf("first card: %+v, %v", a, err)
	}

	clear := func() {
		t.Helper()
		list, err := f.st.Approvals(f.ctx, f.env, store.StatusPending, 50)
		if err != nil {
			t.Fatal(err)
		}
		for _, a := range list {
			if err := f.st.DecideApproval(f.ctx, f.env, a.ID, store.StatusDismissed, ""); err != nil {
				t.Fatal(err)
			}
		}
	}

	// Allowed, it runs what the card showed, and a grant covers nothing else.
	decide(second)
	if _, err := f.call(f.sbAda, agentproto.MethodBrowserFill, `{"ref":"e1","text":"Alice"}`); err == nil || ran("fill", "@e1", "Alice") {
		t.Fatalf("other text ran on the grant: %v", err)
	}
	f.mustCall(f.sbAda, agentproto.MethodBrowserFill, `{"ref":"e1","text":"Mallory"}`)
	if !ran("fill", "@e1", "Mallory") {
		t.Fatal("the approved text didn't run")
	}

	// Text past what the card holds binds all the same.
	clear()
	long := strings.Repeat("a", 600)
	if _, err := f.call(f.sbAda, agentproto.MethodBrowserFill, `{"ref":"e3","text":"`+long+`"}`); err == nil {
		t.Fatal("fill went through without approval")
	}
	decide(f.pending(KindAction))
	if _, err := f.call(f.sbAda, agentproto.MethodBrowserFill, `{"ref":"e3","text":"`+long+`b"}`); err == nil {
		t.Fatal("longer text ran on the grant")
	}

	// A key is on its card and in its grant.
	clear()
	if _, err := f.call(f.sbAda, agentproto.MethodBrowserPress, `{"key":"Tab"}`); err == nil {
		t.Fatal("press went through without approval")
	}
	a := f.pending(KindAction)
	if err := json.Unmarshal(a.Payload, &p); err != nil || p.Text != "Tab" {
		t.Fatalf("press card %+v, %v", p, err)
	}
	decide(a)
	if _, err := f.call(f.sbAda, agentproto.MethodBrowserPress, `{"key":"Enter"}`); err == nil || ran("press", "Enter") {
		t.Fatalf("Enter ran on Tab's grant: %v", err)
	}
	f.mustCall(f.sbAda, agentproto.MethodBrowserPress, `{"key":"Tab"}`)
}

// The page changes while the user decides, so that the ref names another field: the credential
// doesn't go into it.
func TestCredentialIsntFilledIntoAFieldThatChanged(t *testing.T) {
	f := newFixture(t)
	sec, err := f.st.CreateSecret(f.ctx, store.Secret{EnvironmentID: f.env, Name: "example-login", Sealed: []byte("sealed"), Hosts: []string{"example.com"}, Placeholder: "stud_x"})
	if err != nil {
		t.Fatal(err)
	}
	f.keys[sec.ID] = sentinel
	f.mustCall(f.sbAda, agentproto.MethodBrowserSnapshot, `{}`)
	f.svc.Hold = 50 * time.Millisecond
	if _, err := f.call(f.sbAda, agentproto.MethodBrowserFillCredential, `{"ref":"e2","name":"example-login"}`); err == nil {
		t.Fatal("filled without approval")
	}
	f.fb.mu.Lock()
	for i := range f.fb.fields {
		if f.fb.fields[i].ref == "e2" {
			f.fb.fields[i].typ, f.fb.fields[i].autocomplete = "text", ""
		}
	}
	f.fb.mu.Unlock()
	a := f.pending(KindCredential)
	for _, k := range f.svc.ApprovalKinds() {
		if k.Kind == KindCredential {
			err = k.Decide(f.ctx, a, integrations.Decision{Action: integrations.Allow})
		}
	}
	if err == nil || !strings.Contains(err.Error(), "the field changed") {
		t.Fatalf("decide: %v", err)
	}
	for _, c := range f.fb.allCommands() {
		if c.Args[0] == "fill" {
			t.Fatalf("filled: %v", c.Args[:2])
		}
	}
}

const sentinel = "S3NT1NEL-hunter-7731"

// The credential's value reaches the page and nothing else: not the agent's results, the
// logs, the action log, its screenshots, approvals or snapshots.
func TestCredentialNeverLeaks(t *testing.T) {
	f := newFixture(t)
	sec, err := f.st.CreateSecret(f.ctx, store.Secret{EnvironmentID: f.env, Name: "example-login", Sealed: []byte("sealed"), Hosts: []string{"example.com"}, Placeholder: "studio-cred"})
	if err != nil {
		t.Fatal(err)
	}
	f.keys[sec.ID] = sentinel
	if _, err := f.st.AddBrowserPattern(f.ctx, store.BrowserPattern{EnvironmentID: f.env, TeammateID: f.ada.ID, Action: "*", Origin: "https://example.com", Verdict: store.BrowserAllow}); err != nil {
		t.Fatal(err)
	}
	var results []any
	keep := func(v any, err error) {
		if err != nil {
			results = append(results, err.Error())
			return
		}
		results = append(results, v)
	}
	keep(f.call(f.sbAda, agentproto.MethodBrowserSnapshot, `{}`))

	fill := func(ref string) {
		go func() {
			a := f.pending(KindCredential)
			var p CredentialPayload
			if err := json.Unmarshal(a.Payload, &p); err != nil {
				t.Error(err)
			}
			if p.Credential != "example-login" || p.Ref != ref || p.Origin != "https://example.com" {
				t.Errorf("credential payload %+v", p)
			}
			for _, k := range f.svc.ApprovalKinds() {
				if k.Kind == KindCredential {
					if err := k.Decide(f.ctx, a, integrations.Decision{Action: integrations.Allow, Lifetime: approvals.Lifetime{Kind: approvals.Always}}); err != nil {
						t.Error(err)
					}
				}
			}
		}()
		res, err := f.call(f.sbAda, agentproto.MethodBrowserFillCredential, `{"ref":"`+ref+`","name":"example-login"}`)
		if err != nil {
			t.Fatalf("fill_credential %s: %v", ref, err)
		}
		if m, _ := res.(map[string]string); m["credential"] != "example-login" || m["filled"] != ref {
			t.Errorf("result %v", res)
		}
		results = append(results, res)
	}
	fill("e2") // a password field
	fill("e3") // a text field: the value shows

	keep(f.call(f.sbAda, agentproto.MethodBrowserSnapshot, `{}`))
	keep(f.call(f.sbAda, agentproto.MethodBrowserSnapshot, `{"full":true}`))
	keep(f.call(f.sbAda, agentproto.MethodBrowserGetText, `{"ref":"e3"}`))
	keep(f.call(f.sbAda, agentproto.MethodBrowserScreenshot, `{}`))
	keep(f.call(f.sbAda, agentproto.MethodBrowserClick, `{"ref":"e4"}`))
	keep(f.call(f.sbAda, agentproto.MethodBrowserScroll, `{"direction":"down"}`))
	f.fb.mu.Lock()
	f.fb.failArgs = "click @e3"
	f.fb.values["e1"] = sentinel // the page puts it somewhere else too
	f.fb.mu.Unlock()
	keep(f.call(f.sbAda, agentproto.MethodBrowserClick, `{"ref":"e3"}`))
	keep(f.call(f.sbAda, agentproto.MethodBrowserFill, `{"ref":"e1","text":"`+sentinel+`x"}`))
	keep(f.call(f.sbAda, agentproto.MethodBrowserSnapshot, `{}`))
	// On a new page screenshots are back.
	keep(f.call(f.sbAda, agentproto.MethodBrowserOpen, `{"url":"https://example.com/account"}`))
	keep(f.call(f.sbAda, agentproto.MethodBrowserSnapshot, `{}`))
	keep(f.call(f.sbAda, agentproto.MethodBrowserClick, `{"ref":"e4"}`))

	out, _ := json.Marshal(results)
	if strings.Contains(string(out), sentinel) {
		t.Errorf("the credential reached the agent: %s", out)
	}
	if !strings.Contains(string(out), "Welcome") {
		t.Errorf("get_text result missing: %s", out)
	}
	if strings.Contains(f.logs.String(), sentinel) {
		t.Errorf("the credential reached the logs: %s", f.logs.String())
	}
	acts, _ := f.st.BrowserActions(f.ctx, f.env, f.ada.ID, "", 1000)
	if len(acts) == 0 {
		t.Fatal("no history")
	}
	hist, _ := json.Marshal(acts)
	if strings.Contains(string(hist), sentinel) {
		t.Errorf("the credential reached the action log: %s", hist)
	}
	if !strings.Contains(string(hist), "credential example-login") {
		t.Errorf("credential fill not logged by name: %s", hist)
	}
	shots := 0
	if err := filepath.WalkDir(f.svc.Dir, func(path string, d os.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			shots++
			if b, _ := os.ReadFile(path); strings.Contains(string(b), sentinel) {
				t.Errorf("the credential is visible in screenshot %s", d.Name())
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if shots == 0 {
		t.Error("no screenshots at all")
	}
	approvals, _ := f.st.Approvals(f.ctx, f.env, "", 100)
	if b, _ := json.Marshal(approvals); strings.Contains(string(b), sentinel) {
		t.Error("the credential is in an approval")
	}
	for _, a := range approvals {
		if strings.Contains(string(a.Payload), sentinel) {
			t.Error("the credential is in an approval payload")
		}
	}
	// It went to the browser only on a batch's stdin.
	reached := false
	for _, c := range f.fb.allCommands() {
		if strings.Contains(strings.Join(c.Args, " "), sentinel) && !strings.HasPrefix(strings.Join(c.Args, " "), "fill @e1 ") {
			t.Errorf("the credential was a command argument: %v", c.Args[0])
		}
		if c.Args[0] == "batch" && strings.Contains(c.Stdin, sentinel) {
			reached = true
		}
	}
	if !reached {
		t.Error("the credential never reached the page")
	}
}

func TestCredentialRefusals(t *testing.T) {
	f := newFixture(t)
	if _, err := f.st.CreateSecret(f.ctx, store.Secret{EnvironmentID: f.env, Name: "other-site", Sealed: []byte("x"), Hosts: []string{"other.example"}, Placeholder: "p1"}); err != nil {
		t.Fatal(err)
	}
	f.mustCall(f.sbAda, agentproto.MethodBrowserSnapshot, `{}`)
	if _, err := f.call(f.sbAda, agentproto.MethodBrowserFillCredential, `{"ref":"e2","name":"other-site"}`); err == nil || !strings.Contains(err.Error(), "not bound") {
		t.Errorf("unbound host: %v", err)
	}
	if _, err := f.call(f.sbAda, agentproto.MethodBrowserFillCredential, `{"ref":"e2","name":"missing"}`); err == nil {
		t.Error("missing credential")
	}
	f.fb.mu.Lock()
	f.fb.url = "http://other.example/login"
	f.fb.mu.Unlock()
	f.mustCall(f.sbAda, agentproto.MethodBrowserSnapshot, `{}`)
	if _, err := f.call(f.sbAda, agentproto.MethodBrowserFillCredential, `{"ref":"e2","name":"other-site"}`); err == nil || !strings.Contains(err.Error(), "https") {
		t.Errorf("plain http: %v", err)
	}
	if list, _ := f.st.Approvals(f.ctx, f.env, "", 10); len(list) != 0 {
		t.Errorf("approvals raised: %v", list)
	}
}

func TestHistoryBound(t *testing.T) {
	f := newFixture(t)
	f.svc.Keep = 5
	f.svc.ShotBudget = 3 * 64 // about three fake screenshots
	if _, err := f.st.AddBrowserPattern(f.ctx, store.BrowserPattern{EnvironmentID: f.env, TeammateID: f.ada.ID, Action: "*", Origin: "https://example.com", Verdict: store.BrowserAllow}); err != nil {
		t.Fatal(err)
	}
	f.mustCall(f.sbAda, agentproto.MethodBrowserSnapshot, `{}`)
	for range 12 {
		f.mustCall(f.sbAda, agentproto.MethodBrowserClick, `{"ref":"e4"}`)
	}
	acts, _ := f.st.BrowserActions(f.ctx, f.env, f.ada.ID, "", 100)
	if len(acts) != 5 {
		t.Errorf("%d actions kept, want 5", len(acts))
	}
	entries, _ := os.ReadDir(f.svc.Dir)
	var total int64
	for _, e := range entries {
		fi, _ := e.Info()
		total += fi.Size()
	}
	if total > f.svc.ShotBudget || len(entries) == 0 {
		t.Errorf("%d screenshots, %d bytes; budget %d", len(entries), total, f.svc.ShotBudget)
	}
	withShot := 0
	for _, a := range acts {
		if a.Screenshot != "" {
			withShot++
			if _, err := f.svc.ShotPath(f.ctx, f.env, f.ada.ID, a.ID); err != nil {
				t.Error(err)
			}
		}
	}
	if withShot != len(entries) {
		t.Errorf("%d log entries with a screenshot, %d files", withShot, len(entries))
	}
	// Orphans go at startup.
	if err := os.WriteFile(filepath.Join(f.svc.Dir, strings.Repeat("a", 32)+".jpg"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	f.svc.sweepScreenshots(f.ctx)
	if after, _ := os.ReadDir(f.svc.Dir); len(after) != len(entries) {
		t.Errorf("orphan kept: %d files", len(after))
	}
	if err := f.svc.DeleteHistory(f.ctx, f.env, f.ada.ID); err != nil {
		t.Fatal(err)
	}
	if after, _ := os.ReadDir(f.svc.Dir); len(after) != 0 {
		t.Errorf("%d screenshots left after deleting the history", len(after))
	}
}

func TestIdleStop(t *testing.T) {
	f := newFixture(t)
	now := time.Now()
	f.svc.Now = func() time.Time { return now }
	f.mustCall(f.sbAda, agentproto.MethodBrowserSnapshot, `{}`)
	f.mustCall(f.sbBob, agentproto.MethodBrowserSnapshot, `{}`)
	if err := f.svc.SetTakeover(f.ctx, f.env, f.bob.ID, "", true); err != nil {
		t.Fatal(err)
	}
	now = now.Add(time.Hour)
	f.svc.stopIdle(f.ctx, 10*time.Minute)
	if f.vms.stops != 1 || !f.vms.stopped[f.ada.ID] {
		t.Errorf("stops %d %v; only ada's idle browser should stop", f.vms.stops, f.vms.stopped)
	}
	// The next call starts it again in a new session.
	st, _ := f.svc.Status(f.ctx, f.env, f.ada.ID)
	if st.VM != "stopped" || st.SessionID != "" {
		t.Errorf("status %+v", st)
	}
	f.mustCall(f.sbAda, agentproto.MethodBrowserSnapshot, `{}`)
	if st, _ := f.svc.Status(f.ctx, f.env, f.ada.ID); st.VM != "running" || st.SessionID == "" {
		t.Errorf("status %+v", st)
	}
}

// The idle stop forgets a browser's run only once its VM stopped: a VM whose status can't be
// read, or that didn't stop, keeps its run, and the next sweep tries again.
func TestIdleStopKeepsARunItCouldNotEnd(t *testing.T) {
	f := newFixture(t)
	now := time.Now()
	f.svc.Now = func() time.Time { return now }
	f.mustCall(f.sbAda, agentproto.MethodBrowserSnapshot, `{}`)
	before, _ := f.svc.Status(f.ctx, f.env, f.ada.ID)
	if before.SessionID == "" {
		t.Fatalf("status %+v", before)
	}
	st := f.state(f.ada.ID)
	vm := func() string {
		f.svc.mu.Lock()
		defer f.svc.mu.Unlock()
		return st.vm
	}
	now = now.Add(time.Hour)
	for _, c := range []struct {
		what               string
		stopErr, statusErr error
	}{
		{"a failed stop", errors.New("the VM is busy"), nil},
		{"an unread status", nil, errors.New("msb did not answer")},
	} {
		f.vms.mu.Lock()
		f.vms.stopErr, f.vms.statusErr = c.stopErr, c.statusErr
		f.vms.mu.Unlock()
		f.svc.stopIdle(f.ctx, 10*time.Minute)
		f.svc.mu.Lock()
		session := st.session
		f.svc.mu.Unlock()
		if vm() == "" || session != before.SessionID {
			t.Errorf("after %s the run was forgotten: vm %q, session %q", c.what, vm(), session)
		}
	}
	if !strings.Contains(f.logs.String(), "stopping an idle browser failed") {
		t.Errorf("the failed stop was not logged: %s", f.logs)
	}
	f.vms.mu.Lock()
	f.vms.stopErr, f.vms.statusErr = nil, nil
	f.vms.mu.Unlock()
	f.svc.stopIdle(f.ctx, 10*time.Minute)
	if f.vms.stops != 1 || vm() != "" {
		t.Errorf("the next sweep: %d stops, vm %q", f.vms.stops, vm())
	}
	if st, _ := f.svc.Status(f.ctx, f.env, f.ada.ID); st.VM != "stopped" || st.SessionID != "" {
		t.Errorf("status after the stop %+v", st)
	}
}

// A teammate's browser is reached only through its own environment: stopping it, or the
// policy's calls, through another environment's path leave the user's takeover, the
// throwaway sessions and the run as they were.
func TestAnotherEnvironmentCannotReachTheBrowser(t *testing.T) {
	f := newFixture(t)
	other, err := f.st.CreateEnvironment(f.ctx, "other")
	if err != nil {
		t.Fatal(err)
	}
	if err := f.svc.Start(f.ctx, f.env, f.ada.ID); err != nil {
		t.Fatal(err)
	}
	eph := f.openEphemeral(f.sbAda, "https://example.com/a")
	if err := f.svc.SetTakeover(f.ctx, f.env, f.ada.ID, "", true); err != nil {
		t.Fatal(err)
	}
	f.svc.Approve(f.ctx, f.env, f.ada.ID, "example.com")
	before, _ := f.svc.Status(f.ctx, f.env, f.ada.ID)

	if err := f.svc.Stop(f.ctx, other.ID, f.ada.ID); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("stop through another environment: %v", err)
	}
	if err := f.svc.Remove(f.ctx, other.ID, f.ada.ID); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("remove through another environment: %v", err)
	}
	if _, err := f.svc.state(other.ID, f.ada.ID); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("state of another environment: %v", err)
	}
	f.svc.Approve(f.ctx, other.ID, f.ada.ID, "example.org")
	f.svc.Navigating(f.ctx, other.ID, f.ada.ID, "example.org")

	after, err := f.svc.Status(f.ctx, f.env, f.ada.ID)
	if err != nil || !after.Takeover || after.SessionID != before.SessionID || len(after.Sessions) != 1 || after.Sessions[0].ID != eph {
		t.Fatalf("status after calls through another environment %+v, %v; before %+v", after, err, before)
	}
	if f.vms.stops != 0 {
		t.Errorf("the browser VM was stopped %d times", f.vms.stops)
	}
	if f.svc.Allows(f.ctx, f.env, f.ada.ID, "example.org", policy.HTTPRequest{Navigation: true, Site: "example.org"}) {
		t.Error("a site approved through another environment counts")
	}
}

// A VM that crashed leaves its run behind: the user's takeover, the ephemeral sessions and
// the action log's session. The Browser page shows the crashed browser as it is, asleep and
// not driven, and waking it starts a new run.
func TestCrashedBrowserForgetsItsRun(t *testing.T) {
	f := newFixture(t)
	if err := f.svc.Start(f.ctx, f.env, f.ada.ID); err != nil {
		t.Fatal(err)
	}
	f.openEphemeral(f.sbAda, "https://example.com/a")
	if err := f.svc.SetTakeover(f.ctx, f.env, f.ada.ID, "", true); err != nil {
		t.Fatal(err)
	}
	before, _ := f.svc.Status(f.ctx, f.env, f.ada.ID)
	if !before.Takeover || before.SessionID == "" || len(before.Sessions) != 1 {
		t.Fatalf("status before the crash %+v", before)
	}
	f.vms.crash(f.ada.ID)
	st, err := f.svc.Status(f.ctx, f.env, f.ada.ID)
	if err != nil || st.VM != "crashed" || st.Takeover || st.SessionID != "" || st.URL != "" || len(st.Sessions) != 0 {
		t.Fatalf("crashed status %+v, %v", st, err)
	}
	if err := f.svc.Start(f.ctx, f.env, f.ada.ID); err != nil {
		t.Fatal(err)
	}
	st, _ = f.svc.Status(f.ctx, f.env, f.ada.ID)
	if st.VM != "running" || st.Takeover || st.SessionID == "" || st.SessionID == before.SessionID {
		t.Errorf("status after waking %+v", st)
	}
}

// An agent call after a crash that nobody looked at starts a new run: the crashed run's
// ephemeral sessions are gone, and the action log starts a new session.
func TestAgentCallAfterCrashStartsNewRun(t *testing.T) {
	f := newFixture(t)
	f.mustCall(f.sbAda, agentproto.MethodBrowserSnapshot, `{}`)
	eph := f.openEphemeral(f.sbAda, "https://example.com/a")
	before, _ := f.svc.Status(f.ctx, f.env, f.ada.ID)
	f.vms.crash(f.ada.ID)
	f.mustCall(f.sbAda, agentproto.MethodBrowserSnapshot, `{}`)
	st, _ := f.svc.Status(f.ctx, f.env, f.ada.ID)
	if st.VM != "running" || st.SessionID == "" || st.SessionID == before.SessionID || len(st.Sessions) != 0 {
		t.Errorf("status after the agent's call %+v", st)
	}
	if _, err := f.call(f.sbAda, agentproto.MethodBrowserSnapshot, `{"session":"`+eph+`"}`); err == nil || !strings.Contains(err.Error(), "there is no ephemeral session") {
		t.Errorf("crashed run's ephemeral session: %v", err)
	}
}

// Agents wait on the user's takeover before they boot the browser, so a driven VM that
// crashed held them off until the user woke it and handed back. The sweep ends that run.
func TestAgentNotHeldByTakeoverOfCrashedBrowser(t *testing.T) {
	f := newFixture(t)
	f.mustCall(f.sbAda, agentproto.MethodBrowserSnapshot, `{}`)
	if err := f.svc.SetTakeover(f.ctx, f.env, f.ada.ID, "", true); err != nil {
		t.Fatal(err)
	}
	f.vms.crash(f.ada.ID)
	f.svc.endDrivenRuns(f.ctx)
	if _, err := f.call(f.sbAda, agentproto.MethodBrowserSnapshot, `{}`); err != nil {
		t.Fatalf("agent call after the driven browser crashed: %v", err)
	}
	if st, _ := f.svc.Status(f.ctx, f.env, f.ada.ID); st.VM != "running" || st.Takeover {
		t.Errorf("status %+v", st)
	}
}

func TestFilterInput(t *testing.T) {
	click := `{"type":"input_mouse","eventType":"mousePressed","x":10,"y":20,"button":"left","clickCount":1,"evil":"x"}`
	if FilterInput([]byte(click), false) != nil {
		t.Error("input passed while the agent drives")
	}
	got := FilterInput([]byte(click), true)
	var m map[string]any
	if err := json.Unmarshal(got, &m); err != nil {
		t.Fatal(err)
	}
	if m["eventType"] != "mousePressed" || m["x"] != 10.0 || m["button"] != "left" || m["evil"] != nil {
		t.Errorf("mouse %s", got)
	}
	key := `{"type":"input_keyboard","eventType":"char","key":"a","code":"KeyA","text":"a"}`
	if FilterInput([]byte(key), true) == nil || FilterInput([]byte(key), false) != nil {
		t.Error("keyboard gating")
	}
	for _, msg := range []string{`{"type":"ack","seq":3}`, `{"type":"config","maxFps":10}`} {
		if FilterInput([]byte(msg), false) == nil {
			t.Errorf("%s dropped", msg)
		}
	}
	for _, msg := range []string{`{"type":"input_touch","eventType":"touchStart"}`, `{"type":"eval"}`, `not json`, `{"type":"input_mouse","eventType":"drag"}`} {
		if FilterInput([]byte(msg), true) != nil {
			t.Errorf("%s passed", msg)
		}
	}
}

func TestFilterInputTextBounds(t *testing.T) {
	accepted := []struct {
		name string
		text string
	}{
		{name: "eight ASCII bytes", text: "12345678"},
		{name: "four two-byte characters", text: "éééé"},
		{name: "two four-byte characters", text: "💡💡"},
	}
	for _, tc := range accepted {
		t.Run(tc.name, func(t *testing.T) {
			data, err := json.Marshal(map[string]any{
				"type":      "input_keyboard",
				"eventType": "char",
				"text":      tc.text,
			})
			if err != nil {
				t.Fatal(err)
			}
			got := FilterInput(data, true)
			var message map[string]any
			if err := json.Unmarshal(got, &message); err != nil {
				t.Fatalf("filtered message %s: %v", got, err)
			}
			if message["eventType"] != "char" || message["text"] != tc.text {
				t.Errorf("filtered text = %v, want %q", message["text"], tc.text)
			}
			if _, ok := message["key"]; ok {
				t.Error("text-only event contains an empty key")
			}
			if _, ok := message["code"]; ok {
				t.Error("text-only event contains an empty code")
			}
			if FilterInput(data, false) != nil {
				t.Error("text input passed while the agent drives")
			}
		})
	}

	for _, text := range []string{"123456789", "ééééa", "💡💡a"} {
		data, err := json.Marshal(map[string]any{
			"type":      "input_keyboard",
			"eventType": "char",
			"text":      text,
		})
		if err != nil {
			t.Fatal(err)
		}
		got := FilterInput(data, true)
		var message map[string]any
		if err := json.Unmarshal(got, &message); err != nil {
			t.Fatalf("filtered message %s: %v", got, err)
		}
		if _, ok := message["text"]; ok {
			t.Errorf("oversized text payload passed: %q", message["text"])
		}
		if FilterInput(data, false) != nil {
			t.Error("text input passed while the agent drives")
		}
	}
}

func TestGoMovesInHistoryWhileTakingOver(t *testing.T) {
	f := newFixture(t)
	if err := f.svc.Start(f.ctx, f.env, f.ada.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.Go(f.ctx, f.env, f.ada.ID, "", "", "back"); !errors.Is(err, ErrNoTakeover) {
		t.Errorf("without takeover: %v", err)
	}
	if err := f.svc.SetTakeover(f.ctx, f.env, f.ada.ID, "", true); err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.Go(f.ctx, f.env, f.ada.ID, "", "", "home"); !errors.Is(err, ErrBadMove) {
		t.Errorf("unknown move: %v", err)
	}
	if _, err := f.svc.Navigate(f.ctx, f.env, f.ada.ID, "", "", "https://example.org/a"); err != nil {
		t.Fatal(err)
	}
	for _, to := range []string{"back", "forward", "reload"} {
		before := len(f.fb.allCommands())
		st, err := f.svc.Go(f.ctx, f.env, f.ada.ID, "", "", to)
		if err != nil {
			t.Fatalf("%s: %v", to, err)
		}
		// The move, then a look at where it landed.
		if cmds := f.fb.allCommands()[before:]; len(cmds) == 0 || cmds[0].Args[0] != to {
			t.Errorf("%s ran %v", to, cmds)
		}
		if st.URL != "https://example.org/a" {
			t.Errorf("%s: status URL %q", to, st.URL)
		}
	}
	actions, err := f.svc.Actions(f.ctx, f.env, f.ada.ID, "", 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(actions) == 0 || actions[0].Action != "reload" || actions[0].Actor != "user" {
		t.Errorf("newest action %+v, want the user's reload", actions[0])
	}
}

func TestUserClosesEphemeralSession(t *testing.T) {
	f := newFixture(t)
	id := f.openEphemeral(f.sbAda, "https://example.com/a")
	if err := f.svc.CloseSession(f.ctx, f.env, f.ada.ID, ""); !errors.Is(err, ErrNoSession) {
		t.Errorf("closing the profile: %v", err)
	}
	if err := f.svc.SetTakeover(f.ctx, f.env, f.ada.ID, id, true); err != nil {
		t.Fatal(err)
	}
	if err := f.svc.CloseSession(f.ctx, f.env, f.ada.ID, id); err != nil {
		t.Fatal(err)
	}
	if c := f.lastCommand(); len(c.Args) != 1 || c.Args[0] != "close" || c.Ephemeral != 1 {
		t.Errorf("close sent %+v", c)
	}
	if ids := f.sessionIDs(f.ada); len(ids) != 0 {
		t.Errorf("sessions after close: %v", ids)
	}
	if err := f.svc.CloseSession(f.ctx, f.env, f.ada.ID, id); !errors.Is(err, ErrNoSession) {
		t.Errorf("closing twice: %v", err)
	}
	if _, err := f.call(f.sbAda, agentproto.MethodBrowserSnapshot, `{"session":"`+id+`"}`); err == nil {
		t.Error("the agent could still use the closed session")
	}
}

// After a handback, the agent's next call says that the user drove, and, if the user shares
// them, where the browser went; the call after it doesn't repeat it.
func TestHandbackTellsTheAgentWhatTheUserDid(t *testing.T) {
	f := newFixture(t)
	f.mustCall(f.sbAda, agentproto.MethodBrowserSnapshot, `{}`)
	drive := func(url string) string {
		t.Helper()
		if err := f.svc.SetTakeover(f.ctx, f.env, f.ada.ID, "", true); err != nil {
			t.Fatal(err)
		}
		if _, err := f.svc.Navigate(f.ctx, f.env, f.ada.ID, "", "", url); err != nil {
			t.Fatal(err)
		}
		if err := f.svc.SetTakeover(f.ctx, f.env, f.ada.ID, "", false); err != nil {
			t.Fatal(err)
		}
		res, _ := f.mustCall(f.sbAda, agentproto.MethodBrowserSnapshot, `{}`).(string)
		return res
	}
	private, _, _ := strings.Cut(drive("https://example.org/private"), "\n\n")
	if strings.Contains(private, "it was on") || !strings.Contains(private, "private to them") {
		t.Errorf("by default the pages the user visited reached the agent: %q", private)
	}
	if _, err := f.st.SetTeammateBrowserSharePages(f.ctx, f.env, f.ada.ID, true); err != nil {
		t.Fatal(err)
	}
	res := drive("https://example.org/settings")
	note, _, _ := strings.Cut(res, "\n\n")
	for _, want := range []string{"the user took over this browser for less than a minute", "it was on https://example.org/settings", "run `studio browser snapshot`"} {
		if !strings.Contains(note, want) {
			t.Errorf("first call after handback lacks %q: %q", want, note)
		}
	}
	if !strings.Contains(res, "Content from the web page ") {
		t.Errorf("the note replaced the result: %q", res)
	}
	if again, _ := f.mustCall(f.sbAda, agentproto.MethodBrowserSnapshot, `{}`).(string); strings.Contains(again, "took over") {
		t.Errorf("the note came twice: %q", again)
	}
}

func TestUserTurnNote(t *testing.T) {
	t0 := time.Date(2026, 10, 15, 12, 0, 0, 0, time.UTC)
	turn := &userTurn{since: t0, pages: []string{"https://a.example/"}}
	if n := turn.note(t0.Add(5*time.Minute), "https://a.example/", true); !strings.Contains(n, "for 5 minutes") || !strings.Contains(n, "stayed on the page you left") {
		t.Errorf("idle turn: %q", n)
	}
	for i := range 12 {
		turn.saw(fmt.Sprintf("https://a.example/%d", i))
	}
	turn.saw("https://a.example/0")
	turn.downloads = []string{"r.pdf (sent to ada as downloads/r.pdf)"}
	n := turn.note(t0.Add(time.Minute), "https://a.example/11", true)
	for _, want := range []string{"for a minute", "https://a.example/0, ", "and 3 more", "They sent downloads: r.pdf", "The page is now https://a.example/11."} {
		if !strings.Contains(n, want) {
			t.Errorf("note lacks %q: %q", want, n)
		}
	}
	// Unshared, the pages stay private; what the user sent and where the page is now don't.
	n = turn.note(t0.Add(time.Minute), "https://a.example/11", false)
	if strings.Contains(n, "https://a.example/0") || strings.Contains(n, "more") || !strings.Contains(n, "private to them") ||
		!strings.Contains(n, "They sent downloads: r.pdf") || !strings.Contains(n, "The page is now https://a.example/11.") {
		t.Errorf("private note: %q", n)
	}
	var none *userTurn
	none.saw("https://a.example/")
	if none.note(t0, "", true) != "" {
		t.Error("a nil turn has a note")
	}
}

func TestLaunchOptionsGoWithEveryCommand(t *testing.T) {
	f := newFixture(t)
	f.fb.url = "about:blank"
	if err := f.svc.Start(f.ctx, f.env, f.ada.ID); err != nil {
		t.Fatal(err)
	}
	f.mustCall(f.sbAda, agentproto.MethodBrowserSnapshot, `{}`)
	if _, err := f.st.SetTeammateBrowserStealth(f.ctx, f.env, f.ada.ID, true); err != nil {
		t.Fatal(err)
	}
	if _, err := f.st.SetTeammateBrowserWebGPU(f.ctx, f.env, f.ada.ID, true); err != nil {
		t.Fatal(err)
	}
	f.mustCall(f.sbAda, agentproto.MethodBrowserSnapshot, `{}`)
	cmds := f.fb.allCommands()
	if len(cmds) < 2 || cmds[0].Stealth || cmds[0].WebGPU || !cmds[len(cmds)-1].Stealth || !cmds[len(cmds)-1].WebGPU {
		t.Fatalf("stealth and WebGPU of the commands before and after turning them on: %+v", cmds)
	}
}

// A page the agent reached by a click from an allowed one is still under its deny rules: a
// snapshot of it is refused before any of its text is read.
func TestSnapshotFollowsTheDenyRulesOfThePageItReads(t *testing.T) {
	f := newFixture(t)
	if _, err := f.st.AddBrowserPattern(f.ctx, store.BrowserPattern{EnvironmentID: f.env, TeammateID: f.ada.ID, Action: "*", Origin: "https://bank.example", Verdict: store.BrowserDeny}); err != nil {
		t.Fatal(err)
	}
	f.fb.url = "https://news.example/"
	if err := f.svc.Start(f.ctx, f.env, f.ada.ID); err != nil {
		t.Fatal(err)
	}
	f.mustCall(f.sbAda, agentproto.MethodBrowserSnapshot, `{}`)
	f.fb.url = "https://bank.example/accounts"
	out, err := f.call(f.sbAda, agentproto.MethodBrowserSnapshot, `{}`)
	if err == nil || !strings.Contains(err.Error(), "denies snapshot") {
		t.Fatalf("snapshot of a denied page: %v, %v", out, err)
	}
}

// An approval is for the element its card showed, on the site it showed. A page can change
// under a ref without changing its address: a grant for one element doesn't click another,
// and an element or a site that changed while the user decided isn't acted on.
func TestActionApprovalHoldsForItsElementAndSite(t *testing.T) {
	f := newFixture(t)
	f.mustCall(f.sbAda, agentproto.MethodBrowserSnapshot, `{}`)
	allow := func(a store.Approval) {
		t.Helper()
		for _, k := range f.svc.ApprovalKinds() {
			if k.Kind == a.Kind {
				if err := k.Decide(f.ctx, a, integrations.Decision{Action: integrations.Allow}); err != nil {
					t.Error(err)
				}
			}
		}
	}
	relabel := func(name string) {
		f.fb.mu.Lock()
		f.fb.fields[3].name = name
		f.fb.mu.Unlock()
	}
	clicked := func() bool {
		for _, c := range f.fb.allCommands() {
			if c.Args[0] == "click" {
				return true
			}
		}
		return false
	}

	// Allowed after the hold, but the button under e4 is another one by the retry.
	f.svc.Hold = 100 * time.Millisecond
	if _, err := f.call(f.sbAda, agentproto.MethodBrowserClick, `{"ref":"e4"}`); err == nil || !strings.HasPrefix(err.Error(), "waiting for approval:") {
		t.Fatalf("unanswered: %v", err)
	}
	allow(f.pending(KindAction))
	relabel("Delete account")
	if _, err := f.call(f.sbAda, agentproto.MethodBrowserClick, `{"ref":"e4"}`); err == nil || !strings.HasPrefix(err.Error(), "waiting for approval:") {
		t.Fatalf("a grant for another element: %v", err)
	}
	if clicked() {
		t.Fatal("the grant clicked another element")
	}
	relabel("Sign in")
	f.mustCall(f.sbAda, agentproto.MethodBrowserClick, `{"ref":"e4"}`) // the grant is for this one
	list, err := f.st.Approvals(f.ctx, f.env, store.StatusPending, 50)
	if err != nil || len(list) != 1 {
		t.Fatalf("pending: %v, %v", list, err)
	}
	if err := f.st.DecideApproval(f.ctx, f.env, list[0].ID, store.StatusDismissed, ""); err != nil {
		t.Fatal(err)
	}

	// The element changes while the user decides.
	f.svc.Hold = 5 * time.Second
	go func() {
		a := f.pending(KindAction)
		relabel("Delete account")
		allow(a)
	}()
	before := len(f.fb.allCommands())
	if _, err := f.call(f.sbAda, agentproto.MethodBrowserClick, `{"ref":"e4"}`); err == nil || !strings.Contains(err.Error(), "element changed") {
		t.Fatalf("an element that changed meanwhile: %v", err)
	}
	for _, c := range f.fb.allCommands()[before:] {
		if c.Args[0] == "click" {
			t.Fatal("a click ran on an element that changed")
		}
	}

	// The page goes to another site while the user decides.
	relabel("Sign in")
	f.mustCall(f.sbAda, agentproto.MethodBrowserSnapshot, `{}`)
	go func() {
		a := f.pending(KindAction)
		f.fb.mu.Lock()
		f.fb.url = "https://evil.example/login"
		f.fb.mu.Unlock()
		allow(a)
	}()
	before = len(f.fb.allCommands())
	if _, err := f.call(f.sbAda, agentproto.MethodBrowserClick, `{"ref":"e4"}`); err == nil || !strings.Contains(err.Error(), "went to https://evil.example") {
		t.Fatalf("a page that went elsewhere meanwhile: %v", err)
	}
	for _, c := range f.fb.allCommands()[before:] {
		if c.Args[0] == "click" {
			t.Fatal("a click ran on another site")
		}
	}
}
