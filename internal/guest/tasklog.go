//go:build linux

package guest

import (
	"bufio"
	"bytes"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"syscall"

	"github.com/lukaskoebe/sandbox-studio/internal/agentproto"
	"github.com/lukaskoebe/sandbox-studio/internal/claudeacp"
)

// The output of a harness's background tasks (docs/harnesses.md#chats-acp). Claude Code writes a
// background command's to <tmp>/claude-<uid>/<project>/<session>/tasks/<task>.output, and keeps a
// subagent's transcript at ~/.claude/projects/<project>/<session>/subagents/agent-<task>.jsonl, to
// which its .output there is a link. The agent user owns those folders and could put anything in
// them, so only a regular file is read, no link is followed, and os.Root keeps to the folder.

// maxTranscript is how much of the end of a subagent's transcript is read for its progress.
const maxTranscript = 4 << 20

// taskID matches the harness's IDs of a session and a task, which name folders and files.
var taskID = regexp.MustCompile(`^[A-Za-z0-9_-]{1,80}$`)

// readTaskLog reads the output of a background task. tmp is where Claude Code keeps its folder of
// temporary files, and home the agent user's.
func readTaskLog(tmp, home string, uid uint32, req agentproto.TaskLogRequest) (agentproto.TaskLog, error) {
	if !taskID.MatchString(req.Session) || !taskID.MatchString(req.Task) {
		return agentproto.TaskLog{}, fmt.Errorf("%q is no background task of a session", req.Task)
	}
	if req.Harness != "claude" {
		return agentproto.TaskLog{Missing: true}, nil
	}
	dir := filepath.Join(tmp, fmt.Sprintf("claude-%d", uid))
	if b, cut, ok := readTaskTail(dir, uid, filepath.Join(req.Session, "tasks", req.Task+".output"), agentproto.MaxJobLog); ok {
		return agentproto.TaskLog{Output: plainOutput(b), Cut: cut}, nil
	}
	dir = filepath.Join(home, ".claude", "projects")
	if b, cut, ok := readTaskTail(dir, uid, filepath.Join(req.Session, "subagents", "agent-"+req.Task+".jsonl"), maxTranscript); ok {
		text := claudeacp.SubagentProgress(b)
		if len(text) > agentproto.MaxJobLog {
			text, cut = afterLine(text[len(text)-agentproto.MaxJobLog:]), true
		}
		return agentproto.TaskLog{Output: plainOutput([]byte(text)), Subagent: true, Cut: cut}, nil
	}
	return agentproto.TaskLog{Missing: true}, nil
}

// readTaskTail reads the end of the file name in one of dir's project folders, at most max bytes from
// the start of a line, and says whether it left anything out.
func readTaskTail(dir string, uid uint32, name string, max int64) (b []byte, cut, ok bool) {
	if fi, err := os.Lstat(dir); err != nil || !fi.IsDir() || fi.Sys().(*syscall.Stat_t).Uid != uid {
		return nil, false, false
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, false, false
	}
	defer root.Close()
	d, err := root.Open(".")
	if err != nil {
		return nil, false, false
	}
	projects, _ := d.ReadDir(-1)
	d.Close()
	for _, p := range projects {
		if !p.IsDir() {
			continue
		}
		path := filepath.Join(p.Name(), name)
		if fi, err := root.Lstat(path); err != nil || !fi.Mode().IsRegular() {
			continue
		}
		// It may have been swapped since: a pipe mustn't hang the open, nor a link lead elsewhere.
		f, err := root.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
		if err != nil {
			continue
		}
		defer f.Close()
		fi, err := f.Stat()
		if err != nil || !fi.Mode().IsRegular() {
			return nil, false, false
		}
		from := fi.Size() - max
		cut = from > 0
		if cut {
			if _, err := f.Seek(from, io.SeekStart); err != nil {
				return nil, false, false
			}
		}
		b, err = io.ReadAll(io.LimitReader(f, max))
		if err != nil {
			return nil, false, false
		}
		if cut {
			b = []byte(afterLine(string(b)))
		}
		return b, cut, true
	}
	return nil, false, false
}

// afterLine is s from its second line on: the first was cut. One long line stays as it is.
func afterLine(s string) string {
	if _, rest, ok := strings.Cut(s, "\n"); ok && rest != "" {
		return rest
	}
	return s
}

// plainOutput is a program's output as plain text, as a job's log has it.
func plainOutput(b []byte) string {
	b = crlf.ReplaceAll(ansi.ReplaceAll(b, nil), []byte("\n"))
	return strings.ToValidUTF8(string(bytes.ReplaceAll(b, []byte{0}, nil)), "�")
}

// taskLog answers KindTaskLog.
func (a *Agent) taskLog(st net.Conn, br *bufio.Reader) error {
	var req agentproto.TaskLogRequest
	if err := readBody(br, 4<<10, &req); err != nil {
		return replyError(st, err)
	}
	out, err := readTaskLog("/tmp", a.user.home, a.user.uid, req)
	if err != nil {
		return replyError(st, err)
	}
	return agentproto.WriteJSONLine(st, out)
}
