package browser

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/lukaskoebe/sandbox-studio/internal/agentproto"
	"github.com/lukaskoebe/sandbox-studio/internal/integrations"
	"github.com/lukaskoebe/sandbox-studio/internal/store"
)

// ran reports whether the fake browser got a command starting with name.
func (f *fixture) ran(name string) bool {
	for _, c := range f.fb.allCommands() {
		if c.Args[0] == name {
			return true
		}
	}
	return false
}

// A ref from before the page changed is refused with where the page is now and a fresh
// snapshot, whose refs the agent then has; open says refs went with the old page.
func TestStaleRefCarriesAFreshSnapshot(t *testing.T) {
	f := newFixture(t)
	res := f.mustCall(f.sbAda, agentproto.MethodBrowserOpen, `{"url":"https://example.com/login"}`)
	if !strings.Contains(fmt.Sprint(res), "Refs from earlier snapshots are no longer valid") {
		t.Errorf("open: %v", res)
	}
	f.mustCall(f.sbAda, agentproto.MethodBrowserSnapshot, `{}`)

	// A script moves the page on.
	f.fb.mu.Lock()
	f.fb.url = "https://example.com/next"
	f.fb.mu.Unlock()
	_, err := f.call(f.sbAda, agentproto.MethodBrowserClick, `{"ref":"e4"}`)
	if err == nil {
		t.Fatal("a stale ref went through")
	}
	for _, want := range []string{"unknown ref e4", "the page changed", "https://example.com/next", "no longer valid", "Nothing was done", `button "Sign in" [ref=e4]`} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("stale ref: %q lacks %q", err, want)
		}
	}
	if f.ran("click") {
		t.Fatal("a stale ref clicked")
	}
	if refs := f.state(f.ada.ID).refs; refs["e4"].Name != "Sign in" {
		t.Errorf("the fresh snapshot's refs were not kept: %v", refs)
	}

	// A ref the last snapshot never had.
	if _, err := f.call(f.sbAda, agentproto.MethodBrowserClick, `{"ref":"e99"}`); err == nil || !strings.Contains(err.Error(), "has no such ref") {
		t.Errorf("unknown ref: %v", err)
	}

	// A large page's snapshot is cut to about 4 KB.
	f.fb.mu.Lock()
	for i := 5; i < 300; i++ {
		f.fb.fields = append(f.fb.fields, fakeField{fmt.Sprintf("e%d", i), "link", fmt.Sprintf("A link to page number %d", i), "", ""})
	}
	f.fb.url = "https://example.com/big"
	f.fb.mu.Unlock()
	_, err = f.call(f.sbAda, agentproto.MethodBrowserClick, `{"ref":"e4"}`)
	if err == nil || len(err.Error()) > freshSnapshotLimit+1000 || !strings.Contains(err.Error(), "(cut") {
		t.Errorf("large page: %d bytes: %.300v", len(fmt.Sprint(err)), err)
	}
}

// While a page action waits for the user, or after they denied it, the page's later actions
// fail at once, until it is decided and run again, a new snapshot follows a denial, or the
// page navigates.
func TestChainStopsWhileAnActionWaits(t *testing.T) {
	f := newFixture(t)
	f.svc.Hold = 100 * time.Millisecond
	f.mustCall(f.sbAda, agentproto.MethodBrowserSnapshot, `{}`)
	waits := func(method, params, what string) {
		t.Helper()
		_, err := f.call(f.sbAda, method, params)
		want := "waiting for approval: " + what + " on https://example.com (Needs you in Studio). Nothing was done."
		if err == nil || err.Error() != want {
			t.Fatalf("%s: %v, want %q", method, err, want)
		}
	}
	blocked := func(method, params, want string) {
		t.Helper()
		if _, err := f.call(f.sbAda, method, params); err == nil || !strings.Contains(err.Error(), want) {
			t.Fatalf("%s: %v, want %q", method, err, want)
		}
	}
	pendingCount := func() int {
		list, _ := f.st.Approvals(f.ctx, f.env, store.StatusPending, 50)
		return len(list)
	}

	waits(agentproto.MethodBrowserFill, `{"ref":"e1","text":"ada"}`, `fill textbox "Email"`)
	blocked(agentproto.MethodBrowserClick, `{"ref":"e4"}`, `blocked: fill textbox "Email" still waits for approval`)
	blocked(agentproto.MethodBrowserPress, `{"key":"Enter"}`, "still waits")
	if n := pendingCount(); n != 1 {
		t.Fatalf("%d cards, want only the fill's", n)
	}
	// Its retry is no later action: it asks again.
	waits(agentproto.MethodBrowserFill, `{"ref":"e1","text":"ada"}`, `fill textbox "Email"`)

	// Allowed, but not run yet: the chain still waits for it.
	f.decide(f.pending(KindAction), integrations.Allow)
	blocked(agentproto.MethodBrowserClick, `{"ref":"e4"}`, "has not run yet")
	f.mustCall(f.sbAda, agentproto.MethodBrowserFill, `{"ref":"e1","text":"ada"}`)
	waits(agentproto.MethodBrowserClick, `{"ref":"e4"}`, `click button "Sign in"`)

	// Denied: the later actions say so, until a new snapshot.
	f.decide(f.pending(KindAction), integrations.Deny)
	blocked(agentproto.MethodBrowserFill, `{"ref":"e1","text":"bob"}`, `blocked: the user did not allow click button "Sign in" on https://example.com`)
	if f.ran("click") {
		t.Fatal("a denied click ran")
	}
	f.mustCall(f.sbAda, agentproto.MethodBrowserSnapshot, `{}`)
	waits(agentproto.MethodBrowserPress, `{"key":"Enter"}`, `press "Enter"`)

	// Navigating ends the wait.
	f.mustCall(f.sbAda, agentproto.MethodBrowserOpen, `{"url":"https://example.com/other"}`)
	f.mustCall(f.sbAda, agentproto.MethodBrowserSnapshot, `{}`)
	waits(agentproto.MethodBrowserClick, `{"ref":"e4"}`, `click button "Sign in"`)

	if st := f.state(f.ada.ID); st.waiting == nil || st.waiting.what != `click button "Sign in"` {
		t.Fatalf("waiting %+v", st.waiting)
	}
}

// Clicks and typing on the calling computer's own localhost, at a port forwarded from it, need
// no approval while the teammate's switch is on; anything else still asks.
func TestOwnLocalhostNeedsNoApproval(t *testing.T) {
	f := newFixture(t)
	f.svc.Hold = 50 * time.Millisecond
	f.fb.mu.Lock()
	f.fb.ports = map[string][]int{f.sbAda.ID: {5173}, f.sbAda2.ID: {8080}}
	f.fb.mu.Unlock()
	if tm, err := f.st.Teammate(f.ctx, f.env, f.ada.ID); err != nil || !tm.BrowserOwnLocalhost {
		t.Fatal("own localhost is off for a new teammate")
	}
	at := func(sb store.Sandbox, url string) {
		t.Helper()
		f.mustCall(sb, agentproto.MethodBrowserOpen, `{"url":"`+url+`"}`)
		f.mustCall(sb, agentproto.MethodBrowserSnapshot, `{}`)
	}
	allowed := func(sb store.Sandbox, url string) {
		t.Helper()
		at(sb, url)
		f.mustCall(sb, agentproto.MethodBrowserFill, `{"ref":"e1","text":"ada"}`)
		f.mustCall(sb, agentproto.MethodBrowserClick, `{"ref":"e4"}`)
	}
	asks := func(sb store.Sandbox, url string) {
		t.Helper()
		at(sb, url)
		if _, err := f.call(sb, agentproto.MethodBrowserClick, `{"ref":"e4"}`); err == nil || !strings.HasPrefix(err.Error(), "waiting for approval:") {
			t.Fatalf("click on %s: %v", url, err)
		}
	}
	allowed(f.sbAda, "http://localhost:5173/login")
	allowed(f.sbAda, "http://127.0.0.1:5173/")
	allowed(f.sbAda, "http://app.localhost:5173/")
	allowed(f.sbAda, "http://[::1]:5173/")
	acts, _ := f.st.BrowserActions(f.ctx, f.env, f.ada.ID, "", 100)
	logged := false
	for _, a := range acts {
		logged = logged || (a.Action == "click" && a.Outcome == "ok" && strings.Contains(a.Detail, "own localhost"))
	}
	if !logged {
		t.Errorf("the click is not logged as own localhost: %+v", acts)
	}

	asks(f.sbAda, "http://localhost:8080/")            // not forwarded from this computer
	asks(f.sbAda, "http://host.studio.internal:5173/") // the user's machine
	asks(f.sbAda, "http://example.com:5173/")          // another site
	asks(f.sbAda2, "http://localhost:5173/")           // the other computer's localhost has no 5173
	allowed(f.sbAda2, "http://localhost:8080/")        // but its own 8080
	asks(f.sbAda, "http://localhost:8080/")            // which isn't ada-dev's

	// Off, it asks.
	if _, err := f.st.SetTeammateBrowserOwnLocalhost(f.ctx, f.env, f.ada.ID, false); err != nil {
		t.Fatal(err)
	}
	asks(f.sbAda, "http://localhost:5173/form")

	// On again, a deny rule still wins.
	if _, err := f.st.SetTeammateBrowserOwnLocalhost(f.ctx, f.env, f.ada.ID, true); err != nil {
		t.Fatal(err)
	}
	if _, err := f.st.AddBrowserPattern(f.ctx, store.BrowserPattern{EnvironmentID: f.env, TeammateID: f.ada.ID, Action: "click", Origin: "http://localhost:5173", Verdict: store.BrowserDeny}); err != nil {
		t.Fatal(err)
	}
	at(f.sbAda, "http://localhost:5173/")
	if _, err := f.call(f.sbAda, agentproto.MethodBrowserClick, `{"ref":"e4"}`); err == nil || !strings.Contains(err.Error(), "denies") {
		t.Fatalf("denied click: %v", err)
	}
}

func TestLoopbackPort(t *testing.T) {
	cases := map[string]int{
		"http://localhost:5173/":         5173,
		"http://LOCALHOST:3000":          3000,
		"https://localhost/":             443,
		"http://localhost/":              80,
		"http://app.localhost:8080/x":    8080,
		"http://127.0.0.1:9000":          9000,
		"http://127.1.2.3:9000":          9000,
		"http://[::1]:4000/":             4000,
		"http://host.studio.internal:80": 0,
		"http://localhost.example.com/":  0,
		"http://10.0.0.1:80/":            0,
		"http://[::2]:80/":               0,
		"ftp://localhost:21/":            0,
		"http://user@localhost:80/":      0,
	}
	for raw, want := range cases {
		got, ok := loopbackPort(raw)
		if !ok {
			got = 0
		}
		if got != want {
			t.Errorf("%s: %d, want %d", raw, got, want)
		}
	}
}
