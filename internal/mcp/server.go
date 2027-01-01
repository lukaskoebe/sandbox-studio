package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/modelcontextprotocol/go-sdk/jsonrpc"
	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/lukaskoebe/sandbox-studio/internal/dashes"
	"github.com/lukaskoebe/sandbox-studio/internal/store"
	"github.com/lukaskoebe/sandbox-studio/internal/version"
)

// codeStudio is the JSON-RPC error code of Studio's own refusals: a server the computer
// doesn't have, or one that can't be reached. Never an HTTP 401, which would start the
// harness's own OAuth sign-in.
const codeStudio = -32000

func studioError(format string, args ...any) error {
	return &jsonrpc.Error{Code: codeStudio, Message: fmt.Sprintf(format, args...)}
}

func invalidParams(format string, args ...any) error {
	return &jsonrpc.Error{Code: jsonrpc.CodeInvalidParams, Message: fmt.Sprintf(format, args...)}
}

// serve answers a computer's MCP requests to https://mcp.studio.internal/<slug>. Studio is the
// MCP server here: it answers the tool list from the pinned tools and passes each call through
// the gate, then makes it itself as the client of the real server. It never forwards the
// agent's Authorization, cookies or session, and answers in both protocol eras on one URL
// (stateless).
func (s *Service) serve(sb store.Sandbox) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		slug := strings.Trim(r.URL.Path, "/")
		for _, h := range []string{"Authorization", "Cookie", "Mcp-Session-Id", "Proxy-Authorization"} {
			r.Header.Del(h)
		}
		srv := s.agentServer(sb, slug)
		h := sdk.NewStreamableHTTPHandler(func(*http.Request) *sdk.Server { return srv }, &sdk.StreamableHTTPOptions{
			Stateless: true,
			// The gateway serves the virtual host on the computer's own connection, whose peer
			// address is the loopback.
			DisableLocalhostProtection: true,
			JSONResponse:               true,
			MaxRequestBodyBytes:        1 << 20,
		})
		h.ServeHTTP(w, r)
	})
}

// agentServer is the MCP server a computer reaches for one slug. Its tools are served from
// receiving middleware, not AddTool, which refuses schemas that aren't objects: the pinned
// definitions pass through as the real server listed them.
func (s *Service) agentServer(sb store.Sandbox, slug string) *sdk.Server {
	srv := sdk.NewServer(&sdk.Implementation{Name: "studio-" + slug, Title: slug + " through Sandbox Studio", Version: version.Version},
		&sdk.ServerOptions{Instructions: s.agentInstructions(sb, slug), Capabilities: &sdk.ServerCapabilities{Tools: &sdk.ToolCapabilities{}}})
	srv.AddReceivingMiddleware(func(next sdk.MethodHandler) sdk.MethodHandler {
		return func(ctx context.Context, method string, req sdk.Request) (sdk.Result, error) {
			switch method {
			case "tools/list":
				return s.listForAgent(ctx, sb, slug)
			case "tools/call":
				p, ok := req.GetParams().(*sdk.CallToolParamsRaw)
				if !ok {
					return nil, invalidParams("tools/call without params")
				}
				return s.callForAgent(ctx, sb, slug, p)
			}
			return next(ctx, method, req)
		}
	})
	return srv
}

// assigned returns the server a computer may use under slug.
func (s *Service) assigned(ctx context.Context, sb store.Sandbox, slug string) (store.MCPServer, error) {
	if !Slug.MatchString(slug) {
		return store.MCPServer{}, studioError("Studio serves MCP servers at https://%s/<name>; %q is no server's name", Host, slug)
	}
	if sb.BuildJobID != "" || sb.Kind != "" {
		return store.MCPServer{}, studioError("this computer gets no MCP servers from Studio")
	}
	list, err := s.Store.MCPServersFor(ctx, sb)
	if err != nil {
		return store.MCPServer{}, err
	}
	for _, m := range list {
		if m.Slug == slug {
			return m, nil
		}
	}
	return store.MCPServer{}, studioError("Studio has no MCP server %q for this computer. If you need it, ask the user for it with "+
		"`studio mcp request %s --reason <why>` (the request_mcp tool): they give it to this computer or set it up in Studio.", slug, slug)
}

// listForAgent answers tools/list from the pinned tools: those not off and still listed, each
// description with the user's note on the tool after it.
func (s *Service) listForAgent(ctx context.Context, sb store.Sandbox, slug string) (*sdk.ListToolsResult, error) {
	m, err := s.assigned(ctx, sb, slug)
	if err != nil {
		return nil, err
	}
	if err := usable(m); err != nil {
		return nil, err
	}
	tools, err := s.Store.MCPTools(ctx, m.ID)
	if err != nil {
		return nil, err
	}
	// The SDK fills cacheScope only in its own handler, and this middleware takes its place:
	// sent empty, Claude Code refuses the whole list. The list is this computer's own, so private.
	out := &sdk.ListToolsResult{Tools: []*sdk.Tool{}, Cacheable: sdk.Cacheable{CacheScope: "private"}}
	for _, t := range tools {
		if t.Policy == store.MCPOff || t.State == store.MCPToolRemoved {
			continue
		}
		var tool sdk.Tool
		if err := json.Unmarshal(t.Def, &tool); err != nil {
			s.log().Warn("a pinned MCP tool doesn't parse", "mcp", m.Slug, "tool", t.Name, "err", err)
			continue
		}
		// The user's note on the tool, for every harness (notes.go).
		tool.Description = withNote(tool.Description, t.Note)
		out.Tools = append(out.Tools, &tool)
	}
	return out, nil
}

// usable refuses a server the user turned off, naming Studio. One that refused Studio's
// credentials is still tried: the user may have updated the secret since.
func usable(m store.MCPServer) error {
	if m.Status == "off" {
		return studioError("the user turned %s off in Studio", m.Title)
	}
	if m.Status == "installing" {
		return studioError("Studio is still installing %s; try again in a minute", m.Title)
	}
	return nil
}

// callForAgent passes a call through the gate: an allowed tool's call goes upstream at once,
// a tool at review raises an mcp.call card first, and an off or unknown tool is refused. A
// call the user edited before it ran answers with what they changed first; the server's answer
// says where it came from (forAgent).
func (s *Service) callForAgent(ctx context.Context, sb store.Sandbox, slug string, p *sdk.CallToolParamsRaw) (*sdk.CallToolResult, error) {
	m, err := s.assigned(ctx, sb, slug)
	if err != nil {
		return nil, err
	}
	if err := usable(m); err != nil {
		return nil, err
	}
	if err := checkArgs(p.Arguments); err != nil {
		return nil, err
	}
	res, edit, g, err := s.gateCall(ctx, sb, m, p.Name, p.Arguments, false)
	if err != nil || g == nil {
		return withEdit(forAgent(res), edit), err
	}
	if g.kind == gateWaiting && g.message == "" {
		return textResult(fmt.Sprintf("Queued for review (approval %s): the user decides on Studio's Home whether this call of %s runs. "+
			"`studio wait %s` prints the result once it has run; don't make the call again.", g.approval, p.Name, g.approval)), nil
	}
	return errorResult(g.message), nil
}

// checkArgs refuses arguments that aren't a JSON object.
func checkArgs(args json.RawMessage) error {
	if len(args) > 0 && string(args) != "null" {
		var obj map[string]json.RawMessage
		if err := json.Unmarshal(args, &obj); err != nil {
			return invalidParams("a tool's arguments are a JSON object")
		}
	}
	return nil
}

// gateCall passes a computer's call of a server's tool through Studio's limits and the gate,
// whatever its path, and makes it: the harness's MCP client (callForAgent), `studio mcp`
// (script.go), or a watch. It returns the server's answer, or Studio's refusal as an error
// result, with the user's edit of the call if they made one; or the call stopped: by a limit,
// or waiting for the user (gated; a call queued for review has no message). The user's rules
// decide by the call's arguments, then the tool's policy (rules.go). An off tool and a call a
// rule denies are refused before the limits, as they cost nothing; a limited call never raises a card. A draft
// (`studio mcp --draft`) goes through the limits as a call does, then waits for the user to
// send it, whatever the tool's policy.
func (s *Service) gateCall(ctx context.Context, sb store.Sandbox, m store.MCPServer, name string, args json.RawMessage, draft bool) (*sdk.CallToolResult, *CallEdit, *gated, error) {
	// A second try when a new session found the tool changed after the gate passed it.
	for try := 0; ; try++ {
		t, err := s.Store.MCPTool(ctx, m.ID, name)
		if errors.Is(err, store.ErrNotFound) || err == nil && t.State == store.MCPToolRemoved {
			return nil, nil, nil, invalidParams("%s has no tool %q%s", m.Slug, name, s.didYouMean(ctx, m, name))
		}
		if err != nil {
			return nil, nil, nil, err
		}
		if t.Policy == store.MCPOff {
			s.logCall(m, sb, t.Name, args, "policy", "off", 0)
			return errorResult(fmt.Sprintf("The user turned %s off in Studio, so it can't be called.", t.Name)), nil, nil, nil
		}
		// Before the card, the log and the call, so that all three have what is sent.
		if !countsAsRead(t) && dashes.HasEm(args) && s.PlainDashes != nil && s.PlainDashes(ctx) {
			args = dashes.Args(args, t.Def)
		}
		d, err := s.decide(ctx, t, args)
		if err != nil {
			return nil, nil, nil, err
		}
		if d.denied {
			s.hit(d)
			s.logCall(m, sb, t.Name, args, d.by(), "denied", 0)
			return errorResult(deniedByRule(t.Name, *d.rule)), nil, nil, nil
		}
		if try == 0 {
			g, err := s.checkLimits(ctx, sb, m, t)
			if err != nil {
				return nil, nil, nil, err
			}
			if g != nil {
				s.logLimited(m, sb, t.Name, args)
				return nil, nil, g, nil
			}
		}
		s.hit(d)
		if d.policy == store.MCPReview || draft {
			res, edit, g, err := s.review(ctx, sb, m, t, args, draft, d.rule != nil)
			if g != nil {
				if g.message == "" && draft {
					g.message = fmt.Sprintf("Your draft of %s waits on Studio's Home (approval %s) for the user to fill in and send. "+
						"`studio wait %s` prints the result once it has run, with what they changed; don't make the call again.", t.Name, g.approval, g.approval)
				}
				return nil, nil, g, nil
			}
			return res, edit, nil, err
		}
		if d.rule != nil {
			// What the rule read is what the server gets: a name given twice reaches it once.
			if _, args, err = argsHash(args); err != nil {
				return nil, nil, nil, invalidParams("the arguments aren't JSON: %v", err)
			}
		}
		start := time.Now()
		res, err := s.callUpstream(ctx, m, sb.ID, t.Name, t.Hash, args)
		if errors.Is(err, errToolChanged) && try == 0 {
			continue
		}
		if err != nil {
			s.logCall(m, sb, t.Name, args, d.by(), "error", time.Since(start))
			return nil, nil, nil, s.upstreamError(m, err)
		}
		status := "ok"
		if res.IsError {
			status = "error"
		}
		s.logCall(m, sb, t.Name, args, d.by(), status, time.Since(start))
		return res, nil, nil, nil
	}
}

// upstreamError is the MCP error the agent gets when the real server can't be reached or
// refused Studio: it names Studio, never asks for a sign-in of the agent's own.
func (s *Service) upstreamError(m store.MCPServer, err error) error {
	var re restartedError
	if errors.As(err, &re) {
		out := s.upstreamError(m, re.err)
		var we *jsonrpc.Error
		if errors.As(out, &we) {
			return &jsonrpc.Error{Code: we.Code, Message: we.Message + " " + restartedNote(m.Title), Data: we.Data}
		}
		return out
	}
	if errors.Is(err, ErrUnauthorized) && m.Auth == "oauth" {
		return studioError("Studio's sign-in to %s ran out or lacks access. The user signs in again in Studio, which asks them on Home.", m.Title)
	}
	if errors.Is(err, ErrUnauthorized) {
		return studioError("%s refused Studio's credentials. The user updates them in Studio's Settings → MCP servers.", m.Title)
	}
	if errors.Is(err, errToolChanged) {
		return studioError("the tool's definition on %s changed just now, so the call wasn't made: list the tools again", m.Title)
	}
	var we *jsonrpc.Error
	if errors.As(err, &we) {
		return &jsonrpc.Error{Code: we.Code, Message: m.Title + ": " + we.Message}
	}
	return studioError("Studio couldn't reach %s: %v", m.Title, err)
}

// logLimited logs a call a limit refused, on one row per computer, tool and minute with the
// calls it stands for, so a program that keeps calling doesn't flood the log.
func (s *Service) logLimited(m store.MCPServer, sb store.Sandbox, tool string, args json.RawMessage) {
	hash, _, _ := argsHash(args)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := s.Store.AddMCPLimitedCall(ctx, store.MCPCall{MCPID: m.ID, SandboxID: sb.ID, Tool: tool, ArgsHash: hash, DecidedBy: "limit",
		At: s.now()}); err != nil {
		s.log().Debug("logging an MCP call", "mcp", m.Slug, "err", err)
	}
}

func (s *Service) logCall(m store.MCPServer, sb store.Sandbox, tool string, args json.RawMessage, by, status string, took time.Duration) {
	hash, _, _ := argsHash(args)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := s.Store.AddMCPCall(ctx, store.MCPCall{MCPID: m.ID, SandboxID: sb.ID, Tool: tool, ArgsHash: hash, DecidedBy: by, Status: status,
		Ms: took.Milliseconds()}); err != nil {
		s.log().Debug("logging an MCP call", "mcp", m.Slug, "err", err)
	}
}
