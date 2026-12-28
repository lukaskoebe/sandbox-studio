//go:build linux

package guest

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	"github.com/lukaskoebe/sandbox-studio/internal/agentproto"
)

const taskSession = "3f1c2b9a-7d4e-4f10-8a6b-5c2d1e0f9a8b"

func TestTaskLog(t *testing.T) {
	tmp, home := t.TempDir(), t.TempDir()
	uid := uint32(os.Getuid())
	tasks := filepath.Join(tmp, fmt.Sprintf("claude-%d", uid), "-workspace", taskSession, "tasks")
	agents := filepath.Join(home, ".claude", "projects", "-workspace", taskSession, "subagents")
	for _, d := range []string{tasks, agents, filepath.Join(tmp, fmt.Sprintf("claude-%d", uid), "-other")} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	write := func(path, text string) {
		if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	read := func(task string) agentproto.TaskLog {
		t.Helper()
		l, err := readTaskLog(tmp, home, uid, agentproto.TaskLogRequest{Harness: "claude", Session: taskSession, Task: task})
		if err != nil {
			t.Fatal(err)
		}
		return l
	}

	write(filepath.Join(tasks, "b1.output"), "\x1b[32mReady\x1b[0m in 412 ms\r\nGET /\n")
	if l := read("b1"); l.Output != "Ready in 412 ms\nGET /\n" || l.Cut || l.Subagent || l.Missing {
		t.Fatalf("%+v", l)
	}
	write(filepath.Join(tasks, "b2.output"), strings.Repeat("a line of output\n", 10_000))
	if l := read("b2"); !l.Cut || len(l.Output) > agentproto.MaxJobLog || len(l.Output) < agentproto.MaxJobLog-100 || !strings.HasPrefix(l.Output, "a line of output\n") {
		t.Fatalf("cut %v, %d bytes", l.Cut, len(l.Output))
	}

	// A subagent's output is a link to its transcript, which is read where it is.
	transcript := filepath.Join(agents, "agent-a1.jsonl")
	write(transcript, `{"type":"user","message":{"role":"user","content":"Find the retries"}}
{"type":"assistant","message":{"content":[{"type":"text","text":"I'll search first."}]}}
{"type":"assistant","message":{"content":[{"type":"tool_use","id":"t1","name":"Grep","input":{"pattern":"retry"}}]}}
{"type":"user","message":{"content":[{"type":"tool_result","tool_use_id":"t1","content":"12 files"}]}}
{"type":"assistant","message":{"content":[{"type":"tool_use","id":"t2","name":"Bash","input":{"command":"go vet"}}]}}
{"type":"user","message":{"content":[{"type":"tool_result","tool_use_id":"t2","is_error":true,"content":"exit 1\nmore"}]}}
{"type":"assistant","mess`)
	if err := os.Symlink(transcript, filepath.Join(tasks, "a1.output")); err != nil {
		t.Fatal(err)
	}
	if l := read("a1"); !l.Subagent || l.Output != "I'll search first.\n\n› Search retry\n› Run go vet\n  failed: exit 1 …\n" {
		t.Fatalf("%+v", l)
	}

	// Links elsewhere, pipes and names that lead out of the folder are never read.
	secret := filepath.Join(home, "secret")
	write(secret, "secret")
	if err := os.Symlink(secret, filepath.Join(tasks, "b3.output")); err != nil {
		t.Fatal(err)
	}
	if err := syscall.Mkfifo(filepath.Join(tasks, "b4.output"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, task := range []string{"b3", "b4", "gone"} {
		if l := read(task); !l.Missing || l.Output != "" {
			t.Errorf("%s: %+v", task, l)
		}
	}
	for _, id := range []string{"", "../b1", "b1/x", "."} {
		if _, err := readTaskLog(tmp, home, uid, agentproto.TaskLogRequest{Harness: "claude", Session: taskSession, Task: id}); err == nil {
			t.Errorf("task %q was read", id)
		}
		if _, err := readTaskLog(tmp, home, uid, agentproto.TaskLogRequest{Harness: "claude", Session: id, Task: "b1"}); err == nil {
			t.Errorf("session %q was read", id)
		}
	}
	// Another user's folder isn't Claude Code's.
	if l, err := readTaskLog(tmp, home, uid+1, agentproto.TaskLogRequest{Harness: "claude", Session: taskSession, Task: "b1"}); err != nil || !l.Missing {
		t.Fatalf("%+v %v", l, err)
	}
	if l, err := readTaskLog(tmp, home, uid, agentproto.TaskLogRequest{Harness: "codex", Session: taskSession, Task: "b1"}); err != nil || !l.Missing {
		t.Fatalf("%+v %v", l, err)
	}
}
