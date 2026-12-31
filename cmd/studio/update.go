package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/lukaskoebe/sandbox-studio/internal/login"
	"github.com/lukaskoebe/sandbox-studio/internal/paths"
	"github.com/lukaskoebe/sandbox-studio/internal/repobackup"
	"github.com/lukaskoebe/sandbox-studio/internal/sandboxes"
	"github.com/lukaskoebe/sandbox-studio/internal/store"
	"github.com/lukaskoebe/sandbox-studio/internal/updates"
	"github.com/lukaskoebe/sandbox-studio/internal/version"
)

// updateRestart ends run so that Studio restarts into a swapped binary, or into the old one
// again after a rollback (restartForUpdate).
type updateRestart struct{ resume updates.Resume }

func (*updateRestart) Error() string { return "restarting for an update" }

// updatesDir holds the downloads, the database backup and the install record.
// rollsBack says whether a start that stopped with err before serving counts against the
// new binary. It doesn't when a signal stopped it (Ctrl-C, a closed terminal, a service
// manager's stop), which signal.NotifyContext records as ctx's cause, or when another program
// holds its address. Either way the start still counts as one of its attempts.
func rollsBack(ctx context.Context, err error) bool {
	if cause := context.Cause(ctx); cause != nil && cause != context.Canceled {
		return false
	}
	return !addrInUse(err)
}

// addrInUse says whether err is a listen on an address something else holds: EADDRINUSE, or
// Windows's WSAEADDRINUSE.
func addrInUse(err error) bool {
	var errno syscall.Errno
	return errors.Is(err, syscall.EADDRINUSE) || errors.As(err, &errno) && errno == 10048
}

func updatesDir(p paths.Paths) string { return filepath.Join(p.Data, "updates") }

// newInstaller returns the installer of automatic updates, or nil and why where Studio can't
// replace itself: a development build (no reason), a binary it can't find, or one that Nix
// manages.
func newInstaller(ctx context.Context, p paths.Paths, st *store.Store, logins *login.Service, mgr *sandboxes.Manager, restart func(), log *slog.Logger) (*updates.Installer, string) {
	if !releaseTag.MatchString(version.Version) || strings.HasSuffix(version.Version, "-dirty") {
		return nil, ""
	}
	exe, err := os.Executable()
	if err == nil {
		exe, err = filepath.EvalSymlinks(exe)
	}
	if err != nil {
		log.Warn("automatic updates are unavailable: the running binary is unknown", "err", err)
		return nil, "Studio can't tell which binary it runs from: " + err.Error()
	}
	if strings.HasPrefix(exe, "/nix/store/") {
		return nil, "This Studio runs from the Nix store, which only Nix changes: update it the way you installed it, through Nix."
	}
	if err := os.MkdirAll(updatesDir(p), 0o700); err != nil {
		log.Warn("automatic updates are unavailable", "err", err)
		return nil, "Studio can't make its updates folder: " + err.Error()
	}
	return &updates.Installer{
		Dir: updatesDir(p), Exe: exe, Current: version.Version, Context: ctx, DB: p.DB(),
		Backup: func(ctx context.Context, path string) error {
			// The repositories go beside it; a rollback leaves them as they are (docs/updates.md).
			if err := st.Backup(ctx, path); err != nil {
				return err
			}
			repos := repobackup.For(path)
			if err := os.RemoveAll(repos); err != nil {
				return err
			}
			return repobackup.Copy(p.Repos(), repos)
		},
		Restart: restart, Log: log,
		Idle: func(ctx context.Context) (bool, string, error) { return idleForUpdate(ctx, st, logins, mgr) },
	}, ""
}

// idleForUpdate reports whether a restart would cut nothing off: no chat turn, template
// build or sign-in is running.
func idleForUpdate(ctx context.Context, st *store.Store, logins *login.Service, mgr *sandboxes.Manager) (bool, string, error) {
	chats, err := st.ChatsInState(ctx, store.ChatRunning)
	if err != nil {
		return false, "", err
	}
	if n := len(chats); n > 0 {
		return false, plural(n, "a chat is", "chats are") + " running", nil
	}
	jobs, err := st.RecoverableBuildJobs(ctx)
	if err != nil {
		return false, "", err
	}
	for _, j := range jobs {
		switch j.Status {
		case store.BuildQueued, store.BuildPreparing, store.BuildSettingUp, store.BuildExporting:
			return false, "a template build is running", nil
		}
	}
	if logins.Busy() {
		return false, "a sign-in is open", nil
	}
	if busy := mgr.Busy(); busy != "" {
		return false, busy, nil
	}
	return true, "", nil
}

func plural(n int, one, many string) string {
	if n == 1 {
		return one
	}
	return fmt.Sprintf("%d %s", n, many)
}

// markServed records that this binary serves, once its health check answers: the install
// that put it in place is done.
func markServed(addr string, resume updates.Resume, in *updates.Installer, served chan<- struct{}, log *slog.Logger) {
	if !resume.Waiting() {
		return
	}
	go func() {
		client := &http.Client{Timeout: 2 * time.Second}
		for range 60 {
			resp, err := client.Get("http://" + addr + "/api/auth/status")
			if err == nil {
				resp.Body.Close()
				if resp.StatusCode == http.StatusOK {
					p := resume.Served(log)
					if in != nil {
						in.SetProgress(p)
					}
					close(served)
					return
				}
			}
			time.Sleep(time.Second)
		}
	}()
}

// restartForUpdate runs after Studio shut down for an update. Under a service manager it
// exits for the manager to start the binary now in place. Otherwise, on Unix, this process
// becomes the new binary; on Windows it starts the new binary and watches it until it
// serves, or rolls it back. It returns the exit status.
func restartForUpdate(resume updates.Resume, log *slog.Logger) int {
	if updates.Supervised() {
		return updates.ExitRestart
	}
	args := noBrowser(os.Args[1:])
	if resume.Exit {
		if err := updates.StartAgain(resume.Exe, args); err != nil {
			log.Error("starting Studio again after rolling back the update", "err", err)
			return 1
		}
		return 0
	}
	p, err := paths.Default()
	if err == nil {
		err = updates.Restart(updatesDir(p), args, log)
	}
	if err != nil {
		log.Error("restarting into the update", "err", err)
		return 1
	}
	return 0
}

// noBrowser is the arguments a restarted Studio gets, so that it doesn't open the browser
// again: args with -no-browser, which a Studio that restarted before has already.
func noBrowser(args []string) []string {
	if slices.Contains(args, "-no-browser") || slices.Contains(args, "--no-browser") {
		return args
	}
	return append([]string{"-no-browser"}, args...)
}

// errRestart ends run so that Studio starts again, as Restart in the Studio menu asks.
var errRestart = errors.New("restarting")

// startAgain starts Studio again after errRestart: its service manager does, or this process
// becomes Studio's binary again (on Windows, it starts that detached).
func startAgain(log *slog.Logger) int {
	if updates.Supervised() {
		return updates.ExitRestart
	}
	exe, err := os.Executable()
	if err == nil {
		exe, err = filepath.EvalSymlinks(exe)
	}
	if err == nil {
		err = updates.StartAgain(exe, noBrowser(os.Args[1:]))
	}
	if err != nil {
		log.Error("starting Studio again", "err", err)
		return 1
	}
	return 0
}
