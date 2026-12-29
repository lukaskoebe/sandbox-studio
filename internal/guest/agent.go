//go:build linux

package guest

import (
	"bufio"
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
	"unicode/utf8"

	"github.com/creack/pty"
	"github.com/hashicorp/yamux"
	"github.com/mdlayher/vsock"
	"golang.org/x/sys/unix"

	"github.com/lukaskoebe/sandbox-studio/internal/agentproto"
	"github.com/lukaskoebe/sandbox-studio/internal/version"
)

// User is the unprivileged account that terminals run as.
const User = "agent"

// Workdir is where new terminals start.
const Workdir = "/workspace"

// tmuxConf is the server config for terminal sessions, written to tmuxConfPath at startup.
//
//go:embed tmux.conf
var tmuxConf []byte

const tmuxConfPath = "/run/studio-agent/tmux.conf"

// Agent serves host requests over the vsock channel.
type Agent struct {
	log      *slog.Logger
	user     *account
	configMu sync.Mutex
	shell    atomic.Pointer[string] // what Config.Shell last asked for
	// configured is closed once the first configuration is applied (see awaitConfig).
	configured             chan struct{}
	configMake, configDone sync.Once
	// browserTrust serializes and caches Chromium NSS CA preparation per browser agent.
	browserTrust browserTrustState

	sessMu sync.Mutex
	sess   *yamux.Session // the live host session, for relayed calls

	acp acpSlots // the running ACP agents, one per chat
	mcp acpSlots // an MCP broker's server processes, one per computer

	mcpOnce sync.Once
	// mcpImageOnce removes the containers an earlier guest agent left (mcp_image.go).
	mcpImageOnce sync.Once
	mcpInst      *mcpInstaller // an MCP broker's installs
	mcpPut       sync.Mutex    // held while a file for its tools is written (mcpfiles.go)

	companionOnce sync.Once
	companionSet  *companions // an MCP broker's companion programs

	jobOnce sync.Once
	jobSet  *jobs // the jobs agents started with `studio job start`

	snapOnce sync.Once
	snap     *snapshots // the chats' turn snapshots

	fwdOnce sync.Once
	fwd     *forwarder // a browser VM's forwarded loopback ports

	screen screenHost // the display of graphical programs (screen.go)
}

// New prepares an agent; it fails if the terminal user does not exist.
func New(log *slog.Logger) (*Agent, error) {
	acct, err := lookupAccount(User)
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll("/run/studio-agent", 0o755); err != nil {
		return nil, err
	}
	if err := os.WriteFile(tmuxConfPath, tmuxConf, 0o644); err != nil {
		return nil, err
	}
	return &Agent{log: log, user: acct, mcp: acpSlots{max: agentproto.MaxMCPProcesses, what: "MCP server processes"}}, nil
}

// Run dials the host and serves sessions until ctx is done, reconnecting with backoff.
func (a *Agent) Run(ctx context.Context) error {
	// The jobs of an earlier run of the agent end now, whether or not Studio asks about jobs.
	a.jobs()
	go func() {
		// serveCalls returns only errors, so err is set whenever it returns.
		if err := a.serveCalls(ctx); ctx.Err() == nil {
			a.log.Error("call socket failed; memory hooks and tools are unavailable", "err", err)
		}
	}()
	backoff := 200 * time.Millisecond
	for ctx.Err() == nil {
		start := time.Now()
		err := a.serveOnce(ctx)
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if time.Since(start) > 10*time.Second {
			backoff = 200 * time.Millisecond
		}
		a.log.Warn("host channel closed; reconnecting", "err", err, "in", backoff)
		select {
		case <-time.After(backoff):
		case <-ctx.Done():
		}
		backoff = min(backoff*2, 5*time.Second)
	}
	return ctx.Err()
}

// maxChannelWrite bounds one write to the host. msb's vsock breaks the channel when a single
// guest write is larger than 32 KiB (docs/guest-agent.md), and yamux writes a frame's body
// in one call, up to a stream window of 256 KiB. Smaller writes each stay under the limit.
const maxChannelWrite = 16 << 10

// channelConn is the guest's end of the host channel. Its writes are split into pieces of at
// most maxChannelWrite bytes; reads and Close are the connection's.
type channelConn struct{ net.Conn }

func (c channelConn) Write(p []byte) (int, error) {
	n := 0
	for len(p) > 0 {
		m, err := c.Conn.Write(p[:min(len(p), maxChannelWrite)])
		n += m
		if err != nil {
			return n, err
		}
		p = p[m:]
	}
	return n, nil
}

// hostSession runs the guest's yamux session over the host channel conn.
func hostSession(conn net.Conn) (*yamux.Session, error) {
	return yamux.Client(channelConn{conn}, yamux.DefaultConfig())
}

func (a *Agent) serveOnce(ctx context.Context) error {
	conn, err := vsock.Dial(vsock.Host, agentproto.VsockPort, nil)
	if err != nil {
		return fmt.Errorf("dial host: %w", err)
	}
	sess, err := hostSession(conn)
	if err != nil {
		conn.Close()
		return err
	}
	defer sess.Close()
	go func() {
		<-ctx.Done()
		sess.Close()
	}()

	if err := a.sendHello(sess); err != nil {
		return err
	}
	a.log.Info("connected to host")
	a.setSession(sess)
	for {
		st, err := sess.Accept()
		if err != nil {
			return err
		}
		go a.handle(st)
	}
}

func (a *Agent) sendHello(sess *yamux.Session) error {
	st, err := sess.Open()
	if err != nil {
		return err
	}
	defer st.Close()
	host, _ := os.Hostname()
	if err := agentproto.WriteJSONLine(st, agentproto.Header{Kind: agentproto.KindHello}); err != nil {
		return err
	}
	return agentproto.WriteJSONLine(st, agentproto.Hello{Version: version.Version, Arch: runtime.GOARCH, Hostname: host})
}

func (a *Agent) handle(st net.Conn) {
	defer st.Close()
	br := bufio.NewReader(st)
	var h agentproto.Header
	if err := agentproto.ReadJSONLine(br, &h); err != nil {
		a.log.Warn("bad stream header", "err", err)
		return
	}
	var err error
	switch h.Kind {
	case agentproto.KindPTY:
		err = a.servePTY(st, br, h)
	case agentproto.KindTCP:
		err = servTCP(st, br, h.Port)
	case agentproto.KindSessions:
		err = a.replySessions(st)
	case agentproto.KindPorts:
		err = replyPorts(st, a.user.home)
	case agentproto.KindStopPort:
		err = stopPort(st, h.Port)
	case agentproto.KindDisk:
		err = a.replyDisks(st)
	case agentproto.KindTools:
		err = a.replyTools(st)
	case agentproto.KindHarnessUpdate:
		err = a.updateHarness(st, br)
	case agentproto.KindHarnessKept:
		err = a.settleHarness(st, br)
	case agentproto.KindClaudeSignOut:
		err = forgetClaudeSignIn(st)
	case agentproto.KindKill:
		err = a.killSession(st, h.Session)
	case agentproto.KindTitle:
		err = a.setTitle(st, br, h.Session)
	case agentproto.KindConfig:
		err = a.configure(st, br)
	case agentproto.KindHomeFiles:
		err = a.homeFiles(st, br)
	case agentproto.KindHomeDir:
		err = a.homeDir(st, br)
	case agentproto.KindStartSession:
		err = a.startSession(st, br)
	case agentproto.KindBrowser:
		err = a.browser(st, br)
	case agentproto.KindBrowserDownloads:
		err = a.browserDownloads(st, br)
	case agentproto.KindACP:
		err = a.serveACP(st, br)
	case agentproto.KindSnapshot:
		err = a.snapshot(st, br)
	case agentproto.KindFiles:
		err = a.files(st, br)
	case agentproto.KindUpload:
		err = a.upload(st, br)
	case agentproto.KindPaste:
		err = a.paste(st, br)
	case agentproto.KindRun:
		err = a.serveRun(st, br)
	case agentproto.KindForwards:
		err = a.forwards(st, br)
	case agentproto.KindMCPInstall:
		err = a.installMCP(st, br)
	case agentproto.KindMCP:
		err = a.serveMCP(st, br)
	case agentproto.KindMCPLog:
		err = a.mcpLogs(st, br)
	case agentproto.KindMCPFile:
		err = a.mcpFile(st, br)
	case agentproto.KindMCPForget:
		err = a.forgetMCP(st, br)
	case agentproto.KindMCPCompanions:
		err = a.setCompanions(st, br)
	case agentproto.KindMCPCompanionWatch:
		err = a.watchCompanions(st, br)
	case agentproto.KindMCPCompanionRestart:
		err = a.restartCompanion(st, br)
	case agentproto.KindMCPCompanionLog:
		err = a.companionLog(st, br)
	case agentproto.KindMCPCompanionTerm:
		err = a.companionTerm(st, br, h)
	case agentproto.KindJobStart:
		err = a.startJob(st, br)
	case agentproto.KindJobStop:
		err = a.stopJob(st, br)
	case agentproto.KindJobLog:
		err = a.jobLog(st, br)
	case agentproto.KindJobWatch:
		err = a.watchJobs(st, br)
	case agentproto.KindScreen:
		err = a.screenRequest(st, br)
	case agentproto.KindTaskLog:
		err = a.taskLog(st, br)
	default:
		err = agentproto.WriteJSONLine(st, agentproto.Error{Error: "unknown stream kind " + strconv.Quote(h.Kind)})
	}
	if err != nil && !errors.Is(err, io.EOF) {
		a.log.Warn("stream failed", "kind", h.Kind, "err", err)
	}
}

// configure applies the environment's configuration pushed by Studio.
func (a *Agent) configure(st net.Conn, br *bufio.Reader) error {
	var cfg agentproto.Config
	if err := agentproto.ReadJSONLine(br, &cfg); err != nil {
		return err
	}
	a.configMu.Lock()
	defer a.configMu.Unlock()
	if err := applyConfig("/", cfg, updateCACertificates); err != nil {
		a.log.Warn("applying the environment's configuration failed", "err", err)
		return agentproto.WriteJSONLine(st, agentproto.Error{Error: err.Error()})
	}
	a.shell.Store(&cfg.Shell)
	if _, err := writeIfChanged(terminalShellFile, []byte(a.terminalShell()+"\n")); err != nil {
		a.log.Warn("writing the terminal shell for SSH sessions", "err", err)
	}
	a.markConfigured()
	return agentproto.WriteJSONLine(st, struct{}{})
}

func (a *Agent) markConfigured() { a.configDone.Do(func() { close(a.configuredCh()) }) }

func (a *Agent) configuredCh() chan struct{} {
	a.configMake.Do(func() { a.configured = make(chan struct{}) })
	return a.configured
}

// configWait bounds how long a new terminal waits for the first configuration.
const configWait = 15 * time.Second

// awaitConfig waits until Studio's first configuration is applied, or configWait has passed.
// Studio pushes it right after the agent connects, but a terminal tab that was open
// reconnects as soon as the agent does. On a fresh root disk, as after a rebase, a shell
// started before then finds no secrets in the profile hook and keeps that environment,
// and starts bash where the user picked zsh.
func (a *Agent) awaitConfig() {
	select {
	case <-a.configuredCh():
	case <-time.After(configWait):
		a.log.Warn("starting a terminal before Studio sent the configuration", "waited", configWait)
	}
}

// --- terminals ------------------------------------------------------------------------

func (a *Agent) servePTY(st net.Conn, br *bufio.Reader, h agentproto.Header) error {
	name := h.Session
	if !validSessionName(name) {
		return agentproto.WriteFrame(st, agentproto.FrameExit, []byte("invalid session name"))
	}
	a.awaitConfig()
	shell := a.terminalShell()
	cmd := a.command("tmux", terminalCommand(name, shell)...)
	cmd.Env = append(cmd.Env, "SHELL="+shell) // the later of two values wins
	cmd.Dir = Workdir
	size := &pty.Winsize{Cols: max(h.Cols, 20), Rows: max(h.Rows, 5)}
	f, err := pty.StartWithSize(cmd, size)
	if err != nil {
		return agentproto.WriteFrame(st, agentproto.FrameExit, []byte(err.Error()))
	}
	defer f.Close()

	var wmu sync.Mutex
	write := func(typ byte, p []byte) error {
		wmu.Lock()
		defer wmu.Unlock()
		return agentproto.WriteFrame(st, typ, p)
	}
	go func() {
		var clicks afterClick
		for {
			typ, p, err := agentproto.ReadFrame(br)
			if err != nil {
				// Host went away: detach by killing the tmux client, the session lives on.
				cmd.Process.Signal(syscall.SIGHUP)
				return
			}
			switch typ {
			case agentproto.FrameData:
				_, _ = f.Write(clicks.input(p, time.Now())) // a terminal that is gone ends the read loop below
			case agentproto.FrameResize:
				var r agentproto.Resize
				if json.Unmarshal(p, &r) == nil && r.Cols > 0 && r.Rows > 0 {
					resizeClient(f, cmd.Process, &pty.Winsize{Cols: r.Cols, Rows: r.Rows})
				}
			}
		}
	}()
	buf := make([]byte, 32*1024)
	for {
		n, err := f.Read(buf)
		if n > 0 {
			if werr := write(agentproto.FrameData, buf[:n]); werr != nil {
				cmd.Process.Signal(syscall.SIGHUP)
				break
			}
		}
		if err != nil {
			break
		}
	}
	code := 0
	if err := cmd.Wait(); err != nil {
		var ee *exec.ExitError
		if errors.As(err, &ee) {
			code = ee.ExitCode()
		}
	}
	return write(agentproto.FrameExit, []byte(strconv.Itoa(code)))
}

// resizeClient gives a tmux client its size. tmux sizes a session to the client used last, and
// takes a resize for use: Studio sends the size a terminal has already when the user comes back
// to it, and as the kernel tells of changes only, the client is told here.
func resizeClient(f *os.File, client *os.Process, size *pty.Winsize) {
	now, err := pty.GetsizeFull(f)
	same := err == nil && now.Cols == size.Cols && now.Rows == size.Rows
	_ = pty.Setsize(f, size) // a terminal that is gone ends servePTY's read loop
	if same {
		_ = client.Signal(syscall.SIGWINCH)
	}
}

func validSessionName(s string) bool {
	if s == "" || len(s) > 64 {
		return false
	}
	for _, r := range s {
		if (r < 'a' || r > 'z') && (r < 'A' || r > 'Z') && (r < '0' || r > '9') && r != '-' && r != '_' {
			return false
		}
	}
	return true
}

// sessionFormat separates fields with "|": session names can't contain it, and tmux 3.5
// prints tabs in format output as "_". The pane variables are those of the active pane of
// the session's window. The pane's directory and title come last, as they may contain "|",
// after the directory's length in bytes; the user's title can't (agentproto.CheckTitle).
const sessionFormat = "#{session_name}|#{session_attached}|#{session_windows}|#{session_created}|#{" + agentproto.HarnessOption + "}|#{" + agentproto.ChatOption + "}|#{window_activity}" +
	"|#{pane_current_command}|#{pane_pid}|#{" + agentproto.TitleOption + "}|#{n:pane_current_path}|#{pane_current_path}|#{pane_title}"

func (a *Agent) replySessions(st net.Conn) error {
	out, err := a.command("tmux", "list-sessions", "-F", sessionFormat).Output()
	sessions := []agentproto.Session{}
	if err == nil { // tmux exits non-zero when no server is running: no sessions.
		now := time.Now()
		sessions = parseSessions(string(out), now, func(pid int) ([]string, int64) { return foreground("/proc", pid, now) })
	}
	return agentproto.WriteJSONLine(st, sessions)
}

// parseSessions reads list-sessions output in sessionFormat, at now. fg answers what runs in
// the foreground of a pane's terminal, and since when (foreground). Sessions with names
// Studio couldn't address are skipped. Agents before the chat tag print five fields, those
// before the activity six, and those before the pane seven.
func parseSessions(out string, now time.Time, fg func(pid int) ([]string, int64)) []agentproto.Session {
	sessions := []agentproto.Session{}
	for _, line := range strings.Split(strings.TrimSpace(out), "\n") {
		f := strings.SplitN(line, "|", 11)
		if len(f) < 5 || !validSessionName(f[0]) {
			continue
		}
		chat := ""
		if len(f) >= 6 && validSessionName(f[5]) {
			chat = f[5]
		}
		var activity int64
		if len(f) >= 7 {
			activity, _ = strconv.ParseInt(f[6], 10, 64)
		}
		att, _ := strconv.Atoi(f[1])
		win, _ := strconv.Atoi(f[2])
		created, _ := strconv.ParseInt(f[3], 10, 64)
		s := agentproto.Session{Name: f[0], Attached: att, Windows: win, Created: created, Harness: f[4], Chat: chat, Activity: activity}
		if len(f) == 11 {
			// A "|" in the program's name would shift the fields: then the pid doesn't parse.
			if pid, err := strconv.Atoi(f[8]); err == nil && pid > 0 {
				s.Command, s.Title, s.Clock = f[7], f[9], now.Unix()
				s.Path, s.PaneTitle = pathAndTitle(f[10])
				s.Foreground, s.Started = fg(pid)
			}
		}
		sessions = append(sessions, s)
	}
	return sessions
}

// pathAndTitle reads the end of a line in sessionFormat: "<length>|<directory>|<title>".
func pathAndTitle(s string) (dir, title string) {
	length, rest, _ := strings.Cut(s, "|")
	n, err := strconv.Atoi(length)
	if err != nil || n < 0 || n >= len(rest) || rest[n] != '|' {
		return "", ""
	}
	if title = rest[n+1:]; len(title) > maxPaneTitle || !utf8.ValidString(title) {
		title = ""
	}
	return rest[:n], title
}

// maxPaneTitle is the longest title of a pane passed on, in bytes; programs set them freely.
const maxPaneTitle = 1024

func (a *Agent) killSession(st net.Conn, name string) error {
	if !validSessionName(name) {
		return agentproto.WriteJSONLine(st, agentproto.Error{Error: "invalid session name"})
	}
	// "=" makes tmux match the name exactly instead of by prefix.
	if out, err := a.command("tmux", "kill-session", "-t", "="+name).CombinedOutput(); err != nil {
		return agentproto.WriteJSONLine(st, agentproto.Error{Error: strings.TrimSpace(string(out))})
	}
	return agentproto.WriteJSONLine(st, struct{}{})
}

// --- previews -------------------------------------------------------------------------

func servTCP(st net.Conn, br *bufio.Reader, port int) error {
	if port <= 0 || port > 65535 {
		return fmt.Errorf("invalid port %d", port)
	}
	up, err := dialLoopback(port)
	if err != nil {
		return err
	}
	defer up.Close()
	done := make(chan struct{})
	go func() {
		_, _ = io.Copy(up, br)
		if c, ok := up.(*net.TCPConn); ok {
			_ = c.CloseWrite()
		}
		close(done)
	}()
	_, _ = io.Copy(st, up)
	// A yamux Close only ends our side. Without it the host never learns that the server
	// dropped an idle keep-alive connection, reuses it, and the request hangs.
	st.Close()
	<-done
	return nil
}

// dialLoopback connects to port on IPv4 loopback, then IPv6: dev servers that listen on
// "localhost" (Vite, for one) often bind only ::1.
func dialLoopback(port int) (net.Conn, error) {
	p := strconv.Itoa(port)
	up, err := net.DialTimeout("tcp", net.JoinHostPort("127.0.0.1", p), 5*time.Second)
	if err == nil {
		return up, nil
	}
	if up, err6 := net.DialTimeout("tcp", net.JoinHostPort("::1", p), 5*time.Second); err6 == nil {
		return up, nil
	}
	return nil, err
}

func (a *Agent) replyDisks(st net.Conn) error {
	return agentproto.WriteJSONLine(st, statDisks([]diskDir{{agentproto.DiskHome, a.user.home}, {agentproto.DiskWorkspace, Workdir},
		{agentproto.DiskDocker, agentproto.DockerDir}}, "/"))
}

// diskDir is a disk by its name and a folder on it.
type diskDir struct{ name, dir string }

// statDisks says how full each of disks is, a disk only once, and then the root disk. A disk
// a folder can't be read on is left out.
func statDisks(disks []diskDir, root string) []agentproto.Disk {
	var out []agentproto.Disk
	seen := map[uint64]bool{}
	for _, d := range disks {
		var fs unix.Stat_t
		if unix.Stat(d.dir, &fs) != nil || seen[fs.Dev] {
			continue // a workspace on the home's disk is the home
		}
		seen[fs.Dev] = true
		// Docker's daemon writes as root, which may use the blocks ext4 keeps for it:
		// what the terminal user may use reads 0 B free while Docker still has a twentieth.
		if disk, err := statDisk(d.name, d.dir, d.name == agentproto.DiskDocker); err == nil {
			out = append(out, disk)
		}
	}
	// The root disk comes even when the home is on it, as in a sandbox without a home disk:
	// Studio's warnings about a full home read the home, and the root disk is a disk of its
	// own in Details.
	if disk, err := statDisk(agentproto.DiskRoot, root, false); err == nil {
		out = append(out, disk)
	}
	return out
}

// statDisk is how full the disk dir is on is. Free is what the terminal user may use, or
// root with asRoot; Used is what is written, whoever wrote it.
func statDisk(name, dir string, asRoot bool) (agentproto.Disk, error) {
	var fs unix.Statfs_t
	if err := unix.Statfs(dir, &fs); err != nil {
		return agentproto.Disk{}, err
	}
	free := fs.Bavail
	if asRoot {
		free = fs.Bfree
	}
	return agentproto.Disk{Name: name, Used: int64(fs.Blocks-fs.Bfree) * fs.Bsize, Free: int64(free) * fs.Bsize, Total: int64(fs.Blocks) * fs.Bsize}, nil
}

func replyPorts(st net.Conn, home string) error {
	ports, err := listeningPorts()
	if err != nil {
		return agentproto.WriteJSONLine(st, agentproto.Error{Error: err.Error()})
	}
	ports = slices.DeleteFunc(ports, func(p agentproto.Port) bool { return p.Port == agentproto.ScreenPort })
	names := portNames(home)
	for i := range ports {
		ports[i].Name = names.Of(ports[i].Port)
	}
	return agentproto.WriteJSONLine(st, ports)
}

// portNames reads what `studio preview name` wrote. The file is the agent user's, so only a
// regular file of a sane size counts; none, or one that doesn't parse, is no names.
func portNames(home string) agentproto.PortNames {
	f, err := os.OpenFile(filepath.Join(home, agentproto.PortNamesFile), os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return agentproto.PortNames{}
	}
	defer f.Close()
	if st, err := f.Stat(); err != nil || !st.Mode().IsRegular() || st.Size() > agentproto.MaxPortNamesFile {
		return agentproto.PortNames{}
	}
	var n agentproto.PortNames
	if json.NewDecoder(io.LimitReader(f, agentproto.MaxPortNamesFile)).Decode(&n) != nil {
		return agentproto.PortNames{}
	}
	return n
}

// listeningPorts parses /proc/net/tcp{,6} for sockets in LISTEN state.
func listeningPorts() ([]agentproto.Port, error) {
	seen := map[int]bool{}
	var ports []agentproto.Port
	for _, file := range []string{"/proc/net/tcp", "/proc/net/tcp6"} {
		b, err := os.ReadFile(file)
		if err != nil {
			continue
		}
		for _, line := range strings.Split(string(b), "\n")[1:] {
			f := strings.Fields(line)
			if len(f) < 4 || f[3] != "0A" {
				continue
			}
			_, hexPort, ok := strings.Cut(f[1], ":")
			if !ok {
				continue
			}
			p, err := strconv.ParseInt(hexPort, 16, 32)
			if err != nil || seen[int(p)] {
				continue
			}
			seen[int(p)] = true
			ports = append(ports, agentproto.Port{Port: int(p)})
		}
	}
	return ports, nil
}

// --- running as the terminal user -----------------------------------------------------

type account struct {
	uid, gid uint32
	groups   []uint32
	home     string
}

func lookupAccount(name string) (*account, error) {
	u, err := user.Lookup(name)
	if err != nil {
		return nil, err
	}
	uid, _ := strconv.ParseUint(u.Uid, 10, 32)
	gid, _ := strconv.ParseUint(u.Gid, 10, 32)
	acct := &account{uid: uint32(uid), gid: uint32(gid), home: u.HomeDir}
	gids, _ := u.GroupIds()
	for _, g := range gids {
		if n, err := strconv.ParseUint(g, 10, 32); err == nil {
			acct.groups = append(acct.groups, uint32(n))
		}
	}
	return acct, nil
}

// command builds a command that runs as the terminal user with a login-like environment.
func (a *Agent) command(name string, args ...string) *exec.Cmd {
	cmd := exec.Command(name, args...)
	cmd.SysProcAttr = &syscall.SysProcAttr{
		Setsid: true,
		Credential: &syscall.Credential{
			Uid: a.user.uid, Gid: a.user.gid, Groups: a.user.groups,
		},
	}
	env := []string{
		"HOME=" + a.user.home,
		"USER=" + User,
		"LOGNAME=" + User,
		"SHELL=/bin/bash",
		"TERM=xterm-256color",
		"LANG=en_US.UTF-8",
		"PATH=/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin",
	}
	env = append(env, toolEnv...)
	// Secrets come first so that the system's own variables win; Studio refuses secret names
	// that would shadow them anyway.
	env = append(env, readEnvironmentFile(envFile)...)
	cmd.Env = append(env, readEnvironmentFile("/etc/environment")...)
	cmd.Dir = a.user.home
	return cmd
}

func readEnvironmentFile(path string) []string {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	var env []string
	for _, line := range strings.Split(string(b), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") || !strings.Contains(line, "=") {
			continue
		}
		env = append(env, line)
	}
	return env
}
