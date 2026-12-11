package browser

import (
	"context"
	"fmt"
	"net"
	"net/url"
	"slices"
	"strconv"
	"strings"

	"github.com/lukaskoebe/sandbox-studio/internal/store"
)

// waitingFor is an action of the agent on a page that a hold ended on undecided, or that the
// user denied. A chain of page actions, as a form's fill, fill, click, must not run on
// without it: the later steps of the chain fail at once (blockedBy) until the user decides
// and the agent runs it again, or the page navigates.
type waitingFor struct {
	approval string  // the action's card
	req      Request // action, origin, element; no digest, as a retry with other text replaces the card
	what     string  // the action as the agent reads it, e.g. fill textbox "Username"
	denied   bool
}

// actionText is an action as the agent reads it: fill textbox "Username", press "Enter".
func actionText(r Request, key string) string {
	what := strings.ReplaceAll(r.Action, "_", " ")
	if t := target(r.Role, r.Label); t != "" {
		return what + " " + t
	}
	if key != "" {
		return what + " " + strconv.Quote(clip(key, 40))
	}
	return what
}

// waitingLine is the refusal of an action that waits for the user's approval. The command line
// prints it last (agentcall.waitingError).
func waitingLine(what, origin string) string {
	return fmt.Sprintf("waiting for approval: %s on %s (Needs you in Studio). Nothing was done.", what, origin)
}

// sameAction reports whether r is the waiting action again: its retry.
func (w *waitingFor) sameAction(r Request) bool {
	return w.req.Action == r.Action && w.req.Origin == r.Origin && w.req.Role == r.Role && w.req.Label == r.Label
}

// blockedBy refuses a page-changing action r while an earlier one waits for the user or was
// denied on the same page. The waiting action's retry goes on; so does every action once the
// user's card was closed without an answer.
func (c *call) blockedBy(ctx context.Context, r Request) error {
	c.s.mu.Lock()
	w := c.pg.waiting
	c.s.mu.Unlock()
	if w == nil || w.sameAction(r) {
		return nil
	}
	if !w.denied {
		a, err := c.s.Store.Approval(ctx, c.st.env, w.approval)
		status := a.Status
		if err != nil {
			status = store.StatusDismissed
		}
		switch status {
		case store.StatusPending:
			return refuse("blocked: %s still waits for approval; run that command again first. Nothing was done.", w.what)
		case store.StatusApproved:
			if w.req.Action == "fill_credential" {
				// Studio filled it when the user approved.
				c.settled(w.req)
				return nil
			}
			return refuse("blocked: the user allowed %s, but it has not run yet; run that command again first. Nothing was done.", w.what)
		case store.StatusDenied:
			c.s.mu.Lock()
			if c.pg.waiting == w {
				c.pg.waiting = &waitingFor{approval: w.approval, req: w.req, what: w.what, denied: true}
			}
			c.s.mu.Unlock()
		default:
			c.settled(w.req)
			return nil
		}
	}
	return refuse("blocked: the user did not allow %s on %s, so this was not run either. Take a new snapshot to go on without it.", w.what, w.req.Origin)
}

// waitOn records that r waits for the user on the current page, on card approval.
func (c *call) waitOn(r Request, approval, what string, denied bool) {
	c.s.mu.Lock()
	defer c.s.mu.Unlock()
	c.pg.waiting = &waitingFor{approval: approval, req: Request{Action: r.Action, Origin: r.Origin, Role: r.Role, Label: r.Label}, what: what, denied: denied}
}

// settled forgets the waiting action once r, its retry, was allowed.
func (c *call) settled(r Request) {
	c.s.mu.Lock()
	defer c.s.mu.Unlock()
	if w := c.pg.waiting; w != nil && w.sameAction(r) {
		c.pg.waiting = nil
	}
}

// forgetDenial ends a denial's block: the agent took a new snapshot, to go on without it.
func (c *call) forgetDenial() {
	c.s.mu.Lock()
	defer c.s.mu.Unlock()
	if w := c.pg.waiting; w != nil && w.denied {
		c.pg.waiting = nil
	}
}

// pageActions are the actions that change a page through one of its elements or keys: a
// chain of them stops while one waits (blockedBy), and own localhost allows them.
var pageActions = []string{"click", "fill", "type", "press", "select"}

// ownLocalhost reports whether r, an action the policy asks about, is on the calling computer's
// own localhost, which its teammate lets through without asking (Teammate.BrowserOwnLocalhost):
// the page at pageURL is on a loopback host, at a port Studio forwarded from the calling
// computer itself (forward). host.studio.internal is the user's machine, never this.
func (c *call) ownLocalhost(ctx context.Context, r Request, pageURL string) bool {
	if !slices.Contains(pageActions, r.Action) {
		return false
	}
	port, ok := loopbackPort(pageURL)
	if !ok {
		return false
	}
	c.s.mu.Lock()
	forwarded := c.st.fwdFrom == c.sb.ID && slices.Contains(c.st.fwdPorts, port)
	c.s.mu.Unlock()
	if !forwarded {
		return false
	}
	tm, err := c.s.Store.Teammate(ctx, c.st.env, c.st.teammate)
	return err == nil && tm.BrowserOwnLocalhost
}

// loopbackPort is the port of an http or https address on localhost, a name under .localhost,
// 127.0.0.0/8 or [::1].
func loopbackPort(raw string) (int, bool) {
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.User != nil {
		return 0, false
	}
	host := strings.ToLower(strings.TrimSuffix(u.Hostname(), "."))
	loopback := host == "localhost" || strings.HasSuffix(host, ".localhost")
	if ip := net.ParseIP(host); ip != nil {
		loopback = ip.IsLoopback() && (ip.To4() != nil || ip.Equal(net.IPv6loopback))
	}
	if !loopback {
		return 0, false
	}
	p := u.Port()
	if p == "" {
		p = map[string]string{"http": "80", "https": "443"}[u.Scheme]
	}
	n, err := strconv.Atoi(p)
	return n, err == nil && n > 0 && n < 65536
}
