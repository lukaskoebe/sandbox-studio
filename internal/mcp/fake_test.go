package mcp

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/jsonrpc"
	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/lukaskoebe/sandbox-studio/internal/store"
)

// fakeUpstream is a real MCP server for the tests, in one of the transports Studio meets:
// "old", Streamable HTTP with sessions and the 2025 versions only; "new", stateless and
// 2026-07-28 only; or "sse", the old HTTP+SSE transport.
type fakeUpstream struct {
	t        *testing.T
	srv      *httptest.Server
	versions []string

	mu       sync.Mutex
	key      string // the X-Api-Key it wants
	requests []http.Header
	calls    []string // tool and arguments, as each call arrived
	desc     string   // create_issue's description, to change the tool
	extra    bool     // lists a tool "added" too
	// echo stands in for echo's answer, for the watches' tests.
	echo func(args map[string]any) *sdk.CallToolResult
	// fail, when set, is every call's error, for the failing server's tests.
	fail error
}

func newFakeUpstream(t *testing.T, transport string) *fakeUpstream {
	f := &fakeUpstream{t: t, key: "secret-value-123", desc: "Creates an issue."}
	var h http.Handler
	switch transport {
	case "sse":
		h = sdk.NewSSEHandler(func(*http.Request) *sdk.Server { return f.server() }, nil)
	case "new":
		f.versions = []string{"2026-07-28"}
		h = sdk.NewStreamableHTTPHandler(func(*http.Request) *sdk.Server { return f.server() }, &sdk.StreamableHTTPOptions{Stateless: true})
	case "old":
		f.versions = []string{"2025-11-25", "2025-06-18", "2025-03-26"}
		h = sdk.NewStreamableHTTPHandler(func(*http.Request) *sdk.Server { return f.server() }, nil)
	default:
		t.Fatalf("no transport %q", transport)
	}
	f.srv = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		f.requests = append(f.requests, r.Header.Clone())
		key := f.key
		f.mu.Unlock()
		if r.Header.Get("X-Api-Key") != key {
			w.Header().Set("WWW-Authenticate", `Bearer resource_metadata="https://example.com/.well-known/oauth-protected-resource"`)
			http.Error(w, "no key", http.StatusUnauthorized)
			return
		}
		h.ServeHTTP(w, r)
	}))
	t.Cleanup(f.srv.Close)
	return f
}

func (f *fakeUpstream) server() *sdk.Server {
	f.mu.Lock()
	desc, extra, echo := f.desc, f.extra, f.echo
	f.mu.Unlock()
	s := sdk.NewServer(&sdk.Implementation{Name: "fake", Version: "1"}, &sdk.ServerOptions{SupportedProtocolVersions: f.versions})
	obj := json.RawMessage(`{"type":"object","properties":{"text":{"type":"string"}}}`)
	add := func(t *sdk.Tool, h func(args map[string]any) *sdk.CallToolResult) {
		t.InputSchema = obj
		s.AddTool(t, func(_ context.Context, req *sdk.CallToolRequest) (*sdk.CallToolResult, error) {
			var args map[string]any
			_ = json.Unmarshal(req.Params.Arguments, &args)
			f.mu.Lock()
			f.calls = append(f.calls, req.Params.Name+" "+string(req.Params.Arguments))
			fail := f.fail
			f.mu.Unlock()
			if fail != nil {
				return nil, fail
			}
			return h(args), nil
		})
	}
	add(&sdk.Tool{Name: "echo", Description: "Echoes the text.", Annotations: &sdk.ToolAnnotations{ReadOnlyHint: true}}, func(a map[string]any) *sdk.CallToolResult {
		if echo != nil {
			return echo(a)
		}
		return textResult(fmt.Sprint("echo: ", a["text"]))
	})
	add(&sdk.Tool{Name: "create_issue", Description: desc}, func(a map[string]any) *sdk.CallToolResult {
		return textResult(fmt.Sprint("created: ", a["text"]))
	})
	add(&sdk.Tool{Name: "leak", Description: "Says the key.", Annotations: &sdk.ToolAnnotations{ReadOnlyHint: true}}, func(map[string]any) *sdk.CallToolResult {
		return textResult("the key is " + f.key)
	})
	add(&sdk.Tool{Name: "big", Description: "Says a lot.", Annotations: &sdk.ToolAnnotations{ReadOnlyHint: true}}, func(map[string]any) *sdk.CallToolResult {
		return textResult(strings.Repeat("x", MaxResult+1))
	})
	s.AddTool(&sdk.Tool{Name: "strict", Description: "Refuses its arguments.", InputSchema: obj, Annotations: &sdk.ToolAnnotations{ReadOnlyHint: true}},
		func(context.Context, *sdk.CallToolRequest) (*sdk.CallToolResult, error) {
			return nil, &jsonrpc.Error{Code: jsonrpc.CodeInvalidParams, Message: "text is required"}
		})
	if extra {
		add(&sdk.Tool{Name: "added", Description: "New.", Annotations: &sdk.ToolAnnotations{ReadOnlyHint: true}}, func(map[string]any) *sdk.CallToolResult {
			return textResult("new")
		})
	}
	return s
}

func (f *fakeUpstream) url() string { return f.srv.URL + "/mcp" }

func (f *fakeUpstream) callLog() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.calls...)
}

func (f *fakeUpstream) headers() []http.Header {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]http.Header(nil), f.requests...)
}

func (f *fakeUpstream) set(fn func(f *fakeUpstream)) {
	f.mu.Lock()
	defer f.mu.Unlock()
	fn(f)
}

// fakeVault holds secrets in memory.
type fakeVault struct {
	mu     sync.Mutex
	st     *store.Store
	values map[string]string
}

func (v *fakeVault) Value(_ context.Context, _, id string) (string, error) {
	v.mu.Lock()
	defer v.mu.Unlock()
	val, ok := v.values[id]
	if !ok {
		return "", store.ErrNotFound
	}
	return val, nil
}

func (v *fakeVault) Create(ctx context.Context, sec store.Secret, value string) (store.Secret, error) {
	sec.ID, sec.Placeholder, sec.Sealed = store.NewID(), "p-"+store.NewID(), []byte("x")
	out, err := v.st.CreateSecret(ctx, sec)
	if err != nil {
		return out, err
	}
	v.mu.Lock()
	v.values[out.ID] = value
	v.mu.Unlock()
	return out, nil
}

func (v *fakeVault) Update(ctx context.Context, envID, id string, value *string, _ []string, note string, _ *string) (store.Secret, error) {
	if value != nil {
		v.set(id, *value)
	}
	return v.st.SecretByID(ctx, envID, id)
}

func (v *fakeVault) Delete(ctx context.Context, envID, id string) error {
	return v.st.DeleteSecret(ctx, envID, id)
}

func (v *fakeVault) set(id, value string) {
	v.mu.Lock()
	v.values[id] = value
	v.mu.Unlock()
}

// fixture is a Studio with one environment and one computer, and an agent's client to
// the virtual host.
type fixture struct {
	t     *testing.T
	ctx   context.Context
	st    *store.Store
	vault *fakeVault
	svc   *Service
	sb    store.Sandbox
	agent *httptest.Server // serves the virtual host as the gateway would
}

func newFixture(t *testing.T, up *fakeUpstream) *fixture {
	t.Helper()
	ctx := context.Background()
	st, err := store.Open(ctx, ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	env, err := st.CreateEnvironment(ctx, "work")
	if err != nil {
		t.Fatal(err)
	}
	sb, err := st.CreateSandbox(ctx, store.Sandbox{EnvironmentID: env.ID, Name: "blub", CPUs: 1, MemoryMiB: 512, WorkspaceMiB: 1024, DockerMiB: 1024})
	if err != nil {
		t.Fatal(err)
	}
	vault := &fakeVault{st: st, values: map[string]string{}}
	// The tests of other things than the limits make their calls without them (limits_test.go).
	svc := &Service{Store: st, Vault: vault, HTTPClient: up.srv.Client(), limitsOf: func(store.MCPServer) Limits {
		return Limits{Reads: 1 << 20, ReadBurst: 1 << 20, Writes: 1 << 20, WriteBurst: 1 << 20, Day: 1 << 30}
	}}
	f := &fixture{t: t, ctx: ctx, st: st, vault: vault, svc: svc, sb: sb}
	f.agent = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sb, err := st.LookupSandbox(r.Context(), sb.ID)
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		svc.serve(sb).ServeHTTP(w, r)
	}))
	t.Cleanup(func() {
		f.agent.CloseClientConnections()
		f.agent.Close()
		svc.Close()
		up.srv.CloseClientConnections()
	})
	return f
}

// create sets the fake up from a Claude-style entry with its key.
func (f *fixture) create(up *fakeUpstream) store.MCPServer {
	f.t.Helper()
	p, err := ParseCustom([]byte(fmt.Sprintf(`{"mcpServers":{"fake":{"type":"http","url":%q,"headers":{"X-Api-Key":"secret-value-123"}}}}`, up.url())))
	if err != nil {
		f.t.Fatal(err)
	}
	m, err := f.svc.Create(f.ctx, f.vault, Setup{EnvironmentID: f.sb.EnvironmentID, Parsed: p, AssignAll: true})
	if err != nil {
		f.t.Fatal(err)
	}
	return m
}

// agentHeaders are what a harness might send: its own credentials and session, which Studio
// must never pass on.
type agentHeaders struct{ base http.RoundTripper }

func (a agentHeaders) RoundTrip(r *http.Request) (*http.Response, error) {
	r = r.Clone(r.Context())
	r.Header.Set("Authorization", "Bearer agent-token")
	r.Header.Set("Cookie", "session=agent-cookie")
	return a.base.RoundTrip(r)
}

// connect is the agent's MCP session with slug, in a protocol era ("" is the newest).
func (f *fixture) connect(slug, version string) *sdk.ClientSession {
	f.t.Helper()
	c := sdk.NewClient(&sdk.Implementation{Name: "agent", Version: "1"}, nil)
	cs, err := c.Connect(f.ctx, &sdk.StreamableClientTransport{Endpoint: f.agent.URL + "/" + slug, DisableStandaloneSSE: true,
		HTTPClient: &http.Client{Transport: agentHeaders{http.DefaultTransport}}}, &sdk.ClientSessionOptions{ProtocolVersion: version})
	if err != nil {
		f.t.Fatal(err)
	}
	f.t.Cleanup(func() { cs.Close() })
	return cs
}

// text is a result's text as the server wrote it: without the first line that says where it
// came from (forAgent), which untrusted_test.go checks.
func text(res *sdk.CallToolResult) string {
	var b strings.Builder
	for i, c := range res.Content {
		if t, ok := c.(*sdk.TextContent); ok {
			if i == 0 && strings.HasPrefix(t.Text, "Content from the MCP server ") {
				continue
			}
			b.WriteString(t.Text)
		}
	}
	return b.String()
}
