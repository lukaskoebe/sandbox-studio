package mcp

import (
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
	"strings"
	"sync/atomic"
	"time"
)

// A watch's --select and --until run in a process of their own: Studio's binary again, with
// JQChildCommand, an empty environment, the answer on stdin and the verdict on stdout. jq can
// allocate gigabytes in one step ("x" * 2e9, setpath([1e8]; 1), big numbers multiplied), and a
// watch lives in the database, so in Studio's process one such condition would end Studio on
// every start. The child runs on one thread, with a soft memory limit, a watchdog that ends it
// once its heap passes jqChildHeap, and on Linux the first place in the OOM killer's line and
// an address space limit; Studio kills it at jqTimeout and runs one at a time.

// JQChildCommand is the hidden command of Studio's binary that runs a watch's condition
// (RunJQChild).
const JQChildCommand = "__mcp-watch-jq"

const (
	// jqChildHeap is the heap past which the child's watchdog ends it, and jqChildSoft its
	// GOMEMLIMIT. A large allocation counts in the heap before its pages are touched.
	jqChildHeap = 256 << 20
	jqChildSoft = 192 << 20
	// jqChildSpace is the address space the child may map past what it has at its start
	// (RLIMIT_AS, Linux).
	jqChildSpace = 1 << 30
	// jqExitMemory is the child's exit code when its watchdog ended it.
	jqExitMemory = 3
	// jqChildLife ends a child whose parent is gone.
	jqChildLife = 3 * time.Second
	// maxJQIn and maxJQReply bound what goes in and comes out: a tool's answer is at most
	// MaxResult, the verdict a hash and maxWatchResult.
	maxJQIn    = 4 << 20
	maxJQReply = 256 << 10
)

// errJQMemory is a condition its process ended for the memory it took.
var errJQMemory = errors.New("the condition used too much memory")

// jqExe is the binary that runs conditions (UseJQChild).
var jqExe atomic.Pointer[string]

// UseJQChild has watches run their conditions with path, Studio's own binary, which must call
// RunJQChild for JQChildCommand. Without it, a watch with --select or --until fails.
func UseJQChild(path string) { jqExe.Store(&path) }

// jqSlot lets one condition run at a time, across Studio.
var jqSlot = make(chan struct{}, 1)

// jqRequest is what the child reads: the expressions and the answer.
type jqRequest struct {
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

// evalJQ runs a condition in a child process and returns its verdict.
func evalJQ(ctx context.Context, req jqRequest) (jqReply, error) {
	exe := jqExe.Load()
	if exe == nil {
		return jqReply{}, errors.New("Studio can't run --select or --until here")
	}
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
	ctx, cancel := context.WithTimeout(ctx, jqTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, *exe, JQChildCommand)
	cmd.Env = []string{} // none of Studio's: nil would pass them all
	cmd.Stdin = bytes.NewReader(in)
	out, errOut := &cappedBuffer{max: maxJQReply}, &cappedBuffer{max: 4 << 10}
	cmd.Stdout, cmd.Stderr = out, errOut
	cmd.WaitDelay = 200 * time.Millisecond
	err = cmd.Run()
	if errors.Is(ctx.Err(), context.DeadlineExceeded) {
		return jqReply{}, fmt.Errorf("it ran longer than %s", jqTimeout)
	}
	if err != nil {
		var exit *exec.ExitError
		msg := strings.TrimSpace(errOut.String())
		switch {
		case errors.As(err, &exit) && exit.ExitCode() == jqExitMemory,
			strings.Contains(msg, "out of memory"), strings.Contains(msg, "cannot allocate memory"),
			errors.As(err, &exit) && exit.ExitCode() == -1 && ctx.Err() == nil: // killed: the OOM killer
			return jqReply{}, errJQMemory
		case ctx.Err() != nil:
			return jqReply{}, ctx.Err()
		}
		if i := strings.IndexByte(msg, '\n'); i >= 0 {
			msg = msg[:i]
		}
		if msg == "" {
			msg = err.Error()
		}
		return jqReply{}, fmt.Errorf("its process failed: %s", msg)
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

// RunJQChild is the child's side of evalJQ, for JQChildCommand: it reads a jqRequest on in,
// runs it, and writes a jqReply on out. Its exit code is 0 with a reply, jqExitMemory when
// its heap grew past jqChildHeap.
func RunJQChild(in io.Reader, out io.Writer) int {
	runtime.GOMAXPROCS(1)
	debug.SetMemoryLimit(jqChildSoft)
	limitJQChild(jqChildSpace)
	go watchJQHeap(jqChildHeap)
	time.AfterFunc(jqChildLife, func() { os.Exit(4) })
	r := runJQRequest(in)
	if err := json.NewEncoder(out).Encode(r); err != nil {
		return 1
	}
	return 0
}

func runJQRequest(in io.Reader) jqReply {
	var req jqRequest
	if err := json.NewDecoder(io.LimitReader(in, maxJQIn)).Decode(&req); err != nil {
		return jqReply{Error: fmt.Sprintf("reading the answer: %v", err)}
	}
	c, err := compileCondition(req.Select, req.Until)
	if err != nil {
		return jqReply{Error: err.Error()}
	}
	v, err := decodeJQ(req.Input)
	if err != nil {
		return jqReply{Error: fmt.Sprintf("reading the answer: %v", err)}
	}
	d, err := c.judge(context.Background(), v)
	if err != nil {
		return jqReply{Error: err.Error()}
	}
	return jqReply{Key: hashKey(d.key), Shown: cut(shown(d.value)), Fired: d.fired}
}

// watchJQHeap ends the process once its heap passes limit, every 10 ms. A large allocation
// shows there at once, before its pages are touched.
func watchJQHeap(limit uint64) {
	s := []metrics.Sample{{Name: "/memory/classes/heap/objects:bytes"}}
	for {
		metrics.Read(s)
		if s[0].Value.Kind() == metrics.KindUint64 && s[0].Value.Uint64() > limit {
			os.Exit(jqExitMemory)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// UseOwnJQChild has watches run their conditions with the binary of this process, which must
// call RunJQChild for JQChildCommand.
func UseOwnJQChild() error {
	path, err := jqSelf()
	if err != nil {
		return err
	}
	UseJQChild(path)
	return nil
}
