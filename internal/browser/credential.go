package browser

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"time"

	"github.com/lukaskoebe/sandbox-studio/internal/agentproto"
	"github.com/lukaskoebe/sandbox-studio/internal/approvals"
	"github.com/lukaskoebe/sandbox-studio/internal/policy"
	"github.com/lukaskoebe/sandbox-studio/internal/store"
)

// Credentials: fill_credential(ref, name) asks the user with a browser.credential approval.
// When the user allows it, Studio unseals the vault secret and fills it into the field
// itself, through a batch on stdin so the value is in no process list. The agent sees the
// credential's name only; the value goes into no reply, log line, action log entry or
// snapshot (Redact blanks the field, Scrub every echo of the value).

// ActionPayload is the request of a browser.action approval.
type ActionPayload struct {
	TeammateID   string `json:"teammateId"`
	TeammateName string `json:"teammateName"`
	SandboxID    string `json:"sandboxId"`
	SandboxName  string `json:"sandboxName"`
	Session      string `json:"session,omitempty" doc:"The ephemeral browser session the action runs in; empty for the persistent profile"`
	Action       string `json:"action" doc:"The browser action, such as click or fill"`
	Origin       string `json:"origin" doc:"scheme://host[:port] of the page"`
	URL          string `json:"url"`
	Role         string `json:"role,omitempty" doc:"Accessibility role of the element"`
	Label        string `json:"label,omitempty" doc:"Accessible name of the element"`
	Text         string `json:"text,omitempty" doc:"What the agent wants to type, select or press"`
	Digest       string `json:"digest,omitempty" doc:"Binds the approval to the whole text, which text may clip"`
}

// CredentialPayload is the request of a browser.credential approval.
type CredentialPayload struct {
	TeammateID   string `json:"teammateId"`
	TeammateName string `json:"teammateName"`
	SandboxID    string `json:"sandboxId"`
	SandboxName  string `json:"sandboxName"`
	Session      string `json:"session,omitempty" doc:"The ephemeral browser session the field is in; empty for the persistent profile"`
	Credential   string `json:"credential" doc:"Name of the vault secret"`
	Ref          string `json:"ref"`
	Origin       string `json:"origin"`
	URL          string `json:"url"`
	Role         string `json:"role,omitempty"`
	Label        string `json:"label,omitempty"`
	Field        string `json:"field,omitempty" doc:"Stands for the field's attributes when asked, which must still hold when it is filled"`
}

// credOutcome is the result of filling one approved credential, for the agent call that
// waits for it or its retry.
type credOutcome struct {
	done chan struct{}
	err  error
	at   time.Time
	key  string // teammate, sandbox and subject, to find it on a retry
}

func (s *Service) outcome(approvalID, key string) *credOutcome {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.outcomes == nil {
		s.outcomes = map[string]*credOutcome{}
	}
	now := s.now()
	for id, o := range s.outcomes {
		if now.Sub(o.at) > grantTTL {
			delete(s.outcomes, id)
		}
	}
	o := s.outcomes[approvalID]
	if o == nil {
		o = &credOutcome{done: make(chan struct{}), at: now, key: key}
		s.outcomes[approvalID] = o
	}
	if key != "" {
		o.key = key
	}
	return o
}

// finishedOutcome takes the finished outcome of an earlier approval of the same request.
func (s *Service) finishedOutcome(key string) (*credOutcome, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for id, o := range s.outcomes {
		if o.key != key {
			continue
		}
		select {
		case <-o.done:
			delete(s.outcomes, id)
			return o, s.now().Sub(o.at) <= grantTTL
		default:
		}
	}
	return nil, false
}

// credential finds a vault secret the page may receive, among those the agent sandbox
// sandboxID of teammateID sees and the teammate's browser logins; a secret the sandbox sees
// comes first.
func (s *Service) credential(ctx context.Context, envID, teammateID, sandboxID, name, pageURL string) (store.Secret, error) {
	u, err := url.Parse(pageURL)
	if err != nil || u.Scheme != "https" || u.Hostname() == "" {
		return store.Secret{}, refuse("credentials are filled into https pages only")
	}
	list, err := s.Store.Secrets(ctx, envID)
	if err != nil {
		return store.Secret{}, err
	}
	for _, sec := range append(store.VisibleSecrets(list, sandboxID, teammateID), store.BrowserLogins(list, teammateID)...) {
		if sec.Name != name {
			continue
		}
		for _, h := range sec.Hosts {
			if policy.Covers(h, u.Hostname()) {
				return sec, nil
			}
		}
		return store.Secret{}, refuse("credential %q is not bound to %s; the user can add the host to it in the vault", name, u.Hostname())
	}
	return store.Secret{}, refuse("there is no credential named %q", name)
}

func (c *call) fillCredential(ctx context.Context, params json.RawMessage) (any, error) {
	var in struct {
		Ref  string `json:"ref"`
		Name string `json:"name"`
	}
	if err := decode(params, &in); err != nil {
		return nil, err
	}
	in.Name = strings.TrimSpace(in.Name)
	pageURL, err := c.currentURL(ctx)
	if err != nil {
		return nil, err
	}
	ref, info, err := c.element(in.Ref)
	if err != nil {
		return nil, c.staleRef(ctx, err, pageURL)
	}
	origin := Origin(pageURL)
	sec, err := c.s.credential(ctx, c.st.env, c.st.teammate, c.sb.ID, in.Name, pageURL)
	if err != nil {
		return nil, err
	}
	patterns, err := c.s.Store.BrowserPatterns(ctx, c.st.env, c.st.teammate)
	if err != nil {
		return nil, err
	}
	r := Request{Action: "fill_credential", Origin: origin, Role: info.Role, Label: info.Name}
	if err := c.blockedBy(ctx, r); err != nil {
		return nil, err
	}
	if v, reason := Decide(r, patterns); v == Deny {
		c.s.record(ctx, c.st, c.pg, entry{actor: "agent", sandbox: c.sb.ID, action: r.Action, target: target(info.Role, info.Name), url: pageURL, outcome: "denied", detail: reason})
		return nil, refuse("%s", reason)
	}
	teammate, _ := c.s.Store.Teammate(ctx, c.st.env, c.st.teammate)
	subject := clip(fmt.Sprintf("%s: credential %s into %s on %s%s", teammate.Name, in.Name, target(info.Role, info.Name), origin, sessionNote(c.pg.id)), 500)
	key := c.st.teammate + "\x00" + c.sb.ID + "\x00" + c.pg.id + "\x00" + subject + "\x00" + ref
	result := map[string]string{"filled": ref, "credential": in.Name}
	// A retry after the user approved while the agent was not waiting.
	if o, ok := c.s.finishedOutcome(key); ok {
		c.settled(r)
		if o.err != nil {
			return nil, userError{o.err}
		}
		return result, nil
	}
	payload := CredentialPayload{TeammateID: c.st.teammate, TeammateName: teammate.Name, SandboxID: c.sb.ID, SandboxName: c.sb.Name,
		Session: c.pg.id, Credential: in.Name, Ref: ref, Origin: origin, URL: pageURL, Role: info.Role, Label: info.Name}
	if sec.BrowserOnly && sec.AgentMayUse {
		// The user lets the teammate's agents use this login without asking. Studio fills it
		// as it would an approved one, and the action log says so. The fill takes the browser
		// again, after the user may have taken the session over: as the agent's own, it is
		// refused then, as the agent's commands are.
		<-c.st.run
		err := c.s.fillApproved(ctx, c.st.env, payload, true)
		c.st.run <- struct{}{}
		if err != nil {
			return nil, userError{err}
		}
		return result, nil
	}
	payload.Field = c.s.fieldPrint(ctx, c.st, c.pg, ref)
	raw, _ := json.Marshal(payload)
	asks := c.asks(ctx)
	a, created, err := c.s.Store.RequestExactApproval(ctx, store.Approval{EnvironmentID: c.st.env, SandboxID: c.sb.ID, Kind: KindCredential, Subject: subject, Payload: raw,
		Alone: asks == approvals.Alone})
	if err != nil {
		return nil, err
	}
	o := c.s.outcome(a.ID, key)
	if created {
		c.s.notify(c.st.env)
		c.s.record(ctx, c.st, c.pg, entry{actor: "agent", sandbox: c.sb.ID, action: r.Action, target: target(info.Role, info.Name), url: pageURL, outcome: "pending", detail: "credential " + in.Name})
	}
	if asks != approvals.Ask {
		return nil, refuse("%s", asks.Refusal("Filling in the credential "+in.Name))
	}
	// Studio fills the field when the user approves (decideCredential); this call holds
	// the browser meanwhile, so the decision must not wait for it.
	release := func() { <-c.st.run }
	release()
	defer func() { c.st.run <- struct{}{} }()
	defer c.s.held(c.st.env, a.ID)()
	hold := time.NewTimer(or(c.s.Hold, defaultHold))
	defer hold.Stop()
	select {
	case <-o.done:
	case <-hold.C:
		st, _ := c.s.Store.Approval(ctx, c.st.env, a.ID)
		what := "fill credential " + in.Name
		if t := target(info.Role, info.Name); t != "" {
			what += " into " + t
		}
		if st.Status == store.StatusPending {
			c.waitOn(r, a.ID, what, false)
			return nil, refuse("%s", waitingLine(what, origin))
		}
		if st.Status != store.StatusApproved {
			c.waitOn(r, a.ID, what, true)
			return nil, refuse("the user did not allow credential %s here", in.Name)
		}
		return nil, refuse("the credential is being filled; call again to see the result")
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	c.s.finishedOutcome(key) // consumed here
	c.settled(r)
	if o.err != nil {
		return nil, userError{o.err}
	}
	return result, nil
}

// loginsFor lists the teammate's browser logins bound to the page's host, for the agent:
// their names and usernames, never their values.
func (s *Service) loginsFor(ctx context.Context, envID, teammateID, pageURL string) string {
	u, err := url.Parse(pageURL)
	if err != nil || u.Scheme != "https" || u.Hostname() == "" {
		return ""
	}
	list, err := s.Store.Secrets(ctx, envID)
	if err != nil {
		return ""
	}
	var names []string
	for _, sec := range store.BrowserLogins(list, teammateID) {
		for _, h := range sec.Hosts {
			if policy.Covers(h, u.Hostname()) {
				if sec.Username != "" {
					names = append(names, fmt.Sprintf("%s (username %q)", sec.Name, sec.Username))
				} else {
					names = append(names, sec.Name)
				}
				break
			}
		}
	}
	if len(names) == 0 {
		return ""
	}
	return "saved logins for this site, for `studio browser fill-credential`: " + strings.Join(names, ", ") + "\n"
}

// errDenied ends a credential request the user refused.
var errDenied = errors.New("the user did not allow the credential")

// decideCredential settles a browser.credential approval: on allow, Studio fills the
// value into the page, provided it is still on the approved origin.
func (s *Service) decideCredential(ctx context.Context, a store.Approval, allow bool) error {
	var p CredentialPayload
	if err := json.Unmarshal(a.Payload, &p); err != nil {
		return err
	}
	o := s.outcome(a.ID, "")
	if !allow {
		o.err = errDenied
		close(o.done)
		return nil
	}
	err := s.fillApproved(ctx, a.EnvironmentID, p, false)
	o.err = err
	close(o.done)
	return err
}

// fieldPrint stands for what an element says about itself, to tell it from another under its
// ref: a snapshot would renumber the refs. It reads no input's value (get text reads
// innerText, which holds none), and a page that keeps these the same keeps the print the same.
func (s *Service) fieldPrint(ctx context.Context, st *state, pg *page, ref string) string {
	attrs := []string{"type", "name", "autocomplete", "placeholder", "aria-label", "href"}
	cmds := make([][]string, len(attrs), len(attrs)+1)
	for i, attr := range attrs {
		cmds[i] = []string{"get", "attr", "@" + ref, attr}
	}
	cmds = append(cmds, []string{"get", "text", "@" + ref})
	items, err := s.batch(ctx, st, pg, cmds)
	if err != nil {
		return "unreadable"
	}
	values := make([]string, 0, len(items))
	for _, item := range items {
		if item.Success {
			values = append(values, attrValue(item.Result)+printText(item.Result))
		} else {
			values = append(values, "")
		}
	}
	return textDigest(strings.Join(values, "\x00"))
}

// printText is the text a get text answered, or "".
func printText(raw json.RawMessage) string {
	var v struct {
		Text string `json:"text"`
	}
	_ = json.Unmarshal(raw, &v)
	return strings.TrimSpace(v.Text)
}

// fillApproved fills a credential into the page of the payload's session: one the user
// approved, or one the agent may use without asking (byAgent). The user's approval fills it
// while they drive the session too; the agent's own fill is refused then (ErrPaused), as the
// agent's commands are.
func (s *Service) fillApproved(ctx context.Context, envID string, p CredentialPayload, byAgent bool) error {
	st, err := s.state(envID, p.TeammateID)
	if err != nil {
		return err
	}
	select {
	case st.run <- struct{}{}:
	case <-ctx.Done():
		return ctx.Err()
	}
	defer func() { <-st.run }()
	s.mu.Lock()
	pg := st.pageFor(p.Session)
	driving := pg != nil && pg.takeover
	s.mu.Unlock()
	if byAgent && driving {
		return ErrPaused
	}
	if pg == nil {
		// The ephemeral session ended; log it under its ID all the same.
		pg = &page{id: p.Session}
		s.record(ctx, st, pg, entry{actor: "agent", sandbox: p.SandboxID, action: "fill_credential", target: target(p.Role, p.Label), url: p.URL, outcome: "failed", detail: "credential " + p.Credential + ": the session ended"})
		return refuse("ephemeral session %s ended before the credential was filled", p.Session)
	}
	fail := func(err error) error {
		s.record(ctx, st, pg, entry{actor: "agent", sandbox: p.SandboxID, action: "fill_credential", target: target(p.Role, p.Label), url: p.URL, outcome: "failed", detail: "credential " + p.Credential + ": " + err.Error()})
		return err
	}
	data, _, err := s.exec(ctx, st, pg, agentBrowserGetURL)
	if err != nil {
		return fail(err)
	}
	var cur struct {
		URL string `json:"url"`
	}
	if err := json.Unmarshal(data, &cur); err != nil {
		return fail(errors.New("the page's address was not understood"))
	}
	if Origin(cur.URL) != p.Origin {
		return fail(refuse("the page moved to %s since the request; ask again", Origin(cur.URL)))
	}
	// A page can change while the user decides, and the ref then names another field.
	if p.Field != "" && s.fieldPrint(ctx, st, pg, p.Ref) != p.Field {
		return fail(refuse("the field changed since the request; run `studio browser snapshot` and ask again"))
	}
	sec, err := s.credential(ctx, envID, p.TeammateID, p.SandboxID, p.Credential, cur.URL)
	if err != nil {
		return fail(err)
	}
	value, err := s.Keys.Value(ctx, envID, sec.ID)
	if err != nil {
		return fail(errors.New("the credential could not be read from the vault"))
	}
	// Known before the command runs, so even its error messages are scrubbed.
	s.mu.Lock()
	pg.secrets = append(pg.secrets, value)
	// The page is held to the address the fill went into, so the agent's next call, which
	// compares the page's address with this one, keeps the mark below.
	if cur.URL != pg.url {
		pg.observedURL(cur.URL)
	}
	if pg.credRefs == nil {
		pg.credRefs = map[string]bool{}
	}
	pg.credRefs[p.Ref] = true
	// Even in a password field the value can show later: the page's "Show password" button
	// turns it into text, and the agent could press it. Marked before the fill, as a fill
	// whose reply is lost may have gone in.
	pg.hasPassword = true
	s.mu.Unlock()
	items, err := s.batch(ctx, st, pg, [][]string{{"fill", "@" + p.Ref, value}, {"get", "attr", "@" + p.Ref, "type"}})
	if err != nil {
		return fail(err)
	}
	if !items[0].Success {
		return fail(errors.New(Scrub(or(items[0].Error, "the fill failed"), []string{value})))
	}
	if !items[1].Success || attrValue(items[1].Result) != "password" {
		// The value shows in the field: no screenshots of this page.
		s.mu.Lock()
		pg.visible = true
		s.mu.Unlock()
	}
	s.record(ctx, st, pg, entry{actor: "agent", sandbox: p.SandboxID, action: "fill_credential", target: target(p.Role, p.Label), url: cur.URL, outcome: "ok", detail: "credential " + p.Credential})
	return nil
}

var agentBrowserGetURL = agentproto.BrowserCommand{Args: []string{"get", "url"}}
