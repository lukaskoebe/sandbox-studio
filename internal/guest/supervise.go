//go:build linux

package guest

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
)

// Sandboxes have no init system: microsandbox's agentd stays PID 1, which is what lets it
// freeze every process for full snapshots, forks and live checkpoints. Studio runs
// `studio-agent boot` after each VM boot instead, and the supervisor it starts runs the
// services an init would.

const (
	supervisorLock = "/run/studio-agent/supervisor.lock"
	serviceLogDir  = "/var/log/studio"
	serviceLogMax  = 8 << 20
	containerdSock = "/run/containerd/containerd.sock"
	// stopTimeout leaves dockerd the time it needs to stop containers (15 s by default).
	stopTimeout     = 20 * time.Second
	pidPollInterval = 100 * time.Millisecond
	pidRecordMax    = 32
)

// serviceEnv is the environment of every service. /usr/local/bin comes first so that
// containerd finds Studio's runc wrapper (see OCIRuntime).
var serviceEnv = []string{
	"PATH=/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin",
	"LANG=en_US.UTF-8",
}

// Boot starts the supervisor in the background and returns. It does nothing when a
// supervisor already runs, or when systemd is PID 1: sandboxes created before Studio
// dropped systemd start the agent from their own unit. Either way, it links the `studio`
// command to self.
func Boot(self string) error {
	if err := linkCommand(CommandLink, self); err != nil {
		// The command is a convenience; the agent works without it.
		fmt.Fprintf(os.Stderr, "studio-agent: link %s: %v\n", CommandLink, err)
	}
	if err := linkBrowserStandIns("/usr/local/bin", "/usr/bin", self); err != nil {
		fmt.Fprintf(os.Stderr, "studio-agent: link xdg-open: %v\n", err)
	}
	if err := openKVM(kvmDevice); err != nil {
		// Only VMs of the computer's own need it; everything else works without.
		fmt.Fprintf(os.Stderr, "studio-agent: %s: %v\n", kvmDevice, err)
	}
	if comm, _ := os.ReadFile("/proc/1/comm"); strings.TrimSpace(string(comm)) == "systemd" {
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(supervisorLock), 0o755); err != nil {
		return err
	}
	lock, err := os.OpenFile(supervisorLock, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return err
	}
	defer lock.Close()
	if err := syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		if errors.Is(err, syscall.EWOULDBLOCK) {
			return nil
		}
		return fmt.Errorf("lock supervisor: %w", err)
	}
	// The PID of a supervisor from an earlier boot may belong to another process now.
	if err := lock.Truncate(0); err != nil {
		return err
	}
	if err := os.MkdirAll(serviceLogDir, 0o755); err != nil {
		return err
	}
	out, err := os.OpenFile(filepath.Join(serviceLogDir, "supervisor.log"), os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o644)
	if err != nil {
		return err
	}
	defer out.Close()
	cmd := exec.Command(self, "supervise")
	cmd.Dir = "/"
	cmd.Env = serviceEnv
	cmd.Stdout, cmd.Stderr = out, out
	// The supervisor inherits the locked file as fd 3 and holds the lock for its lifetime,
	// so no second boot can slip in between this process exiting and the supervisor
	// locking.
	cmd.ExtraFiles = []*os.File{lock}
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := cmd.Start(); err != nil {
		return err
	}
	return cmd.Process.Release()
}

// Shutdown stops the supervisor and its services, and returns once they are gone or
// timeout passes. Studio runs it before stopping the VM: microsandbox gives the guest
// two seconds and then kills every process, which would take dockerd and its containers
// down without a clean stop.
func Shutdown(timeout time.Duration) error {
	lock, err := os.OpenFile(supervisorLock, os.O_RDWR, 0)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	defer lock.Close()
	return shutdownSupervisor(lock, timeout, func(pid int) error {
		err := syscall.Kill(pid, syscall.SIGTERM)
		if errors.Is(err, syscall.ESRCH) {
			return nil
		}
		return err
	})
}

// shutdownSupervisor polls lock ownership and PID publication together. The supervisor
// can exit before publishing its PID, in which case acquiring the lock ends shutdown early.
func shutdownSupervisor(lock *os.File, timeout time.Duration, signal func(int) error) error {
	deadline := time.Now().Add(timeout)
	signaled := false
	for {
		err := syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
		if err == nil {
			return nil // no supervisor runs
		}
		if !errors.Is(err, syscall.EWOULDBLOCK) {
			return fmt.Errorf("lock supervisor: %w", err)
		}
		if !signaled {
			pid, ready, err := readSupervisorPID(lock)
			if err != nil {
				return err
			}
			if ready {
				if signal == nil {
					return errors.New("signal supervisor: no signal callback")
				}
				if err := signal(pid); err != nil {
					return fmt.Errorf("signal supervisor: %w", err)
				}
				signaled = true
			}
		}
		remaining := time.Until(deadline)
		if remaining <= 0 {
			if signaled {
				return errors.New("supervisor did not stop in time")
			}
			return errors.New("supervisor did not publish PID in time")
		}
		time.Sleep(min(pidPollInterval, remaining))
	}
}

// readSupervisorPID treats an empty or not-yet-terminated record as pending. Requiring the
// newline written by Supervise avoids mistaking a partially published PID for a process ID.
func readSupervisorPID(r io.ReaderAt) (int, bool, error) {
	var record [pidRecordMax]byte
	n, err := r.ReadAt(record[:], 0)
	if err != nil && !errors.Is(err, io.EOF) {
		return 0, false, err
	}
	if n == 0 {
		return 0, false, nil
	}
	if n == len(record) && record[n-1] != '\n' {
		return 0, false, errors.New("supervisor PID record is too long")
	}
	if record[n-1] != '\n' {
		return 0, false, nil
	}
	text := string(record[:n])
	pid, err := strconv.Atoi(strings.TrimSpace(text))
	if err != nil || pid <= 1 {
		return 0, false, fmt.Errorf("supervisor lock holds no PID: %q", text)
	}
	return pid, true, nil
}

// service is a long-running process the supervisor keeps alive.
type service struct {
	name string
	path string
	args []string
	// before runs ahead of every start; it returns early when ctx is done.
	before func(ctx context.Context)
}

// Supervise runs containerd, dockerd and the agent until ctx is done, restarting them when
// they exit, and then stops them in reverse order. lock is the supervisor lock Boot passed
// down.
func Supervise(ctx context.Context, log *slog.Logger, self string, lock *os.File) error {
	// The lock is already held through the inherited file; this fails if Supervise wasn't
	// started by Boot.
	if err := syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		return fmt.Errorf("supervisor lock (start it with `studio-agent boot`): %w", err)
	}
	syscall.CloseOnExec(int(lock.Fd()))
	// Shutdown reads the PID from the lock file to know whom to stop.
	if err := lock.Truncate(0); err != nil {
		return err
	}
	if _, err := lock.WriteAt([]byte(strconv.Itoa(os.Getpid())+"\n"), 0); err != nil {
		return err
	}
	if err := prepareDisks(); err != nil {
		return err
	}
	// Every user writes to the temporary directories, and only removes its own files there.
	for _, dir := range []string{"/tmp", "/var/tmp"} {
		if err := os.Chmod(dir, 0o777|os.ModeSticky); err != nil {
			log.Warn("opening a temporary directory to everyone", "dir", dir, "err", err)
		}
	}
	if err := clearBuildTemp("/tmp", buildTemp, 0); err != nil {
		log.Warn("clearing the image build's temporary files", "err", err)
	}
	// A home that can't be seeded still works, without some of the image's dotfiles.
	if err := prepareHome(); err != nil {
		log.Warn("seeding the home disk", "err", err)
	}
	// A rebase's new root disk doesn't point at the home's Claude Code yet.
	if err := linkClaude(); err != nil {
		log.Warn("linking Claude Code", "err", err)
	}
	// Nothing else runs the services while the lock is held, so a pid file left by an
	// unclean shutdown is stale.
	os.Remove("/var/run/docker.pid")

	services := []service{
		{name: "containerd", path: "/usr/bin/containerd"},
		{
			name:   "dockerd",
			path:   "/usr/bin/dockerd",
			args:   []string{"--containerd=" + containerdSock},
			before: func(ctx context.Context) { waitForSocket(ctx, containerdSock) },
		},
		{name: "agent", path: self, args: []string{"connect"}},
	}
	// The browser image has no Docker; its VM runs only the agent.
	services = slices.DeleteFunc(services, func(s service) bool {
		_, err := os.Stat(s.path)
		return err != nil
	})
	return superviseAll(ctx, log, serviceLogDir, services, time.Second)
}

func superviseAll(ctx context.Context, log *slog.Logger, logDir string, services []service, minBackoff time.Duration) error {
	type running struct {
		cancel context.CancelFunc
		done   chan struct{}
	}
	var all []running
	for _, s := range services {
		out, err := openServiceLog(logDir, s.name)
		if err != nil {
			return err
		}
		sctx, cancel := context.WithCancel(context.Background())
		done := make(chan struct{})
		go func() {
			defer close(done)
			defer out.Close()
			s.run(sctx, log, out, minBackoff)
		}()
		all = append(all, running{cancel, done})
	}
	<-ctx.Done()
	for i := len(all) - 1; i >= 0; i-- {
		all[i].cancel()
		<-all[i].done
	}
	return nil
}

// run starts the service and restarts it with backoff until ctx is done, then stops it.
func (s service) run(ctx context.Context, log *slog.Logger, out io.Writer, minBackoff time.Duration) {
	backoff := minBackoff
	for ctx.Err() == nil {
		if s.before != nil {
			s.before(ctx)
			if ctx.Err() != nil {
				return
			}
		}
		cmd := exec.Command(s.path, s.args...)
		cmd.Dir = "/"
		cmd.Env = serviceEnv
		cmd.Stdout, cmd.Stderr = out, out
		// Services don't outlive a crashed supervisor, whose successor starts them again.
		cmd.SysProcAttr = &syscall.SysProcAttr{Pdeathsig: syscall.SIGTERM}
		start := time.Now()
		err := cmd.Start()
		if err == nil {
			done := make(chan error, 1)
			go func() { done <- cmd.Wait() }()
			select {
			case err = <-done:
			case <-ctx.Done():
				cmd.Process.Signal(syscall.SIGTERM)
				select {
				case <-done:
				case <-time.After(stopTimeout):
					cmd.Process.Kill()
					<-done
				}
				return
			}
		}
		if time.Since(start) > time.Minute {
			backoff = minBackoff
		}
		log.Warn("service exited; restarting", "service", s.name, "err", err, "in", backoff)
		select {
		case <-time.After(backoff):
		case <-ctx.Done():
			return
		}
		backoff = min(backoff*2, 30*time.Second)
	}
}

// buildTemp are the directories in /tmp that installing the harnesses as root leaves in
// images before v0.8.1. The agent's harness writes there and fails on a root-owned one.
var buildTemp = []string{"opencode"}

// clearBuildTemp removes each named directory in tmp that owner (root) owns. One the agent
// made itself is left alone; a symlink is never followed.
func clearBuildTemp(tmp string, names []string, owner uint32) error {
	var errs []error
	for _, name := range names {
		path := filepath.Join(tmp, name)
		st, err := os.Lstat(path)
		if err != nil {
			if !errors.Is(err, os.ErrNotExist) {
				errs = append(errs, err)
			}
			continue
		}
		if !st.IsDir() || st.Sys().(*syscall.Stat_t).Uid != owner {
			continue
		}
		errs = append(errs, os.RemoveAll(path))
	}
	return errors.Join(errs...)
}

// prepareDisks gives the owned disks, which microsandbox mounts root-owned, the ownership
// and modes the services expect.
func prepareDisks() error {
	acct, err := lookupAccount(User)
	if err != nil {
		return err
	}
	if err := os.Chown(Workdir, int(acct.uid), int(acct.gid)); err != nil {
		return err
	}
	if err := os.Chmod(Workdir, 0o755); err != nil {
		return err
	}
	for dir, mode := range map[string]os.FileMode{
		"/var/lib/docker/containerd-root": 0o711,
		"/var/lib/docker/docker-root":     0o710,
	} {
		if err := os.MkdirAll(dir, mode); err != nil {
			return err
		}
		if err := os.Chmod(dir, mode); err != nil {
			return err
		}
	}
	return nil
}

func waitForSocket(ctx context.Context, path string) {
	for ctx.Err() == nil {
		if c, err := net.DialTimeout("unix", path, time.Second); err == nil {
			c.Close()
			return
		}
		select {
		case <-time.After(200 * time.Millisecond):
		case <-ctx.Done():
		}
	}
}

func openServiceLog(dir, name string) (*cappedLog, error) {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(filepath.Join(dir, name+".log"), os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o644)
	if err != nil {
		return nil, err
	}
	return &cappedLog{f: f, max: serviceLogMax}, nil
}

// cappedLog is a log file that starts over when it reaches max bytes, so that a chatty
// service can't fill the root disk.
type cappedLog struct {
	mu  sync.Mutex
	f   *os.File
	n   int64
	max int64
}

func (l *cappedLog) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.n+int64(len(p)) > l.max {
		if err := l.f.Truncate(0); err == nil {
			if _, err := l.f.Seek(0, io.SeekStart); err == nil {
				l.n = 0
			}
		}
	}
	n, err := l.f.Write(p)
	l.n += int64(n)
	return n, err
}

func (l *cappedLog) Close() error { return l.f.Close() }
