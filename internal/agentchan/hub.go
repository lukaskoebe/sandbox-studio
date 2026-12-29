// Package agentchan is the host side of the guest-agent channel: one listening
// socket per sandbox, a yamux session per connected guest, and typed calls on top.
package agentchan

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"runtime/debug"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/hashicorp/yamux"

	"github.com/lukaskoebe/sandbox-studio/internal/agentproto"
	"github.com/lukaskoebe/sandbox-studio/internal/version"
)

// ErrNotConnected means the sandbox's guest agent has no live session.
var ErrNotConnected = errors.New("guest agent not connected")

// ErrRequestsBusy bounds control requests if a guest is unresponsive.
var ErrRequestsBusy = errors.New("too many pending guest requests")

// Hub tracks guest-agent sessions by sandbox ID.
type Hub struct {
	// OnConnect, if set before the first Listen, runs (in its own goroutine) whenever a
	// guest agent connects.
	OnConnect func(id string)
	// OnDisconnect, if set before the first Listen, runs (in its own goroutine) whenever a
	// guest agent's session ends without Studio closing it (Close, Disconnect): its computer
	// stopped, or the guest agent went.
	OnDisconnect func(id string)
	// OnCall, if set before the first Listen, answers the calls a guest makes on its own
	// (agentproto.KindCall): memory hooks and tools. id is the sandbox whose socket the
	// call came in on, the only identity Studio trusts; ctx carries the chat the guest says
	// made it (agentproto.CallerChat), which OnCall must check is id's.
	OnCall func(ctx context.Context, id, method string, params json.RawMessage) (any, error)
	// OnForward, if set before the first Listen, connects a browser VM's forwarded loopback
	// port (agentproto.KindForward) to where it leads. id is the VM whose socket the stream
	// came in on.
	OnForward func(ctx context.Context, id string, port int) (net.Conn, error)

	log *slog.Logger

	mu        sync.Mutex
	listeners map[string]net.Listener
	sessions  map[string]*conn
	waiters   map[string][]chan struct{}
}

type conn struct {
	sess        *yamux.Session
	nc          net.Conn
	hello       agentproto.Hello
	since       time.Time
	requestOpen chan struct{}
}

// NewHub returns an empty hub.
func NewHub(log *slog.Logger) *Hub {
	return &Hub{
		log:       log,
		listeners: map[string]net.Listener{},
		sessions:  map[string]*conn{},
		waiters:   map[string][]chan struct{}{},
	}
}

// Listen starts accepting the guest agent of sandbox id on a Unix socket at path.
// It is idempotent: an existing listener for id is kept.
func (h *Hub) Listen(id, path string) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	if _, ok := h.listeners[id]; ok {
		return nil
	}
	ln, err := listen(path)
	if err != nil {
		return err
	}
	h.listeners[id] = ln
	go h.accept(id, ln)
	return nil
}

// Close stops listening for id and drops its session.
func (h *Hub) Close(id string) {
	h.mu.Lock()
	ln := h.listeners[id]
	c := h.sessions[id]
	delete(h.listeners, id)
	delete(h.sessions, id)
	h.mu.Unlock()
	if ln != nil {
		ln.Close()
	}
	if c != nil {
		c.hangUp()
	}
}

// hangUp ends the guest's connection. It shuts the sending side first: closing a Unix socket
// on Windows can cancel its pending read without telling the guest, which then waits on a
// session that is gone.
func (c *conn) hangUp() {
	if cw, ok := c.nc.(interface{ CloseWrite() error }); ok {
		_ = cw.CloseWrite()
	}
	c.sess.Close()
}

// Disconnect drops the current session of id but keeps listening, so the guest agent can
// connect again. Its open streams, such as terminals, end.
func (h *Hub) Disconnect(id string) {
	h.mu.Lock()
	c := h.sessions[id]
	delete(h.sessions, id)
	h.mu.Unlock()
	if c != nil {
		c.hangUp()
	}
}

// maxHelloLine bounds each of a hello's two lines: a short header, then the agent's
// version, arch and host name.
const maxHelloLine = 4096

// helloTimeout bounds how long a new connection may take to open its hello stream and send
// it. A var so tests can shorten it.
var helloTimeout = 10 * time.Second

// maxPendingHellos bounds a sandbox's connections that haven't said hello yet. Any process in
// the guest can dial the socket, so more are closed at once rather than each held for
// helloTimeout.
const maxPendingHellos = 8

func (h *Hub) accept(id string, ln net.Listener) {
	pending := make(chan struct{}, maxPendingHellos)
	for {
		nc, err := ln.Accept()
		if err != nil {
			// A client that hangs up while it is accepted fails Accept on Windows; only a
			// closed listener ends the loop.
			h.mu.Lock()
			open := h.listeners[id] == ln
			h.mu.Unlock()
			if !open || errors.Is(err, net.ErrClosed) {
				return
			}
			time.Sleep(50 * time.Millisecond)
			continue
		}
		select {
		case pending <- struct{}{}:
		default:
			h.log.Warn("too many guest connections waiting for their hello; closing one", "sandbox", id)
			nc.Close()
			continue
		}
		go h.serve(id, nc, func() { <-pending })
	}
}

// serve runs one connection of sandbox id's guest. helloDone is called once the connection
// said hello or was dropped for not saying it.
func (h *Hub) serve(id string, nc net.Conn, helloDone func()) {
	hello, sess, ok := h.awaitHello(id, nc)
	helloDone()
	if !ok {
		return
	}

	c := &conn{sess: sess, nc: nc, hello: hello, since: time.Now(), requestOpen: make(chan struct{}, 32)}
	h.mu.Lock()
	old := h.sessions[id]
	if old != nil && !old.sess.IsClosed() {
		h.mu.Unlock()
		h.log.Debug("rejected duplicate guest agent connection while current session is live", "sandbox", id)
		_ = sess.Close()
		// The guest retries with capped backoff. If the old session has not yet
		// reported closed here, the newcomer is rejected and recovery waits for
		// a later retry after the old session's closure is observed.
		return
	}
	h.sessions[id] = c
	waiters := h.waiters[id]
	delete(h.waiters, id)
	h.mu.Unlock()
	if old != nil {
		old.hangUp()
	}
	for _, w := range waiters {
		close(w)
	}
	h.log.Info("guest agent connected", "sandbox", id, "version", hello.Version, "arch", hello.Arch)
	if h.OnConnect != nil {
		go h.OnConnect(id)
	}

	h.acceptCalls(id, sess)
	h.mu.Lock()
	// Still the sandbox's session: the guest went, not Studio's Close or Disconnect.
	dropped := h.sessions[id] == c
	if dropped {
		delete(h.sessions, id)
	}
	h.mu.Unlock()
	h.log.Info("guest agent disconnected", "sandbox", id)
	if dropped && h.OnDisconnect != nil {
		go h.OnDisconnect(id)
	}
}

// awaitHello reads the hello a new connection must open with, within helloTimeout and
// maxHelloLine a line, so a guest process can't hold Studio's memory or a slot for ever. It
// closes the connection when that fails.
func (h *Hub) awaitHello(id string, nc net.Conn) (agentproto.Hello, *yamux.Session, bool) {
	sess, err := yamux.Server(nc, yamux.DefaultConfig())
	if err != nil {
		nc.Close()
		return agentproto.Hello{}, nil, false
	}
	deadline := time.Now().Add(helloTimeout)
	ctx, cancel := context.WithDeadline(context.Background(), deadline)
	defer cancel()
	// The guest opens a hello stream first.
	st, err := sess.AcceptStreamWithContext(ctx)
	if err != nil {
		sess.Close()
		return agentproto.Hello{}, nil, false
	}
	_ = st.SetReadDeadline(deadline)
	br := bufio.NewReader(st)
	var hdr agentproto.Header
	var hello agentproto.Hello
	if err := agentproto.ReadJSONLineLimit(br, &hdr, maxHelloLine); err != nil || hdr.Kind != agentproto.KindHello ||
		agentproto.ReadJSONLineLimit(br, &hello, maxHelloLine) != nil {
		h.log.Warn("guest agent sent no hello", "sandbox", id)
		sess.Close()
		return agentproto.Hello{}, nil, false
	}
	st.Close()
	return hello, sess, true
}

// maxGuestCalls bounds the streams of one guest whose header Studio reads, and the calls it
// has in flight that don't wait on the user; more wait in the guest's queue.
const maxGuestCalls = 8

// maxHeldCalls bounds the calls one guest has in flight that can wait on the user for long
// (heldCall). They have slots of their own, so calls that answer at once still get through
// while they wait.
const maxHeldCalls = 8

// heldCall says whether a call of method can wait on the user: a tool's credential helper
// awaiting the user's answer (up to 100 s), or a browser action on a new site awaiting
// approval.
func heldCall(method string) bool {
	return method == agentproto.MethodCredential || strings.HasPrefix(method, agentproto.BrowserMethodPrefix)
}

// callPools are the slots of a guest's calls in flight: held for those heldCall names,
// calls for the rest.
type callPools struct{ calls, held chan struct{} }

// callTimeout bounds one call; hooks give up well before it (agentcall.HookDeadline).
const callTimeout = 2 * time.Minute

// maxGuestForwards bounds the forwarded connections one guest has open; more are refused.
const maxGuestForwards = 64

// acceptCalls serves the streams the guest opens after its hello until the session ends.
func (h *Hub) acceptCalls(id string, sess *yamux.Session) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	admit := make(chan struct{}, maxGuestCalls)
	pools := callPools{calls: make(chan struct{}, maxGuestCalls), held: make(chan struct{}, maxHeldCalls)}
	forwards := make(chan struct{}, maxGuestForwards)
	for {
		st, err := sess.AcceptStream()
		if err != nil {
			return
		}
		select {
		case admit <- struct{}{}:
		case <-sess.CloseChan():
			st.Close()
			return
		}
		go func() {
			admitted := true
			release := func() {
				if admitted {
					admitted = false
					<-admit
				}
			}
			defer release()
			h.serveStream(ctx, id, st, release, pools, forwards)
		}()
	}
}

// serveStream reads the header of a stream the guest opened and serves it. The stream gives
// its admission back with release once it is under a bound of its own: a call once it holds
// a slot of its pool, a forward once its header is read, as it lasts as long as the
// connection.
func (h *Hub) serveStream(ctx context.Context, id string, st net.Conn, release func(), pools callPools, forwards chan struct{}) {
	defer st.Close()
	st.SetReadDeadline(time.Now().Add(10 * time.Second))
	br := bufio.NewReader(st)
	var hdr agentproto.Header
	if err := agentproto.ReadJSONLineLimit(br, &hdr, 4096); err != nil {
		_ = agentproto.WriteJSONLine(st, agentproto.CallReply{Error: "expected a call"})
		return
	}
	switch hdr.Kind {
	case agentproto.KindCall:
		h.serveCall(ctx, id, st, br, release, pools)
	case agentproto.KindForward:
		release()
		select {
		case forwards <- struct{}{}:
			defer func() { <-forwards }()
		default:
			_ = agentproto.WriteJSONLine(st, agentproto.Error{Error: "too many forwarded connections"})
			return
		}
		h.serveForward(ctx, id, st, br, hdr.Port)
	default:
		_ = agentproto.WriteJSONLine(st, agentproto.CallReply{Error: "expected a call"})
	}
}

// serveCall reads a call and answers it under a slot of its pool. A call waits for its slot
// still admitted, so a guest can't have more than maxGuestCalls waiting.
func (h *Hub) serveCall(ctx context.Context, id string, st net.Conn, br *bufio.Reader, release func(), pools callPools) {
	var call agentproto.Call
	if err := agentproto.ReadJSONLineLimit(br, &call, agentproto.MaxCallLine); err != nil {
		_ = agentproto.WriteJSONLine(st, agentproto.CallReply{Error: "bad call: " + err.Error()})
		return
	}
	st.SetReadDeadline(time.Time{})
	pool := pools.calls
	if heldCall(call.Method) {
		pool = pools.held
	}
	select {
	case pool <- struct{}{}:
		defer func() { <-pool }()
	case <-ctx.Done():
		return
	}
	release()
	if h.OnCall == nil {
		_ = agentproto.WriteJSONLine(st, agentproto.CallReply{Error: "calls are not available"})
		return
	}
	ctx, cancel := context.WithTimeout(ctx, callTimeout)
	defer cancel()
	if call.Chat != "" {
		ctx = agentproto.WithCallerChat(ctx, call.Chat)
	}
	if call.MCP != "" {
		ctx = agentproto.WithCallerMCP(ctx, call.MCP)
	}
	result, err := h.handle(ctx, id, call)
	var reply agentproto.CallReply
	if err != nil {
		reply.Error = err.Error()
	} else if reply.Result, err = json.Marshal(result); err != nil {
		reply = agentproto.CallReply{Error: "encoding the result failed"}
	}
	st.SetWriteDeadline(time.Now().Add(10 * time.Second))
	_ = agentproto.WriteJSONLine(st, reply)
}

// handle runs OnCall for call. A handler that panics is a bug in Studio, never the guest's
// to trigger at will: it is logged with its stack and answered as a failed call, and Studio
// keeps running.
func (h *Hub) handle(ctx context.Context, id string, call agentproto.Call) (result any, err error) {
	defer func() {
		if p := recover(); p != nil {
			h.log.Error("agent call panicked", "sandbox", id, "method", call.Method, "panic", p, "stack", string(debug.Stack()))
			result, err = nil, errors.New("the call failed in Studio")
		}
	}()
	return h.OnCall(ctx, id, call.Method, call.Params)
}

// serveForward connects a forwarded port of a browser VM and copies bytes both ways until
// either side ends.
func (h *Hub) serveForward(ctx context.Context, id string, st net.Conn, br *bufio.Reader, port int) {
	st.SetReadDeadline(time.Time{})
	if h.OnForward == nil || port <= 0 || port > 65535 {
		_ = agentproto.WriteJSONLine(st, agentproto.Error{Error: "forwards are not available"})
		return
	}
	dctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	up, err := h.OnForward(dctx, id, port)
	cancel()
	if err != nil {
		_ = agentproto.WriteJSONLine(st, agentproto.Error{Error: err.Error()})
		return
	}
	defer up.Close()
	if err := agentproto.WriteJSONLine(st, struct{}{}); err != nil {
		return
	}
	splice(st, br, up)
}

// splice copies a's bytes (read through ar, which may hold some already) to b and b's to a,
// until both directions end. A yamux Close only ends the writing side, so each direction
// closes its writer when its reader ends.
func splice(a net.Conn, ar io.Reader, b net.Conn) {
	done := make(chan struct{})
	go func() {
		_, _ = io.Copy(b, ar)
		closeWrite(b)
		close(done)
	}()
	_, _ = io.Copy(a, b)
	closeWrite(a)
	<-done
}

func closeWrite(c net.Conn) {
	if cw, ok := c.(interface{ CloseWrite() error }); ok {
		_ = cw.CloseWrite()
		return
	}
	_ = c.Close()
}

// Connected reports whether the guest agent of id is connected, and its hello.
func (h *Hub) Connected(id string) (agentproto.Hello, bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	c, ok := h.sessions[id]
	if !ok {
		return agentproto.Hello{}, false
	}
	return c.hello, true
}

// ConnectedIDs returns the sandboxes whose guest agents are connected, in no order.
func (h *Hub) ConnectedIDs() []string {
	h.mu.Lock()
	defer h.mu.Unlock()
	ids := make([]string, 0, len(h.sessions))
	for id := range h.sessions {
		ids = append(ids, id)
	}
	return ids
}

// WaitConnected blocks until the guest agent of id connects or ctx ends.
func (h *Hub) WaitConnected(ctx context.Context, id string) error {
	h.mu.Lock()
	if _, ok := h.sessions[id]; ok {
		h.mu.Unlock()
		return nil
	}
	ch := make(chan struct{})
	h.waiters[id] = append(h.waiters[id], ch)
	h.mu.Unlock()
	select {
	case <-ch:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (h *Hub) open(ctx context.Context, id string, hdr agentproto.Header) (net.Conn, error) {
	h.mu.Lock()
	c, ok := h.sessions[id]
	h.mu.Unlock()
	if !ok {
		return nil, ErrNotConnected
	}
	st, err := c.sess.Open()
	if err != nil {
		return nil, err
	}
	if dl, ok := ctx.Deadline(); ok {
		st.SetWriteDeadline(dl)
	}
	if err := agentproto.WriteJSONLine(st, hdr); err != nil {
		st.Close()
		return nil, err
	}
	st.SetWriteDeadline(time.Time{})
	return st, nil
}

// request opens a stream, sends hdr and body (unless nil) and decodes the single JSON
// reply into v.
func (h *Hub) request(ctx context.Context, id string, hdr agentproto.Header, body, v any) error {
	return h.requestLimit(ctx, id, hdr, body, v, 1<<20)
}

// requestLimit is request with replies of up to maxReplyBytes.
func (h *Hub) requestLimit(ctx context.Context, id string, hdr agentproto.Header, body, v any, maxReplyBytes int) (retErr error) {
	if err := ctx.Err(); err != nil {
		return err
	}
	h.mu.Lock()
	c, ok := h.sessions[id]
	h.mu.Unlock()
	if !ok {
		return ErrNotConnected
	}
	st, release, err := openLimitedStream(ctx, c.requestOpen, c.sess.Open, ErrRequestsBusy)
	if err != nil {
		return err
	}
	defer release()
	defer st.Close()
	if dl, ok := ctx.Deadline(); ok {
		st.SetDeadline(dl)
	}
	// A caller can cancel before its deadline, including while waiting for a
	// configuration ACK. Yamux Close is a half-close, so also expire reads.
	// Both operations affect only this stream, leaving terminals connected.
	stopCancel := context.AfterFunc(ctx, func() {
		_ = st.SetDeadline(time.Now())
		_ = st.Close()
	})
	defer stopCancel()
	defer func() {
		if err := ctx.Err(); err != nil {
			retErr = err
		}
	}()
	if err := agentproto.WriteJSONLine(st, hdr); err != nil {
		return err
	}
	if body != nil {
		if err := agentproto.WriteJSONLine(st, body); err != nil {
			return err
		}
	}
	line, err := bufio.NewReader(io.LimitReader(st, int64(maxReplyBytes)+1)).ReadBytes('\n')
	if len(line) > maxReplyBytes {
		return fmt.Errorf("guest control reply exceeds %d MiB", maxReplyBytes>>20)
	}
	if err != nil {
		return err
	}
	var e agentproto.Error
	if json.Unmarshal(line, &e) == nil && e.Error != "" {
		if e.Code == agentproto.CodeHarness {
			return HarnessError(e.Error)
		}
		return errors.New(e.Error)
	}
	return json.Unmarshal(line, v)
}

// Sessions lists the guest's tmux sessions, with their times in the host's clock.
func (h *Hub) Sessions(ctx context.Context, id string) ([]agentproto.Session, error) {
	var out []agentproto.Session
	err := h.request(ctx, id, agentproto.Header{Kind: agentproto.KindSessions}, nil, &out)
	now := time.Now().Unix()
	for i := range out {
		out[i] = out[i].InHostClock(now)
	}
	return out, err
}

// KillSession ends a tmux session in the guest, closing its terminals.
func (h *Hub) KillSession(ctx context.Context, id, name string) error {
	var ok struct{}
	return h.request(ctx, id, agentproto.Header{Kind: agentproto.KindKill, Session: name}, nil, &ok)
}

// SetSessionTitle names a tmux session in the guest, or removes its name for "".
func (h *Hub) SetSessionTitle(ctx context.Context, id, name, title string) error {
	var ok struct{}
	return h.request(ctx, id, agentproto.Header{Kind: agentproto.KindTitle, Session: name}, agentproto.SessionTitle{Title: title}, &ok)
}

// Snapshot takes, compares, restores or collects turn snapshots of the guest's workspace.
// The guest keeps them; only the reply's listing and diffs come to the host.
func (h *Hub) Snapshot(ctx context.Context, id string, req agentproto.SnapshotRequest) (agentproto.SnapshotReply, error) {
	var out agentproto.SnapshotReply
	err := h.requestLimit(ctx, id, agentproto.Header{Kind: agentproto.KindSnapshot}, req, &out, agentproto.MaxGuestReply)
	return out, err
}

// Files lists a directory or reads a file of the guest's workspace.
func (h *Hub) Files(ctx context.Context, id string, req agentproto.FilesRequest) (agentproto.FilesReply, error) {
	var out agentproto.FilesReply
	err := h.requestLimit(ctx, id, agentproto.Header{Kind: agentproto.KindFiles}, req, &out, agentproto.MaxGuestReply)
	return out, err
}

// NameTakenError is the guest's refusal of an upload whose name is taken in its folder. The
// message is meant for the user.
type NameTakenError string

func (e NameTakenError) Error() string { return string(e) }

// Upload streams body into a folder of the guest's workspace as req describes. body must hold
// exactly req.Size bytes. The guest replies once the file is in place, under the name it returns.
func (h *Hub) Upload(ctx context.Context, id string, req agentproto.UploadRequest, body io.Reader) (agentproto.UploadReply, error) {
	kind := agentproto.KindUpload
	if req.Paste {
		kind = agentproto.KindPaste
	}
	return h.upload(ctx, id, kind, req, body)
}

func (h *Hub) upload(ctx context.Context, id, kind string, req agentproto.UploadRequest, body io.Reader) (agentproto.UploadReply, error) {
	var out agentproto.UploadReply
	if req.Size < 0 || (req.Paste && req.Size > agentproto.MaxPasteBytes) {
		return out, fmt.Errorf("a pasted file is at most %d MiB", agentproto.MaxPasteBytes>>20)
	}
	if len(req.Dir) > agentproto.MaxUploadDir || len(req.Name) > agentproto.MaxUploadName {
		return out, errors.New("the folder or the file name is too long")
	}
	if err := ctx.Err(); err != nil {
		return out, err
	}
	h.mu.Lock()
	c, ok := h.sessions[id]
	h.mu.Unlock()
	if !ok {
		return out, ErrNotConnected
	}
	st, release, err := openLimitedStream(ctx, c.requestOpen, c.sess.Open, ErrRequestsBusy)
	if err != nil {
		return out, err
	}
	defer release()
	defer st.Close()
	if dl, ok := ctx.Deadline(); ok {
		st.SetDeadline(dl)
	}
	stopCancel := context.AfterFunc(ctx, func() {
		_ = st.SetDeadline(time.Now())
		_ = st.Close()
	})
	defer stopCancel()
	if err := agentproto.WriteJSONLine(st, agentproto.Header{Kind: kind}); err != nil {
		return out, err
	}
	if err := agentproto.WriteJSONLine(st, req); err != nil {
		return out, err
	}
	// The guest reads the whole body even when it refuses the file, so this copy completes
	// before any reply.
	if _, err := io.CopyN(st, body, req.Size); err != nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return out, ctxErr
		}
		return out, err
	}
	line, err := bufio.NewReader(io.LimitReader(st, 1<<20+1)).ReadBytes('\n')
	if ctxErr := ctx.Err(); ctxErr != nil {
		return out, ctxErr
	}
	if err != nil {
		return out, err
	}
	var e agentproto.Error
	if json.Unmarshal(line, &e) == nil && e.Error != "" {
		if e.Code == agentproto.CodeExists {
			return out, NameTakenError(e.Error)
		}
		return out, errors.New(e.Error)
	}
	return out, json.Unmarshal(line, &out)
}

// ErrHomeFull means the guest's home disk has no room for a file Studio writes there. What is
// in the home stays as it was.
var ErrHomeFull = errors.New("the home disk is full; free some space from a terminal, such as with rm -rf ~/.cache ~/.npm, or give the sandbox a bigger home disk")

func homeWriteError(err error) error {
	if agentproto.NoSpace(err) {
		return ErrHomeFull
	}
	return err
}

// WriteHomeFiles writes harness config files into the terminal user's home in the guest.
//
// A guest of another version than the host gets no Keys file, which an older guest would
// write whole over the harness's own, and no block with a Comment, which a guest from before
// comments refuses with the whole request. A block marked EmptyElsewhere goes to it empty
// instead, in a request of its own: that takes out what an agent of an earlier version set up
// there, such as commit signing it may no longer match, and only a guest from before comments,
// which can't have such a block, refuses it.
func (h *Hub) WriteHomeFiles(ctx context.Context, id string, files []agentproto.HomeFile) error {
	if hello, _ := h.Connected(id); hello.Version == version.Version {
		return h.writeHomeFiles(ctx, id, files)
	}
	var kept, emptied []agentproto.HomeFile
	for _, f := range files {
		switch {
		case f.Block && f.EmptyElsewhere:
			emptied = append(emptied, emptyBlock(f))
		case !f.Keys && f.Comment == "":
			kept = append(kept, f)
		}
	}
	var err error
	if len(kept) > 0 {
		err = h.writeHomeFiles(ctx, id, kept)
	}
	if len(emptied) > 0 {
		if eerr := h.writeHomeFiles(ctx, id, emptied); eerr != nil {
			h.log.Debug("emptying blocks in a guest of another version", "sandbox", id, "err", eerr)
		}
	}
	return err
}

func (h *Hub) writeHomeFiles(ctx context.Context, id string, files []agentproto.HomeFile) error {
	var ok struct{}
	return homeWriteError(h.request(ctx, id, agentproto.Header{Kind: agentproto.KindHomeFiles}, agentproto.HomeFiles{Files: files}, &ok))
}

// emptyBlock is f with nothing between its block's markers, which takes the block out of the
// file.
func emptyBlock(f agentproto.HomeFile) agentproto.HomeFile {
	f.Content = f.Comment + agentproto.BlockBegin + "\n" + f.Comment + agentproto.BlockEnd + "\n"
	return f
}

// WriteHomeDir replaces a directory in the terminal user's home as a whole; see
// agentproto.HomeDir. A guest of another version may not know the request, so it gets
// agentproto.ErrGuestOutdated and the caller writes files instead.
func (h *Hub) WriteHomeDir(ctx context.Context, id string, dir agentproto.HomeDir) error {
	if hello, _ := h.Connected(id); hello.Version != version.Version {
		return agentproto.ErrGuestOutdated
	}
	var ok struct{}
	return homeWriteError(h.request(ctx, id, agentproto.Header{Kind: agentproto.KindHomeDir}, dir, &ok))
}

// HarnessError is a session start the guest refused because of the harness itself: it is
// not installed or exits right away. The message is meant for the user.
type HarnessError string

func (e HarnessError) Error() string { return string(e) }

// StartSession starts a detached tmux session running an agent harness in the guest.
func (h *Hub) StartSession(ctx context.Context, id string, req agentproto.StartSession) error {
	var ok struct{}
	return h.request(ctx, id, agentproto.Header{Kind: agentproto.KindStartSession}, req, &ok)
}

// Ports lists TCP ports listening in the guest.
func (h *Hub) Ports(ctx context.Context, id string) ([]agentproto.Port, error) {
	var out []agentproto.Port
	err := h.request(ctx, id, agentproto.Header{Kind: agentproto.KindPorts}, nil, &out)
	return out, err
}

// StopPort stops the programs listening on a TCP port in the guest and names them.
func (h *Hub) StopPort(ctx context.Context, id string, port int) ([]string, error) {
	var out agentproto.StoppedPort
	err := h.request(ctx, id, agentproto.Header{Kind: agentproto.KindStopPort, Port: port}, nil, &out)
	return out.Programs, err
}

// Screen starts or stops the guest's screen, or with an empty action asks how it is.
func (h *Hub) Screen(ctx context.Context, id, action string) (agentproto.Screen, error) {
	var out agentproto.Screen
	err := h.request(ctx, id, agentproto.Header{Kind: agentproto.KindScreen}, agentproto.ScreenRequest{Action: action}, &out)
	return out, err
}

// Disks says how full the guest's home and workspace disks are.
func (h *Hub) Disks(ctx context.Context, id string) ([]agentproto.Disk, error) {
	var out []agentproto.Disk
	err := h.request(ctx, id, agentproto.Header{Kind: agentproto.KindDisk}, nil, &out)
	return out, err
}

// Tools lists the guest's harness versions and what mise has (agentproto.KindTools).
func (h *Hub) Tools(ctx context.Context, id string) (agentproto.Tools, error) {
	var out agentproto.Tools
	err := h.requestLimit(ctx, id, agentproto.Header{Kind: agentproto.KindTools}, nil, &out, agentproto.MaxToolsLine)
	return out, err
}

// UpdateHarness has the guest install a harness's version, and returns its tools after
// (agentproto.KindHarnessUpdate). It takes as long as npm does: minutes on a slow network.
func (h *Hub) UpdateHarness(ctx context.Context, id string, req agentproto.HarnessUpdate) (agentproto.Tools, error) {
	var out agentproto.Tools
	err := h.requestLimit(ctx, id, agentproto.Header{Kind: agentproto.KindHarnessUpdate}, req, &out, agentproto.MaxToolsLine)
	return out, err
}

// SettleHarness has the guest put back the version an update kept, or delete it, and returns its
// tools after (agentproto.KindHarnessKept).
func (h *Hub) SettleHarness(ctx context.Context, id string, req agentproto.HarnessKept) (agentproto.Tools, error) {
	var out agentproto.Tools
	err := h.requestLimit(ctx, id, agentproto.Header{Kind: agentproto.KindHarnessKept}, req, &out, agentproto.MaxToolsLine)
	return out, err
}

// ClaudeSignOut has the guest delete its home's copy of Claude Code's sign-in, unread
// (agentproto.KindClaudeSignOut): a fork starts signed out.
func (h *Hub) ClaudeSignOut(ctx context.Context, id string) error {
	var ok struct{}
	return h.request(ctx, id, agentproto.Header{Kind: agentproto.KindClaudeSignOut}, nil, &ok)
}

// Configure sends a sandbox its environment's configuration.
func (h *Hub) Configure(ctx context.Context, id string, cfg agentproto.Config) error {
	var ok struct{}
	return h.request(ctx, id, agentproto.Header{Kind: agentproto.KindConfig}, cfg, &ok)
}

// Forwards has a browser VM's guest listen on loopback at exactly ports; see
// agentproto.KindForwards.
func (h *Hub) Forwards(ctx context.Context, id string, ports []int) error {
	if len(ports) > agentproto.MaxForwards {
		ports = ports[:agentproto.MaxForwards]
	}
	var ok struct{}
	return h.request(ctx, id, agentproto.Header{Kind: agentproto.KindForwards}, agentproto.Forwards{Ports: ports}, &ok)
}

// DialTCP connects to a loopback port inside the guest.
func (h *Hub) DialTCP(ctx context.Context, id string, port int) (net.Conn, error) {
	if port <= 0 || port > 65535 {
		return nil, fmt.Errorf("invalid port %s", strconv.Itoa(port))
	}
	return h.open(ctx, id, agentproto.Header{Kind: agentproto.KindTCP, Port: port})
}

// PTY is an attached terminal: Read returns output, Write sends input.
type PTY struct {
	st   net.Conn
	wmu  sync.Mutex
	pend []byte
	exit chan string
}

// OpenPTY attaches to (or creates) the tmux session name in the guest.
func (h *Hub) OpenPTY(ctx context.Context, id, name string, cols, rows uint16) (*PTY, error) {
	st, err := h.open(ctx, id, agentproto.Header{Kind: agentproto.KindPTY, Session: name, Cols: cols, Rows: rows})
	if err != nil {
		return nil, err
	}
	return &PTY{st: st, exit: make(chan string, 1)}, nil
}

// Read returns terminal output. It returns io.EOF after the shell exits.
func (p *PTY) Read(b []byte) (int, error) {
	for len(p.pend) == 0 {
		typ, payload, err := agentproto.ReadFrame(p.st)
		if err != nil {
			if errors.Is(err, io.EOF) {
				return 0, fmt.Errorf("terminal channel ended without exit frame: %w", io.ErrUnexpectedEOF)
			}
			return 0, err
		}
		switch typ {
		case agentproto.FrameData:
			p.pend = payload
		case agentproto.FrameExit:
			select {
			case p.exit <- string(payload):
			default:
			}
			return 0, io.EOF
		}
	}
	n := copy(b, p.pend)
	p.pend = p.pend[n:]
	return n, nil
}

// Write sends terminal input.
func (p *PTY) Write(b []byte) (int, error) {
	p.wmu.Lock()
	defer p.wmu.Unlock()
	if err := agentproto.WriteFrame(p.st, agentproto.FrameData, b); err != nil {
		return 0, err
	}
	return len(b), nil
}

// Resize changes the terminal size.
func (p *PTY) Resize(cols, rows uint16) error {
	b, _ := json.Marshal(agentproto.Resize{Cols: cols, Rows: rows})
	p.wmu.Lock()
	defer p.wmu.Unlock()
	return agentproto.WriteFrame(p.st, agentproto.FrameResize, b)
}

// Close detaches; the tmux session keeps running in the guest.
func (p *PTY) Close() error { return p.st.Close() }
