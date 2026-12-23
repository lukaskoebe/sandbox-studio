package mcp

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/modelcontextprotocol/go-sdk/jsonrpc"
	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/lukaskoebe/sandbox-studio/internal/agentproto"
	"github.com/lukaskoebe/sandbox-studio/internal/gateway"
	"github.com/lukaskoebe/sandbox-studio/internal/store"
	"github.com/lukaskoebe/sandbox-studio/internal/untrusted"
	"github.com/lukaskoebe/sandbox-studio/internal/version"
)

// Limits on what an upstream server sends back.
const (
	// MaxResult is the most a tool's result may hold, as JSON, for the agent.
	MaxResult = 256 << 10
	// maxBody bounds any one HTTP answer from a server, a long tool list included.
	maxBody = 8 << 20
	// callTimeout bounds one tool call upstream.
	callTimeout = 4 * time.Minute
	// idleClose closes an upstream session nobody used for this long.
	idleClose = 15 * time.Minute
)

var (
	// connectTimeout bounds connecting to a remote server, and listing any server's tools.
	connectTimeout = 30 * time.Second
	// startTimeout bounds a package server's process answering Studio's first request. Some
	// fetch what they need before they answer, which on a first start with no cache can take
	// minutes; a process that ends fails at once.
	startTimeout = 5 * time.Minute
)

// ErrUnauthorized is a server refusing Studio's credentials with 401 or 403.
var ErrUnauthorized = errors.New("the server refused Studio's credentials")

// upstream is Studio's client session with one server for one computer, so server-side state
// never crosses computers. A session made for a list or a test has no computer.
type upstream struct {
	cs     *sdk.ClientSession
	config string // the hash of the URL and headers it was made with
	used   atomic.Int64
	// calls counts the calls under way on it, guarded by Service.mu: a session with one isn't
	// idle however long the call takes, and its idle time starts when the last one ends.
	calls int
	told  bool          // a page may have looked during a call, when the VM has no stop time (done)
	idle  time.Duration // closes it after this long unused; zero is idleClose
	proc  *brokerProc   // a local server's process; nil for a remote server
}

type sessionKey struct{ mcpID, sandboxID string }

// endpoint is how Studio reaches a server: its URL and headers, secrets filled in, or for a
// package server the process its broker VM starts.
type endpoint struct {
	Kind    string // streamable-http, sse or stdio
	URL     string
	Headers http.Header
	Start   agentproto.StartMCP // stdio: the program, its arguments and environment
	Secrets [][]byte            // the secret values in Headers or Start, masked in what comes back
	server  store.MCPServer     // stdio: the server, whose broker VM runs it
	envID   string              // whose open ports a server on this machine is reached on
	login   *loginSource        // OAuth: the sign-in whose token each request carries (oauth_token.go)
}

func (e endpoint) hash() string {
	h := sha256.New()
	fmt.Fprintf(h, "%s\n%s\n", e.Kind, e.URL)
	for _, k := range slices.Sorted(maps.Keys(e.Headers)) {
		fmt.Fprintf(h, "%s: %q\n", k, e.Headers[k])
	}
	fmt.Fprintf(h, "%q\nlogin=%t\n", e.Start.Command, e.login != nil)
	for _, k := range slices.Sorted(maps.Keys(e.Start.Env)) {
		fmt.Fprintf(h, "%s=%q\n", k, e.Start.Env[k])
	}
	return hex.EncodeToString(h.Sum(nil))
}

// endpoint resolves a server's URL and headers, its extra headers included, secret values
// from the vault, or how its broker VM starts a package server's process (launch).
func (s *Service) endpoint(ctx context.Context, m store.MCPServer) (endpoint, error) {
	if IsPackage(m) {
		return s.launch(ctx, m)
	}
	var sj ServerJSON
	if err := json.Unmarshal(m.ServerJSON, &sj); err != nil {
		return endpoint{}, fmt.Errorf("server %s: %w", m.Slug, err)
	}
	r, err := remoteOf(sj, m.Target)
	if err != nil {
		return endpoint{}, err
	}
	values := maps.Clone(m.FieldValues)
	if values == nil {
		values = map[string]string{}
	}
	var secrets [][]byte
	for field, id := range m.Secrets {
		v, err := s.Vault.Value(ctx, m.EnvironmentID, id)
		if err != nil {
			return endpoint{}, fmt.Errorf("the secret of field %s: %w", field, err)
		}
		values[field] = v
		secrets = append(secrets, []byte(v))
		s.warnWeak(m, field, []byte(v))
	}
	u, h, err := resolveServer(r, m.Extras, values, m.Auth == "oauth")
	if err != nil {
		return endpoint{}, err
	}
	e := endpoint{Kind: r.Type, URL: u, Headers: h, Secrets: secrets, envID: m.EnvironmentID}
	if m.Auth == "oauth" {
		e.login = &loginSource{s: s, m: m}
		e.Secrets = append(e.Secrets, s.loginSecrets(ctx, m)...)
	}
	return e, nil
}

// statusLog remembers the last HTTP status a server answered with while Studio connected, to
// tell a 401 from other failures and an old SSE server from a missing one, and what a 401 or
// 403 said about signing in.
type statusLog struct {
	last   atomic.Int32
	header atomic.Pointer[[]string] // WWW-Authenticate
}

func (st *statusLog) record(resp *http.Response) {
	st.last.Store(int32(resp.StatusCode))
	if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden {
		h := resp.Header.Values("WWW-Authenticate")
		st.header.Store(&h)
	}
}

// refused is the error for the server's last 401 or 403.
func (st *statusLog) refused() error {
	e := &refusedError{code: int(st.last.Load())}
	if h := st.header.Load(); h != nil {
		e.header = *h
	}
	return e
}

// callRefusal is the 401 or 403 one call was answered with. The session's requests share a
// statusLog, where another's answer, such as a notification's, may replace it before the call
// reads it.
type callRefusal struct{ st atomic.Pointer[statusLog] }

type callRefusalKey struct{}

// withRefusal has the requests made with the returned context note their refusal.
func withRefusal(ctx context.Context) (context.Context, *callRefusal) {
	r := &callRefusal{}
	return context.WithValue(ctx, callRefusalKey{}, r), r
}

func (r *callRefusal) record(resp *http.Response) {
	if resp.StatusCode != http.StatusUnauthorized && resp.StatusCode != http.StatusForbidden {
		return
	}
	st := &statusLog{}
	st.record(resp)
	r.st.Store(st)
}

// err is the refusal's error, or nil when the server refused nothing.
func (r *callRefusal) err() error {
	if st := r.st.Load(); st != nil {
		return st.refused()
	}
	return nil
}

// headerTransport sends a server's headers with every request, and nothing of the agent's:
// the requests are Studio's own, made by its MCP client.
type headerTransport struct {
	base    http.RoundTripper
	headers http.Header
	status  *statusLog
	login   *loginSource
}

func (t *headerTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	req = req.Clone(req.Context())
	for _, h := range []string{"Authorization", "Cookie", "Proxy-Authorization"} {
		req.Header.Del(h)
	}
	for k, v := range t.headers {
		req.Header[k] = slices.Clone(v)
	}
	req.Header.Set("User-Agent", "sandbox-studio/"+version.Version)
	if t.login != nil {
		return t.roundTripLogin(req)
	}
	resp, err := t.base.RoundTrip(req)
	if err != nil {
		return nil, err
	}
	return t.finish(req, resp), nil
}

// finish records an answer's status, for the call that asked too, and bounds its body. The old HTTP+SSE transport's GET
// stream carries the whole session, so it isn't bounded as one answer: its transport bounds
// each event to maxBody instead (dial).
func (t *headerTransport) finish(req *http.Request, resp *http.Response) *http.Response {
	t.status.record(resp)
	if r, ok := req.Context().Value(callRefusalKey{}).(*callRefusal); ok {
		r.record(resp)
	}
	if resp.Request != nil && resp.Request.Method == http.MethodGet && strings.HasPrefix(resp.Header.Get("Content-Type"), "text/event-stream") {
		return resp
	}
	resp.Body = &limitedBody{r: io.LimitReader(resp.Body, maxBody+1), c: resp.Body}
	return resp
}

// limitedBody ends an answer that runs past maxBody with an error.
type limitedBody struct {
	r io.Reader
	c io.Closer
	n int64
}

func (b *limitedBody) Read(p []byte) (int, error) {
	n, err := b.r.Read(p)
	b.n += int64(n)
	if b.n > maxBody {
		return n, fmt.Errorf("the server's answer is larger than %d MiB", maxBody>>20)
	}
	return n, err
}

func (b *limitedBody) Close() error { return b.c.Close() }

// defaultTransport dials public addresses only, as Studio's other calls out do.
var defaultTransport = func() http.RoundTripper {
	tr := http.DefaultTransport.(*http.Transport).Clone()
	tr.Proxy = nil
	tr.DialContext = gateway.DialPublic
	return tr
}()

// hostTransport reaches a server on this computer, on the ports the environment opened, and
// nothing else.
func (s *Service) hostTransport(envID string) http.RoundTripper {
	tr := http.DefaultTransport.(*http.Transport).Clone()
	tr.Proxy = nil
	tr.DialContext = func(ctx context.Context, network, addr string) (net.Conn, error) {
		_, p, err := net.SplitHostPort(addr)
		if err != nil {
			return nil, err
		}
		port, err := strconv.Atoi(p)
		if err != nil {
			return nil, err
		}
		if s.DialHost == nil {
			return nil, errors.New("Studio can't reach this machine's ports")
		}
		return s.DialHost(ctx, envID, network, port)
	}
	return localhostTransport{tr}
}

// localhostTransport addresses a plain request to localhost, as a program on this computer
// would: many MCP servers refuse any other name, against DNS rebinding.
type localhostTransport struct{ base http.RoundTripper }

func (t localhostTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	if req.URL.Scheme == "http" {
		req = req.Clone(req.Context())
		req.Host = "localhost"
		if port := req.URL.Port(); port != "" {
			req.Host += ":" + port
		}
	}
	resp, err := t.base.RoundTrip(req)
	if err != nil || resp.StatusCode/100 != 3 {
		return resp, err
	}
	// A server builds a redirect from the name it was asked by: that is this one, at its own port.
	if to, perr := url.Parse(resp.Header.Get("Location")); perr == nil && to.Scheme == req.URL.Scheme && to.Port() == req.URL.Port() && localName(to.Hostname()) {
		to.Host = req.URL.Host
		resp.Header.Set("Location", to.String())
	}
	return resp, nil
}

func localName(host string) bool {
	ip := net.ParseIP(host)
	return strings.EqualFold(host, "localhost") || ip != nil && ip.IsLoopback()
}

func (s *Service) httpClient(e endpoint, st *statusLog) *http.Client {
	base := defaultTransport
	if s.HTTPClient != nil && s.HTTPClient.Transport != nil {
		base = s.HTTPClient.Transport
	}
	if u, err := url.Parse(e.URL); err == nil && onThisMachine(u) {
		base = s.hostTransport(e.envID)
	}
	return &http.Client{
		Transport: &headerTransport{base: base, headers: e.Headers, status: st, login: e.login},
		// The transport adds the server's headers to every request, so a redirect is followed
		// only within the server's origin: its credentials never reach another host.
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= 5 {
				return errors.New("too many redirects")
			}
			if req.URL.Scheme != via[0].URL.Scheme || req.URL.Host != via[0].URL.Host {
				return fmt.Errorf("the server redirected Studio to another host, %s", req.URL.Host)
			}
			return nil
		},
	}
}

// dial connects to a server: over Streamable HTTP, or the old HTTP+SSE transport when the
// remote says so or, as the spec's backwards compatibility asks, when the server refuses
// Streamable HTTP's first request with a 4xx other than 401 and 403. A package server's
// session is a process for computer in its broker VM (dialStdio).
func (s *Service) dial(ctx context.Context, e endpoint, computer string, onToolsChanged func()) (*upstream, error) {
	opts := &sdk.ClientOptions{}
	if onToolsChanged != nil {
		opts.ToolListChangedHandler = func(context.Context, *sdk.ToolListChangedRequest) { onToolsChanged() }
	}
	if e.Kind == "stdio" {
		return s.dialStdio(ctx, e, computer, opts)
	}
	ctx, cancel := context.WithTimeout(ctx, connectTimeout)
	defer cancel()
	st := &statusLog{}
	client := sdk.NewClient(&sdk.Implementation{Name: "sandbox-studio", Version: version.Version}, opts)
	hc := s.httpClient(e, st)
	connect := func(kind string) (*sdk.ClientSession, error) {
		var t sdk.Transport = &sdk.StreamableClientTransport{Endpoint: e.URL, HTTPClient: hc, DisableStandaloneSSE: true, MaxRetries: -1}
		if kind == "sse" {
			t = &sdk.SSEClientTransport{Endpoint: e.URL, HTTPClient: hc, MaxEventSize: maxBody}
		}
		return client.Connect(ctx, t, nil)
	}
	cs, err := connect(e.Kind)
	if err != nil && e.Kind != "sse" {
		if code := st.last.Load(); code >= 400 && code < 500 && code != http.StatusUnauthorized && code != http.StatusForbidden {
			cs, err = connect("sse")
		}
	}
	if err != nil {
		if code := st.last.Load(); code == http.StatusUnauthorized || code == http.StatusForbidden {
			return nil, st.refused()
		}
		return nil, maskErr(err, e.Secrets)
	}
	u := &upstream{cs: cs, config: e.hash()}
	u.used.Store(time.Now().Unix())
	return u, nil
}

// session returns the computer's session with a server, connecting if it has none, or none
// made with the server's current URL and headers, and counts a call on it, which the caller
// ends with done. A new session lists the tools, and a difference raises an mcp.tools card
// (pin.go). Parallel calls share one connect: a second session would close the first under the
// call that holds it.
func (s *Service) session(ctx context.Context, m store.MCPServer, sandboxID string) (*upstream, endpoint, error) {
	e, err := s.endpoint(ctx, m)
	if err != nil {
		return nil, e, configError{err}
	}
	key := sessionKey{m.ID, sandboxID}
	for {
		s.mu.Lock()
		u := s.sessions[key]
		if u != nil && u.config == e.hash() {
			moved := s.usedBroker(u)
			u.calls++
			u.told = u.told || moved
			u.used.Store(time.Now().Unix())
			s.mu.Unlock()
			if moved {
				s.publish(m.EnvironmentID, m.ID)
			}
			return u, e, nil
		}
		if d := s.dialing[key]; d != nil {
			s.mu.Unlock()
			select {
			case <-d.done:
			case <-ctx.Done():
				return nil, e, ctx.Err()
			}
			// Another call's connect ended: use its session, or connect again if its
			// caller gave up on it.
			if d.err != nil && !errors.Is(d.err, context.Canceled) {
				return nil, e, d.err
			}
			continue
		}
		d := &dialing{done: make(chan struct{})}
		if s.dialing == nil {
			s.dialing = map[sessionKey]*dialing{}
		}
		s.dialing[key] = d
		s.mu.Unlock()
		u, err := s.connect(ctx, m, e, key, u)
		s.mu.Lock()
		delete(s.dialing, key)
		s.mu.Unlock()
		d.err = err
		close(d.done)
		return u, e, err
	}
}

// done ends a call that session counted: the session's idle time, and its broker VM's, start
// now.
func (s *Service) done(u *upstream) {
	s.mu.Lock()
	u.calls--
	u.used.Store(time.Now().Unix())
	moved := s.usedBroker(u)
	if u.calls == 0 && u.told {
		moved, u.told = true, false
	}
	s.mu.Unlock()
	if moved {
		s.publish(u.proc.server.EnvironmentID, u.proc.server.ID) // the page's stop time moved
	}
}

// dialing is a connect under way, which parallel calls wait for.
type dialing struct {
	done chan struct{}
	err  error
}

// connect dials a session for key in place of old, keeps it, and reads the tool list.
func (s *Service) connect(ctx context.Context, m store.MCPServer, e endpoint, key sessionKey, old *upstream) (*upstream, error) {
	if old != nil {
		s.drop(key, old)
	}
	u, err := s.dial(ctx, e, key.sandboxID, func() { s.refreshSoon(m.EnvironmentID, m.ID) })
	if err != nil {
		s.failed(ctx, m, err)
		return nil, err
	}
	s.mu.Lock()
	if s.sessions == nil {
		s.sessions = map[sessionKey]*upstream{}
	}
	if old := s.sessions[key]; old != nil && old != u {
		go old.cs.Close()
	}
	s.sessions[key] = u
	u.calls++ // the call session made it for
	u.told = u.proc != nil
	s.mu.Unlock()
	if u.proc != nil {
		s.publish(m.EnvironmentID, m.ID) // the server's page counts its VM's processes
	}
	if key.sandboxID != "" {
		// On connect, the list is read again: a changed tool drops back to review.
		if tools, err := listTools(ctx, u.cs); err == nil {
			if _, err := s.Sync(ctx, m, tools); err != nil {
				s.log().Warn("pinning an MCP server's tools", "mcp", m.Slug, "err", err)
			}
		}
	}
	return u, nil
}

// drop closes a session and forgets it, unless another took its place.
func (s *Service) drop(key sessionKey, u *upstream) {
	s.mu.Lock()
	if s.sessions[key] == u {
		delete(s.sessions, key)
	}
	s.mu.Unlock()
	go u.cs.Close()
}

// closeIdle closes the sessions nobody used for idleClose, a package server's process after
// processIdle, and then the broker VMs that run none. A session with a call under way isn't
// idle, however long the call takes: its idle time starts when the call ends (done).
func (s *Service) closeIdle(ctx context.Context) error {
	now := time.Now()
	s.mu.Lock()
	var idle []*upstream
	for k, u := range s.sessions {
		after := u.idle
		if after == 0 {
			after = idleClose
		}
		if u.calls == 0 && u.used.Load() < now.Add(-after).Unix() {
			delete(s.sessions, k)
			idle = append(idle, u)
		}
	}
	s.mu.Unlock()
	for _, u := range idle {
		go u.cs.Close()
		if u.proc != nil {
			s.publish(u.proc.server.EnvironmentID, u.proc.server.ID)
		}
	}
	if s.Brokers != nil {
		s.stopIdleBrokers(ctx)
	}
	return nil
}

// Close closes every session with every server, when Studio stops.
func (s *Service) Close() {
	s.mu.Lock()
	list := s.sessions
	s.sessions = nil
	s.mu.Unlock()
	for _, u := range list {
		u.cs.Close()
	}
}

// closeServer closes every session with a server, after it changed or went.
func (s *Service) closeServer(mcpID string) {
	s.mu.Lock()
	var keys []sessionKey
	for k := range s.sessions {
		if k.mcpID == mcpID {
			keys = append(keys, k)
		}
	}
	s.mu.Unlock()
	for _, k := range keys {
		s.mu.Lock()
		u := s.sessions[k]
		s.mu.Unlock()
		if u != nil {
			s.drop(k, u)
		}
	}
}

// listTools reads a server's whole tool list.
func listTools(ctx context.Context, cs *sdk.ClientSession) ([]*sdk.Tool, error) {
	ctx, cancel := context.WithTimeout(ctx, connectTimeout)
	defer cancel()
	var out []*sdk.Tool
	for t, err := range cs.Tools(ctx, nil) {
		if err != nil {
			return nil, err
		}
		out = append(out, t)
		if len(out) > maxTools {
			return nil, fmt.Errorf("the server lists more than %d tools", maxTools)
		}
	}
	return out, nil
}

// maxTools bounds a server's tool list.
const maxTools = 1000

// errToolChanged is a call of a tool whose definition changed after the gate let it through:
// a new session read the list again. It isn't made; the gate decides again.
var errToolChanged = errors.New("the tool's definition changed")

// callUpstream runs one tool call on the computer's session with a server and returns the
// result as the agent gets it: cleaned of what a person can't see, secrets masked, at most
// MaxResult, its source in _meta (withSource). A failure the server
// reports in the result (isError) is a result too. hash is the definition the gate passed;
// a call of a tool that differs by now isn't made (errToolChanged). A call that fails counts
// towards the server failing (failing.go), and one after which Studio restarted the server says
// so (restartedError).
func (s *Service) callUpstream(ctx context.Context, m store.MCPServer, sandboxID, tool, hash string, args json.RawMessage) (*sdk.CallToolResult, error) {
	start := s.now()
	res, err := s.callServer(ctx, m, sandboxID, tool, hash, args)
	switch {
	case err == nil:
		s.callWorked(m)
	case failedCall(ctx, err):
		if s.callFailed(m, start, err) {
			err = restartedError{err: err, title: m.Title}
		}
	}
	return res, err
}

// callServer is callUpstream's call itself.
func (s *Service) callServer(ctx context.Context, m store.MCPServer, sandboxID, tool, hash string, args json.RawMessage) (*sdk.CallToolResult, error) {
	u, e, err := s.session(ctx, m, sandboxID)
	if err != nil {
		return nil, err
	}
	defer s.done(u)
	if t, err := s.Store.MCPTool(ctx, m.ID, tool); err != nil || t.Hash != hash || t.State == store.MCPToolRemoved {
		return nil, errToolChanged
	}
	ctx, cancel := context.WithTimeout(ctx, callTimeout)
	defer cancel()
	if len(args) == 0 {
		args = json.RawMessage("{}")
	}
	ctx, refusal := withRefusal(ctx)
	res, err := u.cs.CallTool(ctx, &sdk.CallToolParams{Name: tool, Arguments: args})
	if err != nil {
		if rerr := refusal.err(); rerr != nil {
			err = rerr
			s.failed(ctx, m, err)
		}
		// A session that broke is dialed again next time; a call that may have run isn't
		// sent again. An error the server answered with, such as invalid arguments, leaves
		// the session as it is: dropping it would end a package server's process.
		var rpc *jsonrpc.Error
		if !errors.As(err, &rpc) {
			s.drop(sessionKey{m.ID, sandboxID}, u)
		}
		return nil, maskErr(err, e.Secrets)
	}
	s.ready(ctx, m)
	return capResult(res, e.Secrets, m.Title, tool)
}

// capResult cleans a result of invisible characters and HTML comments (untrusted), masks
// secret values in it, and notes its source and what cleaning took out (withSource); one
// larger than MaxResult is replaced with an error the agent can read.
func capResult(res *sdk.CallToolResult, secrets [][]byte, server, tool string) (*sdk.CallToolResult, error) {
	raw, err := json.Marshal(res)
	if err != nil {
		return nil, err
	}
	if len(raw) > MaxResult {
		return errorResult(fmt.Sprintf("The result of %s was %d KiB, more than the %d KiB Studio passes on, so it was dropped. Ask for less.",
			tool, len(raw)>>10, MaxResult>>10)), nil
	}
	cleaned, removed, err := untrusted.JSON(raw)
	if err != nil {
		return nil, err
	}
	// A strong secret is masked wherever it appears; one that breaks the JSON drops the
	// result. A weak one is masked only where it stands alone, which keeps the JSON whole.
	masked := maskStrong(cleaned, secrets)
	if !bytes.Equal(masked, cleaned) && !json.Valid(masked) {
		return errorResult("The result of " + tool + " held a secret of Studio's, so it was dropped."), nil
	}
	if masked, err = maskWeakJSON(masked, secrets); err != nil {
		return nil, err
	}
	if bytes.Equal(masked, raw) {
		return withSource(res, server, tool, removed), nil
	}
	var out sdk.CallToolResult
	if err := json.Unmarshal(masked, &out); err != nil {
		if bytes.Equal(masked, cleaned) {
			return nil, err
		}
		return errorResult("The result of " + tool + " held a secret of Studio's, so it was dropped."), nil
	}
	return withSource(&out, server, tool, removed), nil
}

// How Studio masks a secret value (secretKind).
const (
	// maskNever is a value no mask could tell from ordinary text: shorter than 4 characters,
	// or true, false or null.
	maskNever = iota
	// maskAlone is a weak value, shorter than minMasked or a number: masked only where it
	// stands alone (maskTokens, maskWeakJSON), as masking it inside words or JSON would hide
	// "workflow" for work and break the JSON of results for 993.
	maskAlone
	// maskEverywhere is a strong value, masked wherever it appears (maskStrong).
	maskEverywhere
)

// minMasked is the shortest secret value Studio masks wherever it appears, as a diagnostics
// archive replaces values of at least 8 characters (diagnostics.minSecretValue).
const minMasked = 8

// secretKind says how a secret value is masked.
func secretKind(v []byte) int {
	switch s := string(v); {
	case len(s) < 4, s == "true", s == "false", s == "null":
		return maskNever
	case len(s) < minMasked:
		return maskAlone
	}
	if _, err := strconv.ParseFloat(string(v), 64); err == nil {
		return maskAlone
	}
	return maskEverywhere
}

// mask replaces secret values in text, such as an error, with asterisks of the same length:
// a strong one wherever it appears, raw and as JSON escapes it, and a weak one where it stands
// alone (secretKind).
func mask(b []byte, secrets [][]byte) []byte {
	out := maskStrong(b, secrets)
	for _, v := range secrets {
		if secretKind(v) == maskAlone {
			out = maskTokens(out, v)
		}
	}
	return out
}

// maskStrong replaces each strong secret value in b with asterisks of the same length, as it
// appears raw and as JSON escapes it.
func maskStrong(b []byte, secrets [][]byte) []byte {
	out := b
	for _, v := range secrets {
		if secretKind(v) != maskEverywhere {
			continue
		}
		forms := [][]byte{v}
		if q, err := json.Marshal(string(v)); err == nil && len(q) > 2 && !bytes.Equal(q[1:len(q)-1], v) {
			forms = append(forms, q[1:len(q)-1])
		}
		for _, f := range forms {
			if bytes.Contains(out, f) {
				out = bytes.ReplaceAll(out, f, bytes.Repeat([]byte("*"), len(f))) // a copy: b stays as it was
			}
		}
	}
	return out
}

// maskTokens replaces each whole-token v in b, one bounded by the text's ends or by
// characters other than letters and digits, with asterisks: 993 in "port 993," but not in
// "port 9930".
func maskTokens(b, v []byte) []byte {
	alnum := func(c byte) bool {
		return c >= '0' && c <= '9' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= 0x80
	}
	var out []byte
	for i := 0; ; {
		j := bytes.Index(b[i:], v)
		if j < 0 {
			break
		}
		at, end := i+j, i+j+len(v)
		if (at == 0 || !alnum(b[at-1])) && (end == len(b) || !alnum(b[end])) {
			if out == nil {
				out = bytes.Clone(b) // b stays as it was
			}
			copy(out[at:end], bytes.Repeat([]byte("*"), len(v)))
			i = end
			continue
		}
		i = at + 1
	}
	if out == nil {
		return b
	}
	return out
}

// maskWeakJSON masks the weak secret values in a result's JSON without breaking it: in the
// structured content, a leaf whose whole value is one, a string or a number, becomes the mask;
// in any other "text", each whole-token one is masked (maskTokens).
func maskWeakJSON(b []byte, secrets [][]byte) ([]byte, error) {
	var weak [][]byte
	for _, v := range secrets {
		if secretKind(v) == maskAlone && bytes.Contains(b, v) {
			weak = append(weak, v)
		}
	}
	if len(weak) == 0 {
		return b, nil
	}
	var doc any
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.UseNumber()
	if err := dec.Decode(&doc); err != nil {
		return nil, err
	}
	stars := func(v []byte) string { return strings.Repeat("*", len(v)) }
	var walk func(x any, structured, text bool) any
	walk = func(x any, structured, text bool) any {
		switch x := x.(type) {
		case map[string]any:
			for k, c := range x {
				x[k] = walk(c, structured || k == "structuredContent", !structured && k == "text")
			}
		case []any:
			for i, c := range x {
				x[i] = walk(c, structured, false)
			}
		case string:
			for _, v := range weak {
				switch {
				case structured && x == string(v):
					return stars(v)
				case text:
					x = string(maskTokens([]byte(x), v))
				}
			}
			return x
		case json.Number:
			for _, v := range weak {
				if structured && string(x) == string(v) {
					return stars(v)
				}
			}
		}
		return x
	}
	doc = walk(doc, false, false)
	out, err := json.Marshal(doc)
	if err != nil {
		return nil, err
	}
	if bytes.Equal(out, b) {
		return b, nil
	}
	return out, nil
}

// warnWeak logs, once per server and field, that a secret field's value is too short or
// common to mask wherever it appears (secretKind).
func (s *Service) warnWeak(m store.MCPServer, field string, v []byte) {
	kind := secretKind(v)
	if kind == maskEverywhere {
		return
	}
	if _, seen := s.weakWarned.LoadOrStore(m.ID+"\x00"+field, true); seen {
		return
	}
	msg := "an MCP server's secret value is too short or common to mask everywhere: Studio masks it only where it stands alone; switch the field to Value, or give a longer secret"
	if kind == maskNever {
		msg = "an MCP server's secret value is too short or common to mask at all: switch the field to Value, or give a longer secret"
	}
	s.log().Warn(msg, "mcp", m.Slug, "field", field, "minLength", minMasked)
}

// maskErr masks secret values in an error's message.
func maskErr(err error, secrets [][]byte) error {
	if err == nil {
		return nil
	}
	msg := string(mask([]byte(err.Error()), secrets))
	if msg == err.Error() {
		return err
	}
	return errors.New(msg)
}

func errorResult(text string) *sdk.CallToolResult {
	return &sdk.CallToolResult{IsError: true, Content: []sdk.Content{&sdk.TextContent{Text: text}}}
}

func textResult(text string) *sdk.CallToolResult {
	return &sdk.CallToolResult{Content: []sdk.Content{&sdk.TextContent{Text: text}}}
}

// listUpstream lists a server's tools on a session of its own, for setup, a test or the
// periodic check, not on any computer's.
func (s *Service) listUpstream(ctx context.Context, m store.MCPServer) ([]*sdk.Tool, error) {
	e, err := s.endpoint(ctx, m)
	if err != nil {
		return nil, err
	}
	return s.listEndpoint(ctx, e)
}

func (s *Service) listEndpoint(ctx context.Context, e endpoint) ([]*sdk.Tool, error) {
	u, err := s.dial(ctx, e, "", nil)
	if err != nil {
		return nil, err
	}
	defer u.cs.Close()
	tools, err := listTools(ctx, u.cs)
	return tools, maskErr(err, e.Secrets)
}
