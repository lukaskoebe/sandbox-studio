//go:build e2e

package e2e

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"sync"

	"github.com/modelcontextprotocol/go-sdk/jsonrpc"
	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
)

// Failing MCP servers, for a test of Studio's restart of a server whose calls fail
// (docs/mcp.md#a-failing-server). PUT /api/e2e/mcp/fail {calls, slug, error} fails the next
// calls of tools: without slug, the fake upstream at https://mcp.example.test/mcp answers them
// with a JSON-RPC internal error, error or "the tracker's database is down"; with the slug of a
// package server, its broker VM's process exits on each instead of answering, as one that
// crashed. A Restart doesn't reset the count, so calls: 3 fails until Studio restarts the server
// and works after, and a larger count keeps it failing. calls: 0 stops it. The fake upstream's
// switch is every remote server's on it, so a test that uses it must not share the upstream with
// others running at the same time; a package server's is its own.
var mcpFails = struct {
	mu    sync.Mutex
	calls map[string]int // by slug, "" for the fake upstream
	text  string
}{calls: map[string]int{}}

const defaultMCPFail = "the tracker's database is down"

// takeMCPFail tells whether the next call of slug's tools fails, and counts it.
func takeMCPFail(slug string) (string, bool) {
	mcpFails.mu.Lock()
	defer mcpFails.mu.Unlock()
	if mcpFails.calls[slug] <= 0 {
		return "", false
	}
	mcpFails.calls[slug]--
	text := mcpFails.text
	if text == "" {
		text = defaultMCPFail
	}
	return text, true
}

// failUpstream has the fake upstream's server fail its tools' calls while asked to.
func failUpstream(s *sdk.Server) {
	s.AddReceivingMiddleware(func(next sdk.MethodHandler) sdk.MethodHandler {
		return func(ctx context.Context, method string, req sdk.Request) (sdk.Result, error) {
			if method == "tools/call" {
				if text, ok := takeMCPFail(""); ok {
					return nil, &jsonrpc.Error{Code: jsonrpc.CodeInternalError, Message: text}
				}
			}
			return next(ctx, method, req)
		}
	})
}

// failProcess has a broker VM's server process for slug exit on its tools' calls while asked
// to: stop ends it without an answer.
func failProcess(s *sdk.Server, slug string, stop func()) {
	s.AddReceivingMiddleware(func(next sdk.MethodHandler) sdk.MethodHandler {
		return func(ctx context.Context, method string, req sdk.Request) (sdk.Result, error) {
			if method == "tools/call" {
				if _, ok := takeMCPFail(slug); ok {
					stop()
					return nil, context.Canceled
				}
			}
			return next(ctx, method, req)
		}
	})
}

func serveMCPFail(w http.ResponseWriter, req *http.Request) {
	var body struct {
		Slug  string `json:"slug"`
		Calls int    `json:"calls"`
		Error string `json:"error"`
	}
	if err := json.NewDecoder(io.LimitReader(req.Body, 4096)).Decode(&body); err != nil || body.Calls < 0 {
		http.Error(w, "want {calls, slug?, error?}", http.StatusBadRequest)
		return
	}
	mcpFails.mu.Lock()
	mcpFails.calls[body.Slug] = body.Calls
	mcpFails.text = body.Error
	mcpFails.mu.Unlock()
	writeJSON(w, http.StatusOK, struct{}{})
}
