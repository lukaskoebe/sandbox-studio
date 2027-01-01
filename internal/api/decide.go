package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"reflect"
	"strings"
	"time"

	"github.com/danielgtaylor/huma/v2"

	"github.com/lukaskoebe/sandbox-studio/internal/approvals"
	"github.com/lukaskoebe/sandbox-studio/internal/configrepo"
	"github.com/lukaskoebe/sandbox-studio/internal/events"
	"github.com/lukaskoebe/sandbox-studio/internal/gitreview"
	"github.com/lukaskoebe/sandbox-studio/internal/integrations"
	"github.com/lukaskoebe/sandbox-studio/internal/mcp"
	"github.com/lukaskoebe/sandbox-studio/internal/policy"
	"github.com/lukaskoebe/sandbox-studio/internal/remote"
	"github.com/lukaskoebe/sandbox-studio/internal/store"
	"github.com/lukaskoebe/sandbox-studio/internal/studiorepo"
)

// DecideBody is an answer to an approval, in the one form every kind takes
// (docs/design/gates-and-grants.md): the action, how long it holds, whom it covers, a note,
// and the kind's own options. The fields after options are the older spelling of single
// options and of a lifetime, which Studio still reads.
type DecideBody struct {
	Action   string         `json:"action" enum:"allow,deny,dismiss,allow_once,deny_once,allow_site,allow_session" doc:"allow, deny, or dismiss, which only closes the request. What allow and deny do is the kind's: for network requests they make a rule, unless lifetime says once or session; for git.push, allow pushes upstream; for git.pr, allow opens the pull request; for git.review, allow posts the review and deny discards it; for git.comment, allow posts the comment and deny discards it; for git.resolve, allow resolves the threads and deny leaves them; for git.merge, allow merges the pull request at the commit its card shows and deny leaves it; for teammate.soul, allow saves the soul and deny declines it; for mcp.call, allow runs the call and deny refuses it, with the note; for mcp.tools, allow takes note of the changes and deny turns the new and changed tools off; for mcp.connect, allow gives the computer the server its options name and deny declines, with the note. The older allow_once and deny_once are allow and deny with the lifetime once; allow_session is allow with the lifetime session for the hosts host covers; allow_site, for a browser navigation to a new site, allows the site for the browser session"`
	Lifetime string         `json:"lifetime,omitempty" maxLength:"32" doc:"How long an allow or a deny holds: once (this request only, nothing is kept), session (until the run ends: the sandbox stops, or the browser's session), always (until someone removes it), or a time such as 1h or 30m, a minute at least and 30 days at most, which Studio counts from now. An approval's lifetimes lists what its kind takes. Omitted is the kind's usual one: always for a network request, until the sandbox stops for credential.issue, once for the others"`
	Scope    string         `json:"scope,omitempty" enum:"sandbox,teammate,environment" default:"environment" doc:"Whom a kept answer covers: only the requesting sandbox, the sandboxes of its teammate, or the environment. Kinds whose scope is fixed ignore it"`
	Note     string         `json:"note,omitempty" maxLength:"8000" doc:"For git approvals, mcp.call and mcp.connect: a note passed on to the sandbox, such as why a push was rejected, with the reviewer's line comments. For network requests allowed or denied with a rule: why, kept on the rule (at most 500 characters); empty gets a note of what was asked, by which sandbox and when"`
	Options  map[string]any `json:"options,omitempty" doc:"The kind's own options, which Studio checks against what the kind takes; one it doesn't take is refused. Network requests: host, ports, method, pathPrefix, browserOnly, range. git.push: pullRequest, force, updateCheckedOut. git.pr: pullRequest. git.review: review. git.comment: comment. git.merge: method, head. teammate.soul: soul. mcp.connect: mcpId. mcp.call: argsPatch, keepNote, rule. Each is described at the field of its name below, which is its older spelling"`

	Host             string                       `json:"host,omitempty" doc:"Network requests: the host pattern the rule covers; empty means the requested host"`
	Ports            []int                        `json:"ports,omitempty" minimum:"1" maximum:"65535" doc:"Network requests: the ports the rule covers; omitted means the default ports for the request, empty means any port"`
	Method           string                       `json:"method,omitempty" doc:"Network requests allowed or denied with a rule: the request method the rule covers; empty covers any"`
	PathPrefix       string                       `json:"pathPrefix,omitempty" doc:"Network requests allowed or denied with a rule: a path prefix ending in *, such as /repos/*, that the rule covers; empty covers any path"`
	BrowserOnly      bool                         `json:"browserOnly,omitempty" doc:"Network requests allowed or denied with a rule: the rule covers only the requests of the environment's browser VMs"`
	PullRequest      *gitreview.PullRequestChoice `json:"pullRequest,omitempty" doc:"For git.push approved with allow, when the review offers a pull request: whether to open it now. Omitted, the pull request waits for a git.pr approval. For git.pr approved with allow: its title and whether it names who pushed it"`
	Force            bool                         `json:"force,omitempty" doc:"For git.push approved with allow: approve a push whose review is forced, which rewrites the branch and drops commits. allow without it is refused for such a push"`
	UpdateCheckedOut *bool                        `json:"updateCheckedOut,omitempty" doc:"For git.push approved with allow, when the review says checkedOut: update the working copy's files along with the branch, as git's receive.denyCurrentBranch=updateInstead does. Omitted, it does; false pushes as git would, which refuses"`
	Review           *gitreview.ReviewEdit        `json:"review,omitempty" doc:"For git.review approved with allow: the review as edited, which Studio posts. Omitted posts the draft as it is"`
	Comment          *gitreview.CommentEdit       `json:"comment,omitempty" doc:"For git.comment approved with allow: the comment as edited, which Studio posts. Omitted posts it as it is"`
	Soul             *string                      `json:"soul,omitempty" maxLength:"16384" doc:"For teammate.soul approved with allow: the soul as edited, which Studio saves. Omitted saves the proposal as it is"`
	MCPID            string                       `json:"mcpId,omitempty" maxLength:"64" doc:"For mcp.connect approved with allow: the MCP server to give the computer. Studio assigns it, and turns it on if it was off"`
	Remember         bool                         `json:"remember,omitempty" doc:"The older spelling of the lifetime always, for browser.action, credential.issue, mcp.call and chat.permission"`
	ExpiresAt        *time.Time                   `json:"expiresAt,omitempty" doc:"The older spelling of a lifetime for a time, for network requests: when the rule created by allow or deny stops matching, which must be in the future"`
}

// NetworkOptions are the options of a network approval's decision: what the rule covers.
type NetworkOptions struct {
	Host        string `json:"host,omitempty" maxLength:"253" doc:"The host pattern the rule covers; empty means the requested host"`
	Ports       []int  `json:"ports,omitempty" maxItems:"64" minimum:"1" maximum:"65535" doc:"The ports the rule covers; omitted means the default ports for the request, empty means any port"`
	Method      string `json:"method,omitempty" maxLength:"16" doc:"The request method the rule covers; empty covers any"`
	PathPrefix  string `json:"pathPrefix,omitempty" maxLength:"512" doc:"A path prefix ending in *, such as /repos/*, that the rule covers; empty covers any path"`
	BrowserOnly bool   `json:"browserOnly,omitempty" doc:"The rule covers only the requests of the environment's browser VMs"`
	Range       bool   `json:"range,omitempty" doc:"For a request that is part of a scan (its view's scan): one rule for the whole scan, its network on its port or its address on the range of ports it tried, instead of one for the request. Takes neither host nor ports"`
}

// options are the kind's options of the body: those under options, and those in their older
// spelling. One given both ways is refused.
func (b *DecideBody) options() (map[string]any, error) {
	old := map[string]any{}
	if b.Host != "" {
		old["host"] = b.Host
	}
	if b.Ports != nil { // empty means any port
		old["ports"] = b.Ports
	}
	if b.Method != "" {
		old["method"] = b.Method
	}
	if b.PathPrefix != "" {
		old["pathPrefix"] = b.PathPrefix
	}
	if b.BrowserOnly {
		old["browserOnly"] = true
	}
	if b.PullRequest != nil {
		old["pullRequest"] = b.PullRequest
	}
	if b.Force {
		old["force"] = true
	}
	if b.UpdateCheckedOut != nil {
		old["updateCheckedOut"] = *b.UpdateCheckedOut
	}
	if b.Review != nil {
		old["review"] = b.Review
	}
	if b.Comment != nil {
		old["comment"] = b.Comment
	}
	if b.Soul != nil {
		old["soul"] = *b.Soul
	}
	if b.MCPID != "" {
		old["mcpId"] = b.MCPID
	}
	out := maps.Clone(b.Options)
	if out == nil {
		out = map[string]any{}
	}
	for k, v := range old {
		if _, twice := out[k]; twice {
			return nil, huma.Error422UnprocessableEntity(k + " is given twice: under options and on its own")
		}
		out[k] = v
	}
	return out, nil
}

// decision is the body as the one Decision. For a kind of an integration, kind, the older
// actions and remember become a lifetime; for a network request, where kind is nil, the engine
// reads the actions itself.
func (b *DecideBody) decision(kind *integrations.ApprovalKind) (integrations.Decision, error) {
	d := integrations.Decision{Action: b.Action, Note: strings.TrimSpace(b.Note), Scope: b.Scope}
	l, err := approvals.ParseLifetime(b.Lifetime)
	if err != nil {
		return d, huma.Error422UnprocessableEntity(err.Error())
	}
	d.Lifetime = l
	if kind != nil {
		old := map[string]approvals.Lifetime{
			policy.ActionAllowOnce: {Kind: approvals.Once}, policy.ActionDenyOnce: {Kind: approvals.Once},
			policy.ActionAllowSession: {Kind: approvals.Session},
		}
		if was, ok := old[b.Action]; ok {
			d.Action = strings.SplitN(b.Action, "_", 2)[0]
			if !l.IsZero() && l != was {
				return d, huma.Error422UnprocessableEntity(fmt.Sprintf("%s and the lifetime %s disagree", b.Action, l))
			}
			d.Lifetime = was
		}
		// remember on a kind that keeps no answer says nothing, as it always did.
		if b.Remember && kind.Takes(approvals.Lifetime{Kind: approvals.Always}) {
			if !d.Lifetime.IsZero() && d.Lifetime.Kind != approvals.Always {
				return d, huma.Error422UnprocessableEntity(fmt.Sprintf("remember and the lifetime %s disagree", d.Lifetime))
			}
			d.Lifetime = approvals.Lifetime{Kind: approvals.Always}
		}
	}
	opts, err := b.options()
	if err != nil {
		return d, err
	}
	if len(opts) > 0 {
		if d.Options, err = json.Marshal(opts); err != nil {
			return d, apiError(err)
		}
	}
	return d, nil
}

// checkOptions checks the options a decision names under options against what its kind
// takes: proto is a zero value of the kind's options, nil when it takes none.
func checkOptions(kind string, proto any, opts map[string]any) error {
	if len(opts) == 0 {
		return nil
	}
	if proto == nil {
		return huma.Error422UnprocessableEntity(fmt.Sprintf("a %s takes no options", kind))
	}
	// The value as JSON reads it, so that the check sees what the kind will.
	raw, err := json.Marshal(opts)
	if err != nil {
		return apiError(err)
	}
	var v any
	if err := json.Unmarshal(raw, &v); err != nil {
		return apiError(err)
	}
	errs := huma.NewModelValidator().Validate(reflect.TypeOf(proto), v)
	if len(errs) == 0 {
		return nil
	}
	details := make([]error, 0, len(errs))
	for _, e := range errs {
		if d, ok := e.(*huma.ErrorDetail); ok {
			d.Location = strings.TrimSuffix("body.options."+d.Location, ".")
		}
		details = append(details, e)
	}
	return huma.Error422UnprocessableEntity(fmt.Sprintf("these are not options of a %s", kind), details...)
}

// keeps reports whether a decision leaves an answer behind that decides later requests, which
// a paired device may only do after a passkey check. The network's own rules are judged by
// what they cover (deviceMayDecide); an integration's answer for good, or for a time, is kept.
func keeps(remember, integration bool, d integrations.Decision) bool {
	return remember || integration && (d.Always() || d.Lifetime.For > 0)
}

func (s *Server) registerDecide(api huma.API) {
	type decideIn struct {
		Env  string `path:"env" doc:"Environment ID"`
		ID   string `path:"id" doc:"Approval ID"`
		Body DecideBody
	}
	huma.Register(api, huma.Operation{
		OperationID: "decideApproval", Method: http.MethodPost, Path: "/api/environments/{env}/approvals/{id}/decide", Tags: []string{"approvals"},
		Description: "Answers an approval. Every kind takes the same body: an action, a lifetime from the approval's lifetimes, a scope, a note and the kind's own options.",
	}, func(ctx context.Context, in *decideIn) (*struct{ Body ApprovalView }, error) {
		a, err := s.Store.Approval(ctx, in.Env, in.ID)
		if err != nil {
			return nil, apiError(err)
		}
		kind, integration := s.Integrations.Kind(a.Kind)
		kind = kind.For(a)
		var proto any = NetworkOptions{}
		if integration {
			proto = kind.Options
		}
		if err := checkOptions(a.Kind, proto, in.Body.Options); err != nil {
			return nil, err
		}
		var of *integrations.ApprovalKind
		if integration {
			of = &kind
		}
		d, err := in.Body.decision(of)
		if err != nil {
			return nil, err
		}
		var net NetworkOptions
		if !integration {
			if err := d.Read(&net); err != nil {
				return nil, apiError(err)
			}
		}
		if _, ok := remote.DeviceFrom(ctx); ok {
			host := net.Host
			if net.Range {
				host = "*" // a rule for a whole scan covers more than the request: as for a wildcard
			}
			// The check sees the decision as it will be carried out, whichever way it was spelled.
			if err := deviceMayDecide(ctx, s.approvalView(ctx, a), d.Action, d.Lifetime, host, net.Ports, d.Scope, keeps(in.Body.Remember, integration, d)); err != nil {
				return nil, err
			}
			// A denied call's note kept as the tool's is a setting, as setMCPToolNote is.
			// So is a rule for calls like the card's, as createMCPRule is.
			keep, _ := in.Body.Options["keepNote"].(bool)
			if _, rule := in.Body.Options["rule"]; (keep || rule) && a.Kind == mcp.KindCall {
				if p := remote.StepUpProblem(ctx); p != nil {
					return nil, &huma.ErrorModel{Type: p.Type, Status: p.Status, Title: p.Title, Detail: p.Detail}
				}
			}
		}
		if integration {
			decided, _, err := s.decideIntegration(ctx, in.Env, in.ID, d)
			if err != nil {
				return nil, err
			}
			if err := s.alwaysApproveAfter(ctx, decided, d); err != nil {
				return nil, err
			}
			return &struct{ Body ApprovalView }{s.approvalView(ctx, decided)}, nil
		}
		pd := policy.Decision{Action: d.Action, Host: net.Host, Ports: net.Ports, Scope: d.Scope, Method: net.Method, PathPrefix: net.PathPrefix,
			BrowserOnly: net.BrowserOnly, Range: net.Range, Note: in.Body.Note, Lifetime: d.Lifetime}
		if in.Body.ExpiresAt != nil {
			pd.ExpiresAt = *in.Body.ExpiresAt
		}
		// A lasting rule for the teammate is the user's commit to its network/rules.yaml,
		// where its settings live in its repository (phase 4): the rule and its commit are
		// made under the repository's lock, the commit naming the card.
		var whose []string
		if d.Scope == "teammate" && (d.Action == "allow" || d.Action == "deny") && (d.Lifetime.IsZero() || d.Lifetime.Class() == approvals.Always) &&
			in.Body.ExpiresAt == nil && a.SandboxID != "" {
			if sb, err := s.Store.Sandbox(ctx, in.Env, a.SandboxID); err == nil && sb.TeammateID != "" {
				whose = []string{sb.TeammateID}
			}
		}
		verb := map[string]string{"allow": "Allow", "deny": "Deny"}[d.Action]
		ans := &studiorepo.Answer{Approval: a.ID, Title: strings.TrimSpace(verb + " " + oneLine(a.Subject, 120))}
		resolved := false
		var made []string // the rules Resolve made
		err = s.settingsEdit(studiorepo.WithAnswer(ctx, ans), in.Env, whose, func(ctx context.Context) error {
			before, err := s.Store.Rules(ctx, in.Env)
			if err != nil {
				return err
			}
			had := map[string]bool{}
			for _, r := range before {
				had[r.ID] = true
			}
			// The rule first, settled once it is sure to stay: the card is answered only if
			// the teammate's file took it.
			if _, err := s.Policy.Resolve(policy.DeferSettle(ctx), in.Env, in.ID, pd); err != nil {
				return err
			}
			resolved = true
			after, err := s.Store.Rules(ctx, in.Env)
			if err != nil {
				return err
			}
			for _, r := range after {
				if !had[r.ID] {
					made = append(made, r.ID)
				}
			}
			return nil
		})
		if !resolved {
			return nil, apiError(err)
		}
		if err != nil && (len(whose) == 0 || ans.Commit == "") {
			// The answer didn't stick: no rule stays that the file doesn't have, and the
			// request still waits.
			s.Log.Warn("settings: committing a lasting answer", "approval", a.ID, "err", err)
			for _, id := range made {
				if derr := s.Store.DeleteRule(ctx, in.Env, id); derr != nil && !errors.Is(derr, store.ErrNotFound) {
					s.Log.Warn("settings: taking back a lasting answer's rule", "approval", a.ID, "rule", id, "err", derr)
				}
			}
			if s.Bus != nil {
				s.Bus.Publish(events.Event{Topic: events.TopicRules, EnvironmentID: in.Env})
			}
			if errors.Is(err, configrepo.ErrRefused) {
				return nil, huma.Error422UnprocessableEntity("The answer wasn't taken into the teammate's network/rules.yaml, and the request still waits: " + err.Error())
			}
			return nil, huma.Error500InternalServerError("The answer couldn't be written to the teammate's network/rules.yaml, and the request still waits: " + err.Error())
		}
		if err != nil {
			// Committed; only what followed failed.
			s.Log.Warn("settings: after committing a lasting answer", "approval", a.ID, "err", err)
		}
		if err := s.Policy.Settle(ctx, in.Env); err != nil {
			return nil, apiError(err)
		}
		decided, err := s.Store.Approval(ctx, in.Env, in.ID)
		if err != nil {
			return nil, apiError(err)
		}
		s.noteActivity(ctx, a, d, ans.Commit, true)
		return &struct{ Body ApprovalView }{s.approvalView(ctx, decided)}, nil
	})
}

// alwaysApproveAfter turns on the teammate's Always approve for changes to the user's tasks
// once its proposal was approved with the option (gitreview.ProposalOptions), which Decide
// checked goes with this proposal.
func (s *Server) alwaysApproveAfter(ctx context.Context, a store.Approval, d integrations.Decision) error {
	if a.Kind != gitreview.KindProposal || a.Status != store.StatusApproved {
		return nil
	}
	var opts gitreview.ProposalOptions
	if d.Read(&opts) != nil || !opts.AlwaysApproveTasks {
		return nil
	}
	p, err := gitreview.ReadProposal(a)
	if err != nil {
		return apiError(err)
	}
	if _, err := s.setAlwaysApproveTasks(ctx, a.EnvironmentID, p.TeammateID, true); err != nil {
		s.Log.Warn("settings: turning on Always approve with a proposal", "approval", a.ID, "err", err)
		return huma.Error500InternalServerError("The proposal merged, but Always approve couldn't be turned on: " + err.Error() +
			". Turn it on in the teammate's settings, under Tasks.")
	}
	return nil
}

// lifetimesOf are how long an answer to the approval can hold, for its view.
func (s *Server) lifetimesOf(a store.Approval) []string {
	if k, ok := s.Integrations.Kind(a.Kind); ok {
		return k.For(a).Lifetimes
	}
	if a.Kind == policy.KindNetwork || a.Kind == policy.KindRequest {
		return policy.Lifetimes(a)
	}
	return nil
}

// noteActivity adds the user's answer to the row of the teammate's activity log its decision
// took (store.ActivityRow): who answered, from where, how long the answer holds, for whom, the
// note and the commit it made. Only a network answer has a scope that counts.
func (s *Server) noteActivity(ctx context.Context, a store.Approval, d integrations.Decision, commit string, network bool) {
	by := "user"
	if _, ok := remote.DeviceFrom(ctx); ok {
		by = "device"
	}
	row := store.ActivityDecision{By: by, Note: d.Note, Commit: commit}
	if d.Action != integrations.Dismiss {
		row.Lifetime = d.Lifetime.String()
		if network {
			switch {
			case strings.HasSuffix(d.Action, "_once"):
				row.Lifetime = approvals.Once
			case d.Action == policy.ActionAllowSession || d.Action == policy.ActionAllowSite:
				row.Lifetime = approvals.Session
			case row.Lifetime == "":
				row.Lifetime = approvals.Always
			}
			if row.Lifetime != approvals.Once && row.Lifetime != approvals.Session {
				row.Scope = d.Scope
			}
		}
	}
	if err := s.Store.NoteActivityDecision(ctx, a.ID, row); err != nil {
		s.Log.Warn("activity: noting a decision", "approval", a.ID, "err", err)
	}
}

// oneLine is s on one line, at most n characters.
func oneLine(s string, n int) string {
	s = strings.Join(strings.Fields(s), " ")
	if r := []rune(s); len(r) > n {
		s = string(r[:n-1]) + "…"
	}
	return s
}
