package mcp

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"io"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/lukaskoebe/sandbox-studio/internal/agentproto"
	"github.com/lukaskoebe/sandbox-studio/internal/dnsproxy"
	"github.com/lukaskoebe/sandbox-studio/internal/store"
)

// Signing in to a local server (docs/mcp.md#signing-in-to-a-local-server). A local server's own
// program signs in, in its broker VM: it opens the provider's page with xdg-open or $BROWSER and
// waits for the browser to come back to http://localhost:<port>/callback, or it prints a device
// code. The VM has no browser and no user, so open-url hands the page to Studio, which records
// a sign-in attempt for the process and asks the user on an mcp.login card. The user opens the
// page in a browser of their own and pastes the address it ended on, which Studio replays to
// the process's port inside the VM (Replay), or opens it in Studio's login window
// (login_browser.go). A device code the process printed shows on the card. The tokens stay in
// the program's files in the VM's home; Studio holds none of them.

const (
	// openURLWindow and openURLMax bound the pages a server's processes may open: more than
	// openURLMax in openURLWindow are refused, so that a server can't fill the inbox.
	openURLWindow = 10 * time.Minute
	openURLMax    = 5
	// deviceWatch is how long after a process starts Studio reads its stderr for a device code.
	deviceWatch = 15 * time.Minute
	// deviceEvery is how often it reads.
	deviceEvery = 10 * time.Second
	// replayTimeout bounds a replay, from the connection to the program's answer.
	replayTimeout = 30 * time.Second
	// maxReplayAnswer bounds what Studio reads of the program's answer to a replay.
	maxReplayAnswer = 64 << 10
)

// signInMeta is the key of a server.json's _meta under which a local server says where its
// program keeps its sign-in: {"files": ["~/.config/tool/token.json"]}. Sign out removes them.
const signInMeta = "io.github.lukaskoebe.sandbox-studio/sign-in"

// brokerProc is a local server's process for one computer, which a session talks to.
type brokerProc struct {
	server   store.MCPServer
	brokerID string
	computer string // a sandbox ID, or agentproto.MCPStudio
	started  time.Time
}

// brokerAttempt is a sign-in a local server's process asked for: the page it opened, and the
// loopback port it waits on for the answer.
type brokerAttempt struct {
	ID                           string
	EnvID, MCPID, Slug, BrokerID string
	Computer                     string // the process's computer; agentproto.MCPStudio for Studio's own
	URL                          string // the page, as the process opened it; for a device code alone, its page
	Host                         string // the page's host: the provider
	Port                         int    // the redirect URI's loopback port; 0 when the page names none
	Path                         string // the redirect URI's path, which the answer must come back to
	Device                       *DeviceCode
	Created                      time.Time
}

func (a *brokerAttempt) expires() time.Time { return a.Created.Add(loginTTL) }

// BrokerLogin is what an mcp.login card shows of a sign-in a local server's program asked for.
type BrokerLogin struct {
	Attempt      string      `json:"attempt" doc:"The sign-in's ID, for a replay of the address the browser ended on"`
	URL          string      `json:"url" doc:"The page the program opened, to open in a browser"`
	Host         string      `json:"host" doc:"The page's host: the provider the user signs in to"`
	Port         int         `json:"port,omitempty" doc:"The loopback port in the broker VM the program waits on for the answer; absent when it waits on none"`
	Path         string      `json:"path,omitempty" doc:"The path the answer must come back to"`
	Device       *DeviceCode `json:"device,omitempty" doc:"A device code the program printed: open its page and enter the code"`
	Computer     string      `json:"computer" doc:"The computer whose process of the server asked: a sandbox ID, or studio for Studio's own"`
	ComputerName string      `json:"computerName,omitempty" doc:"The computer's name, when Studio knows it"`
	Expires      time.Time   `json:"expires"`
	Via          string      `json:"via,omitempty" enum:"paste,window" doc:"How the answer reached the program, once it did: the address the user pasted, replayed in the broker, or Studio's login window"`
}

// DeviceCode is a device sign-in a process printed (RFC 8628): a page to open and a code to
// enter there.
type DeviceCode struct {
	URL  string `json:"url"`
	Host string `json:"host"`
	Code string `json:"code"`
}

func (a *brokerAttempt) view() *BrokerLogin {
	return &BrokerLogin{Attempt: a.ID, URL: a.URL, Host: a.Host, Port: a.Port, Path: a.Path, Device: a.Device, Computer: a.Computer, Expires: a.expires()}
}

// page is an address a process opened, as Studio checked it.
type page struct {
	url, host  string
	port       int // the redirect URI's loopback port, 0 if none
	returnPath string
}

// checkPage refuses an address that isn't a provider's page: only http and https, a host that
// isn't the VM's own loopback or one of Studio's services, and no user name or password.
func checkPage(raw string) (page, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" || len(raw) > agentproto.MaxOpenURL {
		return page{}, errors.New("Studio opens an address of up to 8192 characters")
	}
	u, err := url.Parse(raw)
	if err != nil {
		return page{}, fmt.Errorf("the address doesn't parse: %w", err)
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return page{}, fmt.Errorf("Studio opens only http and https pages, not %q", u.Scheme)
	}
	host := strings.ToLower(u.Hostname())
	switch {
	case host == "":
		return page{}, errors.New("the address names no host")
	case u.User != nil:
		return page{}, errors.New("the address holds a user name or password, which Studio doesn't open")
	case isLoopback(host):
		return page{}, errors.New("the page is on the VM's own loopback, which no browser of the user's can reach")
	case host == dnsproxy.VirtualDomain || strings.HasSuffix(host, "."+dnsproxy.VirtualDomain):
		return page{}, errors.New("the page is one of Studio's own services, which a server's program can't open")
	}
	p := page{url: raw, host: host}
	if ru, err := url.Parse(u.Query().Get("redirect_uri")); err == nil && ru.Scheme == "http" && isLoopback(ru.Hostname()) {
		if port, err := strconv.Atoi(ru.Port()); err == nil && port > 0 && port <= 65535 {
			p.port, p.returnPath = port, ru.EscapedPath()
			if p.returnPath == "" {
				p.returnPath = "/"
			}
		}
	}
	return p, nil
}

// isLoopback tells whether host names the machine's own loopback.
func isLoopback(host string) bool {
	host = strings.ToLower(strings.Trim(host, "[]"))
	if host == "localhost" || strings.HasSuffix(host, ".localhost") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

// OpenURL answers open-url from broker VM sb: process ("server/computer", as the guest agent
// told it from the caller's PID) wants a page opened. Studio checks the address, records a
// sign-in attempt for the process and asks the user on an mcp.login card. It returns at once.
func (s *Service) OpenURL(ctx context.Context, sb store.Sandbox, process string, params json.RawMessage) (any, error) {
	var in agentproto.MCPOpenURL
	if err := json.Unmarshal(params, &in); err != nil {
		return nil, errors.New("bad open-url call")
	}
	m, err := s.Store.BrokerServer(ctx, sb.EnvironmentID, sb.ID)
	if err != nil {
		return nil, errors.New("this VM serves no MCP server")
	}
	slug, computer, ok := strings.Cut(process, "/")
	if !ok || slug != m.Slug || computer == "" {
		return nil, errors.New("only a process of the MCP server may open a page")
	}
	p, err := checkPage(in.URL)
	if err != nil {
		return nil, err
	}
	a, fresh, err := s.recordAttempt(m, sb.ID, computer, p, nil)
	if err != nil {
		return nil, err
	}
	if fresh {
		// A process that prints a device code may open its page too.
		if d, ok := ParseDeviceCode(s.stderrTail(ctx, sb.ID, m.Slug, computer)); ok {
			s.oauth.mu.Lock()
			a.Device = d
			s.oauth.mu.Unlock()
		}
		s.raiseBrokerCard(ctx, m, a)
	}
	s.log().Info("an MCP server's program asked for a sign-in", "mcp", m.Slug, "computer", computer, "host", p.host, "port", p.port)
	return map[string]string{"message": "Studio asked the user to open " + p.host}, nil
}

// recordAttempt records a sign-in a process asked for, in place of the process's older one. A
// process that opens the same page again gets its attempt back, not fresh. More than openURLMax
// new pages of a server in openURLWindow are refused.
func (s *Service) recordAttempt(m store.MCPServer, brokerID, computer string, p page, device *DeviceCode) (a *brokerAttempt, fresh bool, err error) {
	o := &s.oauth
	o.mu.Lock()
	defer o.mu.Unlock()
	now := o.clock()
	o.pruneBrokerLocked(now)
	for _, old := range o.brokerAttempts {
		if old.MCPID == m.ID && old.Computer == computer && old.URL == p.url {
			return old, false, nil
		}
	}
	recent := slices.DeleteFunc(o.opened[m.ID], func(t time.Time) bool { return now.Sub(t) > openURLWindow })
	if len(recent) >= openURLMax {
		o.opened[m.ID] = recent
		return nil, false, fmt.Errorf("the server asked for %d sign-ins in %d minutes: Studio asks the user again later", len(recent), int(openURLWindow.Minutes()))
	}
	if o.opened == nil {
		o.opened = map[string][]time.Time{}
	}
	o.opened[m.ID] = append(recent, now)
	for id, old := range o.brokerAttempts {
		if old.MCPID == m.ID && old.Computer == computer {
			delete(o.brokerAttempts, id)
		}
	}
	if len(o.brokerAttempts) >= maxAttempts {
		var oldest *brokerAttempt
		for _, old := range o.brokerAttempts {
			if oldest == nil || old.Created.Before(oldest.Created) {
				oldest = old
			}
		}
		delete(o.brokerAttempts, oldest.ID)
	}
	a = &brokerAttempt{ID: randomToken(), EnvID: m.EnvironmentID, MCPID: m.ID, Slug: m.Slug, BrokerID: brokerID, Computer: computer,
		URL: p.url, Host: p.host, Port: p.port, Path: p.returnPath, Device: device, Created: now}
	if o.brokerAttempts == nil {
		o.brokerAttempts = map[string]*brokerAttempt{}
	}
	o.brokerAttempts[a.ID] = a
	return a, true, nil
}

// pruneBrokerLocked drops the attempts that ran out.
func (o *oauthState) pruneBrokerLocked(now time.Time) {
	for id, a := range o.brokerAttempts {
		if !now.Before(a.expires()) {
			delete(o.brokerAttempts, id)
		}
	}
}

// brokerAttempt returns a live sign-in attempt of server mcpID.
func (s *Service) brokerAttempt(mcpID, id string) (*brokerAttempt, bool) {
	o := &s.oauth
	o.mu.Lock()
	defer o.mu.Unlock()
	o.pruneBrokerLocked(o.clock())
	a, ok := o.brokerAttempts[id]
	if !ok || a.MCPID != mcpID {
		return nil, false
	}
	cp := *a
	return &cp, true
}

// IsBrokerAttempt tells whether id is a live sign-in a local server's program asked for.
func (s *Service) IsBrokerAttempt(mcpID, id string) bool {
	_, ok := s.brokerAttempt(mcpID, id)
	return ok
}

// latestAttempt returns the newest live attempt of a server, if any.
func (s *Service) latestAttempt(mcpID string) *brokerAttempt {
	o := &s.oauth
	o.mu.Lock()
	defer o.mu.Unlock()
	o.pruneBrokerLocked(o.clock())
	var latest *brokerAttempt
	for _, a := range o.brokerAttempts {
		if a.MCPID == mcpID && (latest == nil || a.Created.After(latest.Created)) {
			latest = a
		}
	}
	if latest == nil {
		return nil
	}
	cp := *latest
	return &cp
}

// endAttempts drops a server's attempts: it signed in or out.
func (s *Service) endAttempts(mcpID string) {
	o := &s.oauth
	o.mu.Lock()
	defer o.mu.Unlock()
	for id, a := range o.brokerAttempts {
		if a.MCPID == mcpID {
			delete(o.brokerAttempts, id)
		}
	}
}

// raiseBrokerCard asks the user to sign in for a local server's program, in place of an older
// card of the server.
func (s *Service) raiseBrokerCard(ctx context.Context, m store.MCPServer, a *brokerAttempt) {
	s.oauth.mu.Lock()
	view := a.view()
	s.oauth.mu.Unlock()
	if view.Computer == agentproto.MCPStudio {
		view.ComputerName = "Studio itself"
	} else if view.Computer == UserComputer {
		view.ComputerName = "your own calls from its page"
	} else if name, ok := agentproto.CallerCompanion(view.Computer); ok {
		view.ComputerName = "its companion program " + name
	} else if sb, err := s.Store.Sandbox(ctx, m.EnvironmentID, view.Computer); err == nil {
		view.ComputerName = sb.Name
	}
	raw, err := json.Marshal(LoginPayload{MCPID: m.ID, Slug: m.Slug, Title: m.Title, Reason: "requested", Broker: view})
	if err != nil {
		return
	}
	c, _, err := s.Store.RequestExactApproval(context.WithoutCancel(ctx), store.Approval{EnvironmentID: m.EnvironmentID, Kind: KindLogin, Subject: loginSubject(m), Payload: raw})
	if err != nil {
		s.log().Warn("asking for a sign-in for an MCP server's program", "mcp", m.Slug, "err", err)
		return
	}
	s.publishApproval(m.EnvironmentID, c.ID, "")
	s.publish(m.EnvironmentID, m.ID)
}

// processLive tells whether the server's process for computer runs, as far as Studio knows: it
// has a session with it.
func (s *Service) processLive(mcpID, computer string) bool {
	if name, ok := agentproto.CallerCompanion(computer); ok {
		return s.companionRuns(mcpID, name)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for k, u := range s.sessions {
		if k.mcpID == mcpID && u.proc != nil && u.proc.computer == computer {
			return true
		}
	}
	return false
}

// ReplayResult says how a program took the answer Studio replayed to it.
type ReplayResult struct {
	Status   int    `json:"status" doc:"The HTTP status the program answered with"`
	Text     string `json:"text,omitempty" doc:"The start of its answer, as plain text"`
	SignedIn bool   `json:"signedIn" doc:"The program took the answer (a 2xx or 3xx status)"`
}

// Replay hands the address the user's browser ended on to the program that asked for the
// sign-in: an HTTP GET of its exact path and query to the loopback port the attempt registered,
// in the server's broker VM. Studio replays only an http address on localhost or 127.0.0.1, on
// that port and the redirect URI's path, while the attempt lasts and its process runs.
func (s *Service) Replay(ctx context.Context, m store.MCPServer, attemptID, raw string) (ReplayResult, error) {
	a, ok := s.brokerAttempt(m.ID, attemptID)
	if !ok {
		return ReplayResult{}, errLoginState
	}
	target, host, err := replayTarget(raw, a)
	if err != nil {
		return ReplayResult{}, err
	}
	ctx, cancel := context.WithTimeout(ctx, replayTimeout)
	defer cancel()
	conn, err := s.dialAttempt(ctx, m, a)
	if err != nil {
		return ReplayResult{}, err
	}
	defer conn.Close()
	stop := context.AfterFunc(ctx, func() { conn.SetDeadline(time.Now()) })
	defer stop()
	res, err := replayGet(conn, target, host)
	if err != nil {
		return ReplayResult{}, loginErr("the program on port %d didn't answer: %v", a.Port, err)
	}
	if res.SignedIn {
		s.signedIn(ctx, m, a, "paste")
	}
	return res, nil
}

// dialAttempt connects to the loopback port an attempt registered, in the broker that asked,
// while its process runs.
func (s *Service) dialAttempt(ctx context.Context, m store.MCPServer, a *brokerAttempt) (net.Conn, error) {
	if !s.processLive(m.ID, a.Computer) {
		return nil, loginErr("the process that asked for the sign-in stopped: ask the agent to use the server again for a new one")
	}
	if s.Guest == nil {
		return nil, errNoBrokers
	}
	if sb, err := s.Store.BrokerSandbox(ctx, m.EnvironmentID, m.ID); err != nil || sb.ID != a.BrokerID {
		return nil, loginErr("the server's broker VM changed since it asked for the sign-in")
	}
	conn, err := s.Guest.DialTCP(ctx, a.BrokerID, a.Port)
	if err != nil {
		return nil, loginErr("Studio couldn't reach the program on port %d in its VM: %v", a.Port, err)
	}
	return conn, nil
}

// DialLoginForward is the broker variant of the browser's DialForward, for the login window
// of design path 2 (login_browser.go, DialWindowForward). A login browser
// that loads localhost:<port> reaches the program waiting for the answer: only on the port the
// attempt registered, only in the broker that asked, only while the attempt lasts and its
// process runs. The connection ends when the attempt would run out.
func (s *Service) DialLoginForward(ctx context.Context, m store.MCPServer, attemptID string, port int) (net.Conn, error) {
	a, ok := s.brokerAttempt(m.ID, attemptID)
	if !ok {
		return nil, errLoginState
	}
	if a.Port == 0 || port != a.Port {
		return nil, loginErr("the sign-in forwards only port %d, not %d", a.Port, port)
	}
	conn, err := s.dialAttempt(ctx, m, a)
	if err != nil {
		return nil, err
	}
	if err := conn.SetDeadline(a.expires()); err != nil {
		conn.Close()
		return nil, err
	}
	return conn, nil
}

// replayTarget checks a pasted address against the attempt and returns the request target to
// replay, its path and query exactly as pasted, and the Host header.
func replayTarget(raw string, a *brokerAttempt) (target, host string, err error) {
	raw = strings.TrimSpace(raw)
	if a.Port == 0 {
		return "", "", loginErr("the program waits for no answer on a port: finish the sign-in where the page says")
	}
	u, err := url.Parse(raw)
	if err != nil || u.Scheme == "" || u.Host == "" {
		return "", "", loginErr("paste the whole address your browser ended on, starting with http://localhost")
	}
	switch h := strings.ToLower(u.Hostname()); {
	case u.Scheme != "http":
		return "", "", loginErr("the address must start with http://, as the program's own does")
	case h != "localhost" && h != "127.0.0.1":
		return "", "", loginErr("Studio replays only an address on localhost or 127.0.0.1, not %s", u.Hostname())
	case u.Port() != strconv.Itoa(a.Port):
		return "", "", loginErr("the program waits on port %d, but the address is for port %q", a.Port, u.Port())
	case u.User != nil:
		return "", "", loginErr("the address holds a user name or password")
	case a.Path != "" && u.EscapedPath() != a.Path:
		return "", "", loginErr("the program waits for the answer at %s, but the address is for %s", a.Path, u.EscapedPath())
	case u.RawQuery == "" && u.Fragment != "":
		return "", "", loginErr("the address holds the answer after a #, which browsers never send to the program")
	}
	// The path and query exactly as pasted: after the host, up to a #.
	rest := raw[strings.Index(raw, "://")+3:]
	i := strings.IndexAny(rest, "/?#")
	if i < 0 {
		return "/", u.Host, nil
	}
	target, _, _ = strings.Cut(rest[i:], "#")
	if strings.HasPrefix(target, "?") {
		target = "/" + target
	}
	if target == "" {
		target = "/"
	}
	for _, c := range []byte(target) {
		if c <= ' ' || c == 0x7f {
			return "", "", loginErr("the address holds spaces or control characters: paste it as the browser shows it")
		}
	}
	return target, u.Host, nil
}

// replayGet sends GET target over conn as a browser would and reads the answer.
func replayGet(conn net.Conn, target, host string) (ReplayResult, error) {
	if _, err := fmt.Fprintf(conn, "GET %s HTTP/1.1\r\nHost: %s\r\nUser-Agent: Mozilla/5.0 (Sandbox Studio)\r\nAccept: text/html,*/*\r\nConnection: close\r\n\r\n", target, host); err != nil {
		return ReplayResult{}, err
	}
	resp, err := http.ReadResponse(bufio.NewReader(conn), nil)
	if err != nil {
		return ReplayResult{}, err
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, maxReplayAnswer))
	return ReplayResult{Status: resp.StatusCode, Text: plainText(body, 200), SignedIn: resp.StatusCode >= 200 && resp.StatusCode < 400}, nil
}

var (
	htmlDrop  = regexp.MustCompile(`(?is)<(script|style|head)\b.*?</(script|style|head)>`)
	htmlTag   = regexp.MustCompile(`(?s)<[^>]*>`)
	htmlBlock = regexp.MustCompile(`(?i)</(h[1-6]|p|div|li|tr|pre)>|<br\s*/?>`)
	spaces    = regexp.MustCompile(`[\s\p{Zs}]+`)
)

// plainText is the start of an answer as plain text, tags dropped, at most n runes.
func plainText(body []byte, n int) string {
	t := htmlDrop.ReplaceAllString(string(body), " ")
	// A heading or paragraph ends a sentence: "Signed in. You can close this window."
	t = htmlBlock.ReplaceAllString(t, "\n")
	t = html.UnescapeString(htmlTag.ReplaceAllString(t, " "))
	var parts []string
	for line := range strings.SplitSeq(t, "\n") {
		line = strings.TrimSpace(spaces.ReplaceAllString(line, " "))
		if line == "" {
			continue
		}
		if k := len(parts) - 1; k >= 0 && !strings.ContainsAny(parts[k][len(parts[k])-1:], ".!?:;") {
			parts[k] += "."
		}
		parts = append(parts, line)
	}
	t = strings.Join(parts, " ")
	if !utf8.ValidString(t) {
		t = strings.ToValidUTF8(t, "")
	}
	if utf8.RuneCountInString(t) > n {
		t = string([]rune(t)[:n]) + "…"
	}
	return t
}

// signedIn records that the program took a sign-in's answer, and closes the server's cards.
func (s *Service) signedIn(ctx context.Context, m store.MCPServer, a *brokerAttempt, via string) {
	ctx = context.WithoutCancel(ctx)
	s.endAttempts(m.ID)
	if err := s.Store.PutMCPBrokerLogin(ctx, store.MCPBrokerLogin{MCPID: m.ID, Host: a.Host, Via: via, SignedInAt: time.Now()}); err != nil {
		s.log().Warn("recording an MCP server's sign-in", "mcp", m.Slug, "err", err)
	}
	s.closeLoginCardsVia(ctx, m, "signed-in", via)
	s.publish(m.EnvironmentID, m.ID)
}

var (
	// deviceCodeRe finds a user code after the word code: XXXX-XXXX and kin, or 6 to 12
	// capitals and digits, as RFC 8628's examples and the big providers print them.
	deviceCodeRe = regexp.MustCompile(`(?i:\bcode\b)[^A-Za-z0-9\n]{0,24}\b([A-Z0-9]{3,}(?:-[A-Z0-9]{3,})+|[A-Z0-9]{6,12})\b`)
	deviceURLRe  = regexp.MustCompile(`https?://[^\s"'<>` + "`" + `]+`)
)

// ParseDeviceCode finds a device sign-in in a process's stderr: the last user code it printed,
// and the page on the same line or the nearest of the three lines around it. Best effort: ok is
// false when either is missing.
func ParseDeviceCode(log string) (*DeviceCode, bool) {
	lines := strings.Split(log, "\n")
	for i := len(lines) - 1; i >= 0; i-- {
		m := deviceCodeRe.FindStringSubmatch(lines[i])
		if m == nil || !strings.ContainsAny(m[1], "ABCDEFGHIJKLMNOPQRSTUVWXYZ") {
			continue
		}
		for _, j := range []int{i, i - 1, i + 1, i - 2, i + 2, i - 3, i + 3} {
			if j < 0 || j >= len(lines) {
				continue
			}
			for _, raw := range slices.Backward(deviceURLRe.FindAllString(lines[j], -1)) {
				raw = strings.TrimRight(raw, ".,;:)]}!")
				u, err := url.Parse(raw)
				if err != nil || u.Hostname() == "" || isLoopback(u.Hostname()) || u.User != nil {
					continue
				}
				return &DeviceCode{URL: raw, Host: strings.ToLower(u.Hostname()), Code: m[1]}, true
			}
		}
		return nil, false
	}
	return nil, false
}

// watchDevices reads the stderr of the processes that started in the last deviceWatch for a
// device code, and asks the user to enter a new one on the server's card.
func (s *Service) watchDevices(ctx context.Context) error {
	if s.Guest == nil {
		return nil
	}
	type watched struct {
		server    store.MCPServer
		brokerID  string
		computers []string
	}
	now := time.Now()
	s.mu.Lock()
	byBroker := map[string]*watched{}
	for _, u := range s.sessions {
		if p := u.proc; p != nil && now.Sub(p.started) < deviceWatch {
			w := byBroker[p.brokerID]
			if w == nil {
				w = &watched{server: p.server, brokerID: p.brokerID}
				byBroker[p.brokerID] = w
			}
			w.computers = append(w.computers, p.computer)
		}
	}
	s.mu.Unlock()
	for _, w := range byBroker {
		lctx, cancel := context.WithTimeout(ctx, 5*time.Second)
		l, err := s.Guest.MCPLog(lctx, w.brokerID, w.server.Slug)
		cancel()
		if err != nil {
			continue
		}
		for _, computer := range w.computers {
			if d, ok := ParseDeviceCode(l.Processes[computer]); ok {
				s.deviceSeen(ctx, w.server, w.brokerID, computer, d)
			}
		}
	}
	return nil
}

// deviceSeen puts a device code a process printed on the server's card: on the process's
// attempt if it has one, or on a new one. A code is shown once.
func (s *Service) deviceSeen(ctx context.Context, m store.MCPServer, brokerID, computer string, d *DeviceCode) {
	o := &s.oauth
	o.mu.Lock()
	now := o.clock()
	key := m.ID + " " + d.Code
	if t, ok := o.codes[key]; ok && now.Sub(t) < loginTTL {
		o.mu.Unlock()
		return
	}
	if o.codes == nil {
		o.codes = map[string]time.Time{}
	}
	for k, t := range o.codes {
		if now.Sub(t) >= loginTTL {
			delete(o.codes, k)
		}
	}
	o.codes[key] = now
	o.pruneBrokerLocked(now)
	var a *brokerAttempt
	for _, old := range o.brokerAttempts {
		if old.MCPID == m.ID && old.Computer == computer {
			a = old
		}
	}
	if a != nil && a.Device != nil && *a.Device == *d {
		// open-url found it as the process opened the page: the card shows it already.
		o.mu.Unlock()
		return
	}
	if a != nil {
		a.Device = d
	}
	o.mu.Unlock()
	if a == nil {
		var err error
		a, _, err = s.recordAttempt(m, brokerID, computer, page{url: d.URL, host: d.Host}, d)
		if err != nil {
			s.log().Info("a device code of an MCP server's program", "mcp", m.Slug, "err", err)
			return
		}
	}
	s.raiseBrokerCard(ctx, m, a)
}

// SignInFiles are where a local server's program keeps its sign-in, when its server.json says
// (signInMeta); nil when Studio doesn't know.
func SignInFiles(m store.MCPServer) []string {
	if IsImage(m) {
		return nil // they would be in its containers, which keep volumes only (ForgetSignIn)
	}
	var sj struct {
		Meta map[string]json.RawMessage `json:"_meta"`
	}
	if json.Unmarshal(m.ServerJSON, &sj) != nil {
		return nil
	}
	var meta struct {
		Files []string `json:"files"`
	}
	if json.Unmarshal(sj.Meta[signInMeta], &meta) != nil || len(meta.Files) > agentproto.MaxForgetFiles {
		return nil
	}
	for _, f := range meta.Files {
		if _, err := agentproto.SignInFile(f); err != nil {
			return nil
		}
	}
	return meta.Files
}

// BrokerLoginState is a local server's sign-in for the API.
type BrokerLoginState struct {
	SignedInAt *time.Time   `json:"signedInAt,omitempty" doc:"When the program last took a sign-in through Studio"`
	Host       string       `json:"host,omitempty" doc:"The provider's host of that sign-in"`
	Via        string       `json:"via,omitempty" enum:"paste,window" doc:"How the answer reached the program: the address the user pasted, replayed in the broker, or Studio's login window. Empty for the user's own browser, a device code and a sign-in Studio didn't see"`
	Files      []string     `json:"files,omitempty" doc:"Where the program keeps its sign-in, as its server.json says: Sign out removes them. Absent when Studio doesn't know"`
	Waiting    *BrokerLogin `json:"waiting,omitempty" doc:"A sign-in the program asked for, waiting for the user"`
}

// BrokerLoginOf returns a local server's sign-in for the API, nil for a remote server.
func (s *Service) BrokerLoginOf(ctx context.Context, m store.MCPServer) (*BrokerLoginState, error) {
	if !IsPackage(m) {
		return nil, nil
	}
	v := &BrokerLoginState{Files: SignInFiles(m)}
	l, err := s.Store.MCPBrokerLogin(ctx, m.ID)
	switch {
	case err == nil:
		v.SignedInAt, v.Host, v.Via = &l.SignedInAt, l.Host, l.Via
	case !errors.Is(err, store.ErrNotFound):
		return nil, err
	}
	if a := s.latestAttempt(m.ID); a != nil {
		v.Waiting = a.view()
	}
	return v, nil
}

// ForgetSignIn removes a local server's sign-in from its broker VM's home: the files its
// program keeps it in, when Studio knows them (Sign out), or with reset the whole home, seeded
// again as the image left it (Forget the sign-in), and an image server's volumes with it. The server's processes stop first; the
// install and the VM's network rules stay.
func (s *Service) ForgetSignIn(ctx context.Context, m store.MCPServer, reset bool) (store.MCPServer, error) {
	if !IsPackage(m) {
		return m, invalid("%s is a remote server: Studio holds its sign-in", m.Title)
	}
	files := SignInFiles(m)
	if !reset && len(files) == 0 {
		return m, invalid("Studio doesn't know where %s keeps its sign-in: forget the sign-in instead, which resets the server's home", m.Title)
	}
	if s.Installing(m.ID) {
		return m, ErrInstalling
	}
	s.closeServer(m.ID)
	s.endAttempts(m.ID)
	if _, err := s.Store.BrokerSandbox(ctx, m.EnvironmentID, m.ID); err == nil {
		if s.Brokers == nil || s.Guest == nil {
			return m, errNoBrokers
		}
		sb, err := s.broker(ctx, m)
		if err != nil {
			return m, fmt.Errorf("Studio couldn't start the broker VM: %w", err)
		}
		req := agentproto.MCPForget{Server: m.Slug, Files: files, Reset: reset}
		if reset {
			req.Files = nil
		}
		// The companions stop first, and start again once the sign-in is gone: they may keep it
		// in the home too.
		if err := s.stopCompanions(ctx, m, sb.ID); err != nil {
			return m, err
		}
		defer func() {
			if _, err := s.ensureCompanions(context.WithoutCancel(ctx), m, sb.ID); err != nil {
				s.log().Warn("starting an MCP server's companions again", "mcp", m.Slug, "err", err)
			}
		}()
		// The processes stop as their sessions close, which takes a moment.
		deadline := time.Now().Add(10 * time.Second)
		for {
			err = s.Guest.ForgetMCP(ctx, sb.ID, req)
			if err == nil || !strings.Contains(err.Error(), "still runs") || time.Now().After(deadline) {
				break
			}
			time.Sleep(200 * time.Millisecond)
		}
		if err != nil {
			return m, fmt.Errorf("Studio couldn't remove the sign-in: %w", err)
		}
	} else if !errors.Is(err, store.ErrNotFound) {
		return m, err
	}
	if err := s.Store.DeleteMCPBrokerLogin(ctx, m.ID); err != nil {
		return m, err
	}
	s.closeLoginCards(ctx, m, "dismissed")
	s.publish(m.EnvironmentID, m.ID)
	return s.Store.MCPServer(ctx, m.EnvironmentID, m.ID)
}
