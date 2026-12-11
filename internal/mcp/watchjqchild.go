package mcp

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"runtime"
	"runtime/debug"
	"runtime/metrics"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/lukaskoebe/sandbox-studio/internal/childproc"
)

// A watch's --select and --until run in a process of their own: Studio's binary again, with
// JQChildCommand, an empty environment, the answer on stdin and the verdict on stdout. jq can
// allocate gigabytes in one step ("x" * 2e9, setpath([1e8]; 1), big numbers multiplied), and a
// watch lives in the database, so in Studio's process one such condition would end Studio on
// every start. The child runs with a watchdog that ends it once its Go runtime has mapped more
// than jqChildMem, two threads for Go code so the watchdog runs while jq works, and no garbage
// collector: a collection stops the world until jq's goroutine stops, which in a long copy
// held the watchdog off for over a second (a gigabyte and more). On Linux the child also has
// the first place in the OOM killer's line and an address space limit; on Windows Studio puts
// it in a job object with a memory limit; on macOS the watchdog is all. Studio runs one at a
// time.
//
// Starting the binary can take a while on a busy host, so its time to start (jqSpawn) and its
// time to judge (jqTimeout) are apart: the child says it is ready once it read its input, with
// the version of this protocol, and the judging's second starts then.

// JQChildCommand is the hidden command of Studio's binary that runs a watch's condition
// (RunJQChild).
const JQChildCommand = "__mcp-watch-jq"

const (
	// jqProtocol is the version of what the child and Studio say to each other. A child
	// that says another is a binary replaced on disk since Studio started.
	jqProtocol = 1
	// jqReadyPrefix starts the line the child writes once it read its input: then the
	// version.
	jqReadyPrefix = "studio-jq "
	// jqChildMem is the memory past which the child's watchdog ends it: all its Go runtime
	// mapped, garbage included, which counts a large allocation once it is mapped, before its
	// pages are touched (the heap's own count can lag it by a second).
	jqChildMem = 256 << 20
	// jqChildSpace is the memory the child may take: on Linux the address space past what
	// it has mapped at its start (RLIMIT_AS), on Windows its job object's limit.
	jqChildSpace = 512 << 20
	// jqExitMemory is the child's exit code when its watchdog ended it, jqExitTime when its
	// own clock did.
	jqExitMemory = 3
	jqExitTime   = 4
	// jqChildGrace is how long past jqTimeout the child ends itself, jqKillGrace when Studio
	// ends it.
	jqChildGrace = 100 * time.Millisecond
	jqKillGrace  = 500 * time.Millisecond
	// maxJQIn and maxJQReply bound what goes in and comes out: a tool's answer is at most
	// MaxResult, the verdict a hash and maxWatchResult.
	maxJQIn    = 4 << 20
	maxJQReply = 256 << 10
)

// jqSpawn is how long the child has to start and read its input (tests shorten it).
var jqSpawn = 5 * time.Second

// What becomes of a condition whose process didn't judge it.
var (
	// errJQMemory is a condition its process ended for the memory it took.
	errJQMemory = errors.New("the condition used too much memory")
	// errJQTime is a condition that ran longer than its second.
	errJQTime = fmt.Errorf("it ran longer than %s", jqTimeout)
	// errJQNotReady is a process that didn't read its input within jqSpawn: a busy host. The
	// round doesn't count, and the next tries again.
	errJQNotReady = errors.New("its process didn't start in time")
)

// What the agent reads when the child can't run.
const (
	jqCantCheck = "Studio can't check conditions on this install"
	jqUpdated   = "Studio was updated on disk; restart it to check conditions"
)

// jqFault is a child that can't run at all: what the agent reads, and for Studio's log the
// details, which may name the host's paths.
type jqFault struct {
	msg, detail string
}

func (f *jqFault) Error() string { return f.msg }

// jqExe is the binary that runs conditions (UseJQChild).
var jqExe atomic.Pointer[string]

// UseJQChild has watches run their conditions with path, Studio's own binary, which must call
// RunJQChild for JQChildCommand. Without it, a watch with --select or --until is refused.
func UseJQChild(path string) {
	jqExe.Store(&path)
}

// jqSlot lets one condition run at a time, across Studio.
var jqSlot = make(chan struct{}, 1)

// jqRequest is what the child reads: the protocol's version, the expressions and the answer.
type jqRequest struct {
	V      int             `json:"v"`
	Select string          `json:"select,omitempty"`
	Until  string          `json:"until,omitempty"`
	Input  json.RawMessage `json:"input"`
}

// jqReply is the child's verdict: the selected value's hash, to compare, and as the news shows
// it; whether --until held; or what went wrong.
type jqReply struct {
	Key   string `json:"key"`
	Shown string `json:"shown"`
	Fired bool   `json:"fired,omitempty"`
	Error string `json:"error,omitempty"`
}

// evalJQ runs a condition in a child process and returns its verdict. Besides the
// condition's own errors, it fails with errJQNotReady, a *jqFault, errJQMemory or errJQTime.
func evalJQ(ctx context.Context, req jqRequest) (jqReply, error) {
	exe := jqExe.Load()
	if exe == nil {
		return jqReply{}, &jqFault{msg: jqCantCheck, detail: "no binary to run conditions with (UseJQChild)"}
	}
	req.V = jqProtocol
	in, err := json.Marshal(req)
	if err != nil {
		return jqReply{}, err
	}
	select {
	case jqSlot <- struct{}{}:
	case <-ctx.Done():
		return jqReply{}, ctx.Err()
	}
	defer func() { <-jqSlot }()
	return runJQChild(ctx, *exe, in)
}

func runJQChild(ctx context.Context, exe string, in []byte) (jqReply, error) {
	cmd := exec.Command(exe, JQChildCommand)
	cmd.Env = []string{} // none of Studio's: nil would pass them all
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return jqReply{}, err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return jqReply{}, err
	}
	errOut := &cappedBuffer{max: 4 << 10}
	cmd.Stderr = errOut
	cmd.WaitDelay = 200 * time.Millisecond
	childproc.Tie(cmd)
	if err := cmd.Start(); err != nil {
		return jqReply{}, &jqFault{msg: jqCantCheck, detail: fmt.Sprintf("starting %s: %v", exe, err)}
	}
	// Confined before it reads its input, so before it runs any of it.
	release, err := childproc.Contain(cmd, jqChildSpace)
	if err != nil {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		return jqReply{}, &jqFault{msg: jqCantCheck, detail: fmt.Sprintf("limiting its memory: %v", err)}
	}
	defer release()
	go func() {
		_, _ = stdin.Write(in)
		_ = stdin.Close()
	}()
	ready := make(chan string, 1) // the child's ready line, or "" when it ended without one
	done := make(chan struct{})   // its stdout closed: it ended
	out := &cappedBuffer{max: maxJQReply}
	go func() {
		defer close(done)
		br := bufio.NewReaderSize(stdout, 64)
		line, err := br.ReadSlice('\n')
		if err != nil {
			ready <- ""
			_, _ = io.Copy(io.Discard, br)
			return
		}
		ready <- string(line)
		_, _ = io.Copy(out, br)
	}()
	end := func() error {
		// Wait closes the pipe, also if a process the child started holds it open.
		_ = cmd.Process.Kill()
		err := cmd.Wait()
		<-done
		return err
	}
	spawn := time.NewTimer(jqSpawn)
	defer spawn.Stop()
	var line string
	select {
	case line = <-ready:
	case <-spawn.C:
		_ = end()
		return jqReply{}, errJQNotReady
	case <-ctx.Done():
		_ = end()
		return jqReply{}, ctx.Err()
	}
	if line == "" {
		err := end()
		return jqReply{}, &jqFault{msg: jqCantCheck, detail: fmt.Sprintf("%s ended before it read its input: %v: %s", exe, err, childCause(errOut.String()))}
	}
	if v, ok := strings.CutPrefix(strings.TrimSpace(line), jqReadyPrefix); !ok || v != strconv.Itoa(jqProtocol) {
		_ = end()
		return jqReply{}, &jqFault{msg: jqUpdated, detail: fmt.Sprintf("%s answered %q, Studio speaks version %d", exe, strings.TrimSpace(line), jqProtocol)}
	}
	judging := time.NewTimer(jqTimeout + jqKillGrace)
	defer judging.Stop()
	select {
	case <-done:
	case <-judging.C:
		_ = end()
		return jqReply{}, errJQTime
	case <-ctx.Done():
		_ = end()
		return jqReply{}, ctx.Err()
	}
	if err := cmd.Wait(); err != nil {
		return jqReply{}, childFailed(err, errOut.String())
	}
	var r jqReply
	if err := json.Unmarshal(out.Bytes(), &r); err != nil {
		return jqReply{}, fmt.Errorf("its process answered oddly: %v", err)
	}
	if r.Error != "" {
		return r, errors.New(r.Error)
	}
	return r, nil
}

// childFailed is what a child that exited with err after it was ready means, its stderr
// errOut.
func childFailed(err error, errOut string) error {
	var exit *exec.ExitError
	code := -2
	if errors.As(err, &exit) {
		code = exit.ExitCode()
	}
	switch {
	case code == jqExitMemory, strings.Contains(errOut, "out of memory"), strings.Contains(errOut, "cannot allocate memory"),
		code == -1: // killed by a signal Studio didn't send: the OOM killer
		return errJQMemory
	case code == jqExitTime:
		return errJQTime
	}
	msg := childCause(errOut)
	if msg == "" {
		msg = err.Error()
	}
	return fmt.Errorf("its process failed: %s", msg)
}

// childCause is the first line of a child's stderr that says what went wrong: not the log
// lines that packages of Studio's binary write as they start (JSON), nor a stack's.
func childCause(errOut string) string {
	for line := range strings.Lines(errOut) {
		line = strings.TrimSpace(line)
		if line == "" || (strings.HasPrefix(line, "{") && json.Valid([]byte(line))) {
			continue
		}
		if len(line) > 200 {
			line = line[:200]
		}
		return line
	}
	return ""
}

// cappedBuffer keeps the first max bytes written to it and drops the rest.
type cappedBuffer struct {
	bytes.Buffer
	max int
}

func (b *cappedBuffer) Write(p []byte) (int, error) {
	if room := b.max - b.Len(); room > 0 {
		b.Buffer.Write(p[:min(len(p), room)])
	}
	return len(p), nil
}

// jqHealth is what Studio learned of the child: that it answered, or why it can't run. It
// holds for the binary it learned it of; another one set since starts afresh.
var jqHealth struct {
	mu    sync.Mutex
	exe   *string
	ok    bool
	fault *jqFault
}

// jqLearned forgets what jqHealth learned of another binary than the one set now. Called with
// jqHealth.mu held.
func jqLearned() {
	if exe := jqExe.Load(); jqHealth.exe != exe {
		jqHealth.exe, jqHealth.ok, jqHealth.fault = exe, false, nil
	}
}

// jqUsable says whether conditions can run, from a trial once (cached): nil, or a *jqFault
// for the agent. A child that only was slow to start counts as usable.
func jqUsable(ctx context.Context) error {
	jqHealth.mu.Lock()
	defer jqHealth.mu.Unlock()
	jqLearned()
	if jqHealth.fault != nil {
		return jqHealth.fault
	}
	if jqHealth.ok {
		return nil
	}
	r, err := evalJQ(ctx, jqRequest{Until: "true", Input: json.RawMessage("1")})
	var f *jqFault
	switch {
	case err == nil && r.Fired:
		jqHealth.ok = true
		return nil
	case errors.Is(err, errJQNotReady), ctx.Err() != nil:
		return nil
	case errors.As(err, &f):
	case err == nil:
		f = &jqFault{msg: jqCantCheck, detail: "its trial condition didn't hold"}
	default:
		f = &jqFault{msg: jqCantCheck, detail: "its trial condition failed: " + err.Error()}
	}
	jqHealth.fault = f
	return f
}

// jqBroke records that the child can't run any more, such as after its binary was replaced:
// new watches with conditions are refused from then.
func jqBroke(f *jqFault) {
	jqHealth.mu.Lock()
	defer jqHealth.mu.Unlock()
	jqLearned()
	jqHealth.ok, jqHealth.fault = false, f
}

// RunJQChild is the child's side of evalJQ, for JQChildCommand: it reads a jqRequest on in,
// says it is ready, runs it, and writes a jqReply on out. Its exit code is 0 with a reply,
// jqExitMemory when it took more than jqChildMem, jqExitTime when it ran out of time.
func RunJQChild(in io.Reader, out io.Writer) int {
	// Two threads for Go code: one for jq, one for the watchdog and the clock, which a
	// long copy on the only one would hold off. No garbage collector, whose stops of the
	// world would too: the child lives for a second.
	runtime.GOMAXPROCS(2)
	debug.SetGCPercent(-1)
	limitJQChild(jqChildSpace)
	go watchJQMemory(jqChildMem)
	life := time.AfterFunc(jqSpawn, func() { os.Exit(jqExitTime) })
	var req jqRequest
	read := json.NewDecoder(io.LimitReader(in, maxJQIn)).Decode(&req)
	if _, err := fmt.Fprintf(out, "%s%d\n", jqReadyPrefix, jqProtocol); err != nil {
		return 1
	}
	life.Reset(jqTimeout + jqChildGrace)
	ctx, cancel := context.WithTimeout(context.Background(), jqTimeout)
	defer cancel()
	var r jqReply
	switch {
	case read != nil:
		r = jqReply{Error: fmt.Sprintf("reading the answer: %v", read)}
	case req.V != jqProtocol:
		r = jqReply{Error: jqUpdated}
	default:
		r = judgeRequest(ctx, req)
	}
	if jqMapped() > jqChildMem {
		// Faster than the watchdog looks: a large allocation it didn't touch, which cost
		// little, but the limit is the same however fast.
		return jqExitMemory
	}
	if err := json.NewEncoder(out).Encode(r); err != nil {
		return 1
	}
	return 0
}

func judgeRequest(ctx context.Context, req jqRequest) jqReply {
	c, err := compileCondition(req.Select, req.Until)
	if err != nil {
		return jqReply{Error: err.Error()}
	}
	v, err := decodeJQ(req.Input)
	if err != nil {
		return jqReply{Error: fmt.Sprintf("reading the answer: %v", err)}
	}
	d, err := c.judge(ctx, v)
	if err != nil {
		return jqReply{Error: err.Error()}
	}
	return jqReply{Key: hashKey(d.key), Shown: cut(shown(d.value)), Fired: d.fired}
}

// watchJQMemory ends the process once its Go runtime mapped more than limit, every 5 ms. A
// large allocation shows there at once, before its pages are touched.
func watchJQMemory(limit uint64) {
	for {
		if jqMapped() > limit {
			os.Exit(jqExitMemory)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// jqMapped is the memory the process's Go runtime mapped, garbage and free spans included.
func jqMapped() uint64 {
	s := []metrics.Sample{{Name: "/memory/classes/total:bytes"}}
	metrics.Read(s)
	if s[0].Value.Kind() != metrics.KindUint64 {
		return 0
	}
	return s[0].Value.Uint64()
}

// UseOwnJQChild has watches run their conditions with the binary of this process, which must
// call RunJQChild for JQChildCommand.
func UseOwnJQChild() error {
	path, err := childproc.Self()
	if err != nil {
		return err
	}
	UseJQChild(path)
	return nil
}
