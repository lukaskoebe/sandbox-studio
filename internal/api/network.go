package api

import (
	"context"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"maps"
	"net"
	"net/http"
	"net/textproto"
	"os"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/danielgtaylor/huma/v2"
	"golang.org/x/net/http/httpguts"

	"github.com/lukaskoebe/sandbox-studio/internal/agentmem"
	"github.com/lukaskoebe/sandbox-studio/internal/approvals"
	"github.com/lukaskoebe/sandbox-studio/internal/apps"
	"github.com/lukaskoebe/sandbox-studio/internal/browser"
	"github.com/lukaskoebe/sandbox-studio/internal/budget"
	"github.com/lukaskoebe/sandbox-studio/internal/chat"
	"github.com/lukaskoebe/sandbox-studio/internal/claudesub"
	"github.com/lukaskoebe/sandbox-studio/internal/credentials"
	"github.com/lukaskoebe/sandbox-studio/internal/events"
	"github.com/lukaskoebe/sandbox-studio/internal/gateway"
	"github.com/lukaskoebe/sandbox-studio/internal/gitreview"
	"github.com/lukaskoebe/sandbox-studio/internal/jobs"
	"github.com/lukaskoebe/sandbox-studio/internal/lead"
	"github.com/lukaskoebe/sandbox-studio/internal/mcp"
	"github.com/lukaskoebe/sandbox-studio/internal/nextstep"
	"github.com/lukaskoebe/sandbox-studio/internal/peers"
	"github.com/lukaskoebe/sandbox-studio/internal/policy"
	"github.com/lukaskoebe/sandbox-studio/internal/reminders"
	"github.com/lukaskoebe/sandbox-studio/internal/reports"
	"github.com/lukaskoebe/sandbox-studio/internal/secretcheck"
	"github.com/lukaskoebe/sandbox-studio/internal/souls"
	"github.com/lukaskoebe/sandbox-studio/internal/store"
	"github.com/lukaskoebe/sandbox-studio/internal/suggest"
	"github.com/lukaskoebe/sandbox-studio/internal/tasks"
)

// ApprovalTeammate is the teammate owning the sandbox of a network approval, with the
// settings its card starts with.
type ApprovalTeammate struct {
	ID            string `json:"id"`
	Name          string `json:"name"`
	ApprovalScope string `json:"approvalScope" enum:"sandbox,teammate,environment" doc:"The scope the card preselects"`
	PatternLevel  string `json:"patternLevel,omitempty" enum:"exact,wildcard" doc:"The host pattern level the teammate last chose, which the card preselects; empty if none"`
}

// ApprovalView is an approval with the details of its request decoded from the payload.
type ApprovalView struct {
	store.Approval
	Network *policy.NetworkRequest `json:"network,omitempty"`
	// Lifetimes are how long an answer to the approval can hold.
	Lifetimes []string `json:"lifetimes,omitempty" doc:"How long an answer to this approval can hold, as a decision's lifetime names it: once, session, always, and time for a time such as 1h. Absent: the kind keeps no answer"`
	// Held and HeldUntil say whether an action waits on a pending approval's answer now.
	Held      bool       `json:"held,omitempty" doc:"Whether an action is held for this approval's answer now: a connection, a tool call, a command that asks for credentials, an agent's own permission request. Absent when nothing waits, as after the hold ran out or a restart: an answer then only helps the next attempt, or runs a queued call"`
	HeldUntil *time.Time `json:"heldUntil,omitempty" doc:"When the last action held for this approval gives up. Absent when nothing is held, and when what is held waits for as long as it takes, as an agent's permission request does"`
	// Scan is set for a pending network request that is part of a scan.
	Scan *policy.ScanView `json:"scan,omitempty" doc:"For a pending network request that is part of a scan: many addresses of one network on one port, or many ports of one address, from one computer within seconds. The scan's requests show as one, and the attempts after them are refused at once and counted here"`
	// Teammate is set for network approvals from a sandbox that a teammate owns.
	Teammate *ApprovalTeammate    `json:"teammate,omitempty"`
	Git      *gitreview.GitDetail `json:"git,omitempty" doc:"Set for git.push and git.pr approvals"`
	// ForgeReview is set for git.review approvals.
	ForgeReview *gitreview.ReviewDetail `json:"forgeReview,omitempty" doc:"A teammate's review draft of a pull request, and what became of it"`
	// ForgeComment is set for git.comment approvals.
	ForgeComment *gitreview.CommentDraft `json:"forgeComment,omitempty" doc:"A teammate's comment on a pull request's conversation, and what became of it"`
	// ForgeResolve is set for git.resolve approvals.
	ForgeResolve *gitreview.ResolveDraft `json:"forgeResolve,omitempty" doc:"A teammate's ask to resolve review threads of a pull request, and what became of it"`
	// ForgeMerge is set for git.merge approvals.
	ForgeMerge *gitreview.MergeDraft `json:"forgeMerge,omitempty" doc:"A teammate's ask to merge a pull request, and what became of it"`
	// MemoryShare is set for memory.share approvals.
	MemoryShare *agentmem.SharePayload `json:"memoryShare,omitempty" doc:"A teammate's proposal for shared memory"`
	// MemoryConflict is set for memory.conflict approvals.
	MemoryConflict *agentmem.ConflictPayload `json:"memoryConflict,omitempty" doc:"Two facts that disagree"`
	// BrowserAction, BrowserCredential, BrowserControl and BrowserShow are set for
	// browser.action, browser.credential, browser.control and browser.show.
	BrowserAction     *browser.ActionPayload     `json:"browserAction,omitempty" doc:"An agent's browser action on a new origin"`
	BrowserCredential *browser.CredentialPayload `json:"browserCredential,omitempty" doc:"An agent asks Studio to fill a vault credential into a page"`
	BrowserControl    *browser.ControlPayload    `json:"browserControl,omitempty" doc:"An agent asks the user, who drives the browser, to hand it back"`
	BrowserShow       *browser.ShowPayload       `json:"browserShow,omitempty" doc:"An agent shows the user a page in its browser"`
	// GitCredential is set for git.credential approvals.
	GitCredential *gitreview.GitCredentialPayload `json:"gitCredential,omitempty" doc:"git in a sandbox wants credentials for a host no forge covers"`
	// GitSign is set for git.sign records.
	GitSign *gitreview.SignPayload `json:"gitSign,omitempty" doc:"A commit or tag Studio signed with the user's SSH key"`
	// SecretRejected is set for secret.rejected approvals.
	SecretRejected *secretcheck.RejectedPayload `json:"secretRejected,omitempty" doc:"A host keeps refusing a secret's value"`
	// CredentialIssue is set for credential.issue approvals.
	CredentialIssue *credentials.IssuePayload `json:"credentialIssue,omitempty" doc:"A sandbox's tool asks for credentials made from a secret with a kind"`
	// ChatPermission is set for chat.permission approvals.
	ChatPermission *chat.PermissionPayload `json:"chatPermission,omitempty" doc:"A chat's agent asks to run a tool"`
	// LeadPlan is set for lead.plan approvals.
	LeadPlan *lead.PlanPayload `json:"leadPlan,omitempty" doc:"The messages Lead sends to teammates once the user approves"`
	// Report is set for studio.report approvals.
	Report *reports.Payload `json:"report,omitempty" doc:"An agent offers a report, for Studio's developers, of something in Studio or its computer that confused or misled it"`
	// SoulChange is set for teammate.soul approvals.
	SoulChange *souls.Proposal `json:"soulChange,omitempty" doc:"A teammate proposes a new soul for itself, and what became of it"`
	// MCPCall is set for mcp.call approvals.
	MCPCall *mcp.CallPayload `json:"mcpCall,omitempty" doc:"An agent's call of a tool at review on an MCP server Studio owns, and what became of it"`
	// MCPTools is set for mcp.tools approvals.
	MCPTools *mcp.ToolsPayload `json:"mcpTools,omitempty" doc:"Tools an MCP server Studio owns added, changed or removed, with their definitions before and after"`
	// MCPConnect is set for mcp.connect approvals.
	MCPConnect *mcp.ConnectPayload `json:"mcpConnect,omitempty" doc:"An agent asking for an MCP server its computer doesn't have, with the best matches, and what became of it"`
	// MCPLogin is set for mcp.login approvals.
	MCPLogin *mcp.LoginPayload `json:"mcpLogin,omitempty" doc:"An MCP server Studio signs in to with OAuth wants a sign-in again"`
	// MCPScripting is set for mcp.scripting approvals.
	MCPScripting *mcp.ScriptingPayload `json:"mcpScripting,omitempty" doc:"An agent asking to call an MCP server's tools as commands and watch them, which its CLI usage switch allows"`
	// MCPLimit is set for mcp.limit approvals and mcp.limited records.
	// MCPWatch is set for mcp.watch approvals and mcp.watched records.
	MCPWatch *mcp.WatchPayload `json:"mcpWatch,omitempty" doc:"A watch of a tool at Review that waits for the user (mcp.watch), or what became of a watch (mcp.watched)"`
	MCPLimit *mcp.LimitPayload `json:"mcpLimit,omitempty" doc:"A computer at an MCP server's daily cap (mcp.limit), or a call a per-minute limit refused (mcp.limited)"`
	// ClaudeToken is set for claude.token approvals, ClaudeSignIn for claude.signin cards.
	ClaudeToken  *claudesub.TokenCard  `json:"claudeToken,omitempty" doc:"A request held because it carries what looks like Claude Code's sign-in to a host that isn't Anthropic's (claude.token)"`
	ClaudeSignIn *claudesub.SignInCard `json:"claudeSignIn,omitempty" doc:"A computer's Claude Code sign-in that ends soon, or ended (claude.signin)"`
	// Job is set for job.ended cards.
	Job *jobs.JobEnded `json:"job,omitempty" doc:"Jobs that ended with no chat to tell: one a terminal started, or whose chat is gone (job.ended)"`
	// TaskSchedule is set for task.schedule approvals.
	TaskSchedule *tasks.ScheduleProposal    `json:"taskSchedule,omitempty" doc:"A teammate proposes a schedule for one of its tasks, or taking one away, and what became of it"`
	RepoProposal *gitreview.ProposalPayload `json:"repoProposal,omitempty" doc:"A teammate proposes a change to its settings as a branch propose/<name> of its Studio repository; proposed has its files as each type shows them"`
	// AppProposal is set for app.publish approvals.
	AppProposal *apps.PublishPayload `json:"appProposal,omitempty" doc:"A teammate proposes an app it keeps for the user, or a change to one, and what became of it; proposed shows the app"`
	// TurnBudget is set for teammate.budget approvals.
	TurnBudget *budget.TurnCard `json:"turnBudget,omitempty" doc:"A teammate used its turns of the day and asks for more, and what became of it"`
	// TeammateAsk is set for teammate.ask approvals.
	TeammateAsk *peers.AskPayload `json:"teammateAsk,omitempty" doc:"A teammate wants to ask another a question (studio ask)"`
	// NextStep is set for chat.next approvals.
	NextStep *nextstep.ProposedStep `json:"nextStep,omitempty" doc:"An agent proposes the next step of its chat (studio next): allow starts it as a turn there, deny declines it with a note"`
	// ChatReminder is set for chat.reminder records.
	ChatReminder *reminders.Record `json:"chatReminder,omitempty" doc:"A reminder an agent set with studio remind, and what became of it"`
	// Suggestion is set for suggest.* approvals.
	// Proposed is set for every kind with which an agent proposes a change to configuration.
	Proposed   *approvals.ProposedChange `json:"proposed,omitempty" doc:"For a kind with which an agent proposes a change to configuration (a suggested rule or tool policy, a teammate's instructions, a task's schedule, an MCP server, shared memory): what it changes, where in the environment file, the change as lines of that file, and why it can't be applied once what it was proposed against changed"`
	Suggestion *suggest.SuggestedChange  `json:"suggestion,omitempty" doc:"A change to Studio's settings an agent suggests with studio suggest, with the setting now while it waits, and what became of it"`
}

// heldUntil says whether an action waits on the approval now and until when, from the wait the
// gates share; a network engine that keeps its own is asked too.
func (s *Server) heldUntil(id string) (time.Time, bool) {
	if until, ok := s.Waiters.HeldUntil(id); ok {
		return until, true
	}
	if s.Policy != nil {
		return s.Policy.HeldUntil(id)
	}
	return time.Time{}, false
}

func (s *Server) approvalView(ctx context.Context, a store.Approval) ApprovalView {
	v := ApprovalView{Approval: a, Lifetimes: s.lifetimesOf(a)}
	if until, ok := s.heldUntil(a.ID); ok && a.Status == store.StatusPending {
		v.Held = true
		if !until.IsZero() {
			v.HeldUntil = &until
		}
	}
	switch a.Kind {
	case policy.KindNetwork, policy.KindRequest:
		var req policy.NetworkRequest
		if json.Unmarshal(a.Payload, &req) == nil {
			v.Network = &req
		}
	case gitreview.KindPush, gitreview.KindPR:
		if s.Git != nil {
			v.Git, _ = s.Git.GitDetail(ctx, a)
		}
	case gitreview.KindReview:
		if s.Git != nil {
			v.ForgeReview, _ = s.Git.ReviewDetail(ctx, a)
		}
	case gitreview.KindComment:
		v.ForgeComment, _ = gitreview.CommentDetail(a)
	case gitreview.KindMerge:
		v.ForgeMerge, _ = gitreview.MergeDetail(a)
	case gitreview.KindResolve:
		v.ForgeResolve, _ = gitreview.ResolveDetail(a)
	case agentmem.ApprovalKind:
		var p agentmem.SharePayload
		if json.Unmarshal(a.Payload, &p) == nil {
			v.MemoryShare = &p
		}
	case browser.KindAction:
		var p browser.ActionPayload
		if json.Unmarshal(a.Payload, &p) == nil {
			v.BrowserAction = &p
		}
	case browser.KindCredential:
		var p browser.CredentialPayload
		if json.Unmarshal(a.Payload, &p) == nil {
			v.BrowserCredential = &p
		}
	case browser.KindControl:
		var p browser.ControlPayload
		if json.Unmarshal(a.Payload, &p) == nil {
			v.BrowserControl = &p
		}
	case browser.KindShow:
		var p browser.ShowPayload
		if json.Unmarshal(a.Payload, &p) == nil {
			v.BrowserShow = &p
		}
	case gitreview.KindCredential:
		var p gitreview.GitCredentialPayload
		if json.Unmarshal(a.Payload, &p) == nil {
			v.GitCredential = &p
		}
	case gitreview.KindSign:
		var p gitreview.SignPayload
		if json.Unmarshal(a.Payload, &p) == nil {
			v.GitSign = &p
		}
	case secretcheck.Kind:
		var p secretcheck.RejectedPayload
		if json.Unmarshal(a.Payload, &p) == nil {
			v.SecretRejected = &p
		}
	case credentials.Kind:
		var p credentials.IssuePayload
		if json.Unmarshal(a.Payload, &p) == nil {
			v.CredentialIssue = &p
		}
	case chat.ApprovalKind:
		var p chat.PermissionPayload
		if json.Unmarshal(a.Payload, &p) == nil {
			v.ChatPermission = &p
		}
	case agentmem.ConflictApprovalKind:
		var p agentmem.ConflictPayload
		if json.Unmarshal(a.Payload, &p) == nil {
			v.MemoryConflict = &p
		}
	case lead.ApprovalKind:
		var p lead.PlanPayload
		if json.Unmarshal(a.Payload, &p) == nil {
			v.LeadPlan = &p
		}
	case reports.Kind:
		var p reports.Payload
		if json.Unmarshal(a.Payload, &p) == nil {
			v.Report = &p
		}
	case souls.Kind:
		v.SoulChange, _ = souls.ReadProposal(ctx, s.Store, a)
	case mcp.KindCall:
		v.MCPCall, _ = mcp.ReadCall(a)
	case mcp.KindTools:
		v.MCPTools, _ = mcp.ReadTools(a)
	case mcp.KindConnect:
		v.MCPConnect, _ = mcp.ReadConnect(a)
	case mcp.KindLogin:
		v.MCPLogin, _ = mcp.ReadLogin(a)
	case mcp.KindScripting:
		v.MCPScripting, _ = mcp.ReadScripting(a)
	case mcp.KindLimit, mcp.KindLimited:
		v.MCPLimit, _ = mcp.ReadLimit(a)
	case mcp.KindWatch, mcp.KindWatched:
		v.MCPWatch, _ = mcp.ReadWatch(a)
	case jobs.KindEnded:
		v.Job, _ = jobs.ReadEnded(a)
	case claudesub.KindToken:
		v.ClaudeToken, _ = claudesub.ReadToken(a)
	case claudesub.KindSignIn:
		v.ClaudeSignIn, _ = claudesub.ReadSignIn(a)
	case tasks.KindSchedule:
		v.TaskSchedule, _ = tasks.ReadProposal(a)
	case gitreview.KindProposal:
		v.RepoProposal, _ = gitreview.ReadProposal(a)
	case apps.KindPublish:
		v.AppProposal, _ = apps.ReadProposal(a)
	case budget.Kind:
		v.TurnBudget, _ = budget.ReadCard(a)
	case peers.KindAsk:
		v.TeammateAsk, _ = peers.ReadAsk(a)
	case nextstep.Kind:
		if p, err := nextstep.Read(a); err == nil {
			v.NextStep = &p
		}
	case reminders.Kind:
		v.ChatReminder, _ = reminders.ReadRecord(a)
	}
	if suggest.Is(a.Kind) {
		v.Suggestion, _ = suggest.View(ctx, s.Store, a)
	}
	v.Proposed = s.Integrations.Proposed(ctx, a)
	if policy.IsNetworkKind(a.Kind) {
		v.Teammate = s.approvalOwner(ctx, a)
		if s.Policy != nil && a.Status == store.StatusPending {
			if scan, ok := s.Policy.Scan(a.ID); ok {
				v.Scan = &scan
			}
		}
	}
	return v
}

// approvalOwner returns the teammate owning the sandbox of an approval, or nil if the
// sandbox is unowned or gone.
func (s *Server) approvalOwner(ctx context.Context, a store.Approval) *ApprovalTeammate {
	if a.SandboxID == "" {
		return nil
	}
	sb, err := s.Store.Sandbox(ctx, a.EnvironmentID, a.SandboxID)
	if err != nil || sb.TeammateID == "" {
		return nil
	}
	t, err := s.Store.Teammate(ctx, a.EnvironmentID, sb.TeammateID)
	if err != nil {
		return nil
	}
	return &ApprovalTeammate{ID: t.ID, Name: t.Name, ApprovalScope: t.ApprovalScope, PatternLevel: t.ApprovalPattern}
}

// approvalViews lists up to 200 approvals of an environment (all of them if env is empty),
// newest first. The status "all" lists every status.
func (s *Server) approvalViews(ctx context.Context, env, status string) ([]ApprovalView, error) {
	if status == "all" {
		status = ""
	}
	list, err := s.Store.Approvals(ctx, env, status, 200)
	if err != nil {
		return nil, err
	}
	out := make([]ApprovalView, len(list))
	for i, a := range list {
		out[i] = s.approvalView(ctx, a)
	}
	return out, nil
}

// checkEnvironment answers 404 for an unknown environment instead of letting a write fail on
// a foreign key.
func (s *Server) checkEnvironment(ctx context.Context, env string) error {
	_, err := s.Store.Environment(ctx, env)
	return apiError(err)
}

// RuleInput is the editable part of a network rule.
type RuleInput struct {
	Host        string            `json:"host" minLength:"1" doc:"example.com, *.example.com (includes example.com), an IP address, or a range of addresses such as 198.18.0.0/24 (IPv4 /8 or narrower, IPv6 /32 or narrower), which covers connections to its addresses but no name"`
	Ports       []int             `json:"ports,omitempty" minimum:"1" maximum:"65535" doc:"Empty or omitted means any port, unless portRanges names some"`
	PortRanges  []store.PortRange `json:"portRanges,omitempty" maxItems:"16" doc:"Ranges of ports the rule covers besides ports, such as from 8000 to 8100"`
	Action      string            `json:"action" enum:"allow,proxy,caddy,deny" doc:"allow passes connections through untouched; proxy lets Studio handle the HTTP requests, to set headers; caddy hands them to a Caddyfile"`
	Config      RuleConfigInput   `json:"config,omitempty"`
	Method      string            `json:"method,omitempty" doc:"allow and deny rules only: the request method the rule covers, one of GET, HEAD, POST, PUT, PATCH, DELETE, OPTIONS; empty covers any method. Only requests on connections Studio terminates (a browser VM's HTTPS, and hosts of proxy rules) are matched against it"`
	PathPrefix  string            `json:"pathPrefix,omitempty" maxLength:"512" doc:"allow and deny rules only: the request paths the rule covers, a prefix ending in * such as /repos/*; empty covers any path"`
	SandboxID   string            `json:"sandboxId,omitempty" doc:"Limits the rule to one sandbox of this environment"`
	TeammateID  string            `json:"teammateId,omitempty" doc:"Limits the rule to the sandboxes one teammate of this environment owns; excludes sandboxId"`
	BrowserOnly bool              `json:"browserOnly,omitempty" doc:"Limits the rule to the requests of the environment's browser VMs: the sandboxes' own connections aren't covered"`
	Note        string            `json:"note,omitempty" maxLength:"500"`
}

// RuleConfigInput is the editable part of a rule's config.
type RuleConfigInput struct {
	Headers    map[string]string `json:"headers,omitempty" maxProperties:"32" doc:"proxy rules only: headers set on every request, replacing the sandbox's. Values may reference secrets as {secret.NAME}, which are only sent over HTTPS to hosts the secret is bound to."`
	Caddyfile  string            `json:"caddyfile,omitempty" maxLength:"32768" doc:"caddy rules only: the routes of a Caddy site, in Caddyfile syntax, that handle the requests. reverse_proxy may send secrets upstream in header_up as {secret.NAME}, over HTTPS to hosts the secret is bound to."`
	Upstream   string            `json:"upstream,omitempty" maxLength:"261" doc:"proxy rules only: a host or host:port to send the requests to instead of the rule's host. The port defaults to the connection's. Secrets go only to the upstream they are bound to."`
	HostHeader string            `json:"hostHeader,omitempty" maxLength:"253" doc:"proxy rules only: the Host header sent upstream, instead of the host the sandbox asked for"`
	SNI        string            `json:"sni,omitempty" maxLength:"253" doc:"proxy rules only: the TLS server name sent upstream and checked against its certificate. Defaults to the upstream host"`
	CA         string            `json:"ca,omitempty" maxLength:"65536" doc:"proxy rules only: PEM certificates trusted for the upstream, in addition to the system's, for upstreams with a private CA"`
}

// headersNotSet are managed by the HTTP machinery or describe the connection, not the
// request, so a rule must not set them.
var headersNotSet = []string{
	"Host", "Content-Length", "Transfer-Encoding", "Connection", "Keep-Alive", "Proxy-Connection",
	"Proxy-Authenticate", "Proxy-Authorization", "Te", "Trailer", "Upgrade",
}

// ruleConfigFrom validates the config of a rule with action in environment env.
func (s *Server) ruleConfigFrom(ctx context.Context, env, action string, in RuleConfigInput) (store.RuleConfig, error) {
	secrets, err := s.ruleSecrets(ctx, env)
	if err != nil {
		return store.RuleConfig{}, apiError(err)
	}
	return s.checkRuleConfig(action, in, secrets)
}

// checkRuleConfig validates the config of a rule with action. The secrets are the ones its
// references may name; they are read from the environment, or from an import file.
func (s *Server) checkRuleConfig(action string, in RuleConfigInput, secrets []store.Secret) (store.RuleConfig, error) {
	if action == store.ActionCaddy || in.Caddyfile != "" {
		return s.caddyConfigFrom(action, in, secrets)
	}
	config, err := overridesFrom(action, in)
	if err != nil {
		return store.RuleConfig{}, err
	}
	if len(in.Headers) == 0 {
		return config, nil
	}
	if action != store.ActionProxy {
		return store.RuleConfig{}, huma.Error422UnprocessableEntity("only proxy rules set headers")
	}
	headers := make(map[string]string, len(in.Headers))
	for name, value := range in.Headers {
		if !httpguts.ValidHeaderFieldName(name) {
			return store.RuleConfig{}, huma.Error422UnprocessableEntity(fmt.Sprintf("%q is not a valid header name", name))
		}
		canonical := textproto.CanonicalMIMEHeaderKey(name)
		if slices.Contains(headersNotSet, canonical) {
			return store.RuleConfig{}, huma.Error422UnprocessableEntity(fmt.Sprintf("rules can't set the %s header", canonical))
		}
		if _, dup := headers[canonical]; dup {
			return store.RuleConfig{}, huma.Error422UnprocessableEntity(fmt.Sprintf("the %s header is set twice", canonical))
		}
		if !httpguts.ValidHeaderFieldValue(value) || len(value) > 8<<10 {
			return store.RuleConfig{}, huma.Error422UnprocessableEntity(fmt.Sprintf("the value of %s is not a valid header value", canonical))
		}
		for _, ref := range gateway.SecretRefs(value) {
			if !slices.ContainsFunc(secrets, func(s store.Secret) bool { return s.Name == ref }) {
				return store.RuleConfig{}, huma.Error422UnprocessableEntity(fmt.Sprintf("%s refers to {secret.%s}, but this environment has no secret %s", canonical, ref, ref))
			}
		}
		headers[canonical] = value
	}
	config.Headers = headers
	return config, nil
}

// maxCAs bounds the certificates a proxy rule trusts for its upstream.
const maxCAs = 8

// overridesFrom checks where a proxy rule sends its requests: the upstream, the Host header, the
// TLS server name and the CA. Only proxy rules have them.
func overridesFrom(action string, in RuleConfigInput) (store.RuleConfig, error) {
	var c store.RuleConfig
	if in.Upstream == "" && in.HostHeader == "" && in.SNI == "" && in.CA == "" {
		return c, nil
	}
	if action != store.ActionProxy {
		return c, huma.Error422UnprocessableEntity("only proxy rules can send requests to another upstream, host or CA")
	}
	var err error
	if in.Upstream != "" {
		if c.Upstream, err = upstreamFrom(in.Upstream); err != nil {
			return c, err
		}
	}
	if in.HostHeader != "" {
		if c.HostHeader, err = hostNameFrom("hostHeader", in.HostHeader); err != nil {
			return c, err
		}
	}
	if in.SNI != "" {
		if c.SNI, err = hostNameFrom("sni", in.SNI); err != nil {
			return c, err
		}
	}
	if in.CA != "" {
		if err := checkCAs(in.CA); err != nil {
			return c, err
		}
		c.CA = in.CA
	}
	return c, nil
}

// upstreamFrom checks an upstream, a host or host:port, and returns it normalized.
func upstreamFrom(in string) (string, error) {
	host, port := strings.TrimSpace(in), ""
	if h, p, err := net.SplitHostPort(host); err == nil {
		host, port = h, p
	} else {
		host = strings.Trim(host, "[]")
	}
	name, err := hostNameFrom("upstream", host)
	if err != nil {
		return "", err
	}
	if port == "" {
		return name, nil
	}
	n, err := strconv.Atoi(port)
	if err != nil || n < 1 || n > 65535 {
		return "", huma.Error422UnprocessableEntity(fmt.Sprintf("upstream %s has port %q; ports are 1 to 65535", in, port))
	}
	return net.JoinHostPort(name, strconv.Itoa(n)), nil
}

// hostNameFrom checks a host name or IP address, with no wildcard, and returns it normalized.
func hostNameFrom(field, in string) (string, error) {
	host, err := policy.ValidPattern(in)
	if err != nil || strings.Contains(host, "*") {
		return "", huma.Error422UnprocessableEntity(fmt.Sprintf("%s %q is not a host name or IP address", field, in))
	}
	return host, nil
}

// checkCAs checks that text holds PEM certificates, and nothing else: a private key has no
// business in a rule.
func checkCAs(text string) error {
	rest := []byte(text)
	n := 0
	for {
		var block *pem.Block
		block, rest = pem.Decode(rest)
		if block == nil {
			break
		}
		if block.Type != "CERTIFICATE" {
			return huma.Error422UnprocessableEntity(fmt.Sprintf("the CA holds a %s block; only CERTIFICATE blocks belong there", block.Type))
		}
		if _, err := x509.ParseCertificate(block.Bytes); err != nil {
			return huma.Error422UnprocessableEntity("the CA holds an invalid certificate: " + err.Error())
		}
		n++
	}
	switch {
	case n == 0:
		return huma.Error422UnprocessableEntity("the CA is not PEM-encoded certificates")
	case n > maxCAs:
		return huma.Error422UnprocessableEntity(fmt.Sprintf("the CA holds %d certificates; at most %d", n, maxCAs))
	}
	return nil
}

// ruleFrom validates in and returns the rule it describes in environment env.
// caddyConfigFrom validates the config of a caddy rule: a Caddyfile that Caddy accepts and
// only sends secrets to hosts they are bound to.
func (s *Server) caddyConfigFrom(action string, in RuleConfigInput, secrets []store.Secret) (store.RuleConfig, error) {
	switch {
	case action != store.ActionCaddy:
		return store.RuleConfig{}, huma.Error422UnprocessableEntity("only caddy rules have a Caddyfile")
	case len(in.Headers) > 0:
		return store.RuleConfig{}, huma.Error422UnprocessableEntity("only proxy rules set headers; a Caddyfile sets them with header_up")
	case in.Upstream != "" || in.HostHeader != "" || in.SNI != "" || in.CA != "":
		return store.RuleConfig{}, huma.Error422UnprocessableEntity("only proxy rules can send requests to another upstream, host or CA")
	case strings.TrimSpace(in.Caddyfile) == "":
		return store.RuleConfig{}, huma.Error422UnprocessableEntity("caddy rules need a Caddyfile")
	case s.Caddy == nil:
		return store.RuleConfig{}, huma.Error422UnprocessableEntity("caddy rules are not available")
	}
	compiled, err := s.Caddy.Check(in.Caddyfile)
	if err != nil {
		return store.RuleConfig{}, huma.Error422UnprocessableEntity("Caddyfile: " + err.Error())
	}
	for _, name := range slices.Sorted(maps.Keys(compiled.Secrets)) {
		named := slices.DeleteFunc(slices.Clone(secrets), func(s store.Secret) bool { return s.Name != name })
		if len(named) == 0 {
			return store.RuleConfig{}, huma.Error422UnprocessableEntity(fmt.Sprintf("the Caddyfile refers to {secret.%s}, but this environment has no secret %s", name, name))
		}
		for _, host := range compiled.Secrets[name] {
			// Secrets of the same name in other scopes are checked per sandbox when sent.
			if !slices.ContainsFunc(named, func(s store.Secret) bool {
				return slices.ContainsFunc(s.Hosts, func(p string) bool { return policy.Covers(p, host) })
			}) {
				return store.RuleConfig{}, huma.Error422UnprocessableEntity(fmt.Sprintf("the Caddyfile sends {secret.%s} to %s, but the secret is not bound to %s", name, host, host))
			}
		}
	}
	return store.RuleConfig{Caddyfile: in.Caddyfile}, nil
}

func (s *Server) ruleFrom(ctx context.Context, env string, in RuleInput) (store.Rule, error) {
	host, err := policy.ValidPattern(in.Host)
	if err != nil {
		return store.Rule{}, apiError(err)
	}
	if in.SandboxID != "" {
		_, err := s.publicSandbox(ctx, env, in.SandboxID)
		if errors.Is(err, store.ErrNotFound) {
			// One of Studio's own VMs may have rules of its own too: an MCP server's or a browser.
			var helper *store.RuleHelper
			if helper, err = s.ruleHelper(ctx, env, in.SandboxID); err == nil && helper == nil {
				err = store.ErrNotFound
			}
			if err == nil && helper.Kind == ruleHelperMCP && in.BrowserOnly {
				return store.Rule{}, huma.Error422UnprocessableEntity("an MCP server's VM has no browser: a browser-only rule can't be scoped to it")
			}
		}
		if errors.Is(err, store.ErrNotFound) {
			return store.Rule{}, huma.Error422UnprocessableEntity(fmt.Sprintf("sandbox %s is not in this environment", in.SandboxID))
		}
		if err != nil {
			return store.Rule{}, apiError(err)
		}
	}
	if in.TeammateID != "" && in.SandboxID != "" {
		return store.Rule{}, huma.Error422UnprocessableEntity("a rule is scoped to a sandbox or a teammate, not both")
	}
	if err := s.checkTeammate(ctx, env, in.TeammateID); err != nil {
		return store.Rule{}, err
	}
	config, err := s.ruleConfigFrom(ctx, env, in.Action, in.Config)
	if err != nil {
		return store.Rule{}, err
	}
	method, path, err := requestPattern(in.Action, in.Method, in.PathPrefix)
	if err != nil {
		return store.Rule{}, err
	}
	ranges, err := policy.ValidPortRanges(in.PortRanges)
	if err != nil {
		return store.Rule{}, huma.Error422UnprocessableEntity(err.Error())
	}
	return store.Rule{EnvironmentID: env, SandboxID: in.SandboxID, TeammateID: in.TeammateID, Host: host, Ports: in.Ports, PortRanges: ranges, Action: in.Action, Config: config, Note: in.Note, Method: method, PathPrefix: path, BrowserOnly: in.BrowserOnly}, nil
}

// requestPattern checks the method and path a rule names: only allow and deny rules can name
// them, and they must be valid.
func requestPattern(action, method, pathPrefix string) (string, string, error) {
	if method == "" && pathPrefix == "" {
		return "", "", nil
	}
	if action != store.ActionAllow && action != store.ActionDeny {
		return "", "", huma.Error422UnprocessableEntity("only allow and deny rules can name a method or path")
	}
	m, err := policy.ValidMethod(method)
	if err != nil {
		return "", "", huma.Error422UnprocessableEntity(err.Error())
	}
	p, err := policy.ValidPathPrefix(pathPrefix)
	if err != nil {
		return "", "", huma.Error422UnprocessableEntity(err.Error())
	}
	return m, p, nil
}

// expiryFrom checks when a rule expires: it must still be in the future.
func expiryFrom(expires *time.Time) (*time.Time, error) {
	if expires != nil && !expires.After(time.Now()) {
		return nil, huma.Error422UnprocessableEntity(policy.ErrExpired.Error())
	}
	return expires, nil
}

type rulePath struct {
	Env string `path:"env" doc:"Environment ID"`
	ID  string `path:"id" doc:"Rule ID"`
}

func (s *Server) registerNetwork(api huma.API) {
	type listIn struct {
		Status string `query:"status" enum:"pending,approved,denied,dismissed,all" default:"pending" doc:"Statuses to list; all lists every status"`
	}
	huma.Register(api, huma.Operation{
		OperationID: "listApprovals", Method: http.MethodGet, Path: "/api/approvals", Tags: []string{"approvals"},
		Description: "Approvals of every environment, newest first. Pending ones wait for the user on Home.",
	}, func(ctx context.Context, in *listIn) (*struct{ Body []ApprovalView }, error) {
		list, err := s.approvalViews(ctx, "", in.Status)
		return &struct{ Body []ApprovalView }{list}, apiError(err)
	})

	type envApprovalsIn struct {
		Env    string `path:"env" doc:"Environment ID"`
		Status string `query:"status" enum:"pending,approved,denied,dismissed,all" default:"all" doc:"Statuses to list; all lists every status"`
	}
	huma.Register(api, huma.Operation{
		OperationID: "listEnvironmentApprovals", Method: http.MethodGet, Path: "/api/environments/{env}/approvals", Tags: []string{"approvals"},
	}, func(ctx context.Context, in *envApprovalsIn) (*struct{ Body []ApprovalView }, error) {
		if err := s.checkEnvironment(ctx, in.Env); err != nil {
			return nil, err
		}
		list, err := s.approvalViews(ctx, in.Env, in.Status)
		return &struct{ Body []ApprovalView }{list}, apiError(err)
	})

	type approvalIn struct {
		Env string `path:"env" doc:"Environment ID"`
		ID  string `path:"id" doc:"Approval ID"`
	}
	huma.Register(api, huma.Operation{
		OperationID: "getApproval", Method: http.MethodGet, Path: "/api/environments/{env}/approvals/{id}", Tags: []string{"approvals"},
		Description: "One approval in any status, such as a git push review a link points to.",
	}, func(ctx context.Context, in *approvalIn) (*struct{ Body ApprovalView }, error) {
		a, err := s.Store.Approval(ctx, in.Env, in.ID)
		if err != nil {
			return nil, apiError(err)
		}
		return &struct{ Body ApprovalView }{s.approvalView(ctx, a)}, nil
	})

	s.registerDecide(api)
	s.registerGrants(api)

	type revertIn struct {
		Env string `path:"env" doc:"Environment ID"`
		ID  string `path:"id" doc:"Approval ID"`
	}
	huma.Register(api, huma.Operation{
		OperationID: "revertApproval", Method: http.MethodPost, Path: "/api/environments/{env}/approvals/{id}/revert", Tags: []string{"approvals"},
		Description: "Undoes a decision the AI reviewer made: its rule is deleted, and the request is asked about from then on. Other decisions can't be reverted.",
	}, func(ctx context.Context, in *revertIn) (*struct{ Body ApprovalView }, error) {
		a, err := s.Policy.Revert(ctx, in.Env, in.ID)
		if err != nil {
			return nil, apiError(err)
		}
		return &struct{ Body ApprovalView }{s.approvalView(ctx, a)}, nil
	})

	huma.Register(api, huma.Operation{
		OperationID: "getReviewer", Method: http.MethodGet, Path: "/api/environments/{env}/reviewer", Tags: []string{"network"},
		Description: "Whether the assisted level can ask an AI reviewer: the environment needs a provider whose utility model can be called.",
	}, func(ctx context.Context, in *envPath) (*struct{ Body reviewerView }, error) {
		if err := s.checkEnvironment(ctx, in.Env); err != nil {
			return nil, err
		}
		v, err := s.reviewer(ctx, in.Env)
		return &struct{ Body reviewerView }{v}, apiError(err)
	})

	huma.Register(api, huma.Operation{
		OperationID: "listRules", Method: http.MethodGet, Path: "/api/environments/{env}/rules", Tags: []string{"network"},
	}, func(ctx context.Context, in *envPath) (*struct{ Body []store.Rule }, error) {
		if err := s.checkEnvironment(ctx, in.Env); err != nil {
			return nil, err
		}
		list, err := s.Store.Rules(ctx, in.Env)
		helpers := map[string]*store.RuleHelper{} // by sandbox ID: rules share their VMs
		for i := range list {
			list[i] = s.withReach(ctx, list[i])
			if id := list[i].SandboxID; id != "" {
				h, seen := helpers[id]
				if !seen {
					h, _ = s.ruleHelper(ctx, in.Env, id)
					helpers[id] = h
				}
				list[i].Helper = h
			}
		}
		return &struct{ Body []store.Rule }{list}, apiError(err)
	})

	type createRuleIn struct {
		Env  string `path:"env" doc:"Environment ID"`
		Body struct {
			RuleInput
			ExpiresAt *time.Time `json:"expiresAt,omitempty" doc:"When the rule stops matching; it must be in the future. Empty means it never expires"`
			Lifetime  string     `json:"lifetime,omitempty" maxLength:"32" doc:"How long the rule holds, in place of expiresAt: always, or a time such as 1h or 30m (a minute to 30 days), which Studio counts from now"`
		}
	}
	huma.Register(api, huma.Operation{
		OperationID: "createRule", Method: http.MethodPost, Path: "/api/environments/{env}/rules", Tags: []string{"network"},
		DefaultStatus: http.StatusCreated,
	}, func(ctx context.Context, in *createRuleIn) (*struct{ Body store.Rule }, error) {
		if err := s.checkEnvironment(ctx, in.Env); err != nil {
			return nil, err
		}
		expires := in.Body.ExpiresAt
		if in.Body.Lifetime != "" {
			// A rule is kept, so it is for good or for a time; Studio counts the time.
			l, err := approvals.ParseLifetime(in.Body.Lifetime)
			if err == nil && l.Kind != approvals.Always && l.For == 0 {
				err = fmt.Errorf("%w: a rule holds for a time such as 1h, or always", approvals.ErrLifetime)
			}
			if err == nil && expires != nil {
				err = fmt.Errorf("%w: give lifetime or expiresAt, not both", approvals.ErrLifetime)
			}
			if err != nil {
				return nil, huma.Error422UnprocessableEntity(err.Error())
			}
			expires = l.Expiry(time.Now())
		}
		r, err := s.changeRule(ctx, in.Env, ruleChange{Input: in.Body.RuleInput, Expires: expires}, nil)
		if err != nil {
			return nil, httpError(err)
		}
		return &struct{ Body store.Rule }{s.withHelper(ctx, s.withReach(ctx, r))}, nil
	})

	type updateRuleIn struct {
		Env  string `path:"env" doc:"Environment ID"`
		ID   string `path:"id" doc:"Rule ID"`
		Body RuleInput
	}
	huma.Register(api, huma.Operation{
		OperationID: "updateRule", Method: http.MethodPut, Path: "/api/environments/{env}/rules/{id}", Tags: []string{"network"},
	}, func(ctx context.Context, in *updateRuleIn) (*struct{ Body store.Rule }, error) {
		old, err := s.Store.Rule(ctx, in.Env, in.ID)
		if err != nil {
			return nil, apiError(err)
		}
		r, err := s.changeRule(ctx, in.Env, ruleChange{ID: old.ID, Input: in.Body}, nil)
		if err != nil {
			return nil, httpError(err)
		}
		return &struct{ Body store.Rule }{s.withHelper(ctx, s.withReach(ctx, r))}, nil
	})

	huma.Register(api, huma.Operation{
		OperationID: "deleteRule", Method: http.MethodDelete, Path: "/api/environments/{env}/rules/{id}", Tags: []string{"network"},
		DefaultStatus: http.StatusNoContent,
	}, func(ctx context.Context, in *rulePath) (*struct{}, error) {
		_, err := s.changeRule(ctx, in.Env, ruleChange{ID: in.ID, Delete: true}, nil)
		return nil, httpError(err)
	})

	huma.Register(api, huma.Operation{
		OperationID: "getTrackers", Method: http.MethodGet, Path: "/api/environments/{env}/trackers", Tags: []string{"network"},
		Description: "The built-in tracker list and whether the environment's browsers are denied it.",
	}, func(ctx context.Context, in *envPath) (*struct{ Body trackersView }, error) {
		v, err := s.trackers(ctx, in.Env)
		return &struct{ Body trackersView }{v}, err
	})

	type setTrackersIn struct {
		Env  string `path:"env" doc:"Environment ID"`
		Body struct {
			Block bool `json:"block" doc:"Deny the listed domains to the environment's browsers unless a rule allows them"`
		}
	}
	huma.Register(api, huma.Operation{
		OperationID: "setTrackers", Method: http.MethodPut, Path: "/api/environments/{env}/trackers", Tags: []string{"network"},
	}, func(ctx context.Context, in *setTrackersIn) (*struct{ Body trackersView }, error) {
		if err := s.checkEnvironment(ctx, in.Env); err != nil {
			return nil, err
		}
		if err := s.Store.SetBlockTrackers(ctx, in.Env, in.Body.Block); err != nil {
			return nil, apiError(err)
		}
		v, err := s.trackers(ctx, in.Env)
		return &struct{ Body trackersView }{v}, err
	})

	type setLevelIn struct {
		Env  string `path:"env" doc:"Environment ID"`
		Body struct {
			Level string `json:"level" enum:"locked,guarded,assisted,open" doc:"What happens when no rule matches: locked asks, guarded allows the curated list and asks, assisted also asks an AI reviewer, open allows public addresses"`
		}
	}
	huma.Register(api, huma.Operation{
		OperationID: "setSecurityLevel", Method: http.MethodPut, Path: "/api/environments/{env}/security-level", Tags: []string{"network"},
		Description: "Sets the environment's security level. It applies to the connections made after the change; approvals already waiting stay as they are. Teammates can override it.",
	}, func(ctx context.Context, in *setLevelIn) (*struct{ Body store.Environment }, error) {
		if err := s.checkEnvironment(ctx, in.Env); err != nil {
			return nil, err
		}
		if err := s.Store.SetSecurityLevel(ctx, in.Env, in.Body.Level); err != nil {
			return nil, apiError(err)
		}
		e, err := s.Store.Environment(ctx, in.Env)
		return &struct{ Body store.Environment }{e}, apiError(err)
	})

	type setUnknownIn struct {
		Env  string `path:"env" doc:"Environment ID"`
		Body struct {
			Unknown string `json:"unknown" enum:"ask,deny" doc:"ask holds an action nothing has answered and asks you; deny records the request and fails the action at once"`
		}
	}
	huma.Register(api, huma.Operation{
		OperationID: "setUnknown", Method: http.MethodPut, Path: "/api/environments/{env}/unknown", Tags: []string{"approvals"},
		Description: "Sets what becomes of a request that nothing has answered, of any kind: no standing answer covers it, the security level doesn't allow it " +
			"and no reviewer decided it. With ask, the action is held and the request waits for you, as always. With deny, for an environment nobody watches, " +
			"the request is recorded the same way and the action fails at once: a connection is refused, a tool hears that nobody is asked, an agent's own " +
			"permission prompt is answered no. Allow what such an environment needs ahead: a rule with a lifetime, or an answer to a recorded request, " +
			"which covers the next try. It applies to requests made after the change.",
	}, func(ctx context.Context, in *setUnknownIn) (*struct{ Body store.Environment }, error) {
		if err := s.checkEnvironment(ctx, in.Env); err != nil {
			return nil, err
		}
		if err := s.Store.SetUnknown(ctx, in.Env, in.Body.Unknown); err != nil {
			return nil, apiError(err)
		}
		// What decides the environment's requests changed: open pages read it again, also
		// when a shell changed it.
		if s.Bus != nil {
			s.Bus.Publish(events.Event{Topic: events.TopicRules, EnvironmentID: in.Env})
		}
		e, err := s.Store.Environment(ctx, in.Env)
		return &struct{ Body store.Environment }{e}, apiError(err)
	})

	type setTeammateLevelIn struct {
		Env  string `path:"env" doc:"Environment ID"`
		ID   string `path:"id" doc:"Teammate ID"`
		Body struct {
			Level string `json:"level" doc:"The level of the teammate's sandboxes, one of locked, guarded, assisted or open; empty hands the teammate back to the environment's level"`
		}
	}
	huma.Register(api, huma.Operation{
		OperationID: "setTeammateSecurityLevel", Method: http.MethodPut, Path: "/api/environments/{env}/teammates/{id}/security-level", Tags: []string{"network"},
		Description: "Overrides the environment's security level for one teammate's sandboxes, or clears the override.",
	}, func(ctx context.Context, in *setTeammateLevelIn) (*struct{ Body store.Teammate }, error) {
		if in.Body.Level != "" && !slices.Contains(store.Levels, in.Body.Level) {
			return nil, huma.Error422UnprocessableEntity(fmt.Sprintf("%q is not a security level", in.Body.Level))
		}
		if err := s.checkEnvironment(ctx, in.Env); err != nil {
			return nil, err
		}
		var t store.Teammate
		if err := s.settingsEdit(ctx, in.Env, []string{in.ID}, func(ctx context.Context) error {
			var err error
			t, err = s.Store.SetTeammateSecurityLevel(ctx, in.Env, in.ID, in.Body.Level)
			return err
		}); err != nil {
			return nil, apiError(err)
		}
		s.publishTeammates(in.Env)
		return &struct{ Body store.Teammate }{t}, nil
	})

	huma.Register(api, huma.Operation{
		OperationID: "getCurated", Method: http.MethodGet, Path: "/api/environments/{env}/curated", Tags: []string{"network"},
		Description: "The curated list of development infrastructure, shipped with Studio, and the entries this environment turned off.",
	}, func(ctx context.Context, in *envPath) (*struct{ Body curatedView }, error) {
		v, err := s.curated(ctx, in.Env)
		return &struct{ Body curatedView }{v}, err
	})

	type setCuratedIn struct {
		Env  string `path:"env" doc:"Environment ID"`
		Body struct {
			Disabled []string `json:"disabled" maxItems:"64" doc:"The IDs of the curated entries this environment turns off. The whole list, which replaces the current one"`
		}
	}
	huma.Register(api, huma.Operation{
		OperationID: "setCurated", Method: http.MethodPut, Path: "/api/environments/{env}/curated", Tags: []string{"network"},
		Description: "Turns curated entries off or on for the environment. A turned-off entry is asked about like any other host.",
	}, func(ctx context.Context, in *setCuratedIn) (*struct{ Body curatedView }, error) {
		if err := s.checkEnvironment(ctx, in.Env); err != nil {
			return nil, err
		}
		_, entries := policy.CuratedList()
		off := []string{}
		for _, id := range in.Body.Disabled {
			if !slices.ContainsFunc(entries, func(e policy.CuratedEntry) bool { return e.ID == id }) {
				return nil, huma.Error422UnprocessableEntity(fmt.Sprintf("%q is not an entry of the curated list", id))
			}
			if !slices.Contains(off, id) {
				off = append(off, id)
			}
		}
		slices.Sort(off)
		if err := s.Store.SetCuratedOff(ctx, in.Env, off); err != nil {
			return nil, apiError(err)
		}
		v, err := s.curated(ctx, in.Env)
		return &struct{ Body curatedView }{v}, err
	})

	huma.Register(api, huma.Operation{
		OperationID: "listConnections", Method: http.MethodGet, Path: "/api/environments/{env}/sandboxes/{id}/connections", Tags: []string{"network"},
		Description: "The sandbox's most recent connections, newest first. The log is kept in memory only.",
	}, func(ctx context.Context, in *sandboxPath) (*struct{ Body []gateway.Conn }, error) {
		if _, err := s.publicSandbox(ctx, in.Env, in.ID); err != nil {
			return nil, apiError(err)
		}
		return &struct{ Body []gateway.Conn }{s.Conns.List(in.ID)}, nil
	})

	recordings := func(ctx context.Context, envID, id string) error {
		if s.Records == nil {
			return huma.Error503ServiceUnavailable("Recording traffic isn't available.")
		}
		_, err := s.publicSandbox(ctx, envID, id)
		return apiError(err)
	}
	huma.Register(api, huma.Operation{
		OperationID: "getRecording", Method: http.MethodGet, Path: "/api/environments/{env}/sandboxes/{id}/recording", Tags: []string{"network"},
		Description: "Whether the sandbox's intercepted traffic is being recorded, and how much was kept.",
	}, func(ctx context.Context, in *sandboxPath) (*struct{ Body gateway.RecordingState }, error) {
		if err := recordings(ctx, in.Env, in.ID); err != nil {
			return nil, err
		}
		return &struct{ Body gateway.RecordingState }{s.Records.State(in.ID)}, nil
	})
	huma.Register(api, huma.Operation{
		OperationID: "setRecording", Method: http.MethodPut, Path: "/api/environments/{env}/sandboxes/{id}/recording", Tags: []string{"network"},
		Description: "Starts or stops recording the HTTP requests the sandbox makes over the connections Studio intercepts (a browser VM's HTTPS, proxy and Caddy rules, hosts with secrets), with their responses. A recording stops by itself after 15 minutes; starting it again restarts the 15 minutes. What it kept is in memory only and goes an hour after it stopped, or when it is cleared.",
	}, func(ctx context.Context, in *struct {
		Env  string `path:"env" doc:"Environment ID"`
		ID   string `path:"id" doc:"Sandbox ID"`
		Body struct {
			Recording bool `json:"recording"`
		}
	}) (*struct{ Body gateway.RecordingState }, error) {
		if err := recordings(ctx, in.Env, in.ID); err != nil {
			return nil, err
		}
		if in.Body.Recording {
			return &struct{ Body gateway.RecordingState }{s.Records.Start(in.ID, gateway.RecordFor)}, nil
		}
		return &struct{ Body gateway.RecordingState }{s.Records.Stop(in.ID)}, nil
	})
	huma.Register(api, huma.Operation{
		OperationID: "clearRecording", Method: http.MethodDelete, Path: "/api/environments/{env}/sandboxes/{id}/recording", Tags: []string{"network"},
		Description:   "Stops recording the sandbox's traffic and drops what was kept.",
		DefaultStatus: http.StatusNoContent,
	}, func(ctx context.Context, in *sandboxPath) (*struct{}, error) {
		if err := recordings(ctx, in.Env, in.ID); err != nil {
			return nil, err
		}
		s.Records.Forget(in.ID)
		return nil, nil
	})
	huma.Register(api, huma.Operation{
		OperationID: "listRecordedRequests", Method: http.MethodGet, Path: "/api/environments/{env}/sandboxes/{id}/recording/requests", Tags: []string{"network"},
		Description: "The requests the sandbox's recording kept, newest first, with their responses: what the sandbox sent and got, with secret values masked.",
	}, func(ctx context.Context, in *sandboxPath) (*struct{ Body []gateway.Exchange }, error) {
		if err := recordings(ctx, in.Env, in.ID); err != nil {
			return nil, err
		}
		return &struct{ Body []gateway.Exchange }{s.Records.List(in.ID)}, nil
	})
}

// reviewerView says whether the AI reviewer of the assisted level can answer, and with which model.
type reviewerView struct {
	Available bool   `json:"available" doc:"Whether the assisted level asks the AI reviewer; without a utility model it asks the user, as guarded does"`
	Provider  string `json:"provider,omitempty" doc:"The provider whose utility model answers"`
	Model     string `json:"model,omitempty" doc:"The utility model that answers"`
}

// withReach fills in r.Unreachable.
// The kinds of RuleHelper.
const (
	ruleHelperMCP     = "mcp-server"
	ruleHelperBrowser = "browser"
)

// ruleHelper describes the sandbox sandboxID of environment env when it is one of Studio's own
// VMs that a rule may name: an MCP server's broker VM or a teammate's browser VM. It is nil for
// any other sandbox, and the error is store.ErrNotFound for none.
func (s *Server) ruleHelper(ctx context.Context, env, sandboxID string) (*store.RuleHelper, error) {
	sb, err := s.Store.Sandbox(ctx, env, sandboxID)
	if err != nil {
		return nil, err
	}
	switch sb.Kind {
	case store.SandboxKindMCPBroker:
		m, err := s.Store.BrokerServer(ctx, env, sb.ID)
		if errors.Is(err, store.ErrNotFound) {
			return &store.RuleHelper{Kind: ruleHelperMCP, Name: sb.Name}, nil
		}
		if err != nil {
			return nil, err
		}
		return &store.RuleHelper{Kind: ruleHelperMCP, Name: m.Title, MCPServerID: m.ID}, nil
	case store.SandboxKindBrowser:
		h := &store.RuleHelper{Kind: ruleHelperBrowser, Name: sb.Name, TeammateID: sb.TeammateID}
		if t, err := s.Store.Teammate(ctx, env, sb.TeammateID); err == nil {
			h.Name = t.Name
		}
		return h, nil
	}
	return nil, nil
}

// withHelper fills in r's Helper.
func (s *Server) withHelper(ctx context.Context, r store.Rule) store.Rule {
	if r.SandboxID != "" {
		r.Helper, _ = s.ruleHelper(ctx, r.EnvironmentID, r.SandboxID)
	}
	return r
}

func (s *Server) withReach(ctx context.Context, r store.Rule) store.Rule {
	if s.Reach != nil {
		r.Unreachable = s.Reach.Unreachable(ctx, r)
	}
	return r
}

func (s *Server) reviewer(ctx context.Context, env string) (reviewerView, error) {
	prov, ok, err := agentmem.EnvironmentUtility(ctx, s.Store, env)
	if err != nil {
		return reviewerView{}, err
	}
	if !ok {
		return reviewerView{}, nil
	}
	m, _ := agentmem.UtilityFor(prov)
	return reviewerView{Available: true, Provider: prov.Name, Model: m.Model}, nil
}

// curatedView is the curated list, with the environment's switch for each entry.
type curatedView struct {
	Version string             `json:"version" doc:"The version of the curated list"`
	Entries []curatedEntryView `json:"entries"`
}

type curatedEntryView struct {
	ID      string   `json:"id"`
	Name    string   `json:"name"`
	Group   string   `json:"group"`
	Hosts   []string `json:"hosts"`
	Ports   []int    `json:"ports"`
	Enabled bool     `json:"enabled" doc:"Whether the guarded and assisted levels allow the entry's hosts"`
	// ReadOnly names the hosts of which only the reads are allowed.
	ReadOnly []string `json:"readOnly,omitempty" doc:"Hosts of the entry that also take writes. Only their reads are allowed; a write asks"`
}

func (s *Server) curated(ctx context.Context, env string) (curatedView, error) {
	e, err := s.Store.Environment(ctx, env)
	if err != nil {
		return curatedView{}, apiError(err)
	}
	version, entries := policy.CuratedList()
	v := curatedView{Version: version, Entries: make([]curatedEntryView, 0, len(entries))}
	for _, c := range entries {
		v.Entries = append(v.Entries, curatedEntryView{ID: c.ID, Name: c.Name, Group: c.Group, Hosts: c.Hosts, Ports: c.Ports, ReadOnly: c.ReadOnly, Enabled: !slices.Contains(e.CuratedOff, c.ID)})
	}
	return v, nil
}

// trackersView is the built-in tracker list and the environment's switch for it.
type trackersView struct {
	Version string   `json:"version" doc:"The version of the built-in tracker list"`
	Block   bool     `json:"block" doc:"Whether the environment's browsers are denied the listed domains"`
	Domains []string `json:"domains" doc:"The listed domains, sorted; an entry also covers its subdomains"`
}

func (s *Server) trackers(ctx context.Context, env string) (trackersView, error) {
	e, err := s.Store.Environment(ctx, env)
	if err != nil {
		return trackersView{}, apiError(err)
	}
	version, domains := policy.TrackerList()
	return trackersView{Version: version, Block: e.BlockTrackers, Domains: domains}, nil
}

// streamEvents sends change notifications as server-sent events; clients refetch what changed.
// The bus drops a subscriber that falls behind, which ends the stream so the client reconnects.
func (s *Server) streamEvents(w http.ResponseWriter, r *http.Request) {
	h := w.Header()
	h.Set("Content-Type", "text/event-stream")
	h.Set("Cache-Control", "no-cache")
	h.Set("X-Accel-Buffering", "no")
	ch, unsubscribe := s.Bus.Subscribe()
	defer unsubscribe()
	defer s.Bus.Watch()()
	rc := http.NewResponseController(w)
	fmt.Fprint(w, "retry: 2000\n\n")
	if rc.Flush() != nil {
		return
	}
	ping := time.NewTicker(20 * time.Second)
	defer ping.Stop()
	for {
		select {
		case <-r.Context().Done():
			return
		case <-ping.C:
			fmt.Fprint(w, ": ping\n\n")
		case e, ok := <-ch:
			if !ok {
				return
			}
			data, _ := json.Marshal(e)
			fmt.Fprintf(w, "data: %s\n\n", data)
		}
		if rc.Flush() != nil {
			return
		}
	}
}

// approvalPicture serves the nth picture a waiting pull request, comment or review shows, as
// Studio copied it out of the sandbox (gitreview/pictures.go). Once the draft is decided the
// copy is gone, and so is the picture.
func (s *Server) approvalPicture(w http.ResponseWriter, r *http.Request) {
	if s.Git == nil {
		http.Error(w, "git is not available", http.StatusServiceUnavailable)
		return
	}
	a, err := s.Store.Approval(r.Context(), r.PathValue("env"), r.PathValue("id"))
	if err != nil {
		http.Error(w, "no such approval", http.StatusNotFound)
		return
	}
	pics := gitreview.ApprovalPictures(a)
	n, err := strconv.Atoi(r.PathValue("n"))
	if err != nil || n < 0 || n >= len(pics) {
		http.Error(w, "the approval shows no such picture", http.StatusNotFound)
		return
	}
	file, err := s.Git.PictureFile(pics[n])
	if err != nil {
		http.Error(w, "the picture is gone", http.StatusNotFound)
		return
	}
	f, err := os.Open(file)
	if err != nil {
		http.Error(w, "the picture is gone", http.StatusNotFound)
		return
	}
	defer f.Close()
	h := w.Header()
	h.Set("Content-Type", pics[n].MIMEType)
	h.Set("Cache-Control", "private, max-age=86400")
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Content-Security-Policy", "default-src 'none'")
	http.ServeContent(w, r, "", time.Time{}, f)
}
