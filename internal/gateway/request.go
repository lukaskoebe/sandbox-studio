package gateway

import (
	"encoding/base64"
	"errors"
	"fmt"
	"mime"
	"net/http"
	"net/url"
	"strings"
	"unicode/utf8"

	"github.com/lukaskoebe/sandbox-studio/internal/approvals"
	"github.com/lukaskoebe/sandbox-studio/internal/policy"
	"github.com/lukaskoebe/sandbox-studio/internal/secrets"
	"github.com/lukaskoebe/sandbox-studio/internal/store"
)

// decideRequest decides one request on a terminated connection of a browser VM. The request
// goes on if the policy allows it, which may take the user's answer; otherwise the message says
// why it was refused, and is returned. all are the secrets the sandbox's requests may carry.
func (g *Gateway) decideRequest(r *http.Request, decider store.Sandbox, host string, port int, all []secrets.Binding) string {
	info := requestInfo(r, host)
	rule, err := g.Policy.Decide(r.Context(), policy.Request{
		EnvironmentID: decider.EnvironmentID, SandboxID: decider.ID, SandboxName: decider.Name,
		Host: host, Port: port, Browser: true, Deferred: true, HTTP: info,
		Placeholder: carriesPlaceholder(r, all, host),
	})
	where := fmt.Sprintf("%s:%d", host, port)
	switch {
	case err == nil && rule.Action == store.ActionDeny && info.Preflight != "":
		return fmt.Sprintf("A Sandbox Studio network rule blocks %s %s on %s, so its preflight fails.", info.Preflight, info.Path, where)
	case err == nil && rule.Action == store.ActionDeny:
		return fmt.Sprintf("A Sandbox Studio network rule blocks %s %s on %s.", info.Method, info.Path, where)
	case err == nil:
		return ""
	case errors.Is(err, policy.ErrNotAsked):
		return notAsked(err).Refusal("A request to "+where) + "."
	case errors.Is(err, policy.ErrUndecided):
		return fmt.Sprintf("Requests to %s are waiting for approval in Sandbox Studio. Retry once the user has allowed them.", where)
	case errors.Is(err, policy.ErrDismissed):
		return fmt.Sprintf("The user dismissed the request to %s.", where)
	case errors.Is(err, policy.ErrDenied):
		return fmt.Sprintf("The user denied the request to %s.", where)
	case errors.Is(err, policy.ErrTracker):
		return fmt.Sprintf("%s is on the tracker list that Sandbox Studio blocks in browsers.", host)
	case errors.Is(err, policy.ErrChromium):
		return fmt.Sprintf("Sandbox Studio blocks %s %s on %s: Chromium calls it for itself, and no page needs it.", info.Method, info.Path, where)
	case errors.Is(err, store.ErrTooManyAsks):
		return tooManyAsks("requests to " + where)
	}
	g.Log.Error("network policy", "sandbox", decider.ID, "host", host, "err", err)
	return fmt.Sprintf("Sandbox Studio could not decide the request to %s: %v", where, err)
}

// retryHint says how an agent learns that the user answered the approval err names, if it
// names one.
func retryHint(err error) string {
	var w policy.WaitingError
	if !errors.As(err, &w) || w.Approval == "" {
		return ""
	}
	return fmt.Sprintf(" `studio wait %s` waits for the answer.", w.Approval)
}

// notAsked is why nobody was asked about a request that ended with policy.ErrNotAsked.
func notAsked(err error) approvals.Answer {
	if errors.Is(err, policy.ErrAlone) {
		return approvals.Alone
	}
	return approvals.Deny
}

// tooManyAsks is the refusal of a request Studio didn't ask the user about, because the sandbox
// already has store.MaxWaitingNetwork requests waiting for an answer.
func tooManyAsks(what string) string {
	return fmt.Sprintf("Sandbox Studio didn't ask the user about %s: %d of this sandbox's requests already wait for approval. Retry once the user has answered some of them.", what, store.MaxWaitingNetwork)
}

// carriesPlaceholder reports whether a request holds the placeholder of a secret that host isn't
// bound to, which the rewrite refuses (intercept.go). The headers, the path and the query are
// checked, and the credentials of a Basic Authorization header decoded. A security level never
// allows such a request.
func carriesPlaceholder(r *http.Request, all []secrets.Binding, host string) bool {
	texts := []string{r.URL.EscapedPath(), r.URL.RawQuery}
	for name, values := range r.Header {
		for _, v := range values {
			texts = append(texts, v)
			if strings.EqualFold(name, "Authorization") && len(v) > 6 && strings.EqualFold(v[:6], "Basic ") {
				if decoded, err := base64.StdEncoding.DecodeString(strings.TrimSpace(v[6:])); err == nil {
					texts = append(texts, string(decoded))
				}
			}
		}
	}
	for _, b := range all {
		if b.Placeholder == "" || !b.Foreign && covers(b, host) {
			continue
		}
		for _, t := range texts {
			if strings.Contains(t, b.Placeholder) {
				return true
			}
		}
	}
	return false
}

// ruleRequest applies the request-level rules to a request on a connection that a proxy rule or a
// host rule allowed: a rule that denies the request refuses it, and nothing is asked about the
// others. On a connection the curated list allowed (curated), a read also passes and a write asks,
// holding the request. It returns what to refuse the request with, or "".
func (g *Gateway) ruleRequest(r *http.Request, decider store.Sandbox, host string, port int, curated bool) string {
	info := requestInfo(r, host)
	rule, err := g.Policy.Decide(r.Context(), policy.Request{
		EnvironmentID: decider.EnvironmentID, SandboxID: decider.ID, SandboxName: decider.Name,
		Host: host, Port: port, HTTP: info, RulesOnly: true, Curated: curated, Unasked: g.updating(decider) != "",
	})
	what := fmt.Sprintf("%s %s on %s", info.Method, info.Path, host)
	switch {
	case err == nil && rule.Action == store.ActionDeny:
		return fmt.Sprintf("A Sandbox Studio network rule blocks %s.", what)
	case err == nil:
		return ""
	case errors.Is(err, policy.ErrUpdating):
		return fmt.Sprintf("Sandbox Studio is updating a coding agent in this computer and doesn't ask about %s meanwhile. Try again in a few minutes.", what)
	case errors.Is(err, policy.ErrUndecided) && curated:
		return fmt.Sprintf("Sandbox Studio allows only reads on %s without asking. %s is waiting for approval: retry once the user has answered.", host, what) + retryHint(err)
	case errors.Is(err, policy.ErrUndecided):
		return ""
	case errors.Is(err, policy.ErrDenied), errors.Is(err, policy.ErrDismissed):
		return fmt.Sprintf("The user turned down %s.", what)
	case errors.Is(err, store.ErrTooManyAsks):
		return tooManyAsks(what)
	}
	g.Log.Error("network policy", "sandbox", decider.ID, "host", host, "err", err)
	return fmt.Sprintf("Sandbox Studio could not check the request %s: %v", what, err)
}

// requestInfo reads what a request says about itself, for its approval. Chromium sets the
// Sec-Fetch headers and page scripts can't, so they tell a top-level navigation from a
// subresource; the Referer is shown, never trusted. The query is left out: it can carry tokens.
func requestInfo(r *http.Request, host string) *policy.HTTPRequest {
	info := &policy.HTTPRequest{Method: clip(r.Method, 16), Path: clip(r.URL.Path, 1024), FullPath: r.URL.Path}
	if r.Header.Get("Sec-Fetch-Mode") == "navigate" && r.Header.Get("Sec-Fetch-Dest") == "document" {
		info.Navigation, info.Site = true, policy.Site(host)
	}
	info.Report = isReport(r)
	// A page's CORS preflight is decided as the request it asks to send, and its card shows that.
	if r.Method == http.MethodOptions && r.Header.Get("Origin") != "" {
		if m, err := policy.ValidMethod(strings.ToUpper(strings.TrimSpace(r.Header.Get("Access-Control-Request-Method")))); err == nil && m != "" {
			info.Preflight = m
		}
	}
	info.Override = r.Header.Get("X-HTTP-Method-Override") != "" || r.Header.Get("X-HTTP-Method") != "" || r.Header.Get("X-Method-Override") != ""
	if ref, err := url.Parse(r.Header.Get("Referer")); err == nil && (ref.Scheme == "http" || ref.Scheme == "https") && ref.Host != "" {
		info.Initiator = clip(ref.Scheme+"://"+ref.Host, 256)
	}
	return info
}

// isReport reports whether r uploads a report Chromium collected for the site: the Reporting
// API's and Network Error Logging's uploads and CSP violation reports, or the preflight that
// precedes one. Chromium sends the uploads itself, not through a page's fetch, so the
// preflight carries no Sec-Fetch-Mode, which every HTTPS request of a page does.
func isReport(r *http.Request) bool {
	ct, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if r.Method == http.MethodPost && (ct == "application/reports+json" || ct == "application/csp-report") {
		return true
	}
	return r.Method == http.MethodOptions && r.TLS != nil && r.Header.Get("Sec-Fetch-Mode") == "" &&
		strings.EqualFold(r.Header.Get("Access-Control-Request-Method"), http.MethodPost) &&
		strings.EqualFold(strings.TrimSpace(r.Header.Get("Access-Control-Request-Headers")), "content-type")
}

// clip shortens s to n characters, keeping it valid UTF-8.
func clip(s string, n int) string {
	s = strings.ToValidUTF8(s, "�")
	if utf8.RuneCountInString(s) > n {
		return string([]rune(s)[:n])
	}
	return s
}
