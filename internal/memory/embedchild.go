package memory

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/lukaskoebe/sandbox-studio/internal/childproc"
)

// The embedding model runs in a process of its own: Studio's binary again, with
// EmbedChildCommand. llama.cpp is native code, and a fault in it (on Windows CI the test
// that embeds with it ended its process without a word, about once in 15 runs) would end
// whatever process it runs in. In the child it costs one embedding and a restart.
//
// Studio downloads the assets (Assets.Ensure) and starts the child with the library directory
// and the model's path. The child says hello with the version of this protocol at once, so a
// binary replaced on disk since Studio started is told apart, then loads the model and says
// so (its dimensions) or why it can't. Then it embeds one newline-delimited JSON request at a
// time ({id, kind, title, text} → {id, vector | error}) until its stdin closes. Starting
// (embedSpawn), loading (embedLoad) and each embedding (embedTimeout) have their own times.
//
// A child that ends or doesn't answer fails the embedding in flight; the memory worker retries
// it a minute later, and search falls back to keywords. The next embedding starts a new child,
// after a backoff that grows with each crash. After crashLimit crashes within crashWindow,
// Llama is Unavailable until Studio restarts, and doctor says so. A text that ends the child
// a second time is the cause, not the child: those crashes don't count, and the embedding
// fails with errInputCrashes, so the worker leaves that chunk to keyword search. Each crash is logged with
// the child's exit status and the end of its stderr, where llama.cpp writes its errors.
//
// The model is loaded in the child alone: Studio's own process holds none of it. A child that
// embedded nothing for embedIdle is ended, which frees its memory; the next embedding starts
// one again, which takes a second or two. After a long text the child gives back what that
// took (llamaModel.trim).
//
// A host short of memory may end the child, as its out-of-memory killer does. That is no
// crash: it counts neither toward crashLimit nor against the text it was embedding. A child
// found gone before an embedding is just started again.

// EmbedChildCommand is the hidden command of Studio's binary that runs the embedding model
// (RunEmbedChild). Its arguments are the llama.cpp library directory and the model's path.
const EmbedChildCommand = "__memory-embed"

const (
	// embedProtocol is the version of what the child and Studio say to each other.
	embedProtocol = 1
	// embedHelloPrefix starts the child's first line: then the version.
	embedHelloPrefix = "studio-embed "
	// crashLimit crashes within crashWindow make Llama Unavailable.
	crashLimit  = 5
	crashWindow = 10 * time.Minute
	// maxEmbedLine bounds a line the child writes: a vector of embeddinggemma's 768
	// dimensions is about 10 KB.
	maxEmbedLine = 4 << 20
)

// Times the child has (tests shorten them).
var (
	// embedSpawn is how long the child has to say hello: a busy host.
	embedSpawn = 15 * time.Second
	// embedLoad is how long it has after that to load the model.
	embedLoad = 3 * time.Minute
	// embedTimeout is how long one embedding may take, counted from when it was sent.
	embedTimeout = 2 * time.Minute
	// restartBackoff is the wait before a child is started again after its first crash;
	// it doubles with each crash within crashWindow, up to maxBackoff.
	restartBackoff = time.Second
	maxBackoff     = 30 * time.Second
	// embedIdle is how long a child stays without an embedding.
	embedIdle = 5 * time.Minute
)

// errEmbedNotReady is a child that didn't say hello within embedSpawn. It isn't a crash.
var errEmbedNotReady = errors.New("the embedding process didn't start in time")

// errInputCrashes is a text that ended the child, by a crash or a hang, twice.
var errInputCrashes = errors.New("this text ends the embedding process")

// errTooHeavyNow is a text whose child the host ended killedLimit times: its memory doesn't last for
// that text now. Later it may, so unlike errInputCrashes it isn't the text's fault for good.
var errTooHeavyNow = errors.New("the host's memory doesn't last for this text")

const killedLimit = 2

// maxSuspects bounds the texts remembered for having ended a child once.
const maxSuspects = 1024

// embedLoaded is the child's second line.
type embedLoaded struct {
	Dims        int    `json:"dims,omitempty"`
	Error       string `json:"error,omitempty"`
	Fix         string `json:"fix,omitempty"`
	Unavailable bool   `json:"unavailable,omitempty"`
}

type embedRequest struct {
	ID    uint64 `json:"id"`
	Kind  string `json:"kind"` // "document" or "query"
	Title string `json:"title,omitempty"`
	Text  string `json:"text"`
}

type embedReply struct {
	ID     uint64    `json:"id"`
	Vector []float32 `json:"vector,omitempty"`
	Error  string    `json:"error,omitempty"`
}

// RunEmbedChild is the child's side, for EmbedChildCommand with args the library directory
// and the model's path: it says hello, loads the model, and embeds the requests on in until
// in ends. llama.cpp's errors go to stderr.
func RunEmbedChild(in io.Reader, out io.Writer, args []string) int {
	w := bufio.NewWriter(out)
	say := func(v any) bool {
		b, err := json.Marshal(v)
		if err != nil {
			return false
		}
		_, _ = w.Write(append(b, '\n'))
		return w.Flush() == nil
	}
	if _, err := fmt.Fprintf(w, "%s%d\n", embedHelloPrefix, embedProtocol); err != nil || w.Flush() != nil {
		return 1
	}
	if len(args) != 2 {
		say(embedLoaded{Error: fmt.Sprintf("want the library directory and the model's path, got %d arguments", len(args))})
		return 2
	}
	m, err := loadLlama(args[0], args[1], os.Stderr)
	if err != nil {
		var u Unavailable
		if errors.As(err, &u) {
			say(embedLoaded{Error: u.Err.Error(), Fix: u.Fix, Unavailable: true})
		} else {
			say(embedLoaded{Error: err.Error()})
		}
		return 1
	}
	defer m.close()
	if !say(embedLoaded{Dims: int(m.dims)}) {
		return 1
	}
	dec := json.NewDecoder(in)
	for {
		var req embedRequest
		if err := dec.Decode(&req); err != nil {
			if errors.Is(err, io.EOF) {
				return 0 // Studio closed it, or ended
			}
			fmt.Fprintf(os.Stderr, "reading a request: %v\n", err)
			return 1
		}
		r := embedReply{ID: req.ID}
		var prompt string
		limit := nCtx
		switch req.Kind {
		case "document":
			prompt = documentPrompt(req.Title, req.Text)
		case "query":
			prompt, limit = queryPrompt(req.Text), maxQueryTokens
		default:
			r.Error = fmt.Sprintf("unknown kind %q", req.Kind)
		}
		if r.Error == "" {
			if v, err := m.embed(prompt, limit); err != nil {
				r.Error = err.Error()
			} else {
				r.Vector = v
			}
		}
		if !say(r) {
			return 1
		}
		if err := m.trim(); err != nil { // after the answer, which needn't wait for it
			fmt.Fprintf(os.Stderr, "a new context: %v\n", err)
			return 1
		}
	}
}

// Llama embeds with embeddinggemma-300m through llama.cpp, in a child process it supervises
// (RunEmbedChild). Nothing is downloaded or started until the first Prepare.
type Llama struct {
	Assets Assets
	// Log gets the child's crashes; nil discards them.
	Log *slog.Logger
	// Exe is the binary to run the child with, which must call RunEmbedChild for
	// EmbedChildCommand; empty is this process's own.
	Exe string

	slot   chan struct{} // one request at a time; holding it guards the fields below
	once   sync.Once
	ready  atomic.Bool
	broken atomic.Pointer[error] // why it can't embed until Studio restarts

	libDir, modelPath string
	child             *embedChild
	nextID            uint64
	crashes           []crash         // within crashWindow
	suspects          map[string]bool // the keys of texts that ended a child once
	killed            map[string]int  // how often the host ended a child on a text
	notBefore         time.Time       // no new child before
	idle              *time.Timer     // ends the child embedIdle after used
	used              time.Time       // when the child was last asked or started
}

func (l *Llama) Model() string { return ModelName }

// Ready says whether Prepare succeeded and it can still embed: a child that crashed is
// started again on the next embedding.
func (l *Llama) Ready() bool { return l.ready.Load() }

// Failure is why it can't embed until Studio restarts, or nil; it is an Unavailable.
func (l *Llama) Failure() error {
	if err := l.broken.Load(); err != nil {
		return *err
	}
	return nil
}

func (l *Llama) acquire(ctx context.Context) error {
	l.once.Do(func() { l.slot = make(chan struct{}, 1) })
	select {
	case l.slot <- struct{}{}:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (l *Llama) release() { <-l.slot }

func (l *Llama) log() *slog.Logger {
	if l.Log == nil {
		return slog.New(slog.DiscardHandler)
	}
	return l.Log
}

// Prepare downloads the pinned assets if needed and starts the child, which loads the model.
func (l *Llama) Prepare(ctx context.Context) error {
	if err := l.acquire(ctx); err != nil {
		return err
	}
	defer l.release()
	if l.ready.Load() {
		return nil
	}
	if err := l.Failure(); err != nil {
		return err
	}
	libDir, modelPath, err := l.Assets.Ensure(ctx)
	var u Unavailable
	if errors.As(err, &u) {
		return l.fail(u) // no llama.cpp for this system: the worker logs it once
	}
	if err != nil {
		return err
	}
	l.libDir, l.modelPath = libDir, modelPath
	if err := l.start(ctx); err != nil {
		return err
	}
	l.ready.Store(true)
	return nil
}

// Close ends the child.
func (l *Llama) Close() {
	_ = l.acquire(context.Background())
	defer l.release()
	l.ready.Store(false)
	if l.idle != nil {
		l.idle.Stop()
	}
	if c := l.child; c != nil {
		l.child = nil
		c.close()
	}
}

// keep notes that the child is in use, and has it ended embedIdle from now unless it is used
// again. Called holding the slot.
func (l *Llama) keep() {
	l.used = time.Now()
	if l.idle == nil {
		l.idle = time.AfterFunc(embedIdle, l.unload)
	} else {
		l.idle.Reset(embedIdle)
	}
}

// unload ends a child nothing used for embedIdle. The embedder stays ready: the next embedding
// starts a child again.
func (l *Llama) unload() {
	_ = l.acquire(context.Background())
	defer l.release()
	if l.child == nil || time.Since(l.used) < embedIdle {
		return // used meanwhile, which set the timer again
	}
	c := l.child
	l.child = nil
	c.close()
	l.log().Debug("memory: ended the idle embedding process")
}

// reap forgets a child that ended since the last embedding, as when the host ran out of
// memory: no text is to blame, and the next one starts at once. Called holding the slot.
func (l *Llama) reap() {
	if l.child == nil {
		return
	}
	select {
	case <-l.child.done:
	default:
		return
	}
	c := l.child
	l.child = nil
	c.kill() // frees what it held
	l.log().Warn("memory: the embedding process ended while idle; starting it again", "status", exitStatus(c.exit), "stderr", c.errOut.tail())
}

// EmbedDocument uses embeddinggemma's document prompt.
func (l *Llama) EmbedDocument(ctx context.Context, title, text string) ([]float32, error) {
	return l.call(ctx, embedRequest{Kind: "document", Title: title, Text: text})
}

// EmbedQuery uses embeddinggemma's retrieval-query prompt.
func (l *Llama) EmbedQuery(ctx context.Context, text string) ([]float32, error) {
	return l.call(ctx, embedRequest{Kind: "query", Text: text})
}

func (l *Llama) call(ctx context.Context, req embedRequest) ([]float32, error) {
	if err := l.acquire(ctx); err != nil {
		return nil, err
	}
	defer l.release()
	if err := l.Failure(); err != nil {
		return nil, err
	}
	if !l.ready.Load() {
		return nil, errors.New("embedding model not loaded")
	}
	l.reap()
	if l.child == nil {
		if wait := time.Until(l.notBefore); wait > 0 {
			return nil, fmt.Errorf("the embedding process failed; it starts again in %s", max(wait.Round(time.Second), time.Second))
		}
		if err := l.start(ctx); err != nil {
			return nil, err
		}
	}
	c := l.child
	l.keep()
	defer func() {
		if l.child != nil {
			l.keep()
		}
	}()
	l.nextID++
	req.ID = l.nextID
	b, err := json.Marshal(req)
	if err != nil {
		return nil, err
	}
	c.send(append(b, '\n'))
	key := inputKey(req)
	timeout := time.NewTimer(embedTimeout)
	defer timeout.Stop()
	for {
		var line []byte
		select {
		case line = <-c.lines:
		case <-c.done:
			// What it wrote before it ended still counts.
			select {
			case line = <-c.lines:
			default:
				return nil, l.lost(c, "while embedding", key)
			}
		case <-timeout.C:
			return nil, l.lost(c, fmt.Sprintf("while embedding: no answer within %s", embedTimeout), key)
		case <-ctx.Done():
			// The child goes on with it; the next call skips its answer.
			return nil, ctx.Err()
		}
		var r embedReply
		if err := json.Unmarshal(line, &r); err != nil {
			return nil, l.lost(c, fmt.Sprintf("while embedding: an odd answer: %v", err), "")
		}
		if r.ID < req.ID {
			continue // an embedding whose caller gave up
		}
		if r.Error != "" {
			return nil, errors.New(r.Error)
		}
		if len(r.Vector) == 0 {
			return nil, errors.New("the embedding process returned no vector")
		}
		return r.Vector, nil
	}
}

// start starts a child and waits until it loaded the model. Called holding the slot.
func (l *Llama) start(ctx context.Context) error {
	exe := l.Exe
	if exe == "" {
		self, err := childproc.Self()
		if err != nil {
			return Unavailable{Err: fmt.Errorf("finding Studio's binary to embed with: %w", err)}
		}
		exe = self
	}
	c, err := startEmbedChild(exe, l.libDir, l.modelPath)
	if err != nil {
		l.log().Error("memory: the embedding process didn't start", "err", err)
		return l.crashed("as it started", err.Error(), "")
	}
	hello, err := c.wait(ctx, embedSpawn)
	if err != nil {
		if errors.Is(err, errEmbedNotReady) || ctx.Err() != nil {
			c.kill() // a busy host, or a caller that gave up: no crash
			return err
		}
		return l.lost(c, "as it started", "")
	}
	if v, ok := strings.CutPrefix(strings.TrimSpace(string(hello)), embedHelloPrefix); !ok || v != strconv.Itoa(embedProtocol) {
		c.kill()
		l.log().Error("memory: the embedding process speaks another protocol: Studio's binary was replaced", "exe", exe, "said", truncate(string(hello), 200))
		return l.fail(Unavailable{Err: errors.New("Studio was updated on disk, and the embedding process runs the new version"), Fix: "Restart Studio."})
	}
	line, err := c.wait(ctx, embedLoad)
	switch {
	case err == nil:
	case errors.Is(err, errEmbedNotReady):
		return l.lost(c, fmt.Sprintf("while loading the model: not loaded within %s", embedLoad), "")
	case ctx.Err() != nil:
		c.kill()
		return err
	default:
		return l.lost(c, "while loading the model", "")
	}
	var loaded embedLoaded
	if err := json.Unmarshal(line, &loaded); err != nil {
		return l.lost(c, fmt.Sprintf("while loading the model: an odd answer: %v", err), "")
	}
	if loaded.Error != "" {
		c.close()
		err := errors.New(loaded.Error)
		if loaded.Unavailable {
			return l.fail(Unavailable{Err: err, Fix: loaded.Fix})
		}
		return err
	}
	l.child = c
	l.keep()
	return nil
}

// lost ends a child that crashed or hung, logs how it ended with the end of its stderr, and
// counts it; key is the text it was embedding, or "". Called holding the slot.
func (l *Llama) lost(c *embedChild, during, key string) error {
	var status string
	if c.kill() {
		status = "ended by Studio"
	} else {
		status = exitStatus(c.exit)
	}
	if l.child == c {
		l.child = nil
	}
	if sig, ok := endedByHost(c.exit); ok && status != "ended by Studio" {
		l.notBefore = time.Now().Add(restartBackoff)
		l.log().Warn("memory: the embedding process was ended from outside, as when the host runs out of memory", "during", during, "signal", sig)
		err := fmt.Errorf("the embedding process was ended from outside %s (%s), as when the host runs out of memory; it starts again with the next embedding", during, sig)
		if key == "" {
			return err
		}
		if l.killed == nil || len(l.killed) >= maxSuspects {
			l.killed = map[string]int{}
		}
		if l.killed[key]++; l.killed[key] >= killedLimit {
			delete(l.killed, key)
			return fmt.Errorf("%w: %w", errTooHeavyNow, err)
		}
		return err
	}
	l.log().Error("memory: the embedding process failed", "during", during, "status", status, "stderr", c.errOut.tail())
	return l.crashed(during, status, key)
}

// crashed counts a crash: after crashLimit within crashWindow, Llama is Unavailable;
// before, the next child waits a backoff. The second crash on the same text (key) is that
// text's fault: it fails with errInputCrashes, and neither it nor the first counts.
func (l *Llama) crashed(during, status, key string) error {
	now := time.Now()
	if key != "" && l.suspects[key] {
		delete(l.suspects, key)
		kept := l.crashes[:0]
		for _, c := range l.crashes {
			if c.key != key {
				kept = append(kept, c)
			}
		}
		l.crashes = kept
		l.notBefore = now
		return fmt.Errorf("the embedding process failed %s (%s), the second time on this text: %w", during, status, errInputCrashes)
	}
	if key != "" {
		if l.suspects == nil || len(l.suspects) >= maxSuspects {
			l.suspects = map[string]bool{}
		}
		l.suspects[key] = true
	}
	kept := l.crashes[:0]
	for _, c := range l.crashes {
		if now.Sub(c.at) < crashWindow {
			kept = append(kept, c)
		}
	}
	l.crashes = append(kept, crash{at: now, key: key})
	n := len(l.crashes)
	if n >= crashLimit {
		return l.fail(Unavailable{
			Err: fmt.Errorf("the embedding model's process failed %d times in %s, the last %s (%s)", n, crashWindow, during, status),
			Fix: "Search uses keywords only until Studio restarts. Studio's log has what the process wrote before it crashed.",
		})
	}
	l.notBefore = now.Add(min(restartBackoff<<(n-1), maxBackoff))
	return fmt.Errorf("the embedding process failed %s (%s); it starts again with the next embedding", during, status)
}

// fail makes Llama Unavailable until Studio restarts.
func (l *Llama) fail(u Unavailable) error {
	var err error = u
	l.broken.Store(&err)
	l.ready.Store(false)
	return err
}

// endedByHost reports whether a process ended by SIGTERM or SIGKILL, which out-of-memory
// killers send and a fault of its own doesn't. Windows has no such signals.
func endedByHost(err error) (syscall.Signal, bool) {
	var exit *exec.ExitError
	if !errors.As(err, &exit) {
		return 0, false
	}
	ws, ok := exit.Sys().(syscall.WaitStatus)
	if !ok || !ws.Signaled() {
		return 0, false
	}
	sig := ws.Signal()
	return sig, sig == syscall.SIGTERM || sig == syscall.SIGKILL
}

// exitStatus says how a process ended: on Windows a crash's exit code is an NTSTATUS, such as
// 0xC0000005 for an access violation.
func exitStatus(err error) string {
	var exit *exec.ExitError
	if errors.As(err, &exit) {
		if code := exit.ExitCode(); runtime.GOOS == "windows" && (code < 0 || code > 0xFFFF) {
			return fmt.Sprintf("exit code 0x%08X", uint32(code))
		}
		return exit.String()
	}
	if err == nil {
		return "exit status 0"
	}
	return err.Error()
}

// crash is when a child ended, and the key of the text it was embedding, if any.
type crash struct {
	at  time.Time
	key string
}

// inputKey identifies what a request embeds, without keeping its text.
func inputKey(req embedRequest) string {
	h := sha256.Sum256([]byte(req.Kind + "\x00" + req.Title + "\x00" + req.Text))
	return hex.EncodeToString(h[:16])
}

// embedChild is one child process.
type embedChild struct {
	cmd     *exec.Cmd
	stdin   io.WriteCloser
	writeMu sync.Mutex
	lines   chan []byte   // the lines it wrote
	done    chan struct{} // it ended, and exit says how
	exit    error
	errOut  *tailBuffer
	free    func() // its job object, on Windows
	stop    chan struct{}
	stopped sync.Once
}

func startEmbedChild(exe, libDir, modelPath string) (*embedChild, error) {
	cmd := exec.Command(exe, EmbedChildCommand, libDir, modelPath)
	cmd.Env = childEnv()
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	c := &embedChild{cmd: cmd, stdin: stdin, lines: make(chan []byte, 16), done: make(chan struct{}),
		errOut: &tailBuffer{max: 8 << 10}, stop: make(chan struct{})}
	cmd.Stderr = c.errOut
	cmd.WaitDelay = time.Second
	childproc.Tie(cmd)
	if err := cmd.Start(); err != nil {
		return nil, fmt.Errorf("starting %s: %w", exe, err)
	}
	if c.free, err = childproc.Contain(cmd, 0); err != nil {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		return nil, err
	}
	go c.read(stdout)
	return c, nil
}

func (c *embedChild) read(stdout io.Reader) {
	defer close(c.done)
	br := bufio.NewReaderSize(stdout, 64<<10)
	for {
		line, err := readLine(br)
		if err != nil {
			break
		}
		select {
		case c.lines <- line:
		case <-c.stop:
		}
	}
	c.exit = c.cmd.Wait() // after the reads, as Wait closes the pipe
}

// readLine reads one line of at most maxEmbedLine bytes.
func readLine(br *bufio.Reader) ([]byte, error) {
	var line []byte
	for {
		part, err := br.ReadSlice('\n')
		line = append(line, part...)
		if len(line) > maxEmbedLine {
			return nil, errors.New("line too long")
		}
		if err == nil {
			return line, nil
		}
		if !errors.Is(err, bufio.ErrBufferFull) {
			return nil, err
		}
	}
}

// wait returns the child's next line, or errEmbedNotReady after d, or an error once it
// ended.
func (c *embedChild) wait(ctx context.Context, d time.Duration) ([]byte, error) {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case line := <-c.lines:
		return line, nil
	case <-c.done:
		select {
		case line := <-c.lines:
			return line, nil
		default:
			return nil, errors.New("it ended")
		}
	case <-t.C:
		return nil, errEmbedNotReady
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

// send writes a request without waiting for the child to read it: one larger than the pipe's
// buffer waits for the child to finish the one before.
func (c *embedChild) send(b []byte) {
	go func() {
		c.writeMu.Lock()
		defer c.writeMu.Unlock()
		_, _ = c.stdin.Write(b)
	}()
}

// kill ends the child and waits for it, and says whether it was still running.
func (c *embedChild) kill() bool {
	running := true
	select {
	case <-c.done:
		running = false
	default:
	}
	c.stopped.Do(func() { close(c.stop) })
	_ = c.cmd.Process.Kill()
	<-c.done
	c.free()
	return running
}

// close asks the child to end, by closing its stdin, and kills it if it doesn't soon.
func (c *embedChild) close() {
	_ = c.stdin.Close()
	select {
	case <-c.done:
	case <-time.After(2 * time.Second):
	}
	c.kill()
}

// childEnv is the child's environment: none of Studio's but what finds libraries. NixOS's
// nix-ld reads NIX_LD*, Windows finds DLLs on PATH, and Go adds SYSTEMROOT there. The
// user's cache folder (HOME on macOS, XDG_CACHE_HOME, LOCALAPPDATA on Windows) is where
// the ffi package unpacks the libffi it carries on macOS and Windows: without it, the
// child can't load libffi and panics as it starts.
func childEnv() []string {
	env := []string{}
	for _, k := range []string{"PATH", "LD_LIBRARY_PATH", "NIX_LD", "NIX_LD_LIBRARY_PATH", "DYLD_LIBRARY_PATH",
		"DYLD_FALLBACK_LIBRARY_PATH", "TMPDIR", "TMP", "TEMP", "HOME", "XDG_CACHE_HOME", "LOCALAPPDATA"} {
		if v, ok := os.LookupEnv(k); ok {
			env = append(env, k+"="+v)
		}
	}
	return env
}

// tailBuffer keeps the last max bytes written to it.
type tailBuffer struct {
	mu  sync.Mutex
	buf []byte
	max int
}

func (b *tailBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.buf = append(b.buf, p...)
	if over := len(b.buf) - b.max; over > 0 {
		b.buf = append(b.buf[:0], b.buf[over:]...)
	}
	return len(p), nil
}

func (b *tailBuffer) tail() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return strings.TrimSpace(string(b.buf))
}
