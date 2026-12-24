// Package tui is the terminal client of a running Studio (docs/tui.md). It is a client of the
// HTTP API the web UI uses: it adds no endpoints, and it signs in as the local owner.
package tui

import (
	"bufio"
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/lukaskoebe/sandbox-studio/internal/agentproto"
	"github.com/lukaskoebe/sandbox-studio/internal/api"
	"github.com/lukaskoebe/sandbox-studio/internal/browser"
	"github.com/lukaskoebe/sandbox-studio/internal/chat"
	"github.com/lukaskoebe/sandbox-studio/internal/events"
	"github.com/lukaskoebe/sandbox-studio/internal/gateway"
	"github.com/lukaskoebe/sandbox-studio/internal/remote"
	"github.com/lukaskoebe/sandbox-studio/internal/sandboxes"
	"github.com/lukaskoebe/sandbox-studio/internal/store"
	"github.com/lukaskoebe/sandbox-studio/internal/webauth"
)

// ErrNotRunning means no Studio answers at the address the TUI was started for.
var ErrNotRunning = errors.New("Studio is not running")

// ErrUnpaired means a remote Studio no longer takes this computer's device cookie: its pairing
// was revoked, signed out or expired, and only pairing again helps.
var ErrUnpaired = errors.New("this computer's pairing with Studio ended: it was revoked, signed out or expired")

// maxAnswer bounds what the client reads from one answer. A page of a chat's log may be larger:
// its items are bounded each, and a page's count of them.
const (
	maxAnswer  = 16 << 20
	maxChatLog = chat.PageItems*chat.MaxBody*2 + maxAnswer // a body's JSON may escape to twice its size
)

// APIError is an answer that is not a success. Detail is the API's problem detail when it
// has one, else the status text; Type is the problem's type, when it has one.
type APIError struct {
	Status int
	Type   string
	Title  string
	Detail string
	cause  error
}

func (e *APIError) Error() string { return e.Detail }

// Client is a session with one running Studio. Connect opens it on this computer's Studio, as
// the local owner; ConnectRemote on another computer's, as a paired device. Close ends it. The
// session is a cookie that only this client holds: it is not a browser's.
type Client struct {
	base   string // the Studio's origin: http://127.0.0.1:7878, or https://name:7881 for a remote one
	cookie string // the session cookie's name
	http   *http.Client

	// A remote Studio's: the User-Agent the host lists the device by, and what keeps a cookie
	// Studio replaced or cleared.
	remote    bool
	userAgent string
	rotated   func(cookie string)

	// near is the session with this computer's Studio that this one goes through and ends with
	// (through.go).
	near *Client

	mu      sync.Mutex
	session string // the value of the session cookie; a remote Studio may replace it
}

// Connect signs in to the Studio at addr as the local owner. control is the control credential
// (webauth.ControlToken), which only a process that can read the catalog has. Studio answers
// with a one-time login ticket, and the ticket is exchanged for the session, as the web login
// does. Connect fails with ErrNotRunning when no Studio answers at addr.
func Connect(ctx context.Context, addr, control string) (*Client, error) {
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		return nil, err
	}
	if ip := net.ParseIP(host); ip == nil || !ip.IsLoopback() {
		return nil, errors.New("Studio's clients connect to a loopback address only; for another computer's Studio, pair with it (studio pair) and use -connect")
	}
	c := &Client{
		base:   "http://" + addr,
		cookie: webauth.SessionCookie,
		http: &http.Client{
			Transport:     &http.Transport{Proxy: nil},
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		},
	}
	if !c.running(ctx) {
		return nil, fmt.Errorf("%w at %s. Start it with `studio`, then try again", ErrNotRunning, addr)
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	var ticket struct {
		Token string `json:"token"`
	}
	if _, err := c.send(ctx, http.MethodPost, "/api/auth/launch", http.Header{"Authorization": {"Bearer " + control}}, nil, &ticket); err != nil {
		return nil, fmt.Errorf("Studio refused the sign-in (run it as the user Studio runs as): %w", err)
	}
	resp, err := c.send(ctx, http.MethodPost, "/api/auth/exchange", nil, map[string]string{"token": ticket.Token}, nil)
	if err != nil {
		return nil, fmt.Errorf("Studio refused the session: %w", err)
	}
	for _, cookie := range resp.Cookies() {
		if cookie.Name == webauth.SessionCookie {
			c.session = cookie.Value
		}
	}
	if c.session == "" {
		return nil, errors.New("Studio did not start a session")
	}
	return c, nil
}

// Remote is a paired device's way to another computer's Studio, over its remote listener
// (docs/design/remote-access.md, stage 3; internal/remoteclient pairs and keeps it).
type Remote struct {
	URL    string // the listener's origin, such as https://studio-host.lan:7881
	Cookie string // the device cookie's value
	// Transport trusts the Studio's pinned CA alone.
	Transport http.RoundTripper
	UserAgent string
	// Rotated keeps the cookie Studio replaced the device's with, or drops it ("") when Studio
	// cleared it: the pairing ended. It may be nil.
	Rotated func(cookie string)
}

// ConnectRemote opens a session with another computer's Studio as the paired device r names. A
// device has the steer tier: it reads, chats, approves and starts and stops computers; what
// needs a passkey check or the host fails with a message that says where to do it. It fails
// with ErrUnpaired when Studio no longer takes the cookie, and with ErrNotRunning when nothing
// answers at r.URL.
func ConnectRemote(ctx context.Context, r Remote) (*Client, error) {
	if r.Cookie == "" {
		return nil, ErrUnpaired
	}
	c := &Client{
		base:   strings.TrimSuffix(r.URL, "/"),
		cookie: remote.DeviceCookie,
		http: &http.Client{
			Transport:     r.Transport,
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		},
		remote: true, userAgent: r.UserAgent, rotated: r.Rotated, session: r.Cookie,
	}
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	var status struct {
		Authenticated bool `json:"authenticated"`
		Remote        bool `json:"remote"`
	}
	if _, err := c.send(ctx, http.MethodGet, "/api/auth/status", nil, nil, &status); err != nil {
		var apiErr *APIError
		var badCert *tls.CertificateVerificationError
		switch {
		case errors.As(err, &apiErr):
			return nil, err
		case errors.As(err, &badCert):
			return nil, fmt.Errorf("%s shows a certificate the CA pinned at pairing didn't sign. Its Studio made a new CA, or it isn't your Studio. Check Settings → Remote access there, then pair again: studio pair %s",
				c.base, c.base)
		}
		return nil, fmt.Errorf("%w at %s: check that remote access is on in Settings → Remote access there, and that this computer is on a network it listens on (%w)", ErrNotRunning, c.base, err)
	}
	if !status.Remote {
		return nil, fmt.Errorf("%s isn't a Studio's remote listener", c.base)
	}
	if !status.Authenticated {
		return nil, ErrUnpaired
	}
	return c, nil
}

// URL is the Studio's origin: where its web UI is, for the hints that send the user there.
func (c *Client) URL() string { return c.base }

// Remote reports whether the client is a paired device of another computer's Studio.
func (c *Client) Remote() bool { return c.remote }

// SignOut ends a paired device's pairing at its Studio, as signing out in its browser does.
func (c *Client) SignOut(ctx context.Context) error {
	if !c.remote {
		return errors.New("only a paired device signs out")
	}
	_, err := c.send(ctx, http.MethodPost, "/api/auth/logout", nil, nil, nil)
	return err
}

// running reports whether a Studio answers at the client's address.
func (c *Client) running(ctx context.Context) bool {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	var status struct {
		Authenticated *bool `json:"authenticated"`
	}
	_, err := c.send(ctx, http.MethodGet, "/api/auth/status", nil, nil, &status)
	return err == nil && status.Authenticated != nil
}

// Close ends the session. Studio clears the cookie; the client keeps nothing else. A paired
// device's session stays: signing out would end its pairing.
func (c *Client) Close(ctx context.Context) error {
	if c.remote {
		c.http.CloseIdleConnections()
		return nil
	}
	if c.near != nil {
		c.http.CloseIdleConnections()
		return c.near.Close(ctx)
	}
	_, err := c.send(ctx, http.MethodPost, "/api/auth/logout", nil, nil, nil)
	c.mu.Lock()
	c.session = ""
	c.mu.Unlock()
	return err
}

// Environments lists the environments of the installation.
func (c *Client) Environments(ctx context.Context) ([]store.Environment, error) {
	var out []store.Environment
	_, err := c.send(ctx, http.MethodGet, "/api/environments", nil, nil, &out)
	return out, err
}

// Sandboxes lists an environment's sandboxes with their live state.
func (c *Client) Sandboxes(ctx context.Context, env string) ([]sandboxes.View, error) {
	var out []sandboxes.View
	_, err := c.send(ctx, http.MethodGet, "/api/environments/"+env+"/sandboxes", nil, nil, &out)
	return out, err
}

// Teammates lists an environment's teammates, whose names the sandboxes show.
func (c *Client) Teammates(ctx context.Context, env string) ([]store.Teammate, error) {
	var out []store.Teammate
	_, err := c.send(ctx, http.MethodGet, "/api/environments/"+env+"/teammates", nil, nil, &out)
	return out, err
}

// PendingApprovals lists the pending approvals of every environment, newest first, without those
// refused while a teammate worked on its own, which nobody waits on: Studio's Home has them.
func (c *Client) PendingApprovals(ctx context.Context) ([]api.ApprovalView, error) {
	var out []api.ApprovalView
	_, err := c.send(ctx, http.MethodGet, "/api/approvals?status=pending", nil, nil, &out)
	return slices.DeleteFunc(out, func(a api.ApprovalView) bool { return a.Alone }), err
}

// Lifecycle starts, stops, suspends or resumes a sandbox and returns it as it is then. A start or
// resume returns when the VM is up, which can take a while.
func (c *Client) Lifecycle(ctx context.Context, env, id, action string) (sandboxes.View, error) {
	var out sandboxes.View
	_, err := c.send(ctx, http.MethodPost, "/api/environments/"+env+"/sandboxes/"+id+"/"+action, nil, nil, &out)
	return out, err
}

// DeleteSandbox deletes a sandbox and its disks.
func (c *Client) DeleteSandbox(ctx context.Context, env, id string) error {
	_, err := c.send(ctx, http.MethodDelete, "/api/environments/"+env+"/sandboxes/"+id, nil, nil, nil)
	return err
}

// Decide answers an approval: a rule or one connection for a network request, or ignoring it.
func (c *Client) Decide(ctx context.Context, env, id string, d Decision) (api.ApprovalView, error) {
	var out api.ApprovalView
	_, err := c.send(ctx, http.MethodPost, "/api/environments/"+env+"/approvals/"+id+"/decide", nil, d, &out)
	return out, err
}

// OpenPullRequest opens the pull request of a push approved without one.
func (c *Client) OpenPullRequest(ctx context.Context, env, id string) error {
	_, err := c.send(ctx, http.MethodPost, "/api/environments/"+env+"/approvals/"+id+"/pull-request", nil, struct{}{}, nil)
	return err
}

// Fork copies a sandbox into a new one named name. It returns at once, with the new sandbox in
// state creating; the copy and the boot go on in Studio, as a create's do.
func (c *Client) Fork(ctx context.Context, env, id, name string) (sandboxes.View, error) {
	var out sandboxes.View
	_, err := c.send(ctx, http.MethodPost, "/api/environments/"+env+"/sandboxes/"+id+"/fork", nil, map[string]string{"name": name}, &out)
	return out, err
}

// Checkpoints lists a sandbox's checkpoints.
func (c *Client) Checkpoints(ctx context.Context, env, sandbox string) ([]store.Checkpoint, error) {
	var out []store.Checkpoint
	_, err := c.send(ctx, http.MethodGet, "/api/environments/"+env+"/sandboxes/"+sandbox+"/checkpoints", nil, nil, &out)
	return out, err
}

// CreateCheckpoint saves a checkpoint of a sandbox's disks. It returns once they are captured.
func (c *Client) CreateCheckpoint(ctx context.Context, env, sandbox, name string) (store.Checkpoint, error) {
	var out store.Checkpoint
	_, err := c.send(ctx, http.MethodPost, "/api/environments/"+env+"/sandboxes/"+sandbox+"/checkpoints", nil, map[string]string{"name": name}, &out)
	return out, err
}

// RestoreCheckpoint puts a stopped sandbox's disks back to a checkpoint.
func (c *Client) RestoreCheckpoint(ctx context.Context, env, sandbox, checkpoint string) (sandboxes.View, error) {
	var out sandboxes.View
	_, err := c.send(ctx, http.MethodPost, "/api/environments/"+env+"/sandboxes/"+sandbox+"/checkpoints/"+checkpoint+"/restore", nil, nil, &out)
	return out, err
}

// Ports lists the ports a running sandbox listens on, with their preview addresses.
func (c *Client) Ports(ctx context.Context, env, sandbox string) ([]api.PreviewPort, error) {
	var out []api.PreviewPort
	_, err := c.send(ctx, http.MethodGet, "/api/environments/"+env+"/sandboxes/"+sandbox+"/ports", nil, nil, &out)
	return out, err
}

// PreviewSetting reads whether Studio offers previews of sandbox ports (Settings → General).
func (c *Client) PreviewSetting(ctx context.Context) (api.PreviewSetting, error) {
	var out api.PreviewSetting
	_, err := c.send(ctx, http.MethodGet, "/api/system/previews", nil, nil, &out)
	return out, err
}

// Terminals lists a running sandbox's terminals: its tmux sessions.
func (c *Client) Terminals(ctx context.Context, env, sandbox string) ([]agentproto.Session, error) {
	var out []agentproto.Session
	_, err := c.send(ctx, http.MethodGet, "/api/environments/"+env+"/sandboxes/"+sandbox+"/terminals", nil, nil, &out)
	return out, err
}

// StartSession starts the sandbox teammate's harness in a new terminal, which it names.
func (c *Client) StartSession(ctx context.Context, env, sandbox string) (agentproto.Session, error) {
	var out agentproto.Session
	_, err := c.send(ctx, http.MethodPost, "/api/environments/"+env+"/sandboxes/"+sandbox+"/sessions", nil, nil, &out)
	return out, err
}

// Usage reads a running sandbox's CPU and memory use, as the workspace's status line does. A
// runtime that reports none answers 501, a sandbox that doesn't run 409.
func (c *Client) Usage(ctx context.Context, env, sandbox string) (sandboxes.ResourceUse, error) {
	var out sandboxes.ResourceUse
	_, err := c.send(ctx, http.MethodGet, "/api/environments/"+env+"/sandboxes/"+sandbox+"/usage", nil, nil, &out)
	return out, err
}

// Lineage reads a sandbox's history: its events, its forks and its checkpoints.
func (c *Client) Lineage(ctx context.Context, env, sandbox string) (sandboxes.Lineage, error) {
	var out sandboxes.Lineage
	_, err := c.send(ctx, http.MethodGet, "/api/environments/"+env+"/sandboxes/"+sandbox+"/lineage", nil, nil, &out)
	return out, err
}

// ResolveConflict settles a memory conflict: keep_a or keep_b retracts the other fact. Studio
// closes the conflict's approval with it.
func (c *Client) ResolveConflict(ctx context.Context, env, id, resolution string) error {
	_, err := c.send(ctx, http.MethodPost, "/api/environments/"+env+"/memory/conflicts/"+id+"/resolve", nil, map[string]string{"resolution": resolution}, nil)
	return err
}

// Answer is the body of an answer to a chat's question: accept with the form's values, or
// decline.
type Answer struct {
	Action  string `json:"action"`
	Content any    `json:"content,omitempty"`
}

// AnswerQuestion answers a question the agent of a chat waits on. Studio answers 409 once the
// agent no longer waits.
func (c *Client) AnswerQuestion(ctx context.Context, env, chatID, item string, a Answer) error {
	_, err := c.send(ctx, http.MethodPost, "/api/environments/"+env+"/chats/"+chatID+"/items/"+item+"/answer", nil, a, nil)
	return err
}

// Templates lists an environment's ready templates, which a new sandbox can start from.
func (c *Client) Templates(ctx context.Context, env string) ([]api.TemplateView, error) {
	var out []api.TemplateView
	_, err := c.send(ctx, http.MethodGet, "/api/environments/"+env+"/templates", nil, nil, &out)
	return out, err
}

// CreateSandbox creates a sandbox for a teammate ("" for none) from a template ("" for the base
// image). It returns at once, with the sandbox in state creating; the create goes on in Studio,
// and the sandboxes topic of the event stream announces each step.
func (c *Client) CreateSandbox(ctx context.Context, env, name, teammate, template string) (sandboxes.View, error) {
	path := "/api/environments/" + env + "/sandboxes"
	var body any = sandboxes.CreateRequest{Name: name, TeammateID: teammate}
	if template != "" {
		path = "/api/environments/" + env + "/templates/" + template + "/sandboxes"
		body = map[string]string{"name": name, "teammateId": teammate}
	}
	var out sandboxes.View
	_, err := c.send(ctx, http.MethodPost, path, nil, body, &out)
	return out, err
}

// EnvironmentChats lists every chat of the environment, most recently active first.
func (c *Client) EnvironmentChats(ctx context.Context, env string) ([]store.Chat, error) {
	var out []store.Chat
	_, err := c.send(ctx, http.MethodGet, "/api/environments/"+env+"/chats", nil, nil, &out)
	return out, err
}

// EnvironmentTerminals lists the terminals of the environment's computers whose guest is
// connected, with what runs in each and whether its agent works.
func (c *Client) EnvironmentTerminals(ctx context.Context, env string) ([]sandboxes.SandboxTerminals, error) {
	var out []sandboxes.SandboxTerminals
	_, err := c.send(ctx, http.MethodGet, "/api/environments/"+env+"/terminals", nil, nil, &out)
	return out, err
}

// SandboxChats lists the chats of a sandbox.
func (c *Client) SandboxChats(ctx context.Context, env, sandbox string) ([]store.Chat, error) {
	var out []store.Chat
	_, err := c.send(ctx, http.MethodGet, "/api/environments/"+env+"/sandboxes/"+sandbox+"/chats", nil, nil, &out)
	return out, err
}

// Chat reads a chat with its turns and the items of its last turns before turn seq before (0:
// of its last turns), at most last of them; 0 for every item. Its stream follows on from the
// chat's rev, and the log's From is where the next page back starts.
func (c *Client) Chat(ctx context.Context, env, id string, last, before int) (chat.Log, error) {
	var out chat.Log
	path := fmt.Sprintf("/api/environments/%s/chats/%s?last=%d&before=%d", env, id, last, before)
	_, err := c.sendUpTo(ctx, maxChatLog, http.MethodGet, path, nil, nil, &out)
	return out, err
}

// prompt is the body of a prompt: the TUI sends text only.
type prompt struct {
	Text     string         `json:"text"`
	Mentions []chat.Mention `json:"mentions,omitempty"`
}

// CreateChat starts a chat with the sandbox's teammate and sends it the first prompt, with the
// files it mentions.
func (c *Client) CreateChat(ctx context.Context, env, sandbox, text string, mentions []chat.Mention) (store.Chat, error) {
	var out store.Chat
	_, err := c.send(ctx, http.MethodPost, "/api/environments/"+env+"/sandboxes/"+sandbox+"/chats", nil, prompt{Text: text, Mentions: mentions}, &out)
	return out, err
}

// SendPrompt starts a turn of a chat, with the files the prompt mentions. Studio refuses it
// while a turn runs.
func (c *Client) SendPrompt(ctx context.Context, env, id, text string, mentions []chat.Mention) (chat.Turn, error) {
	var out chat.Turn
	_, err := c.send(ctx, http.MethodPost, "/api/environments/"+env+"/chats/"+id+"/prompt", nil, prompt{Text: text, Mentions: mentions}, &out)
	return out, err
}

// CancelChat stops the chat's running turn, if any. The turn ends on the stream.
func (c *Client) CancelChat(ctx context.Context, env, id string) error {
	_, err := c.send(ctx, http.MethodPost, "/api/environments/"+env+"/chats/"+id+"/cancel", nil, nil, nil)
	return err
}

// Approvals lists an environment's approvals of every status, newest first.
func (c *Client) Approvals(ctx context.Context, env string) ([]api.ApprovalView, error) {
	var out []api.ApprovalView
	_, err := c.send(ctx, http.MethodGet, "/api/environments/"+env+"/approvals?status=all", nil, nil, &out)
	return out, err
}

// ApprovalsWith lists an environment's approvals of one status, newest first.
func (c *Client) ApprovalsWith(ctx context.Context, env, status string) ([]api.ApprovalView, error) {
	var out []api.ApprovalView
	_, err := c.send(ctx, http.MethodGet, "/api/environments/"+env+"/approvals?status="+url.QueryEscape(status), nil, nil, &out)
	return out, err
}

// GitStatus reads the git repositories of a sandbox's workspace as git sees them.
func (c *Client) GitStatus(ctx context.Context, env, sandbox string) (api.GitStatus, error) {
	var out api.GitStatus
	_, err := c.send(ctx, http.MethodGet, "/api/environments/"+env+"/sandboxes/"+sandbox+"/git", nil, nil, &out)
	return out, err
}

// GitDiff reads one change's diff in a repository of a sandbox's workspace: repo is relative to
// /workspace, path to the repository, from a renamed file's old path, and area staged, unstaged
// or untracked.
func (c *Client) GitDiff(ctx context.Context, env, sandbox, repo, path, from, area string) (api.GitDiff, error) {
	q := url.Values{"repo": {repo}, "path": {path}, "area": {area}}
	if from != "" {
		q.Set("from", from)
	}
	var out api.GitDiff
	_, err := c.send(ctx, http.MethodGet, "/api/environments/"+env+"/sandboxes/"+sandbox+"/git/diff?"+q.Encode(), nil, nil, &out)
	return out, err
}

// Files lists a folder of a sandbox, directories first: path is relative to root, which is ""
// for /workspace, "tmp" for /tmp and "fs" for the whole computer.
func (c *Client) Files(ctx context.Context, env, sandbox, root, path string) (api.FileList, error) {
	var out api.FileList
	_, err := c.send(ctx, http.MethodGet, "/api/environments/"+env+"/sandboxes/"+sandbox+"/files?"+filesQuery(root, path), nil, nil, &out)
	return out, err
}

// FileIndex lists the files of a sandbox's workspace, relative to /workspace, and the ones git
// sees changed, as @ mentions and Search Studio find them.
func (c *Client) FileIndex(ctx context.Context, env, sandbox string) (api.FileIndex, error) {
	var out api.FileIndex
	_, err := c.send(ctx, http.MethodGet, "/api/environments/"+env+"/sandboxes/"+sandbox+"/files/index", nil, nil, &out)
	return out, err
}

// FileContent reads a file of a sandbox, path relative to root as Files has it: text and
// images of at most 1 MiB with their data, other files with why not.
func (c *Client) FileContent(ctx context.Context, env, sandbox, root, path string) (api.FileContent, error) {
	var out api.FileContent
	_, err := c.send(ctx, http.MethodGet, "/api/environments/"+env+"/sandboxes/"+sandbox+"/files/content?"+filesQuery(root, path), nil, nil, &out)
	return out, err
}

// filesQuery is the query of a path under a root.
func filesQuery(root, path string) string {
	q := url.Values{"path": {path}}
	if root != "" {
		q.Set("root", root)
	}
	return q.Encode()
}

// TurnChanges reads the files a turn of a chat changed, with their diffs.
func (c *Client) TurnChanges(ctx context.Context, env, chatID, turn string) (chat.TurnChanges, error) {
	var out chat.TurnChanges
	_, err := c.send(ctx, http.MethodGet, "/api/environments/"+env+"/chats/"+chatID+"/turns/"+turn+"/changes", nil, nil, &out)
	return out, err
}

// Rules lists an environment's network rules.
func (c *Client) Rules(ctx context.Context, env string) ([]store.Rule, error) {
	var out []store.Rule
	_, err := c.send(ctx, http.MethodGet, "/api/environments/"+env+"/rules", nil, nil, &out)
	return out, err
}

// Connections lists a sandbox's most recent connections, newest first. Studio keeps them in
// memory only.
func (c *Client) Connections(ctx context.Context, env, sandbox string) ([]gateway.Conn, error) {
	var out []gateway.Conn
	_, err := c.send(ctx, http.MethodGet, "/api/environments/"+env+"/sandboxes/"+sandbox+"/connections", nil, nil, &out)
	return out, err
}

// Browser reports a teammate's browser: its VM's state and the page it is on.
func (c *Client) Browser(ctx context.Context, env, teammate string) (browser.BrowserStatus, error) {
	var out browser.BrowserStatus
	_, err := c.send(ctx, http.MethodGet, "/api/environments/"+env+"/teammates/"+teammate+"/browser", nil, nil, &out)
	return out, err
}

// BrowserFrame is the latest picture of the page a teammate's browser shows, as a JPEG.
func (c *Client) BrowserFrame(ctx context.Context, env, teammate string) ([]byte, error) {
	var out []byte
	_, err := c.send(ctx, http.MethodGet, "/api/environments/"+env+"/teammates/"+teammate+"/browser/frame", nil, nil, &out)
	return out, err
}

// Do makes one API call for clients other than the TUI, such as the command line: in, when not
// nil, is sent as JSON, and a success answer is decoded into out when out is not nil.
func (c *Client) Do(ctx context.Context, method, path string, in, out any) error {
	_, err := c.send(ctx, method, path, nil, in, out)
	return err
}

// Raw makes one API call whose answer isn't JSON, such as an archive, and returns its body,
// of at most limit bytes.
func (c *Client) Raw(ctx context.Context, method, path string, limit int64) ([]byte, error) {
	var out []byte
	_, err := c.sendUpTo(ctx, limit, method, path, nil, nil, &out)
	return out, err
}

// Subscribe opens the change notifications (/api/events). The channel closes when the stream
// ends for any reason, and the caller then reconnects and refetches what it shows.
func (c *Client) Subscribe(ctx context.Context) (<-chan events.Event, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.base+"/api/events", nil)
	if err != nil {
		return nil, err
	}
	c.authorize(req)
	resp, err := c.http.Do(req)
	if err != nil {
		return nil, err
	}
	c.noteCookies(resp)
	if resp.StatusCode != http.StatusOK {
		defer resp.Body.Close()
		data, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		return nil, c.explain(apiError(resp.StatusCode, data))
	}
	ch := make(chan events.Event)
	go func() {
		defer close(ch)
		defer resp.Body.Close()
		scanner := bufio.NewScanner(resp.Body)
		for scanner.Scan() {
			data, ok := strings.CutPrefix(scanner.Text(), "data: ")
			if !ok {
				continue // keep-alive comments and the retry hint
			}
			var ev events.Event
			if json.Unmarshal([]byte(data), &ev) != nil {
				continue
			}
			select {
			case ch <- ev:
			case <-ctx.Done():
				return
			}
		}
	}()
	return ch, nil
}

// ChatEvent is one change on a chat's stream: the chat, a turn or an item, at a rev. Exactly
// one of Chat, Turn and Item is set.
type ChatEvent struct {
	Rev  int64
	Chat *store.Chat
	Turn *chat.Turn
	Item *chat.Item
}

// maxChatEvent bounds one event of a chat's stream: an item holds at most a few hundred KiB.
const maxChatEvent = 4 << 20

// ChatStream follows a chat from a rev (/api/environments/{env}/chats/{chat}/stream): every turn
// and item written after it, then each change as it happens. The channel closes when the stream
// ends for any reason; the caller reopens it from the last rev it saw, so nothing is missed. A
// deleted chat fails with a 404 APIError.
func (c *Client) ChatStream(ctx context.Context, env, id string, after int64) (<-chan ChatEvent, error) {
	url := fmt.Sprintf("%s/api/environments/%s/chats/%s/stream?after=%d", c.base, env, id, after)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	c.authorize(req)
	resp, err := c.http.Do(req)
	if err != nil {
		return nil, err
	}
	c.noteCookies(resp)
	if resp.StatusCode != http.StatusOK {
		defer resp.Body.Close()
		data, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		return nil, c.explain(apiError(resp.StatusCode, data))
	}
	ch := make(chan ChatEvent)
	go func() {
		defer close(ch)
		defer resp.Body.Close()
		scanner := bufio.NewScanner(resp.Body)
		scanner.Buffer(make([]byte, 0, 64<<10), maxChatEvent)
		var name, data string
		var rev int64
		for scanner.Scan() {
			line := scanner.Text()
			switch {
			case strings.HasPrefix(line, "event: "):
				name = strings.TrimPrefix(line, "event: ")
			case strings.HasPrefix(line, "id: "):
				_, _ = fmt.Sscan(strings.TrimPrefix(line, "id: "), &rev) // a malformed id keeps the last one
			case strings.HasPrefix(line, "data: "):
				data = strings.TrimPrefix(line, "data: ")
			case line == "" && data != "":
				ev, ok := decodeChatEvent(name, rev, data)
				name, data = "", ""
				if !ok {
					continue
				}
				select {
				case ch <- ev:
				case <-ctx.Done():
					return
				}
			}
		}
	}()
	return ch, nil
}

// decodeChatEvent reads one event of a chat's stream. Events it doesn't know are skipped.
func decodeChatEvent(name string, rev int64, data string) (ChatEvent, bool) {
	ev := ChatEvent{Rev: rev}
	var err error
	switch name {
	case "chat":
		ev.Chat = &store.Chat{}
		err = json.Unmarshal([]byte(data), ev.Chat)
	case "turn":
		ev.Turn = &chat.Turn{}
		err = json.Unmarshal([]byte(data), ev.Turn)
	case "item":
		ev.Item = &chat.Item{}
		err = json.Unmarshal([]byte(data), ev.Item)
	default:
		return ev, false
	}
	scrub(&ev)
	return ev, err == nil
}

// send makes one request. in, when not nil, is sent as JSON, and a success answer is decoded
// into out when out is not nil, or kept as it is when out is a *[]byte. The response is returned with its body read and closed, so
// its headers, such as cookies, stay available.
func (c *Client) send(ctx context.Context, method, path string, header http.Header, in, out any) (*http.Response, error) {
	return c.sendUpTo(ctx, maxAnswer, method, path, header, in, out)
}

// sendUpTo is send, reading up to limit bytes of the answer.
func (c *Client) sendUpTo(ctx context.Context, limit int64, method, path string, header http.Header, in, out any) (*http.Response, error) {
	var body io.Reader
	if in != nil {
		data, err := json.Marshal(in)
		if err != nil {
			return nil, err
		}
		body = bytes.NewReader(data)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.base+path, body)
	if err != nil {
		return nil, err
	}
	for k, v := range header {
		req.Header[k] = v
	}
	if in != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	c.authorize(req)
	resp, err := c.http.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	c.noteCookies(resp)
	data, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil {
		return resp, err
	}
	if int64(len(data)) > limit {
		return resp, fmt.Errorf("Studio's answer is larger than the %d MB the TUI reads", limit>>20)
	}
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		return resp, c.explain(apiError(resp.StatusCode, data))
	}
	if raw, ok := out.(*[]byte); ok {
		*raw = data
		return resp, nil
	}
	if out != nil && len(data) > 0 {
		if err := json.Unmarshal(data, out); err != nil {
			return resp, fmt.Errorf("Studio answered with invalid JSON: %w", err)
		}
		scrub(out) // a computer's text never reaches the terminal as it is
	}
	return resp, nil
}

// authorize adds the session cookie to a request, and for a remote Studio the origin and the
// User-Agent: its listener takes a write or a WebSocket only with its own origin, as a browser
// on its page sends.
func (c *Client) authorize(req *http.Request) {
	if s := c.sessionValue(); s != "" {
		req.AddCookie(&http.Cookie{Name: c.cookieName(), Value: s})
	}
	if c.remote {
		req.Header.Set("Origin", c.base)
		req.Header.Set("User-Agent", c.userAgent)
	}
}

func (c *Client) sessionValue() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.session
}

// cookieName is the session cookie's name: Studio's own session's, or a paired device's.
func (c *Client) cookieName() string {
	if c.cookie == "" {
		return webauth.SessionCookie
	}
	return c.cookie
}

// noteCookies follows a remote Studio's changes to the device cookie: a new value replaces it
// (Studio rotates it after a passkey check, which a terminal can't make, but it may), and a
// cleared one means Studio ended the pairing. Rotated keeps either.
func (c *Client) noteCookies(resp *http.Response) {
	if !c.remote {
		return
	}
	for _, ck := range resp.Cookies() {
		if ck.Name != c.cookieName() {
			continue
		}
		value := ck.Value
		if ck.MaxAge < 0 {
			value = ""
		}
		c.mu.Lock()
		changed := value != c.session
		c.session = value
		c.mu.Unlock()
		if changed && c.rotated != nil {
			c.rotated(value)
		}
	}
}

// What a paired terminal is told where the API's words are for a browser.
const (
	terminalHostOnly = "Do this on the computer running Studio: a paired terminal can follow, chat, approve and start and stop computers, but not this."
	terminalStepUp   = "This needs a passkey check, which a terminal can't make. Do it on the computer running Studio, or in a browser paired with a passkey."
)

// explain words a remote Studio's refusals for a terminal: a pairing that ended, a passkey check
// it can't make, and what only the host may do.
func (c *Client) explain(e *APIError) *APIError {
	if !c.remote {
		return e
	}
	switch {
	case e.Status == http.StatusUnauthorized:
		e.Detail = ErrUnpaired.Error() + ". Pair this computer again: studio pair " + c.base
		e.cause = ErrUnpaired
	case e.Type == remote.ProblemStepUp || e.Type == remote.ProblemNoPasskey:
		e.Detail = terminalStepUp
	case e.Status == http.StatusForbidden && strings.Contains(e.Detail, cleanText(remote.HostOnly)):
		e.Detail = strings.Replace(e.Detail, cleanText(remote.HostOnly), terminalHostOnly, 1)
	}
	return e
}

// Unwrap is ErrUnpaired for a remote Studio that no longer takes the device's cookie.
func (e *APIError) Unwrap() error { return e.cause }

// apiError reads a failed answer: the problem detail the API sends, or the plain text of
// the answers the auth endpoints give.
func apiError(status int, body []byte) *APIError {
	e := &APIError{Status: status, Detail: http.StatusText(status)}
	var problem struct {
		Type   string `json:"type"`
		Title  string `json:"title"`
		Detail string `json:"detail"`
	}
	if json.Unmarshal(body, &problem) == nil && problem.Detail != "" {
		e.Detail = cleanText(problem.Detail)
		e.Type, e.Title = problem.Type, cleanText(problem.Title)
	} else if text := strings.TrimSpace(string(body)); text != "" && !strings.HasPrefix(text, "{") {
		e.Detail = cleanText(text)
	}
	return e
}
