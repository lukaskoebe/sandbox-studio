package agentchan

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/hashicorp/yamux"

	"github.com/lukaskoebe/sandbox-studio/internal/agentproto"
	"github.com/lukaskoebe/sandbox-studio/internal/version"
)

// fakeGuest dials the hub socket and answers like a minimal studio-agent. Configurations it
// receives go to configs.
// hangUpConn shuts its sending side before it closes, as the hub does (conn.hangUp): closing
// a Unix socket on Windows can cancel its pending read without telling the other end.
type hangUpConn struct{ net.Conn }

func (c hangUpConn) Close() error {
	if cw, ok := c.Conn.(interface{ CloseWrite() error }); ok {
		_ = cw.CloseWrite()
	}
	return c.Conn.Close()
}

// hangUpHeard is how long the other end may take to hear that a connection closed. Windows now
// and then never completes a Unix socket's pending read when its peer closes, about once in
// 200 times under load; the session then ends at yamux's next keepalive, every 30 s.
func hangUpHeard() <-chan time.Time {
	if runtime.GOOS == "windows" {
		return time.After(45 * time.Second)
	}
	return time.After(5 * time.Second)
}

func fakeGuest(t *testing.T, path string, configs chan<- agentproto.Config) *yamux.Session {
	t.Helper()
	nc, err := Dial(context.Background(), path)
	if err != nil {
		t.Fatal(err)
	}
	sess, err := yamux.Client(hangUpConn{nc}, nil)
	if err != nil {
		t.Fatal(err)
	}
	// The hello's errors are dropped: the hub may close a guest it rejects before the hello is
	// out, and the tests check the session for that.
	if st, err := sess.Open(); err == nil {
		_ = agentproto.WriteJSONLine(st, agentproto.Header{Kind: agentproto.KindHello})
		_ = agentproto.WriteJSONLine(st, agentproto.Hello{Version: "test", Arch: "amd64"})
		st.Close()
	}
	go func() {
		for {
			st, err := sess.Accept()
			if err != nil {
				return
			}
			// Replies are written with their errors dropped: a reply that fails shows up on
			// the hub's side as a failed read, which the test checks.
			go func() {
				defer st.Close()
				br := bufio.NewReader(st)
				var h agentproto.Header
				if err := agentproto.ReadJSONLine(br, &h); err != nil {
					return
				}
				switch h.Kind {
				case agentproto.KindSessions:
					_ = agentproto.WriteJSONLine(st, []agentproto.Session{{Name: "main", Windows: 1}})
				case agentproto.KindPorts:
					_ = agentproto.WriteJSONLine(st, agentproto.Error{Error: "boom"})
				case agentproto.KindRun:
					var req agentproto.RunRequest
					if err := agentproto.ReadJSONLine(br, &req); err != nil {
						return
					}
					_ = agentproto.WriteJSONLine(st, agentproto.RunResult{Stdout: strings.Join(req.Args, " ") + " " + req.Env["TOKEN"], ExitCode: 3})
				case agentproto.KindUpload:
					var req agentproto.UploadRequest
					if err := agentproto.ReadJSONLine(br, &req); err != nil {
						return
					}
					data := make([]byte, req.Size)
					if _, err := io.ReadFull(br, data); err != nil {
						return
					}
					if req.Name == "taken" {
						_ = agentproto.WriteJSONLine(st, agentproto.Error{Error: "taken already exists", Code: agentproto.CodeExists})
						return
					}
					_ = agentproto.WriteJSONLine(st, agentproto.UploadReply{Name: req.Name, Size: int64(len(data))})
				case agentproto.KindBrowserDownloads:
					var req agentproto.BrowserDownloadsRequest
					if err := agentproto.ReadJSONLine(br, &req); err != nil {
						return
					}
					switch req.Name {
					case "":
						_ = agentproto.WriteJSONLine(st, agentproto.BrowserDownloadList{Files: []agentproto.BrowserDownload{{Name: "a.pdf", Size: 3}}})
					case "gone":
						_ = agentproto.WriteJSONLine(st, agentproto.Error{Error: "no such download"})
					default:
						_ = agentproto.WriteJSONLine(st, agentproto.BrowserDownload{Name: req.Name, Size: 3})
						_, _ = st.Write([]byte("abc"))
					}
				case agentproto.KindHomeFiles:
					// Answers with the paths it got, as an error the test can read.
					var req agentproto.HomeFiles
					if err := agentproto.ReadJSONLine(br, &req); err != nil {
						return
					}
					var paths []string
					for _, f := range req.Files {
						paths = append(paths, f.Path)
					}
					_ = agentproto.WriteJSONLine(st, agentproto.Error{Error: "got " + strings.Join(paths, ",")})
				case agentproto.KindConfig:
					var cfg agentproto.Config
					if err := agentproto.ReadJSONLine(br, &cfg); err != nil {
						return
					}
					if cfg.CA == "bad" {
						_ = agentproto.WriteJSONLine(st, agentproto.Error{Error: "bad CA"})
						return
					}
					_ = agentproto.WriteJSONLine(st, struct{}{})
					configs <- cfg
				case agentproto.KindACP:
					var req agentproto.StartACP
					if err := agentproto.ReadJSONLine(br, &req); err != nil {
						return
					}
					if req.Harness == "missing" {
						_ = agentproto.WriteJSONLine(st, agentproto.Error{Error: "not installed", Code: agentproto.CodeHarness})
						return
					}
					// The ack and the agent's first line in one write: the hub must not lose
					// what it buffered.
					_, _ = st.Write([]byte("{}\n{\"hello\":\"" + req.Chat + "\"}\n"))
					_, _ = io.Copy(st, br)
				case agentproto.KindPTY:
					// Echo input upper-cased, then exit on "exit".
					for {
						typ, p, err := agentproto.ReadFrame(br)
						if err != nil {
							return
						}
						if typ != agentproto.FrameData {
							continue
						}
						if string(p) == "exit" {
							_ = agentproto.WriteFrame(st, agentproto.FrameExit, []byte("0"))
							return
						}
						_ = agentproto.WriteFrame(st, agentproto.FrameData, []byte(strings.ToUpper(string(p))))
					}
				}
			}()
		}
	}()
	return sess
}

func TestHub(t *testing.T) {
	dir, err := os.MkdirTemp("", "hub")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	path := filepath.Join(dir, "s.sock")
	h := NewHub(slog.New(slog.NewTextHandler(io.Discard, nil)))
	connected := make(chan string, 1)
	h.OnConnect = func(id string) { connected <- id }
	dropped := make(chan string, 1)
	h.OnDisconnect = func(id string) { dropped <- id }
	if err := h.Listen("sb1", path); err != nil {
		t.Fatal(err)
	}
	defer h.Close("sb1")

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if _, err := h.Sessions(ctx, "sb1"); err != ErrNotConnected {
		t.Fatalf("want ErrNotConnected, got %v", err)
	}
	configs := make(chan agentproto.Config, 1)
	g := fakeGuest(t, path, configs)
	defer g.Close()
	if err := h.WaitConnected(ctx, "sb1"); err != nil {
		t.Fatal(err)
	}
	select {
	case id := <-connected:
		if id != "sb1" {
			t.Fatalf("OnConnect(%q)", id)
		}
	case <-ctx.Done():
		t.Fatal("OnConnect not called")
	}
	if hello, ok := h.Connected("sb1"); !ok || hello.Version != "test" {
		t.Fatalf("hello %+v %v", hello, ok)
	}

	sessions, err := h.Sessions(ctx, "sb1")
	if err != nil || len(sessions) != 1 || sessions[0].Name != "main" {
		t.Fatalf("sessions %+v %v", sessions, err)
	}
	if _, err := h.Ports(ctx, "sb1"); err == nil || err.Error() != "boom" {
		t.Fatalf("want guest error, got %v", err)
	}

	want := agentproto.Config{CA: "pem", Env: map[string]string{"API_KEY": "studio-x"}}
	if err := h.Configure(ctx, "sb1", want); err != nil {
		t.Fatal(err)
	}
	if got := <-configs; got.CA != want.CA || got.Env["API_KEY"] != "studio-x" {
		t.Fatalf("guest got %+v", got)
	}
	if err := h.Configure(ctx, "sb1", agentproto.Config{CA: "bad"}); err == nil || err.Error() != "bad CA" {
		t.Fatalf("want guest error, got %v", err)
	}

	// The guest is of another version than the host, so it gets no Keys files.
	keys := agentproto.HomeFile{Path: ".claude.json", Content: "{}", Mode: 0o600, Keys: true}
	if err := h.WriteHomeFiles(ctx, "sb1", []agentproto.HomeFile{keys}); err != nil {
		t.Fatalf("sent a lone Keys file: %v", err)
	}
	plain := agentproto.HomeFile{Path: "a.md", Content: "a", Mode: 0o644}
	if err := h.WriteHomeFiles(ctx, "sb1", []agentproto.HomeFile{keys, plain}); err == nil || err.Error() != "got a.md" {
		t.Fatalf("want only the plain file sent, got %v", err)
	}

	p, err := h.OpenPTY(ctx, "sb1", "main", 80, 24)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := p.Write([]byte("hi")); err != nil {
		t.Fatal(err)
	}
	buf := make([]byte, 16)
	n, err := p.Read(buf)
	if err != nil || string(buf[:n]) != "HI" {
		t.Fatalf("pty read %q %v", buf[:n], err)
	}
	if _, err := p.Write([]byte("exit")); err != nil {
		t.Fatal(err)
	}
	if _, err := p.Read(buf); err != io.EOF {
		t.Fatalf("want EOF after exit, got %v", err)
	}

	g.Close()
	// The guest went on its own: OnDisconnect hears it.
	select {
	case id := <-dropped:
		if id != "sb1" {
			t.Fatalf("OnDisconnect(%q)", id)
		}
	case <-hangUpHeard():
		t.Fatal("OnDisconnect not called")
	}
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if _, ok := h.Connected("sb1"); !ok {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("session not dropped after guest disconnect")
}

// TestHubDisconnect drops a live session without closing the listener, so the guest
// agent can connect again (resume after suspend).
func TestHubDisconnect(t *testing.T) {
	dir, err := os.MkdirTemp("", "hub")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	path := filepath.Join(dir, "s.sock")
	h := NewHub(slog.New(slog.NewTextHandler(io.Discard, nil)))
	dropped := make(chan string, 1)
	h.OnDisconnect = func(id string) { dropped <- id }
	if err := h.Listen("sb1", path); err != nil {
		t.Fatal(err)
	}
	defer h.Close("sb1")
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	g := fakeGuest(t, path, make(chan agentproto.Config, 1))
	if err := h.WaitConnected(ctx, "sb1"); err != nil {
		t.Fatal(err)
	}
	h.Disconnect("sb1")
	if _, ok := h.Connected("sb1"); ok {
		t.Fatal("still connected after Disconnect")
	}
	select {
	case <-g.CloseChan():
	case <-hangUpHeard():
		t.Fatal("guest session not closed")
	}

	ctx, cancel = context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	g2 := fakeGuest(t, path, make(chan agentproto.Config, 1))
	defer g2.Close()
	if err := h.WaitConnected(ctx, "sb1"); err != nil {
		t.Fatal(err)
	}
	if _, err := h.Sessions(ctx, "sb1"); err != nil {
		t.Fatalf("sessions after reconnect: %v", err)
	}
	// Studio dropped that session itself: no OnDisconnect.
	select {
	case id := <-dropped:
		t.Fatalf("OnDisconnect(%q) after Studio's Disconnect", id)
	default:
	}
}

// TestHubCalls checks that a guest's calls reach OnCall with the sandbox of the socket,
// whatever the payload claims, and that oversized calls are refused.
func TestHubCalls(t *testing.T) {
	dir, _ := os.MkdirTemp("", "hub")
	defer os.RemoveAll(dir)
	h := NewHub(slog.New(slog.NewTextHandler(io.Discard, nil)))
	type got struct{ id, method, params string }
	calls := make(chan got, 4)
	h.OnCall = func(_ context.Context, id, method string, params json.RawMessage) (any, error) {
		calls <- got{id, method, string(params)}
		if method == "fail" {
			return nil, errors.New("nope")
		}
		if method == "panic" {
			panic("a handler's bug")
		}
		return map[string]string{"ok": id}, nil
	}
	sock := filepath.Join(dir, "a.sock")
	if err := h.Listen("sbx-a", sock); err != nil {
		t.Fatal(err)
	}
	defer h.Close("sbx-a")
	sess := fakeGuest(t, sock, nil)
	defer sess.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := h.WaitConnected(ctx, "sbx-a"); err != nil {
		t.Fatal(err)
	}
	call := func(c any) agentproto.CallReply {
		st, err := sess.Open()
		if err != nil {
			t.Fatal(err)
		}
		defer st.Close()
		if err := agentproto.WriteJSONLine(st, agentproto.Header{Kind: agentproto.KindCall}); err != nil {
			t.Fatal(err)
		}
		if err := agentproto.WriteJSONLine(st, c); err != nil {
			t.Fatal(err)
		}
		var r agentproto.CallReply
		if err := agentproto.ReadJSONLine(bufio.NewReader(st), &r); err != nil {
			t.Fatal(err)
		}
		return r
	}
	r := call(agentproto.Call{Method: "hook", Params: json.RawMessage(`{"sandbox":"sbx-b","teammate":"other"}`)})
	if r.Error != "" || string(r.Result) != `{"ok":"sbx-a"}` {
		t.Fatalf("reply: %+v", r)
	}
	if g := <-calls; g.id != "sbx-a" || g.method != "hook" {
		t.Fatalf("call: %+v", g)
	}
	if r := call(agentproto.Call{Method: "fail"}); r.Error != "nope" {
		t.Fatalf("error reply: %+v", r)
	}
	<-calls
	// A handler that panics answers an error; Studio keeps running and answers the next call.
	if r := call(agentproto.Call{Method: "panic"}); r.Error != "the call failed in Studio" {
		t.Fatalf("panic reply: %+v", r)
	}
	<-calls
	if r := call(agentproto.Call{Method: "hook"}); r.Error != "" {
		t.Fatalf("after a panic: %+v", r)
	}
	<-calls
	big := agentproto.Call{Method: "hook", Params: json.RawMessage(`"` + strings.Repeat("x", agentproto.MaxCallLine) + `"`)}
	if r := call(big); r.Error == "" {
		t.Fatal("oversized call accepted")
	}
	select {
	case g := <-calls:
		t.Fatalf("oversized call reached OnCall: %s", g.method)
	default:
	}
}

// Calls that wait on the user, as many as the guest may have, leave room for the calls that
// answer at once; one more waits for a slot of its own kind.
func TestHeldCallsLeaveRoomForOthers(t *testing.T) {
	h := NewHub(slog.New(slog.NewTextHandler(io.Discard, nil)))
	waiting := make(chan string, 2*maxHeldCalls)
	answer := make(chan struct{})
	h.OnCall = func(ctx context.Context, _, method string, _ json.RawMessage) (any, error) {
		if heldCall(method) {
			waiting <- method
			select {
			case <-answer:
			case <-ctx.Done():
			}
		}
		return method, nil
	}
	sock := filepath.Join(t.TempDir(), "a.sock")
	if err := h.Listen("sbx-a", sock); err != nil {
		t.Fatal(err)
	}
	defer h.Close("sbx-a")
	sess := fakeGuest(t, sock, nil)
	defer sess.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := h.WaitConnected(ctx, "sbx-a"); err != nil {
		t.Fatal(err)
	}
	call := func(method string) <-chan agentproto.CallReply {
		replies := make(chan agentproto.CallReply, 1)
		st, err := sess.Open()
		if err != nil {
			t.Fatal(err)
		}
		go func() {
			defer st.Close()
			var r agentproto.CallReply
			if agentproto.WriteJSONLine(st, agentproto.Header{Kind: agentproto.KindCall}) != nil ||
				agentproto.WriteJSONLine(st, agentproto.Call{Method: method}) != nil ||
				agentproto.ReadJSONLine(bufio.NewReader(st), &r) != nil {
				r.Error = "no reply"
			}
			replies <- r
		}()
		return replies
	}
	var held []<-chan agentproto.CallReply
	for i := range maxHeldCalls {
		method := agentproto.MethodCredential
		if i%2 == 1 {
			method = agentproto.MethodBrowserOpen
		}
		held = append(held, call(method))
	}
	for range maxHeldCalls {
		select {
		case <-waiting:
		case <-ctx.Done():
			t.Fatal("the held calls didn't all reach Studio")
		}
	}
	select {
	case r := <-call("hook"):
		if r.Error != "" || string(r.Result) != `"hook"` {
			t.Fatalf("hook reply %+v", r)
		}
	case <-ctx.Done():
		t.Fatal("a hook waited behind calls that wait on the user")
	}
	extra := call(agentproto.MethodCredential)
	select {
	case m := <-waiting:
		t.Fatalf("a %s call ran beyond the held calls' slots", m)
	case <-time.After(100 * time.Millisecond):
	}
	close(answer)
	for _, r := range append(held, extra) {
		select {
		case got := <-r:
			if got.Error != "" {
				t.Fatalf("held call: %+v", got)
			}
		case <-ctx.Done():
			t.Fatal("a held call was never answered")
		}
	}
}

func TestOpenACP(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "s.sock")
	h := NewHub(slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err := h.Listen("sb1", path); err != nil {
		t.Fatal(err)
	}
	defer h.Close("sb1")
	g := fakeGuest(t, path, make(chan agentproto.Config, 1))
	defer g.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := h.WaitConnected(ctx, "sb1"); err != nil {
		t.Fatal(err)
	}

	_, err := h.OpenACP(ctx, "sb1", agentproto.StartACP{Chat: "c1", Harness: "missing", Command: []string{"x"}})
	var he HarnessError
	if !errors.As(err, &he) {
		t.Fatalf("missing adapter: %v", err)
	}
	rwc, err := h.OpenACP(ctx, "sb1", agentproto.StartACP{Chat: "c1", Harness: "opencode", Command: []string{"opencode", "acp"}})
	if err != nil {
		t.Fatal(err)
	}
	defer rwc.Close()
	br := bufio.NewReader(rwc)
	if line, _ := br.ReadString('\n'); line != `{"hello":"c1"}`+"\n" {
		t.Fatalf("first line = %q", line)
	}
	if _, err := io.WriteString(rwc, "echo\n"); err != nil {
		t.Fatal(err)
	}
	if line, _ := br.ReadString('\n'); line != "echo\n" {
		t.Fatalf("echo = %q", line)
	}
}

// TestHubHelloLimits checks that a connection that never finishes its hello can't hold
// Studio's memory or the sandbox's socket: a hello line past its limit, one never sent and
// connections past the waiting limit are closed, and the real agent still connects.
func TestHubHelloLimits(t *testing.T) {
	old := helloTimeout
	helloTimeout = 1500 * time.Millisecond
	t.Cleanup(func() { helloTimeout = old })

	dir, err := os.MkdirTemp("", "hub")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	path := filepath.Join(dir, "s.sock")
	h := NewHub(slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err := h.Listen("sb1", path); err != nil {
		t.Fatal(err)
	}
	defer h.Close("sb1")

	closedWithin := func(t *testing.T, sess *yamux.Session, d time.Duration, what string) {
		t.Helper()
		late := time.After(d)
		for {
			select {
			case <-sess.CloseChan():
				return
			case <-late:
				t.Fatalf("%s: the hub kept the connection open past %s", what, d)
			case <-time.After(100 * time.Millisecond):
				// Windows may not tell a pending read (hangUpHeard), but fails a write.
				if runtime.GOOS == "windows" {
					go func() { _, _ = sess.Ping() }()
				}
			}
		}
	}
	dialSession := func(t *testing.T) *yamux.Session {
		t.Helper()
		nc, err := Dial(context.Background(), path)
		if err != nil {
			t.Fatal(err)
		}
		sess, err := yamux.Client(hangUpConn{nc}, nil)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { sess.Close() })
		return sess
	}

	t.Run("a line past the limit", func(t *testing.T) {
		sess := dialSession(t)
		st, err := sess.Open()
		if err != nil {
			t.Fatal(err)
		}
		// No newline: an unlimited reader would keep reading what the guest sends.
		go func() { _, _ = st.Write([]byte(`{"kind":"` + strings.Repeat("x", 3*maxHelloLine))) }()
		closedWithin(t, sess, helloTimeout+time.Second, "oversized hello")
	})

	t.Run("a hello never sent", func(t *testing.T) {
		sess := dialSession(t)
		if _, err := sess.Open(); err != nil {
			t.Fatal(err)
		}
		closedWithin(t, sess, helloTimeout+time.Second, "silent hello stream")
	})

	t.Run("more waiting than allowed", func(t *testing.T) {
		for range maxPendingHellos {
			dialSession(t) // opens nothing, so each waits for its hello
		}
		start := time.Now()
		extra := dialSession(t)
		closedWithin(t, extra, helloTimeout/2, "a connection past the waiting limit")
		if time.Since(start) >= helloTimeout {
			t.Fatal("the extra connection waited for its hello instead of being closed at once")
		}
	})

	// Once those waited out their time, the agent connects as usual.
	time.Sleep(helloTimeout + 200*time.Millisecond)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	g := fakeGuest(t, path, make(chan agentproto.Config, 1))
	defer g.Close()
	if err := h.WaitConnected(ctx, "sb1"); err != nil {
		t.Fatalf("the agent couldn't connect after the bad connections: %v", err)
	}
}

// homeFilesGuest is a guest agent of version v that only writes home files: it sends each
// request's files to got and accepts them, or, as a guest from before comments, refuses a
// request with a commented block whole.
func homeFilesGuest(t *testing.T, path, v string, comments bool, got chan<- []agentproto.HomeFile) {
	t.Helper()
	nc, err := Dial(context.Background(), path)
	if err != nil {
		t.Fatal(err)
	}
	sess, err := yamux.Client(hangUpConn{nc}, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { sess.Close() })
	st, err := sess.Open()
	if err != nil {
		t.Fatal(err)
	}
	_ = agentproto.WriteJSONLine(st, agentproto.Header{Kind: agentproto.KindHello})
	_ = agentproto.WriteJSONLine(st, agentproto.Hello{Version: v, Arch: "amd64"})
	st.Close()
	go func() {
		for {
			st, err := sess.Accept()
			if err != nil {
				return
			}
			go func() {
				defer st.Close()
				br := bufio.NewReader(st)
				var h agentproto.Header
				var req agentproto.HomeFiles
				if agentproto.ReadJSONLine(br, &h) != nil || h.Kind != agentproto.KindHomeFiles || agentproto.ReadJSONLine(br, &req) != nil {
					return
				}
				got <- req.Files
				for _, f := range req.Files {
					if f.Comment != "" && !comments {
						_ = agentproto.WriteJSONLine(st, agentproto.Error{Error: f.Path + ": a managed block must start and end with its markers"})
						return
					}
				}
				_ = agentproto.WriteJSONLine(st, struct{}{})
			}()
		}
	}()
}

// A guest of another version than the host gets the files it can take, and the blocks marked
// EmptyElsewhere empty, on their own: an agent of the version before keeps no commit signing
// it may no longer match, and a guest from before comments refuses only those.
func TestWriteHomeFilesOtherVersion(t *testing.T) {
	old := version.Version
	t.Cleanup(func() { version.Version = old })
	version.Version = "v1.1.0"

	block := func(body string) string {
		return "# " + agentproto.BlockBegin + "\n" + body + "# " + agentproto.BlockEnd + "\n"
	}
	plain := agentproto.HomeFile{Path: ".config/git/config", Content: "[user]\n", Mode: 0o644}
	keys := agentproto.HomeFile{Path: ".claude.json", Content: "{}", Mode: 0o600, Keys: true}
	gitBlock := agentproto.HomeFile{Path: ".gitconfig", Content: block("[user]\n"), Mode: 0o644, Block: true, Comment: "# "}
	signing := agentproto.HomeFile{Path: ".config/git/studio-signing", Content: block("[commit]\n\tgpgsign = true\n"),
		Mode: 0o644, Block: true, Comment: "# ", EmptyElsewhere: true}
	files := []agentproto.HomeFile{plain, keys, gitBlock, signing}
	emptied := signing
	emptied.Content = block("")

	for _, tc := range []struct {
		name     string
		version  string
		comments bool
		want     [][]agentproto.HomeFile
	}{
		{"the version before", "v1.0.0", true, [][]agentproto.HomeFile{{plain}, {emptied}}},
		{"a guest from before comments", "v0.12.0", false, [][]agentproto.HomeFile{{plain}, {emptied}}},
		{"the host's version", "v1.1.0", true, [][]agentproto.HomeFile{files}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir, err := os.MkdirTemp("", "hub") // short: a socket's path has a limit
			if err != nil {
				t.Fatal(err)
			}
			defer os.RemoveAll(dir)
			path := filepath.Join(dir, "s.sock")
			h := NewHub(slog.New(slog.NewTextHandler(io.Discard, nil)))
			if err := h.Listen("sb1", path); err != nil {
				t.Fatal(err)
			}
			defer h.Close("sb1")
			got := make(chan []agentproto.HomeFile, 4)
			homeFilesGuest(t, path, tc.version, tc.comments, got)
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			if err := h.WaitConnected(ctx, "sb1"); err != nil {
				t.Fatal(err)
			}
			if err := h.WriteHomeFiles(ctx, "sb1", files); err != nil {
				t.Fatalf("WriteHomeFiles: %v", err)
			}
			close(got)
			var requests [][]agentproto.HomeFile
			for r := range got {
				requests = append(requests, r)
			}
			// What the guest got, as JSON: EmptyElsewhere stays on the host.
			want, _ := json.Marshal(tc.want)
			if have, _ := json.Marshal(requests); string(have) != string(want) {
				t.Fatalf("the guest got\n%s\nwant\n%s", have, want)
			}
		})
	}
}
