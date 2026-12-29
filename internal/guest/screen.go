//go:build linux

package guest

import (
	"bufio"
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	goruntime "runtime"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/lukaskoebe/sandbox-studio/internal/agentproto"
)

const (
	// screenInstallLimit is how long the download may take, a held network request included.
	screenInstallLimit = 10 * time.Minute
	// screenStartLimit is how long Selkies gets until its page answers.
	screenStartLimit = 30 * time.Second
	// screenSize is the display's until the tab opens, which then sizes it to itself.
	screenSize       = "1440x900"
	screenRuntimeDir = "/tmp/studio-screen"
)

// screenHost is the computer's screen: Selkies and the display it starts.
type screenHost struct {
	mu     sync.Mutex
	state  string
	err    string
	cancel context.CancelFunc // ends the run that state is about
	done   chan struct{}      // closed once that run has ended

	url   string  // where Selkies answers
	token string  // what its Computer Use asks for
	scale float64 // the screen's pixels per pixel of the last screenshot
}

func (h *screenHost) now() agentproto.Screen {
	h.mu.Lock()
	defer h.mu.Unlock()
	return agentproto.Screen{State: orString(h.state, agentproto.ScreenOff), Error: h.err}
}

func (h *screenHost) set(state, err string) {
	h.mu.Lock()
	h.state, h.err = state, err
	h.mu.Unlock()
}

func orString(s, other string) string {
	if s == "" {
		return other
	}
	return s
}

// screenRequest answers agentproto.KindScreen.
func (a *Agent) screenRequest(st net.Conn, br *bufio.Reader) error {
	var req agentproto.ScreenRequest
	if err := readBody(br, 4<<10, &req); err != nil {
		return replyError(st, err)
	}
	switch req.Action {
	case "":
	case "start":
		a.screen.start(a.runScreen)
	case "stop":
		a.screen.stop()
	default:
		return replyError(st, fmt.Errorf("unknown screen action %q", req.Action))
	}
	return agentproto.WriteJSONLine(st, a.screen.now())
}

// start runs the screen unless it runs already. run returns once the screen has ended.
func (h *screenHost) start(run func(context.Context, func(state string)) error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.done != nil {
		select {
		case <-h.done:
		default:
			return
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	h.state, h.err, h.cancel, h.done = agentproto.ScreenInstalling, "", cancel, done
	go func() {
		defer close(done)
		defer cancel()
		err := run(ctx, func(state string) { h.set(state, "") })
		if err != nil && ctx.Err() == nil {
			h.set(agentproto.ScreenFailed, err.Error())
			return
		}
		h.set(agentproto.ScreenOff, "")
	}()
}

// stop ends the screen, and with it the programs on it, and waits until it has ended.
func (h *screenHost) stop() {
	h.mu.Lock()
	cancel, done := h.cancel, h.done
	h.mu.Unlock()
	if done == nil {
		return
	}
	cancel()
	<-done
	h.set(agentproto.ScreenOff, "")
}

// screenScript starts the bundle's display and then Selkies on it, which sizes it to the tab.
// The bundle's directories come last on PATH: Selkies finds its desktop and dbus-daemon there.
const screenScript = `set -eu
d=$1; n=$2; shift 2
export DISPLAY=":$n" PATH="$PATH:$d/bin:$d/libexec/selkies"
mkdir -p -m 700 "$XDG_RUNTIME_DIR"
rm -f "/tmp/.X$n-lock" "/tmp/.X11-unix/X$n"
"$d/libexec/selkies/Xvfb" ":$n" -screen 0 3840x2160x24 -nolisten tcp -s 0 -dpms \
  +extension RANDR +extension DAMAGE +extension XFIXES +extension XTEST +extension COMPOSITE &
x=$!
until [ -S "/tmp/.X11-unix/X$n" ]; do kill -0 $x; sleep 0.05; done
"$d/bin/selkies" resize "$STUDIO_SCREEN_SIZE" || true
unset STUDIO_SCREEN_SIZE
exec "$d/bin/selkies" "$@"`

// runScreen installs Selkies if the home has none, runs it, and returns once it has ended.
func (a *Agent) runScreen(ctx context.Context, state func(string)) error {
	dir, err := a.installSelkies(ctx)
	if err != nil {
		return err
	}
	state(agentproto.ScreenStarting)
	if c, err := net.DialTimeout("tcp", loopback(agentproto.ScreenPort), time.Second); err == nil {
		c.Close()
		return fmt.Errorf("another program listens on port %d, which the screen needs", agentproto.ScreenPort)
	}
	// Only its own page may connect (--allowed-origins stays unset): a website open in a browser
	// that reaches this computer's ports can't drive the screen. Any page may frame it, as any
	// preview; the preview's sign-in is what keeps others out.
	cmd := a.command("/bin/bash", "-c", screenScript, "studio-screen", dir, strings.TrimPrefix(agentproto.ScreenDisplay, ":"),
		"--addr=127.0.0.1", "--port="+strconv.Itoa(agentproto.ScreenPort), "--frame-ancestors=*",
		"--enable-basic-auth=false", "--desktop=true", "--ui-title=Screen",
		"--video-fullcolor=true", "--video-lossless-still=true",
		"--audio-enabled=false", "--printing-enabled=false", "--gamepad-enabled=false",
		"--second-screen=false", "--enable-sharing=false", "--ui-sidebar-show-apps=false")
	token := rand.Text()
	a.screen.mu.Lock()
	a.screen.url, a.screen.token, a.screen.scale = "http://"+loopback(agentproto.ScreenPort), token, 1
	a.screen.mu.Unlock()
	// In the environment, where other users of the computer can't read it as they can arguments.
	cmd.Env = append(cmd.Env, "SELKIES_COMPUTER_USE_TOKEN="+token, "XDG_RUNTIME_DIR="+screenRuntimeDir, "STUDIO_SCREEN_SIZE="+screenSize)
	log, err := os.CreateTemp("/run/studio-agent", "screen-*.log")
	if err != nil {
		return err
	}
	defer os.Remove(log.Name())
	defer log.Close()
	cmd.Stdout, cmd.Stderr = log, log
	if err := cmd.Start(); err != nil {
		return err
	}
	ended := make(chan error, 1)
	go func() { ended <- cmd.Wait() }()
	stop := func() {
		stopSession(cmd, ended)
		_, _ = a.run("tmux", "set-environment", "-gu", "DISPLAY")
	}

	limit := time.After(screenStartLimit)
	for {
		c, err := net.DialTimeout("tcp", loopback(agentproto.ScreenPort), time.Second)
		if err == nil {
			c.Close()
			break
		}
		select {
		case <-ctx.Done():
			stop()
			return ctx.Err()
		case <-ended:
			return screenEnded(log.Name())
		case <-limit:
			stop()
			return fmt.Errorf("the screen didn't start within %s: %s", screenStartLimit, logTail(log.Name()))
		case <-time.After(200 * time.Millisecond):
		}
	}
	// Terminals opened from now on show their graphical programs here.
	_, _ = a.run("tmux", "set-environment", "-g", "DISPLAY", agentproto.ScreenDisplay)
	state(agentproto.ScreenOn)
	select {
	case <-ctx.Done():
		stop()
		return ctx.Err()
	case <-ended:
		_, _ = a.run("tmux", "set-environment", "-gu", "DISPLAY")
		return screenEnded(log.Name())
	}
}

func loopback(port int) string { return net.JoinHostPort("127.0.0.1", strconv.Itoa(port)) }

func screenEnded(log string) error {
	return fmt.Errorf("the screen ended by itself: %s", logTail(log))
}

func logTail(path string) string {
	b, _ := os.ReadFile(path)
	return tail(string(b), 600)
}

// stopSession ends cmd, which leads a session of its own: SIGTERM first, so that Selkies stops
// the display and the desktop it started, then SIGKILL for its whole group.
func stopSession(cmd *exec.Cmd, ended <-chan error) {
	_ = cmd.Process.Signal(syscall.SIGTERM)
	select {
	case <-ended:
	case <-time.After(stopGrace):
	}
	_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
}

// installSelkies unpacks the pinned bundle into the home, which the home disk keeps, and returns
// its directory. The download goes through the environment's network rules.
func (a *Agent) installSelkies(ctx context.Context) (string, error) {
	machine := map[string]string{"amd64": "x86_64", "arm64": "aarch64"}[goruntime.GOARCH]
	sum, ok := agentproto.SelkiesChecksums[machine]
	if !ok {
		return "", fmt.Errorf("the screen has no build for %s", goruntime.GOARCH)
	}
	dir := filepath.Join(a.user.home, ".local/share/studio/selkies-"+agentproto.SelkiesVersion)
	if _, err := os.Stat(dir); err == nil {
		return dir, nil
	} else if !errors.Is(err, os.ErrNotExist) {
		return "", err
	}
	const script = `set -eu
mkdir -p "$(dirname "$3")"
d=$(mktemp -d "$3.XXXXXX")
trap 'rm -rf "$d"' EXIT
curl -fsSL --retry 2 -o "$d/b.tgz" "$1"
echo "$2  $d/b.tgz" | sha256sum -c --quiet -
mkdir "$d/x"
tar -xzf "$d/b.tgz" -C "$d/x" --strip-components=1 --no-same-owner
mv -T "$d/x" "$3"`
	url := fmt.Sprintf("https://github.com/selkies-project/selkies/releases/download/%[1]s/selkies-%[1]s-%[2]s-linux-gnu.tar.gz",
		agentproto.SelkiesVersion, machine)
	res, err := execRun(ctx, a.command("/bin/bash", "-c", script, "studio-screen-install", url, sum, dir),
		agentproto.RunRequest{Args: []string{"screen installer"}, TimeoutSec: int(screenInstallLimit / time.Second)})
	if err != nil {
		return "", fmt.Errorf("downloading the screen: %w", err)
	}
	if res.ExitCode != 0 {
		return "", fmt.Errorf("downloading the screen: exit code %d: %s", res.ExitCode, tail(res.Stdout+res.Stderr, 600))
	}
	return dir, nil
}
