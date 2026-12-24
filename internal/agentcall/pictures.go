package agentcall

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/lukaskoebe/sandbox-studio/internal/agenthook"
)

// madeSlack widens the time of a tool call when a picture counts as written by it: the hook
// starts a little after the call ended. Without a duration (Codex) a call is taken for a minute.
const madeSlack = 5 * time.Second

// pictureFiles are ev's pictures that are files, by their absolute paths. A tool call names
// every picture it lists, so of those only the ones written while it ran count.
func pictureFiles(ev agenthook.Event, o HookOptions) []agenthook.Picture {
	ran := time.Duration(ev.DurationMs) * time.Millisecond
	if ran == 0 {
		ran = time.Minute
	}
	since := o.Now().Add(-ran - madeSlack)
	seen := map[string]bool{}
	var out []agenthook.Picture
	for _, p := range ev.Pictures {
		if p.Path == "" { // Studio knows the file pasted for it
			out = append(out, p)
			continue
		}
		path := p.Path
		if rest, ok := strings.CutPrefix(path, "~/"); ok {
			path = filepath.Join(o.Home, rest)
		} else if !filepath.IsAbs(path) {
			if ev.Cwd == "" {
				continue
			}
			path = filepath.Join(ev.Cwd, path)
		}
		path = filepath.Clean(path)
		st, err := os.Stat(path)
		if seen[path] || err != nil || !st.Mode().IsRegular() || p.How == agenthook.PictureMade && st.ModTime().Before(since) {
			if p.How == agenthook.PicturePasted {
				p.Path = ""
				out = append(out, p)
			}
			continue
		}
		seen[path] = true
		p.Path = path
		out = append(out, p)
	}
	return agenthook.CleanPictures(out)
}

// tmuxSession is the name of the tmux session this process runs in, or "".
func tmuxSession(ctx context.Context) string {
	pane := os.Getenv("TMUX_PANE")
	if pane == "" {
		return ""
	}
	ctx, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, "tmux", "display-message", "-p", "-t", pane, "#{session_name}").Output()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}
