package browser

import (
	"context"
	"encoding/json"

	"github.com/coder/websocket"
)

// Passwords the user types into a page while driving (docs/browser.md#passwords-the-user-types).
// Agents are paused while the user drives, so they see nothing of the typing itself. Once the
// user hands back, redaction blanks password fields in snapshots and screenshots show them as
// dots, but a page can show a password as text, as a "Show password" button does, and an agent
// could press one. So while the user drives, the watched page reports a password field that
// gets the focus (selectScript), and until the page's address changes Studio keeps the agents
// from screenshots of that page and blanks every field value in their snapshots of it. The
// view hears of the field too, for the note on what the teammate can see. A credential Studio
// fills marks its page the same way (credential.go), for the same button.

// passwordBinding is the function the page calls when a password field gets the focus.
const passwordBinding = "__studioPasswordFocused"

// maxPasswordPayload bounds a report: it holds a box and nothing else.
const maxPasswordPayload = 1 << 10

// passwordFocused marks pg as a page the user may have typed a password into and tells the
// view where the field is, while the user drives.
func (s *Service) passwordFocused(ctx context.Context, client *websocket.Conn, pg *page, params json.RawMessage) {
	var p struct {
		Name    string `json:"name"`
		Payload string `json:"payload"`
	}
	if json.Unmarshal(params, &p) != nil || p.Name != passwordBinding || len(p.Payload) > maxPasswordPayload {
		return
	}
	var field struct {
		Rect *selectRect `json:"rect"`
	}
	// A payload that isn't understood still counts: the page said a password field has the focus.
	_ = json.Unmarshal([]byte(p.Payload), &field)
	s.mu.Lock()
	pg.hasPassword = true
	s.mu.Unlock()
	msg := map[string]any{"type": "studio_password_field"}
	if r := field.Rect; r != nil && r.Width >= 0 && r.Height >= 0 && r.X > -1e5 && r.Y > -1e5 && r.X < 1e5 && r.Y < 1e5 && r.Width < 1e5 && r.Height < 1e5 {
		msg["rect"] = r
	}
	b, _ := json.Marshal(msg)
	_ = client.Write(ctx, websocket.MessageText, b)
}

// frameNavigated forgets a password the user may have typed into pg once its top frame loads
// another document. A navigation within the document changes the address instead, which the
// stream reports (page.observedURL).
func (s *Service) frameNavigated(pg *page, params json.RawMessage) {
	var p struct {
		Frame struct {
			ParentID string `json:"parentId"`
		} `json:"frame"`
	}
	if json.Unmarshal(params, &p) != nil || p.Frame.ParentID != "" {
		return
	}
	s.mu.Lock()
	pg.hasPassword = false
	s.mu.Unlock()
}

// passwordNote tells the agent why a page's field values are blank.
const passwordNote = "note: a password was typed or filled into this page, so its field values are hidden until the page's address changes"

// passwordShot is the agent's answer to a screenshot of such a page.
const passwordShot = "a password was typed or filled into this page, so screenshots are off until the page's address changes; use `studio browser snapshot`"
