package gateway

import (
	"bufio"
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/lukaskoebe/sandbox-studio/internal/caddyrule"
	"github.com/lukaskoebe/sandbox-studio/internal/policy"
	"github.com/lukaskoebe/sandbox-studio/internal/secrets"
	"github.com/lukaskoebe/sandbox-studio/internal/store"
)

// An intercepted connection is terminated by the gateway: TLS with a certificate from the
// environment's CA, then HTTP. Each request is checked and rewritten, and sent on over a
// new connection to the same host. Proxy rules intercept, and so does any connection to a
// host a secret is bound to, since only then can its placeholder be swapped for the value.
// Caddy rules intercept too, and hand the requests to the rule instead; such a rule sets
// credentials itself, and the sandbox's placeholders are not swapped.
//
// Placeholders are swapped in request headers, the path and the query, where credentials
// travel, and never in bodies: an upstream may store a body and hand it back, value and all.
// For the same reason the values of the host's secrets are masked in responses.

// interception serves the requests of one intercepted connection.
type interception struct {
	host       string            // the host the sandbox asked for
	upstream   string            // where requests go: host, unless the rule names another
	tls        bool              // the sandbox spoke TLS; requests go upstream over TLS too
	headers    map[string]string // set on every request; values may reference {secret.NAME}
	hostHeader string            // replaces the Host header of requests, if set
	bound      []secrets.Binding // secrets that may be sent to the upstream
	unbound    []secrets.Binding
	masked     [][]byte                   // values to mask in responses
	caddy      bool                       // requests go through a caddy rule
	broken     string                     // why every request is refused
	gate       func(*http.Request) string // decides each request before it is rewritten; "" lets it on
	stale      func() bool                // true once the connection's decider no longer drives the browser
	proxy      *httputil.ReverseProxy
	log        *slog.Logger
	answered   func(path string, status int, h http.Header, names []string) // told what the upstream answers a request that carried secrets
	login      *secrets.BrowserLogin                                        // sent as Basic credentials to a page asking for them
	held       string                                                       // a login of the host's the agent driving may not use
	signIn     func(*BasicAsk)                                              // told of the pages asking for Basic credentials, and nil after one that didn't
	record     recordTo                                                     // where requests are recorded while the user records the sandbox's traffic
	sites      *LoginSites                                                  // a login window's sites, which its redirects add to (login.go)

	mu      sync.Mutex
	problem string // the last refused request, for the connection log
}

// upstreamOf returns where the requests of a rule with upstream go: the upstream's host and port,
// where the port defaults to the connection's. Without an upstream, that is the host itself.
func upstreamOf(upstream, host string, port int) (string, int) {
	if upstream == "" {
		return host, port
	}
	h, p, err := net.SplitHostPort(upstream)
	if err != nil {
		return upstream, port // a host alone, which may be an IPv6 address
	}
	n, err := strconv.Atoi(p)
	if err != nil {
		return h, port
	}
	return h, n
}

// upstreamCAs returns the certificates trusted for an upstream: the system's, or the ones the
// gateway is given, plus the PEM certificates of a rule's CA.
func (g *Gateway) upstreamCAs(ca string) (*x509.CertPool, error) {
	if ca == "" {
		return g.UpstreamRoots, nil
	}
	var pool *x509.CertPool
	if g.UpstreamRoots != nil {
		pool = g.UpstreamRoots.Clone()
	} else {
		system, err := x509.SystemCertPool()
		if err != nil {
			return nil, err
		}
		pool = system
	}
	if !pool.AppendCertsFromPEM([]byte(ca)) {
		return nil, errors.New("the rule's CA holds no certificates")
	}
	return pool, nil
}

// boundTo splits the secrets of a sandbox's environment by whether they may be sent to
// host. Foreign secrets never may.
func boundTo(all []secrets.Binding, host string) (bound, unbound []secrets.Binding) {
	for _, b := range all {
		if !b.Foreign && covers(b, host) {
			bound = append(bound, b)
		} else {
			unbound = append(unbound, b)
		}
	}
	return bound, unbound
}

func covers(b secrets.Binding, host string) bool {
	for _, p := range b.Hosts {
		if policy.Covers(p, host) {
			return true
		}
	}
	return false
}

// caddySecrets collects the values of the secrets a caddy rule for host sends upstream.
// Each must be bound to every host the rule sends it to.
func caddySecrets(host string, c *caddyrule.Compiled, all []secrets.Binding) (map[string]string, error) {
	values := map[string]string{}
	for name, upstreams := range c.Secrets {
		b, ok := named(all, name)
		if !ok {
			return nil, fmt.Errorf("The Sandbox Studio Caddy rule for %s sends the secret %s, which does not exist.", host, name)
		}
		for _, u := range upstreams {
			if !covers(b, u) {
				return nil, fmt.Errorf("The Sandbox Studio Caddy rule for %s sends the secret %s to %s, which it is not bound to.", host, name, u)
			}
		}
		values[name] = string(b.Value)
	}
	return values, nil
}

// intercept serves the sandbox's requests on c until it hangs up, through caddy if it isn't
// nil. It returns the bytes sent and received on c and the last refused request, if any.
func (g *Gateway) intercept(c net.Conn, br *bufio.Reader, envID, host string, port int, isTLS bool, rule store.Rule, all []secrets.Binding, caddy *caddyrule.Compiled, gate func(*http.Request) string, stale func() bool, answered func(path string, status int, h http.Header, names []string), auth *browserAuth, record recordTo, sites *LoginSites) (sent, received int64, problem string) {
	// Requests go to the rule's upstream, which is the host unless the rule names another. The
	// secrets are bound to the upstream, since that is what receives them.
	upstream, upPort := upstreamOf(rule.Config.Upstream, host, port)
	ic := &interception{host: host, upstream: upstream, tls: isTLS, headers: rule.Config.Headers, hostHeader: rule.Config.HostHeader, log: g.Log, gate: gate, stale: stale, answered: answered, record: record, sites: sites}
	var transport http.RoundTripper
	if caddy == nil {
		ic.bound, ic.unbound = boundTo(all, upstream)
		for _, b := range ic.bound {
			if len(b.Value) > 0 {
				ic.masked = append(ic.masked, b.Value)
			}
		}
		if auth != nil && isTLS {
			ic.useLogin(auth, upstream)
		}
		roots, err := g.upstreamCAs(rule.Config.CA)
		if err != nil {
			ic.broken = fmt.Sprintf("Sandbox Studio cannot use the CA of the rule for %s: %v", host, err)
		}
		sni := upstream
		if rule.Config.SNI != "" {
			sni = rule.Config.SNI
		}
		dial := g.upstreamDialer(envID)
		if sites != nil {
			// A login window's browser reaches public addresses alone (login.go).
			dial = g.publicDialer()
		}
		t := &http.Transport{
			// Every request goes to the upstream, whatever address the sandbox connected to.
			DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
				return dial(ctx, "tcp", net.JoinHostPort(upstream, strconv.Itoa(upPort)))
			},
			TLSClientConfig:     &tls.Config{ServerName: sni, RootCAs: roots},
			ForceAttemptHTTP2:   true,
			TLSHandshakeTimeout: 15 * time.Second,
			// Shorter than the minute after which many servers hang up.
			IdleConnTimeout: 50 * time.Second,
			// An idle connection that died unnoticed, as when this computer slept, is found by a
			// ping, not by the next request.
			HTTP2: &http.HTTP2Config{SendPingTimeout: 20 * time.Second, PingTimeout: 10 * time.Second},
		}
		defer t.CloseIdleConnections()
		transport = resend{t}
	} else {
		ic.caddy, ic.unbound = true, all
		values, err := caddySecrets(host, caddy, all)
		if err != nil {
			ic.broken = err.Error()
		}
		for _, v := range values {
			if v != "" {
				ic.masked = append(ic.masked, []byte(v))
			}
		}
		transport = g.Caddy.Transport(rule.ID, *caddy, values, isTLS, g.guardedDialer(envID, g.Caddy.Dial))
	}
	scheme := "http"
	if isTLS {
		scheme = "https"
	}
	ic.proxy = &httputil.ReverseProxy{
		Rewrite: func(pr *httputil.ProxyRequest) {
			pr.Out.URL.Scheme, pr.Out.URL.Host = scheme, net.JoinHostPort(upstream, strconv.Itoa(upPort))
		},
		Transport:     transport,
		FlushInterval: -1, // streamed responses (server-sent events) pass through as they come
		ModifyResponse: func(resp *http.Response) error {
			ic.noteAnswer(resp.Request, resp.StatusCode, resp.Header)
			ic.noteSignIn(resp)
			if ic.sites != nil {
				ic.sites.redirected(ic.host, resp)
			}
			return ic.maskResponse(resp)
		},
		ErrorHandler: func(w http.ResponseWriter, r *http.Request, err error) {
			if errors.Is(err, context.Canceled) { // the sandbox went away
				return
			}
			ic.noteAnswer(r, 0, nil)
			ic.refuse(w, r, http.StatusBadGateway, upstreamFailure(host, ic.mask(err.Error()), offline(err)))
		},
		ErrorLog: slog.NewLogLogger(g.Log.Handler(), slog.LevelDebug),
	}

	cc := &countingConn{Conn: c, r: br}
	var conn net.Conn = cc
	if isTLS {
		// Shaking hands here rather than in the HTTP server tells why it failed.
		tc := tls.Server(cc, g.serverTLS(envID, host))
		tc.SetDeadline(time.Now().Add(15 * time.Second))
		if err := tc.Handshake(); err != nil {
			return cc.sent.Load(), cc.received.Load(), handshakeProblem(err)
		}
		tc.SetDeadline(time.Time{})
		conn = tc
	}
	serveHTTP(conn, ic, g.Log, time.Minute)
	ic.mu.Lock()
	defer ic.mu.Unlock()
	return cc.sent.Load(), cc.received.Load(), ic.problem
}

func (ic *interception) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	t := ic.tap(w, r)
	if t != nil {
		w = t
		defer t.done()
	}
	// The policy approved host, and the requests go there. A Host header naming another site
	// would otherwise reach it through a shared front end (domain fronting). A local network name
	// is the address the policy approved.
	if name := hostOnly(r.Host); name != "" && standsFor(name) != ic.host {
		ic.refuse(w, r, http.StatusMisdirectedRequest, fmt.Sprintf("This connection is to %s. Open a new connection for %s.", ic.host, name))
		return
	}
	if ic.stale != nil && ic.stale() {
		// Connection: close ends the connection after this answer, with a GOAWAY on HTTP/2,
		// and a browser sends a 421 again on a new connection, which the new driver decides.
		w.Header().Set("Connection", "close")
		ic.refuse(w, r, http.StatusMisdirectedRequest, "Who drives this browser changed. Retry on a new connection.")
		return
	}
	if ic.broken != "" {
		ic.refuse(w, r, http.StatusForbidden, ic.broken)
		return
	}
	if ic.gate != nil {
		if msg := ic.gate(r); msg != "" {
			ic.refuse(w, r, http.StatusForbidden, msg)
			return
		}
	}
	out := r.Clone(r.Context())
	if out.Host == "" {
		out.Host = ic.host
	}
	if ic.hostHeader != "" {
		out.Host = ic.hostHeader
	}
	sent := &sentSecrets{}
	out = out.WithContext(context.WithValue(out.Context(), sentSecretsKey{}, sent))
	if err := ic.rewrite(out, sent); err != nil {
		ic.refuse(w, r, http.StatusForbidden, err.Error())
		return
	}
	if t != nil {
		t.rewritten(r, out, sent)
	}
	ic.proxy.ServeHTTP(w, out)
}

// sentSecrets are the names of the secrets whose values a request carries, and the browser
// login it carries as Basic credentials.
type sentSecrets struct {
	names []string
	login string
}

func (s *sentSecrets) add(name string) {
	if s != nil && !slices.Contains(s.names, name) {
		s.names = append(s.names, name)
	}
}

type sentSecretsKey struct{}

// noteAnswer tells answered what the upstream answered a request that carried secrets: a 401
// says that the values are probably wrong or expired (docs/network.md), and an AI provider's
// 429 that it is at a limit (internal/fallback).
func (ic *interception) noteAnswer(r *http.Request, status int, h http.Header) {
	if ic.answered == nil || r == nil {
		return
	}
	if sent, _ := r.Context().Value(sentSecretsKey{}).(*sentSecrets); sent != nil && len(sent.names) > 0 {
		ic.answered(r.URL.Path, status, h, sent.names)
	}
}

// sigV4Error is the refusal of an AWS Signature Version 4 request that names a placeholder: the
// signature is made with the secret key, so a swapped value can't match it.
const sigV4Error = "The request is signed with AWS Signature Version 4 and names a Sandbox Studio placeholder as its access key. " +
	"AWS clients sign requests with the secret key, so Sandbox Studio can't swap a placeholder into them. " +
	"Add the key in Sandbox Studio as a secret of the kind AWS access key instead: the sandbox's AWS CLI and SDKs then get session credentials through the profile Studio writes to ~/.aws/config."

// signedWithPlaceholder reports whether r is signed with AWS Signature Version 4, in its
// Authorization header or a presigned URL, with a placeholder as its access key.
func signedWithPlaceholder(r *http.Request) bool {
	if auth := r.Header.Get("Authorization"); strings.HasPrefix(auth, "AWS4-HMAC-SHA256 ") && strings.Contains(auth, "Credential="+placeholderPrefix) {
		return true
	}
	cred := r.URL.Query().Get("X-Amz-Credential")
	return strings.HasPrefix(cred, placeholderPrefix)
}

// rewrite swaps placeholders for values and sets the rule's headers.
func (ic *interception) rewrite(r *http.Request, sent *sentSecrets) error {
	if signedWithPlaceholder(r) {
		return errors.New(sigV4Error)
	}
	for name, values := range r.Header {
		for i, v := range values {
			var err error
			if strings.EqualFold(name, "Authorization") && len(v) > 6 && strings.EqualFold(v[:6], "Basic ") {
				v, err = ic.substituteBasic(v, sent)
			} else {
				v, err = ic.substitute(v, "the "+name+" header", nil, sent)
			}
			if err != nil {
				return err
			}
			values[i] = v
		}
	}
	if path := r.URL.EscapedPath(); path != "" {
		escaped, err := ic.substitute(path, "the URL path", url.PathEscape, sent)
		if err != nil {
			return err
		}
		if escaped != path {
			r.URL.RawPath = escaped
			if r.URL.Path, err = url.PathUnescape(escaped); err != nil {
				return err
			}
		}
	}
	query, err := ic.substitute(r.URL.RawQuery, "the URL query", url.QueryEscape, sent)
	if err != nil {
		return err
	}
	r.URL.RawQuery = query
	for name, tmpl := range ic.headers {
		v, err := ic.expand(name, tmpl, sent)
		if err != nil {
			return err
		}
		r.Header.Set(name, v)
	}
	if ic.login != nil && r.Header.Get("Authorization") == "" {
		creds := ic.login.Username + ":" + string(ic.login.Value)
		r.Header.Set("Authorization", "Basic "+base64.StdEncoding.EncodeToString([]byte(creds)))
		sent.login = ic.login.Name
	}
	if len(ic.masked) > 0 {
		// Without an Accept-Encoding of the client's, the transport asks for gzip and
		// decompresses it, so responses can be masked.
		r.Header.Del("Accept-Encoding")
	}
	return nil
}

// substitute swaps the placeholders in s for their values, escaped by escape if it isn't
// nil, and notes them in sent. A placeholder of a secret that isn't bound to the host is
// refused, since sending it shows the sandbox expects it to work there.
func (ic *interception) substitute(s, where string, escape func(string) string, sent *sentSecrets) (string, error) {
	if !strings.Contains(s, placeholderPrefix) {
		return s, nil
	}
	for _, b := range ic.unbound {
		if strings.Contains(s, b.Placeholder) && b.Foreign {
			err := fmt.Errorf("%s holds the placeholder of a secret %s that this sandbox doesn't see in Sandbox Studio.", where, b.Name)
			if _, ok := named(slices.Concat(ic.bound, ic.unbound), b.Name); ok {
				err = fmt.Errorf("%w Use $%s instead, which this sandbox sees.", err, b.Name)
			}
			return "", err
		}
		if strings.Contains(s, b.Placeholder) && ic.caddy {
			return "", fmt.Errorf("%s holds the placeholder of the secret %s. Requests to %s go through a Sandbox Studio Caddy rule, which sets credentials itself and doesn't swap placeholders.",
				where, b.Name, ic.host)
		}
		if strings.Contains(s, b.Placeholder) {
			return "", fmt.Errorf("%s holds the placeholder of the secret %s, which Sandbox Studio only sends to %s, not to %s. Bind the secret to %s in Sandbox Studio if it belongs there.",
				where, b.Name, strings.Join(b.Hosts, ", "), ic.upstream, ic.upstream)
		}
	}
	for _, b := range ic.bound {
		if !strings.Contains(s, b.Placeholder) {
			continue
		}
		if !ic.keepsSecrets() {
			return "", plaintextError(b.Name, ic.host)
		}
		v := string(b.Value)
		if escape != nil {
			v = escape(v)
		}
		s = strings.ReplaceAll(s, b.Placeholder, v)
		sent.add(b.Name)
	}
	return s, nil
}

// --- browser logins -------------------------------------------------------------------------

// browserAuth are the browser logins of the teammate whose browser VM a connection is from.
type browserAuth struct {
	logins []secrets.BrowserLogin
	// agent: an agent drives the browser, and only the logins it may use are sent.
	agent  bool
	signIn func(*BasicAsk)
}

// BasicAsk is a page of a teammate's browser asking for HTTP Basic credentials.
type BasicAsk struct {
	Realm string
	// Login is the browser login the gateway sent, which the host refused, or one it held
	// back as the agent driving may not use it. Empty, the host has no login.
	Login   string
	Refused bool
}

// minMasked is the shortest browser login masked in responses: a shorter password is likely a
// common word, and masking it would garble pages.
const minMasked = 8

// useLogin picks the browser login sent to upstream: the first with a username for it.
func (ic *interception) useLogin(auth *browserAuth, upstream string) {
	ic.signIn = auth.signIn
	for i, l := range auth.logins {
		if l.Username == "" || len(l.Value) == 0 || !slices.ContainsFunc(l.Hosts, func(p string) bool { return policy.Covers(p, upstream) }) {
			continue
		}
		if auth.agent && !l.AgentMayUse {
			if ic.held == "" {
				ic.held = l.Name
			}
			continue
		}
		ic.login = &auth.logins[i]
		if len(l.Value) >= minMasked {
			ic.masked = append(ic.masked, l.Value)
		}
		return
	}
}

// noteSignIn tells signIn whether a page asks for Basic credentials. Only pages count, not
// what they load: the browser shows a page's 401 instead of asking, so the user is asked.
func (ic *interception) noteSignIn(resp *http.Response) {
	if ic.signIn == nil || resp.Request == nil || resp.Request.Header.Get("Sec-Fetch-Dest") != "document" {
		return
	}
	realm, ok := basicRealm(resp)
	if !ok {
		ic.signIn(nil)
		return
	}
	ask := &BasicAsk{Realm: realm, Login: ic.held}
	if sent, _ := resp.Request.Context().Value(sentSecretsKey{}).(*sentSecrets); sent != nil && sent.login != "" {
		ask.Login, ask.Refused = sent.login, true
	}
	ic.signIn(ask)
}

var realmParam = regexp.MustCompile(`(?i)\brealm="([^"]*)"`)

// basicRealm reports whether resp asks for Basic credentials, and in which realm.
func basicRealm(resp *http.Response) (string, bool) {
	if resp.StatusCode != http.StatusUnauthorized {
		return "", false
	}
	for _, v := range resp.Header.Values("WWW-Authenticate") {
		if len(v) < 5 || !strings.EqualFold(v[:5], "basic") || len(v) > 5 && v[5] != ' ' {
			continue
		}
		realm := ""
		if m := realmParam.FindStringSubmatch(v); m != nil {
			realm = strings.ToValidUTF8(m[1], "")
			if len(realm) > 200 {
				realm = strings.ToValidUTF8(realm[:200], "")
			}
		}
		return realm, true
	}
	return "", false
}

// placeholderPrefix starts every placeholder, which saves searching strings without one.
const placeholderPrefix = "studio-"

// substituteBasic swaps placeholders inside HTTP basic credentials, which are base64.
func (ic *interception) substituteBasic(header string, sent *sentSecrets) (string, error) {
	decoded, err := base64.StdEncoding.DecodeString(strings.TrimSpace(header[6:]))
	if err != nil {
		return ic.substitute(header, "the Authorization header", nil, sent)
	}
	creds, err := ic.substitute(string(decoded), "the Authorization header", nil, sent)
	if err != nil || creds == string(decoded) {
		return header, err
	}
	return "Basic " + base64.StdEncoding.EncodeToString([]byte(creds)), nil
}

var secretRef = regexp.MustCompile(`\{secret\.([A-Za-z0-9_]+)\}`)

// SecretRefs lists the names of the secrets a rule header value refers to as {secret.NAME}.
func SecretRefs(value string) []string {
	var names []string
	for _, m := range secretRef.FindAllStringSubmatch(value, -1) {
		names = append(names, m[1])
	}
	return names
}

// expand resolves the {secret.NAME} references of a rule header.
func (ic *interception) expand(header, tmpl string, sent *sentSecrets) (string, error) {
	var err error
	v := secretRef.ReplaceAllStringFunc(tmpl, func(ref string) string {
		name := secretRef.FindStringSubmatch(ref)[1]
		if b, ok := named(ic.bound, name); ok {
			if ic.keepsSecrets() {
				sent.add(name)
				return string(b.Value)
			}
			err = plaintextError(name, ic.host)
		} else if _, ok := named(ic.unbound, name); ok {
			err = fmt.Errorf("The Sandbox Studio rule for %s sets the %s header from the secret %s, which is not bound to %s.", ic.host, header, name, ic.host)
		} else {
			err = fmt.Errorf("The Sandbox Studio rule for %s sets the %s header from the secret %s, which does not exist.", ic.host, header, name)
		}
		return ""
	})
	return v, err
}

// named finds the secret called name that the sandbox sees.
func named(list []secrets.Binding, name string) (secrets.Binding, bool) {
	for _, b := range list {
		if b.Name == name && !b.Foreign {
			return b, true
		}
	}
	return secrets.Binding{}, false
}

// keepsSecrets reports whether a secret may go into the connection's requests: over HTTPS, or
// to this computer, whose plain HTTP the gateway sends over loopback (a local model server's
// key never leaves the machine).
func (ic *interception) keepsSecrets() bool { return ic.tls || isHost(ic.host) }

func plaintextError(name, host string) error {
	return fmt.Errorf("Sandbox Studio only sends the secret %s over HTTPS. Use https://%s.", name, host)
}

// refuse answers a request Studio did not pass on, and notes why for the connection log.
func (ic *interception) refuse(w http.ResponseWriter, r *http.Request, code int, msg string) {
	ic.mu.Lock()
	ic.problem = msg
	ic.mu.Unlock()
	if t, ok := w.(*tap); ok {
		t.refused = msg
	}
	ic.log.Info("intercepted request failed", "host", ic.host, "status", code, "reason", msg)
	writeRefusal(w, r, code, msg)
}

func handshakeProblem(err error) string {
	msg := "TLS handshake: " + err.Error()
	// Clients that reject the certificate say so with an alert. OpenSSL sends it before
	// encrypting, which reads here as a bad record MAC.
	for _, sign := range []string{"unknown certificate", "bad certificate", "bad record MAC"} {
		if strings.Contains(msg, sign) {
			return msg + " (the sandbox probably does not trust the environment's Sandbox Studio CA)"
		}
	}
	return msg
}

// --- masking responses -------------------------------------------------------------------

// mask hides the host's secret values in s.
func (ic *interception) mask(s string) string {
	if len(ic.masked) == 0 || s == "" {
		return s
	}
	return string(maskBytes([]byte(s), ic.masked))
}

// maskResponse hides the values of the host's secrets in a response, in case the upstream
// echoes a request back (error messages quoting a bad key, echo services). Masks have the
// value's length, so Content-Length stays right.
func (ic *interception) maskResponse(resp *http.Response) error {
	if len(ic.masked) == 0 {
		return nil
	}
	if resp.StatusCode == http.StatusSwitchingProtocols {
		return errors.New("Sandbox Studio cannot safely proxy an upgrade while secret values are protected.")
	}
	for _, encoding := range resp.Header.Values("Content-Encoding") {
		for _, coding := range strings.Split(encoding, ",") {
			coding = strings.TrimSpace(coding)
			if coding != "" && !strings.EqualFold(coding, "identity") {
				return errors.New("Sandbox Studio cannot safely mask an encoded response.")
			}
		}
	}
	for _, values := range resp.Header {
		for i, v := range values {
			values[i] = ic.mask(v)
		}
	}
	// ReverseProxy sends trailers after it finishes copying the body. Secret-bearing
	// responses suppress them rather than risk copying an unmasked value.
	resp.Header.Del("Trailer")
	for name := range resp.Header {
		if strings.HasPrefix(strings.ToLower(name), strings.ToLower(http.TrailerPrefix)) {
			delete(resp.Header, name)
		}
	}
	resp.Trailer = nil
	resp.Body = &masker{r: resp.Body, response: resp, values: ic.masked}
	return nil
}

// masker masks values in a stream. It holds back only a raw suffix that could start a value,
// so matches crossing read boundaries can be resolved without buffering the whole response.
type masker struct {
	r        io.ReadCloser
	response *http.Response
	values   [][]byte
	buf      []byte // original bytes read but not yet returned
	marked   []bool // bytes that belong to a complete match in buf
	ready    []byte // masked prefix ready to return
	err      error
	chunk    [32 << 10]byte
}

func (m *masker) Read(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	for len(m.ready) == 0 {
		if m.err != nil {
			if len(m.buf) == 0 {
				return 0, m.err
			}
			markMaskSpans(m.marked, m.buf, m.values)
			m.ready = maskedPrefix(m.buf, m.marked, len(m.buf))
			m.buf, m.marked = nil, nil
			break
		}
		n, err := m.r.Read(m.chunk[:])
		if err == io.EOF && m.response != nil {
			// HTTP/1 reads trailers at EOF and can repopulate Response.Trailer after
			// maskResponse cleared it. Clear it again before ReverseProxy forwards it.
			m.response.Trailer = nil
		}
		if n > 0 {
			m.buf = append(m.buf, m.chunk[:n]...)
			m.marked = append(m.marked, make([]bool, n)...)
			markMaskSpans(m.marked, m.buf, m.values)
		}
		m.err = err
		ready := len(m.buf) - partialTail(m.buf, m.values)
		if m.err != nil {
			ready = len(m.buf)
		}
		if ready > 0 {
			m.ready = maskedPrefix(m.buf, m.marked, ready)
			m.buf, m.marked = m.buf[ready:], m.marked[ready:]
		}
		if len(m.ready) == 0 && m.err != nil {
			return 0, m.err
		}
	}
	n := copy(p, m.ready)
	m.ready = m.ready[n:]
	return n, nil
}

func (m *masker) Close() error { return m.r.Close() }

// maskBytes masks the union of all value matches in original, finding every match before
// changing a byte so overlapping secrets cannot expose one another's suffixes.
func maskBytes(original []byte, values [][]byte) []byte {
	marked := make([]bool, len(original))
	markMaskSpans(marked, original, values)
	return maskedPrefix(original, marked, len(original))
}

// markMaskSpans finds all matches against original bytes and marks their union.
func markMaskSpans(marked []bool, original []byte, values [][]byte) {
	events := make([]int, len(original)+1)
	for _, v := range values {
		if len(v) == 0 {
			continue
		}
		for from := 0; from+len(v) <= len(original); {
			i := bytes.Index(original[from:], v)
			if i < 0 {
				break
			}
			start := from + i
			events[start]++
			events[start+len(v)]--
			from = start + 1 // also find overlapping occurrences of the same value
		}
	}
	active := 0
	for i := range original {
		active += events[i]
		if active > 0 {
			marked[i] = true
		}
	}
}

// partialTail returns the longest suffix of b that is a proper prefix of a value.
func partialTail(b []byte, values [][]byte) int {
	tail := 0
	for _, v := range values {
		if len(v) == 0 {
			continue
		}
		for i := max(0, len(b)-len(v)+1); i < len(b)-tail; i++ {
			if b[i] == v[0] && bytes.HasPrefix(v, b[i:]) {
				tail = len(b) - i
				break
			}
		}
	}
	return tail
}

// maskedPrefix returns a copy of original[:n] with marked bytes replaced by asterisks.
func maskedPrefix(original []byte, marked []bool, n int) []byte {
	out := append([]byte(nil), original[:n]...)
	for i, shouldMask := range marked[:n] {
		if shouldMask {
			out[i] = '*'
		}
	}
	return out
}

// --- serving -------------------------------------------------------------------------------

// serverTLS is the TLS configuration presented to a sandbox for host. A sandbox that connected to
// a local network name checks the certificate against that name, not the address it stands for.
func (g *Gateway) serverTLS(envID, host string) *tls.Config {
	return &tls.Config{
		GetCertificate: func(hello *tls.ClientHelloInfo) (*tls.Certificate, error) {
			name := host
			if sni := policy.Normalize(hello.ServerName); sni != host && standsFor(sni) == host {
				name = sni
			}
			return g.CA.Leaf(hello.Context(), envID, name)
		},
		NextProtos: []string{"h2", "http/1.1"},
	}
}

// refuseTLS completes the TLS handshake to answer the sandbox's first request with msg,
// which an agent can read, unlike a closed connection.
func (g *Gateway) refuseTLS(c net.Conn, br *bufio.Reader, envID, host, msg string) {
	c.SetDeadline(time.Now().Add(10 * time.Second))
	tc := tls.Server(&countingConn{Conn: c, r: br}, g.serverTLS(envID, host))
	serveHTTP(tc, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Connection", "close")
		writeRefusal(w, r, http.StatusForbidden, msg)
	}), g.Log, 10*time.Second)
}

// writeRefusal answers a request Studio refused with why, as text. A page's request (one with an
// Origin) may read the answer, so that it, and DevTools, show the reason rather than "CORS
// error": the answer is Studio's, with nothing of the upstream's in it. A refused preflight still
// fails, as a preflight needs an OK status.
func writeRefusal(w http.ResponseWriter, r *http.Request, code int, msg string) {
	h := w.Header()
	h.Set("Content-Type", "text/plain; charset=utf-8")
	h.Set("X-Sandbox-Studio", "refused")
	if origin := r.Header.Get("Origin"); origin != "" {
		h.Set("Access-Control-Allow-Origin", origin)
		h.Set("Access-Control-Allow-Credentials", "true")
		h.Set("Access-Control-Expose-Headers", "X-Sandbox-Studio")
		h.Add("Vary", "Origin")
	}
	w.WriteHeader(code)
	_, _ = io.WriteString(w, msg+"\n")
}

// serveHTTP serves HTTP/1.1 or HTTP/2 on c with h until the client hangs up or waits
// longer than timeout for a request.
func serveHTTP(c net.Conn, h http.Handler, log *slog.Logger, timeout time.Duration) {
	l := &singleListener{c: c, done: make(chan struct{})}
	var hijacked atomic.Bool
	srv := &http.Server{
		Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			h.ServeHTTP(w, r)
			if hijacked.Load() { // an upgraded connection (WebSocket) ends with its handler
				l.Close()
			}
		}),
		ReadHeaderTimeout: timeout,
		IdleTimeout:       2 * timeout,
		ErrorLog:          slog.NewLogLogger(log.Handler(), slog.LevelDebug),
		ConnState: func(_ net.Conn, s http.ConnState) {
			switch s {
			case http.StateHijacked:
				hijacked.Store(true)
			case http.StateClosed:
				l.Close()
			}
		},
	}
	_ = srv.Serve(l) // it returns once the connection is done, with the listener closed
}

// singleListener hands out one connection, then blocks until closed.
type singleListener struct {
	c    net.Conn
	once sync.Once
	done chan struct{}
	used atomic.Bool
}

func (l *singleListener) Accept() (net.Conn, error) {
	if !l.used.Swap(true) {
		return l.c, nil
	}
	<-l.done
	return nil, net.ErrClosed
}

func (l *singleListener) Close() error   { l.once.Do(func() { close(l.done) }); return nil }
func (l *singleListener) Addr() net.Addr { return l.c.LocalAddr() }

// countingConn reads through r (which holds the peeked bytes) and counts the traffic.
type countingConn struct {
	net.Conn
	r              io.Reader
	sent, received atomic.Int64
}

func (c *countingConn) Read(p []byte) (int, error) {
	n, err := c.r.Read(p)
	c.sent.Add(int64(n))
	return n, err
}

func (c *countingConn) Write(p []byte) (int, error) {
	n, err := c.Conn.Write(p)
	c.received.Add(int64(n))
	return n, err
}

// hostOnly returns the normalized host of a Host header.
func hostOnly(hostport string) string {
	if h, _, err := net.SplitHostPort(hostport); err == nil {
		hostport = h
	}
	return policy.Normalize(strings.TrimSuffix(strings.TrimPrefix(hostport, "["), "]"))
}

// upstreamFailure says why a request the gateway sent on got no answer: plainly when the
// machine Studio runs on has no network, which agents pass on to the user as it is.
func upstreamFailure(host, why string, offline bool) string {
	if offline {
		return fmt.Sprintf("Sandbox Studio could not reach %s: the machine Studio runs on seems to be offline (%s). Try again once its network is back.", host, why)
	}
	return fmt.Sprintf("Sandbox Studio could not complete the request to %s: %s", host, why)
}

// offline reports whether a dial failed for want of any network: a name lookup that couldn't
// reach a resolver, or no route at all. A name that doesn't exist is no sign of it.
func offline(err error) bool {
	var dns *net.DNSError
	if errors.As(err, &dns) {
		return !dns.IsNotFound && (dns.IsTemporary || dns.IsTimeout)
	}
	return errors.Is(err, syscall.ENETUNREACH)
}
