package api

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/danielgtaylor/huma/v2"

	"github.com/lukaskoebe/sandbox-studio/internal/gitreview"
	"github.com/lukaskoebe/sandbox-studio/internal/lead"
	"github.com/lukaskoebe/sandbox-studio/internal/mcp"
	"github.com/lukaskoebe/sandbox-studio/internal/notify"
	"github.com/lukaskoebe/sandbox-studio/internal/policy"
	"github.com/lukaskoebe/sandbox-studio/internal/store"
)

// NotifyElsewhere is an environment's "Also tell me in" (docs/notifications.md#also-tell-me-in):
// its settings and how the last message went.
type NotifyElsewhere struct {
	Settings NotifySettings `json:"settings"`
	Status   NotifyStatus   `json:"status"`
}

// The API's names for the notify types, so that the generated schemas say what they are.
type (
	// NotifySettings are an environment's "Also tell me in".
	NotifySettings notify.Settings
	// NotifyStatus is how the last message elsewhere went.
	NotifyStatus notify.Status
	// NotifyResult is what became of a test message.
	NotifyResult notify.Result
)

func notifyView(st notify.Settings, status notify.Status) NotifyElsewhere {
	return NotifyElsewhere{Settings: NotifySettings(st), Status: NotifyStatus(status)}
}

// registerNotify adds the settings of Studio's notifications elsewhere and their test.
func (s *Server) registerNotify(api huma.API) {
	tags := []string{"notifications"}
	type envIn struct {
		Env string `path:"env" doc:"Environment ID"`
	}
	type setIn struct {
		Env  string `path:"env" doc:"Environment ID"`
		Body NotifySettings
	}
	huma.Register(api, huma.Operation{
		OperationID: "getNotifyElsewhere", Method: http.MethodGet, Path: "/api/environments/{env}/notifications/elsewhere", Tags: tags,
		Summary: "Read where Studio also tells you that something needs you, and how the last message went",
	}, func(ctx context.Context, in *envIn) (*struct{ Body NotifyElsewhere }, error) {
		if err := s.notifyReady(ctx, in.Env); err != nil {
			return nil, err
		}
		st, err := s.Notify.Settings(ctx, in.Env)
		if err != nil {
			return nil, apiError(err)
		}
		return &struct{ Body NotifyElsewhere }{notifyView(st, s.Notify.Status(ctx, in.Env))}, nil
	})
	huma.Register(api, huma.Operation{
		OperationID: "setNotifyElsewhere", Method: http.MethodPut, Path: "/api/environments/{env}/notifications/elsewhere", Tags: tags,
		Summary: "Set where Studio also tells you that something needs you",
		Description: "Studio calls the tool of the MCP server with the arguments, {text} and {link} filled in, whenever something waits for you " +
			"(and, as what says, proposals and finished turns). It only tells: nothing that comes back is read, and no answer is taken from it. " +
			"Without mcpId and tool it tells nobody elsewhere. 404 for a server or tool the environment doesn't have, 422 for arguments that " +
			"aren't an object or don't say {text}.",
	}, func(ctx context.Context, in *setIn) (*struct{ Body NotifyElsewhere }, error) {
		if err := s.notifyReady(ctx, in.Env); err != nil {
			return nil, err
		}
		if err := s.checkNotifyTool(ctx, in.Env, notify.Settings(in.Body)); err != nil {
			return nil, err
		}
		if err := s.Notify.SetSettings(ctx, in.Env, notify.Settings(in.Body)); err != nil {
			return nil, notifyError(err)
		}
		st, err := s.Notify.Settings(ctx, in.Env)
		if err != nil {
			return nil, apiError(err)
		}
		return &struct{ Body NotifyElsewhere }{notifyView(st, s.Notify.Status(ctx, in.Env))}, nil
	})
	huma.Register(api, huma.Operation{
		OperationID: "testNotifyElsewhere", Method: http.MethodPost, Path: "/api/environments/{env}/notifications/elsewhere/test", Tags: tags,
		Summary: "Send a test message with these settings, kept or not",
		Description: "Calls the tool once with a test line and a link to the environment's Home. A call the server refused or failed is still 200, " +
			"with ok false and error. It counts toward the messages a minute; past them it is 429.",
	}, func(ctx context.Context, in *setIn) (*struct{ Body NotifyResult }, error) {
		if err := s.notifyReady(ctx, in.Env); err != nil {
			return nil, err
		}
		if err := s.checkNotifyTool(ctx, in.Env, notify.Settings(in.Body)); err != nil {
			return nil, err
		}
		res, err := s.Notify.Test(ctx, in.Env, notify.Settings(in.Body))
		if err != nil {
			return nil, notifyError(err)
		}
		return &struct{ Body NotifyResult }{NotifyResult(res)}, nil
	})
}

func (s *Server) notifyReady(ctx context.Context, env string) error {
	if s.Notify == nil {
		return huma.Error503ServiceUnavailable("notifications elsewhere are not available")
	}
	if _, err := s.Store.Environment(ctx, env); err != nil {
		return apiError(err)
	}
	return nil
}

// checkNotifyTool checks that the settings' server and tool are the environment's.
func (s *Server) checkNotifyTool(ctx context.Context, env string, st notify.Settings) error {
	if st.MCPID == "" && st.Tool == "" {
		return nil
	}
	if st.MCPID == "" || st.Tool == "" {
		return huma.Error422UnprocessableEntity("pick both a server and one of its tools")
	}
	m, err := s.Store.MCPServer(ctx, env, st.MCPID)
	if errors.Is(err, store.ErrNotFound) {
		return huma.Error404NotFound("the environment has no such MCP server")
	} else if err != nil {
		return apiError(err)
	}
	t, err := s.Store.MCPTool(ctx, m.ID, st.Tool)
	if errors.Is(err, store.ErrNotFound) || err == nil && t.State == store.MCPToolRemoved {
		return huma.Error404NotFound(m.Title + " lists no tool " + st.Tool)
	}
	return apiError(err)
}

func notifyError(err error) error {
	switch {
	case errors.Is(err, notify.ErrInvalid):
		return huma.Error422UnprocessableEntity(strings.TrimPrefix(err.Error(), notify.ErrInvalid.Error()+": "))
	case errors.Is(err, notify.ErrTooMany):
		return huma.NewError(http.StatusTooManyRequests, strings.TrimPrefix(err.Error(), notify.ErrTooMany.Error()+": "))
	}
	return apiError(err)
}

// NotifyCaller is how Studio's notifications call the tool the user picked: as Studio's own
// call through the MCP service, logged under the server's Calls as Studio's.
func (s *Server) NotifyCaller() notify.Caller {
	return func(ctx context.Context, env, mcpID, tool string, args json.RawMessage) (notify.Result, error) {
		if s.MCP == nil {
			return notify.Result{}, errors.New("MCP servers are not available")
		}
		m, err := s.Store.MCPServer(ctx, env, mcpID)
		if errors.Is(err, store.ErrNotFound) {
			return notify.Result{}, errors.New("the MCP server is gone: pick another in Settings → Notifications")
		} else if err != nil {
			return notify.Result{}, err
		}
		r, err := s.MCP.Notify(ctx, m, tool, args)
		switch {
		case errors.Is(err, mcp.ErrToolUnknown):
			return notify.Result{}, errors.New(m.Title + " lists no tool " + tool + " any more")
		case errors.Is(err, mcp.ErrServerBusy) && m.Status == "off":
			return notify.Result{}, errors.New(m.Title + " is off: turn it on under MCP servers")
		case errors.Is(err, mcp.ErrServerBusy):
			return notify.Result{}, errors.New(m.Title + " installs now: messages reach it once it is ready")
		case err != nil:
			return notify.Result{}, err
		}
		out := notify.Result{OK: r.OK, Error: r.Error, Answer: clipRunes(resultWords(r.Result), 500)}
		if !r.OK && out.Error == "" {
			out.Error = m.Title + " answered with an error: " + firstOf(out.Answer, "no words")
		}
		return out, nil
	}
}

// resultWords is the text of an MCP CallToolResult.
func resultWords(raw json.RawMessage) string {
	var r struct {
		Content []struct {
			Type string `json:"type"`
			Text string `json:"text"`
		} `json:"content"`
	}
	if json.Unmarshal(raw, &r) != nil {
		return ""
	}
	var parts []string
	for _, c := range r.Content {
		if c.Type == "text" && strings.TrimSpace(c.Text) != "" {
			parts = append(parts, strings.TrimSpace(c.Text))
		}
	}
	return strings.Join(parts, "\n")
}

func clipRunes(s string, n int) string {
	if utf8.RuneCountInString(s) <= n {
		return s
	}
	return string([]rune(s)[:n-1]) + "…"
}

// NotifyWho names a computer for a notification: its teammate with the computer in brackets,
// "Iris (web-app)", or the computer alone.
func (s *Server) NotifyWho(ctx context.Context, env, sandboxID string) string {
	if sandboxID == "" {
		return ""
	}
	sb, err := s.Store.Sandbox(ctx, env, sandboxID)
	if err != nil {
		return ""
	}
	if sb.TeammateID != "" {
		if t, err := s.Store.Teammate(ctx, env, sb.TeammateID); err == nil && t.Name != "" {
			return t.Name + " (" + sb.Name + ")"
		}
	}
	return sb.Name
}

// NotifyApproval says what a waiting approval asks in a notification's line, the path of the
// page that answers it, and whether it is a proposal.
func (s *Server) NotifyApproval(ctx context.Context, a store.Approval) (line, path string, proposal bool) {
	v := s.approvalView(ctx, a)
	who := s.NotifyWho(ctx, a.EnvironmentID, a.SandboxID)
	path = "/e/" + a.EnvironmentID
	switch {
	case a.Kind == gitreview.KindPush || a.Kind == gitreview.KindPR || a.Kind == gitreview.KindMerge:
		path += "/git/reviews/" + a.ID
	case a.Kind == lead.ApprovalKind && v.LeadPlan != nil && v.LeadPlan.PlanID != "":
		path += "/lead/plans/" + v.LeadPlan.PlanID
	}
	return NotifyLine(v, who), path, v.Proposed != nil
}

// imperatives start the summaries that read on after "wants to".
var imperatives = []string{"Push ", "Open a pull request", "Review ", "Comment on ", "Resolve ", "Merge ", "Fill ", "Call ", "Script ", "Watch "}

// NotifyLine is a waiting approval in a line for a notification elsewhere, from the same
// summary the TUI's lists show (ApprovalSummary): `Iris (web-app) wants to push 3 commits to
// main on github/acme/web: “Fix coupon rounding”.` who is the teammate and computer that
// asked, or empty. It never carries a tool's arguments, a diff or a secret's value.
func NotifyLine(v ApprovalView, who string) string {
	sum := oneLineOf(ApprovalSummary(v))
	if who == "" {
		who = ApprovalSource(v)
	}
	verb := false
	switch {
	case policy.IsNetworkKind(v.Kind) && v.Network != nil:
		sum, verb = "reach "+v.Network.Host, true
		if v.Network.Write {
			sum = "write to " + v.Network.Host
		}
	case v.Kind == "browser.action":
		verb = true
	default:
		for _, p := range imperatives {
			if strings.HasPrefix(sum, p) {
				verb = true
				break
			}
		}
	}
	if v.Kind == gitreview.KindPush && v.Git != nil && v.Git.Review != nil && len(v.Git.Review.Commits) > 0 {
		if subject := oneLineOf(v.Git.Review.Commits[0].Subject); subject != "" {
			sum += ": “" + clipRunes(subject, 80) + "”"
		}
	}
	var line string
	switch {
	case who != "" && verb:
		line = who + " wants to " + lowerFirst(sum)
	case verb:
		line = ApprovalKindTitle(v.Kind) + ": " + sum
	case who != "" && !mentions(sum, who):
		line = who + ": " + sum
	default:
		line = sum
	}
	line = clipRunes(line, 300)
	if r, _ := utf8.DecodeLastRuneInString(line); !strings.ContainsRune(".!?…", r) {
		line += "."
	}
	return line
}

// mentions says whether the summary already names who asked: the teammate or the computer.
func mentions(sum, who string) bool {
	name, computer, _ := strings.Cut(who, " (")
	computer = strings.TrimSuffix(computer, ")")
	return strings.Contains(sum, name) || computer != "" && strings.Contains(sum, computer)
}

func lowerFirst(s string) string {
	r, n := utf8.DecodeRuneInString(s)
	if n == 0 {
		return s
	}
	// "Open a pull request" reads on; a name such as "GitHub" isn't a verb and isn't here.
	return string(unicode.ToLower(r)) + s[n:]
}
