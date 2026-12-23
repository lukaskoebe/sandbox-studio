package connected

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/lukaskoebe/sandbox-studio/internal/childproc"
	"github.com/lukaskoebe/sandbox-studio/internal/store"
	"github.com/lukaskoebe/sandbox-studio/internal/version"
	"github.com/lukaskoebe/sandbox-studio/internal/webauth"
)

// The way there: the system's ssh, with the user's own config, keys and known hosts, and never a
// question. One ssh keeps a forward to the other Studio's loopback port, and another runs
// `studio login-url` there, as the user would by hand.

const (
	// upTimeout is how long ssh may take to have the forward up, a slow VPN's handshake included.
	upTimeout = 25 * time.Second
	// answerTimeout is how long the other Studio may take to answer a login or a check.
	answerTimeout = 15 * time.Second
	maxSSHOutput  = 16 << 10
	maxAnswer     = 64 << 10
)

// Problem is why a connection isn't there, as the user reads it.
type Problem struct {
	Text string
	// Wait is set when trying again by itself can't help, and may ask the user something: an SSH
	// agent that confirms each use of a key would ask on every try.
	Wait bool
}

func (p *Problem) Error() string { return p.Text }

func problem(format string, args ...any) *Problem {
	return &Problem{Text: fmt.Sprintf(format, args...)}
}

func waitProblem(format string, args ...any) *Problem {
	return &Problem{Text: fmt.Sprintf(format, args...), Wait: true}
}

var (
	hostPattern    = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9_.@:%-]{0,254}$`)
	programPattern = regexp.MustCompile(`^[A-Za-z0-9_./~\\][A-Za-z0-9_./~+@:\\-]{0,254}$`)
)

// link is a connection that is up: the forward, and a login at the other Studio.
type link struct {
	far  string // the other Studio's own address, 127.0.0.1:7878
	tr   *http.Transport
	stop func()
	done chan struct{} // closed once ssh ended
	why  func() error  // why ssh ended, after done

	mu       sync.Mutex
	cookie   string
	renewing chan struct{} // held while a new login is on its way
	logins   func(ctx context.Context, old string) (string, error)
}

// sshArgs come before the host in every call.
func (s *Service) sshArgs(more ...string) []string {
	args := slices.Clone(s.SSHArgs)
	for _, o := range append([]string{
		"BatchMode=yes", "ConnectTimeout=15", "ServerAliveInterval=15", "ServerAliveCountMax=3",
		// A connection of its own: a shared one (ControlMaster) would keep the forward after this ssh.
		"ControlMaster=no", "ControlPath=none",
		"RequestTTY=no", "RemoteCommand=none", "PermitLocalCommand=no", "ForwardAgent=no", "ForwardX11=no",
	}, more...) {
		args = append(args, "-o", o)
	}
	return args
}

func (s *Service) ssh(ctx context.Context, args ...string) *exec.Cmd {
	program := s.SSH
	if program == "" {
		program = "ssh"
	}
	cmd := exec.CommandContext(ctx, program, args...)
	// The messages are read below. A jump host's ssh doesn't get the options here, BatchMode among
	// them: without a terminal and an askpass it has nowhere to ask.
	cmd.Env = append(os.Environ(), "LC_ALL=C", "SSH_ASKPASS_REQUIRE=never")
	alone(cmd)
	childproc.Tie(cmd)
	// What ssh started, such as a jump host's ssh, holds its stderr and may outlive it.
	cmd.WaitDelay = 2 * time.Second
	return cmd
}

// tail keeps the end of what a program writes.
type tail struct {
	mu sync.Mutex
	b  []byte
}

func (t *tail) Write(p []byte) (int, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.b = append(t.b, p...)
	if over := len(t.b) - maxSSHOutput; over > 0 {
		t.b = append([]byte(nil), t.b[over:]...)
	}
	return len(p), nil
}

func (t *tail) reset() {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.b = nil
}

func (t *tail) String() string {
	t.mu.Lock()
	defer t.mu.Unlock()
	return string(t.b)
}

// dial connects to c's Studio. old is the login of the connection before, which the new one
// replaces there.
func (s *Service) dial(ctx context.Context, c store.ConnectedStudio, old string) (_ *link, err error) {
	far := net.JoinHostPort("127.0.0.1", strconv.Itoa(c.Port))
	network, local, spec, clean, err := forwardAt()
	if err != nil {
		return nil, err
	}
	run, cancel := context.WithCancel(context.WithoutCancel(ctx))
	// The user's own forwards for this host may be taken by an ssh of theirs: that is no reason to
	// give up, so the socket says whether this one is up, not ExitOnForwardFailure.
	// Not on Windows, where another program could have taken the port in between.
	exit := "ExitOnForwardFailure=no"
	if network != "unix" {
		exit = "ExitOnForwardFailure=yes"
	}
	args := append(s.sshArgs(exit, "StreamLocalBindUnlink=yes"), "-N", "-L", spec+":"+far, "--", c.Host)
	cmd := s.ssh(run, args...)
	var out tail
	cmd.Stderr = &out
	if err := cmd.Start(); err != nil {
		cancel()
		clean()
		if errors.Is(err, exec.ErrNotFound) {
			return nil, waitProblem("This computer has no ssh command")
		}
		return nil, problem("ssh didn't start: %v", err)
	}
	closeJob, jerr := childproc.Contain(cmd, 0)
	if jerr != nil {
		closeJob = func() {}
		s.log().Warn("ssh may outlive a Studio that crashes", "err", jerr)
	}
	l := &link{far: far, done: make(chan struct{}), stop: cancel, renewing: make(chan struct{}, 1)}
	var waitErr error
	go func() {
		waitErr = cmd.Wait()
		cancel()
		closeJob()
		clean()
		close(l.done)
	}()
	l.why = func() error { return s.sshProblem(c, out.String(), waitErr) }
	defer func() {
		if err != nil {
			l.close()
		}
	}()

	dialer := &net.Dialer{Timeout: 5 * time.Second}
	if err := s.waitUp(ctx, l, c, func() bool {
		if network == "unix" {
			_, err := os.Stat(local)
			return err == nil
		}
		conn, err := dialer.DialContext(ctx, network, local)
		if err == nil {
			conn.Close()
		}
		return err == nil
	}); err != nil {
		return nil, err
	}
	l.tr = &http.Transport{
		Proxy: nil, DisableCompression: true, MaxIdleConnsPerHost: 16, IdleConnTimeout: 90 * time.Second,
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			return dialer.DialContext(ctx, network, local)
		},
	}
	l.logins = func(ctx context.Context, old string) (string, error) { return s.login(ctx, c, l, old) }
	if l.cookie, err = l.logins(ctx, old); err != nil {
		return nil, err
	}
	out.reset() // what it said so far isn't why it ends later
	return l, nil
}

// forwardAt is where the forward listens: a socket in a folder only the user reads, or on Windows,
// whose ssh forwards none, a free loopback port. The other Studio wants a login either way.
func forwardAt() (network, addr, spec string, clean func(), err error) {
	if runtime.GOOS == "windows" {
		l, err := net.Listen("tcp4", "127.0.0.1:0")
		if err != nil {
			return "", "", "", nil, err
		}
		addr := l.Addr().String()
		l.Close()
		return "tcp4", addr, addr, func() {}, nil
	}
	// The path has to fit a socket address, about 100 bytes: nothing of the Studio's name in it.
	dir, err := os.MkdirTemp("", "studio-ssh-")
	if err != nil {
		return "", "", "", nil, err
	}
	sock := filepath.Join(dir, "s")
	return "unix", sock, sock, func() { _ = os.RemoveAll(dir) }, nil
}

// sweep removes the folders of a Studio that crashed: nothing answers at their sockets.
func sweep() {
	socks, _ := filepath.Glob(filepath.Join(os.TempDir(), "studio-ssh-*", "s"))
	for _, sock := range socks {
		if c, err := net.DialTimeout("unix", sock, time.Second); err == nil {
			c.Close()
		} else if errors.Is(err, syscall.ECONNREFUSED) {
			_ = os.RemoveAll(filepath.Dir(sock))
		}
	}
}

func (s *Service) waitUp(ctx context.Context, l *link, c store.ConnectedStudio, up func() bool) error {
	deadline := time.NewTimer(upTimeout)
	defer deadline.Stop()
	for {
		if up() {
			return nil
		}
		select {
		case <-l.done:
			return l.why()
		case <-ctx.Done():
			return ctx.Err()
		case <-deadline.C:
			return problem("%s didn't answer over SSH", c.Host)
		case <-time.After(30 * time.Millisecond):
		}
	}
}

// close ends the connection and waits for ssh to be gone.
func (l *link) close() {
	l.stop()
	<-l.done
	if l.tr != nil {
		l.tr.CloseIdleConnections()
	}
}

// login asks for a login link on the other computer, as its owner would, and redeems it in place
// of the login old.
func (s *Service) login(ctx context.Context, c store.ConnectedStudio, l *link, old string) (string, error) {
	link, err := s.loginURL(ctx, c, l.far)
	if err != nil {
		return "", err
	}
	select {
	case <-l.done:
		return "", l.why() // on Windows, another program may listen in its place
	default:
	}
	u, err := url.Parse(link)
	if err != nil {
		return "", problem("The studio command on %s gave no login link", c.Host)
	}
	body, _ := json.Marshal(map[string]string{"token": strings.TrimPrefix(u.Fragment, "studio-login=")})
	ctx, cancel := context.WithTimeout(ctx, answerTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "http://"+l.far+"/api/auth/exchange", bytes.NewReader(body))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", userAgent()) // what its list of logins shows
	if old != "" {
		req.AddCookie(&http.Cookie{Name: webauth.SessionCookie, Value: old})
	}
	resp, err := l.tr.RoundTrip(req)
	if err != nil {
		return "", s.noAnswer(c)
	}
	defer resp.Body.Close()
	for _, k := range resp.Cookies() {
		if k.Name == webauth.SessionCookie && k.Value != "" {
			return k.Value, nil
		}
	}
	return "", problem("The Studio on %s didn't take the login (HTTP %d)", c.Host, resp.StatusCode)
}

func userAgent() string {
	name, _ := os.Hostname()
	return strings.TrimSpace("Sandbox Studio/" + version.Version + " on " + name)
}

func (s *Service) noAnswer(c store.ConnectedStudio) error {
	return problem("%s answers over SSH, but no Studio answers there on port %d. Start it there", c.Host, c.Port)
}

// programs are the studio commands to try: the one given, else the one the shell finds, then the
// installer's place, which a command over SSH on Linux doesn't look in.
func programs(c store.ConnectedStudio) []string {
	if c.Program != "" {
		return []string{c.Program}
	}
	return []string{"studio", "~/.local/bin/studio"}
}

func (s *Service) loginURL(ctx context.Context, c store.ConnectedStudio, far string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, upTimeout)
	defer cancel()
	var failed error
	for _, program := range programs(c) {
		cmd := s.ssh(ctx, append(s.sshArgs("ClearAllForwardings=yes"), "--", c.Host, program, "-addr", far, "login-url")...)
		var stdout, stderr tail
		cmd.Stdout, cmd.Stderr = &stdout, &stderr
		err := cmd.Run()
		if link := findLogin(stdout.String()); link != "" {
			return link, nil
		}
		if ctx.Err() != nil {
			return "", problem("The studio command on %s didn't answer", c.Host)
		}
		said := lastLine(stderr.String())
		var exit *exec.ExitError
		switch {
		case errors.As(err, &exit) && exit.ExitCode() == 255:
			return "", s.sshProblem(c, stderr.String(), err)
		case notFound(exit, stderr.String()):
			if failed == nil {
				failed = waitProblem("The studio command wasn't found on %s: install Studio there, or give the command's path", c.Host)
			}
		case strings.Contains(stderr.String(), "is it running?"):
			return "", s.noAnswer(c)
		case said != "":
			failed = problem("The studio command on %s says: %s", c.Host, said)
			if c.Program == "" {
				failed = problem("The studio command on %s says: %s. If that isn't Studio's own command, give its path", c.Host, said)
			}
		default:
			// A computer's own studio command, the agents', has no login-url.
			failed = waitProblem("%q on %s gave no login link: give the path of that Studio's own command", program, c.Host)
		}
	}
	return "", failed
}

// findLogin is the login link among what the command printed, after a login shell's greetings.
func findLogin(out string) string {
	for _, f := range slices.Backward(strings.Fields(out)) {
		if strings.HasPrefix(f, "http://") && strings.Contains(f, "#studio-login=") {
			return f
		}
	}
	return ""
}

func notFound(exit *exec.ExitError, stderr string) bool {
	if exit == nil {
		return false
	}
	return exit.ExitCode() == 127 || strings.Contains(stderr, "is not recognized") || strings.Contains(stderr, "No such file or directory")
}

func lastLine(out string) string {
	lines := strings.Split(strings.TrimSpace(out), "\n")
	line := strings.TrimSpace(lines[len(lines)-1])
	if r := []rune(line); len(r) > 300 {
		line = string(r[:300]) + "…"
	}
	return line
}

// sshProblem says why ssh gave up.
func (s *Service) sshProblem(c store.ConnectedStudio, out string, err error) error {
	// A forward of the user's own that is taken, or a connection through this one that was refused.
	lines := slices.DeleteFunc(strings.Split(out, "\n"), func(l string) bool {
		return strings.HasPrefix(l, "bind ") || strings.HasPrefix(l, "channel ")
	})
	out = strings.Join(lines, "\n")
	has := func(parts ...string) bool {
		return slices.ContainsFunc(parts, func(p string) bool { return strings.Contains(out, p) })
	}
	switch {
	case has("REMOTE HOST IDENTIFICATION HAS CHANGED"):
		return waitProblem("%s shows another host key than before. If you know why, take the old one out of ~/.ssh/known_hosts, then run “ssh %s” once", c.Host, c.Host)
	case has("Host key verification failed"):
		return waitProblem("This computer doesn't know %s's host key yet. Run “ssh %s” once in a terminal and confirm it", c.Host, c.Host)
	case has("Permission denied", "Too many authentication failures"):
		help := ""
		if os.Getenv("SSH_AUTH_SOCK") == "" && runtime.GOOS != "windows" {
			help = ". Studio was started without an SSH agent (SSH_AUTH_SOCK)"
		}
		return waitProblem("%s didn't take this computer's SSH key: “ssh %s” has to work without asking for a password%s", c.Host, c.Host, help)
	case has("Could not resolve hostname"):
		return problem("%s isn't a name this computer finds, or it is offline", c.Host)
	case has("Connection refused"):
		return problem("%s has no SSH server that answers", c.Host)
	case has("timed out", "No route to host", "Network is unreachable", "Host is down"):
		return problem("%s doesn't answer: it may be off, or on another network", c.Host)
	}
	if said := lastLine(out); said != "" {
		return problem("ssh to %s: %s", c.Host, said)
	}
	if err != nil {
		return problem("ssh to %s ended: %v", c.Host, err)
	}
	return problem("ssh to %s ended", c.Host)
}

func (l *link) login() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.cookie
}

// again gets a new login in place of old, which the other Studio no longer takes. Requests that
// find out together ask once.
func (l *link) again(ctx context.Context, old string) error {
	select {
	case l.renewing <- struct{}{}:
		defer func() { <-l.renewing }()
	case <-ctx.Done():
		return ctx.Err()
	}
	if l.login() != old {
		return nil
	}
	c, err := l.logins(ctx, old)
	if err == nil {
		l.mu.Lock()
		l.cookie = c
		l.mu.Unlock()
	}
	return err
}

// signedIn asks the other Studio whether the login is still good.
func (l *link) signedIn(ctx context.Context) (bool, error) {
	ctx, cancel := context.WithTimeout(ctx, answerTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://"+l.far+"/api/auth/status", nil)
	if err != nil {
		return false, err
	}
	req.AddCookie(&http.Cookie{Name: webauth.SessionCookie, Value: l.login()})
	resp, err := l.tr.RoundTrip(req)
	if err != nil {
		return false, err
	}
	defer resp.Body.Close()
	var v struct {
		Authenticated bool `json:"authenticated"`
	}
	if resp.StatusCode != http.StatusOK {
		return false, fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	err = json.NewDecoder(io.LimitReader(resp.Body, maxAnswer)).Decode(&v)
	return v.Authenticated, err
}

// logout ends the login there, so that its list doesn't fill with ones nobody uses.
func (l *link) logout() {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "http://"+l.far+"/api/auth/logout", nil)
	if err != nil {
		return
	}
	req.AddCookie(&http.Cookie{Name: webauth.SessionCookie, Value: l.login()})
	if resp, err := l.tr.RoundTrip(req); err == nil {
		resp.Body.Close()
	}
}
