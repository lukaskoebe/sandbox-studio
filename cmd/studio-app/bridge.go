package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"strings"
)

// The page's messages to the app (web/src/lib/desktop.ts), through the webview's message
// handler.
const (
	msgOpen     = "studio:open "     // + an http(s) URL for the system browser
	msgNotify   = "studio:notify "   // + a notice as JSON
	msgSelfTest = "studio:selftest " // + the self-test's JSON
	msgQuit     = "studio:quit"      // Studio shut down from the page, so the app goes too
	msgWindow   = "studio:window "   // + minimise, maximise or close, a frameless window's buttons
	msgLogin    = "studio:login"     // the page's login ended, so the app opens Studio with a new one
)

// notice is a notification the page asks the system to show.
type notice struct {
	ID    string `json:"id"`
	Title string `json:"title"`
	Body  string `json:"body"`
	// AllowAll adds a button that answers what the notice names, through the page.
	AllowAll bool `json:"allowAll,omitempty"`
}

// The Allow all button of a notice, which tells the page.
const (
	allowAllCategory = "studio.allow-all"
	allowAllAction   = "allow-all"
)

// allowAllScript tells the page a notice's Allow all was clicked (web/src/lib/desktop.ts).
func allowAllScript(id string) string {
	detail, _ := json.Marshal(id)
	return fmt.Sprintf(`window.dispatchEvent(new CustomEvent("studio:allow-all", {detail: %s}))`, detail)
}

// bridge takes the page's messages. Only Studio's own origin may send them: a page the window
// was led to elsewhere gets nothing from the app.
type bridge struct {
	base     string
	open     func(url string) error
	notify   func(notice) error
	quit     func()
	window   func(action string)
	login    func()
	selfTest func(map[string]any) // set in a self-test
	opened   string               // what the page asked to open, in a self-test
}

func (b *bridge) handle(msg, origin string) error {
	// What a window's buttons do comes from any page: the app's own has no origin, and each
	// page can do as much with Wails' own messages, which reach no bridge.
	if action, ok := strings.CutPrefix(msg, msgWindow); ok {
		switch action {
		case "minimise", "maximise", "close":
			b.window(action)
			return nil
		}
		return fmt.Errorf("the page asked the window to %q", action)
	}
	if !sameOrigin(origin, b.base) {
		return fmt.Errorf("ignored a message from %q", origin)
	}
	switch {
	case strings.HasPrefix(msg, msgOpen):
		target := strings.TrimPrefix(msg, msgOpen)
		u, err := url.Parse(target)
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
			return fmt.Errorf("the page asked to open %q, which isn't a web address", target)
		}
		return b.open(u.String())
	case strings.HasPrefix(msg, msgNotify):
		var n notice
		if err := json.Unmarshal([]byte(strings.TrimPrefix(msg, msgNotify)), &n); err != nil {
			return fmt.Errorf("a notification: %w", err)
		}
		if n.Title == "" {
			return errors.New("a notification without a title")
		}
		if n.ID == "" {
			n.ID = n.Title
		}
		return b.notify(n)
	case msg == msgQuit:
		b.quit()
		return nil
	case msg == msgLogin && b.login != nil:
		// The session ended: signed out everywhere, or a session of an older Studio. The app
		// asks Studio for a login link, as when it starts.
		b.login()
		return nil
	case strings.HasPrefix(msg, msgSelfTest) && b.selfTest != nil:
		var out map[string]any
		if err := json.Unmarshal([]byte(strings.TrimPrefix(msg, msgSelfTest)), &out); err != nil {
			return err
		}
		b.selfTest(out)
		return nil
	}
	return nil // Wails' own messages, from pages it serves; Studio's pages send none.
}

func sameOrigin(origin, base string) bool {
	o, err1 := url.Parse(origin)
	b, err2 := url.Parse(base)
	return err1 == nil && err2 == nil && o.Scheme == b.Scheme && o.Host == b.Host
}
