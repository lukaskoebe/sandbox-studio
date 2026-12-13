package agentcall

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/lukaskoebe/sandbox-studio/internal/agenthook"
	"github.com/lukaskoebe/sandbox-studio/internal/agentproto"
)

// studioHome is a guest's home with ~/studio cloned from the Studio repository, which is a bare
// repository on disk that git reaches through insteadOf, as the gateway would.
type studioHome struct {
	t          *testing.T
	home, bare string
}

func (s *studioHome) git(dir string, args ...string) string {
	s.t.Helper()
	cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
	out, err := cmd.CombinedOutput()
	if err != nil {
		s.t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

func (s *studioHome) work() string { return filepath.Join(s.home, "studio") }

func (s *studioHome) write(p, content string) {
	s.t.Helper()
	full := filepath.Join(s.work(), p)
	if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
		s.t.Fatal(err)
	}
	if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
		s.t.Fatal(err)
	}
}

func newStudioHome(t *testing.T) *studioHome {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("no git binary")
	}
	dir := t.TempDir()
	s := &studioHome{t: t, home: filepath.Join(dir, "home"), bare: filepath.Join(dir, "teammate.git")}
	config := filepath.Join(dir, "gitconfig")
	// A config file reads a backslash as an escape: on Windows the path is written with
	// slashes, which git takes there too.
	if err := os.WriteFile(config, []byte("[user]\n\tname = Iris\n\temail = iris@example.com\n[url \""+filepath.ToSlash(s.bare)+"\"]\n\tinsteadOf = "+agentproto.StudioRemote+"\n[init]\n\tdefaultBranch = main\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GIT_CONFIG_GLOBAL", config)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	t.Setenv("HOME", s.home)
	seed := filepath.Join(dir, "seed")
	if err := os.MkdirAll(seed, 0o755); err != nil {
		t.Fatal(err)
	}
	s.git(dir, "init", "-q", "--bare", s.bare)
	s.git(dir, "init", "-q", seed)
	if err := os.WriteFile(filepath.Join(seed, "README.md"), []byte("# Iris\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	s.git(seed, "add", "-A")
	s.git(seed, "commit", "-q", "-m", "Start")
	s.git(seed, "push", "-q", s.bare, "HEAD:refs/heads/main")
	if err := os.MkdirAll(s.home, 0o755); err != nil {
		t.Fatal(err)
	}
	s.git(s.home, "clone", "-q", agentproto.StudioRemote, "studio")
	return s
}

func TestStudioRescue(t *testing.T) {
	s := newStudioHome(t)
	ctx := context.Background()
	o := HookOptions{Home: s.home, Chat: "c-1"}
	wip := func() string {
		out, _ := exec.Command("git", "-C", s.bare, "rev-parse", "-q", "--verify", "refs/heads/wip/c-1").Output()
		return strings.TrimSpace(string(out))
	}

	// Nothing to save.
	if err := studioRescue(ctx, o, "s-1"); err != nil || wip() != "" {
		t.Fatalf("a clean clone: %v, wip %q", err, wip())
	}
	// An untracked and a staged file are saved; the clone stays as it was.
	s.write("one-time/2026-12-12/draft.md", "first\n")
	s.write("memory/x.md", "x\n")
	s.git(s.work(), "add", "memory/x.md")
	head := s.git(s.work(), "rev-parse", "HEAD")
	status := s.git(s.work(), "status", "--porcelain")
	if err := studioRescue(ctx, o, "s-1"); err != nil {
		t.Fatal(err)
	}
	first := wip()
	if first == "" {
		t.Fatal("no wip/c-1")
	}
	if got := s.git(s.bare, "show", "wip/c-1:one-time/2026-12-12/draft.md"); got != "first" {
		t.Errorf("draft.md on wip/c-1: %q", got)
	}
	if msg := s.git(s.bare, "log", "-1", "--format=%an %B", "wip/c-1"); !strings.HasPrefix(msg, "Iris Work in progress at the end of a turn") || !strings.HasSuffix(msg, "Chat: c-1") {
		t.Errorf("message: %s", msg)
	}
	if s.git(s.work(), "rev-parse", "HEAD") != head || s.git(s.work(), "status", "--porcelain") != status {
		t.Error("the rescue changed the clone")
	}
	if s.git(s.bare, "rev-parse", "main") != head {
		t.Error("the rescue moved main")
	}
	// Unchanged, nothing new is pushed; changed, the branch moves on, a fast-forward.
	if err := studioRescue(ctx, o, "s-1"); err != nil || wip() != first {
		t.Fatalf("again: %v, %s", err, wip())
	}
	s.write("one-time/2026-12-12/draft.md", "second\n")
	if err := studioRescue(ctx, o, "s-1"); err != nil {
		t.Fatal(err)
	}
	if second := wip(); second == first {
		t.Fatal("wip/c-1 didn't move")
	}
	s.git(s.bare, "merge-base", "--is-ancestor", first, "wip/c-1")

	// Committed and not pushed counts too; a session started by hand has a branch of its own.
	s.git(s.work(), "add", "-A")
	s.git(s.work(), "commit", "-q", "-m", "Draft")
	if err := studioRescue(ctx, HookOptions{Home: s.home}, "abc"); err != nil {
		t.Fatal(err)
	}
	if got := s.git(s.bare, "show", "wip/session-abc:memory/x.md"); got != "x" {
		t.Errorf("wip/session-abc: %q", got)
	}
	if msg := s.git(s.bare, "log", "-1", "--format=%B", "wip/session-abc"); strings.Contains(msg, "Chat:") {
		t.Errorf("a session started by hand names a chat: %s", msg)
	}
	// A name that can't be a branch is no rescue.
	if err := studioRescue(ctx, HookOptions{Home: s.home, Chat: "../x"}, ""); err != nil {
		t.Errorf("a bad name: %v", err)
	}
	// Not the Studio repository: nothing happens.
	s.git(s.work(), "config", "remote.origin.url", "https://example.com/other.git")
	if err := studioRescue(ctx, HookOptions{Home: s.home, Chat: "c-2"}, ""); err != nil {
		t.Errorf("another repository: %v", err)
	}
}

func TestStudioSessionStart(t *testing.T) {
	s := newStudioHome(t)
	ctx := context.Background()
	o := HookOptions{Home: s.home}
	// Another computer, or Studio, commits to main.
	other := filepath.Join(t.TempDir(), "other")
	s.git(s.home, "clone", "-q", agentproto.StudioRemote, other)
	if err := os.WriteFile(filepath.Join(other, "notes.md"), []byte("n\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	s.git(other, "add", "-A")
	s.git(other, "commit", "-q", "-m", "Elsewhere")
	s.git(other, "push", "-q", "origin", "HEAD:main")

	// A clone with changes is left as it is, and the agent is told.
	s.write("memory/x.md", "x\n")
	note := studioSessionStart(ctx, o)
	if !strings.Contains(note, "~/studio (your Studio repository) has 1 changed file you haven't committed") {
		t.Errorf("note: %q", note)
	}
	if s.git(s.work(), "rev-parse", "HEAD") == s.git(s.bare, "rev-parse", "main") {
		t.Error("a clone with changes was pulled")
	}
	// Clean, it is pulled, and only the README is pointed at.
	if err := os.Remove(filepath.Join(s.work(), "memory", "x.md")); err != nil {
		t.Fatal(err)
	}
	if note := studioSessionStart(ctx, o); note != studioReadme {
		t.Errorf("note: %q", note)
	}
	if s.git(s.work(), "rev-parse", "HEAD") != s.git(s.bare, "rev-parse", "main") {
		t.Error("the clean clone wasn't pulled")
	}
	// Commits not pushed are named.
	s.write("memory/y.md", "y\n")
	s.git(s.work(), "add", "-A")
	s.git(s.work(), "commit", "-q", "-m", "Mine")
	if note := studioSessionStart(ctx, o); note != studioReadme+"\n\n~/studio has 1 commit you haven't pushed: `git push`." {
		t.Errorf("note: %q", note)
	}
}

// The session-start hook adds the note to Studio's context, and the stop hook rescues.
func TestHooksKeepStudioRepository(t *testing.T) {
	s := newStudioHome(t)
	h, _ := agenthook.Lookup("claude")
	fc := &fakeCaller{reply: func(string, json.RawMessage) (any, error) {
		return agenthook.Result{Context: "From Studio."}, nil
	}}
	s.write("memory/x.md", "x\n")
	var out bytes.Buffer
	in := `{"session_id":"s-9","hook_event_name":"SessionStart","source":"startup","cwd":"/workspace"}`
	if err := RunHook(context.Background(), h, agenthook.SessionStart, strings.NewReader(in), &out, HookOptions{Caller: fc, Home: s.home, Chat: "c-9"}); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), `From Studio.\n\n~/studio is your Studio repository, for your own work: read ~/studio/README.md`) ||
		!strings.Contains(out.String(), `\n\n~/studio (your Studio repository) has 1 changed file`) {
		t.Errorf("session start: %s", out.String())
	}
	// Studio hears the chat, for the notes of a task's thread.
	var ev agenthook.Event
	if len(fc.calls) != 1 || json.Unmarshal(fc.calls[0].Params, &ev) != nil || ev.Chat != "c-9" {
		t.Errorf("session start's call: %+v", fc.calls)
	}
	out.Reset()
	in = `{"session_id":"s-9","hook_event_name":"Stop","cwd":"/workspace"}`
	_ = RunHook(context.Background(), h, agenthook.Stop, strings.NewReader(in), &out, HookOptions{Caller: fc, Home: s.home, Chat: "c-9"})
	if got := s.git(s.bare, "show", "wip/c-9:memory/x.md"); got != "x" {
		t.Errorf("wip/c-9: %q", got)
	}
}

// A rescue Studio refuses, or one cut short, isn't lost silently: the next session start tells
// the agent, once, and the work stays in the clone.
func TestStudioRescueFailureIsTold(t *testing.T) {
	s := newStudioHome(t)
	ctx := context.Background()
	hook := filepath.Join(s.bare, "hooks", "pre-receive")
	if err := os.WriteFile(hook, []byte("#!/bin/sh\necho 'Sandbox Studio: push to wip/c-1 refused, 1 problem' >&2\nexit 1\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	s.write("memory/x.md", "x\n")
	if err := studioRescue(ctx, HookOptions{Home: s.home, Chat: "c-1"}, ""); err == nil {
		t.Fatal("a refused rescue succeeded")
	}
	note := studioSessionStart(ctx, HookOptions{Home: s.home})
	if !strings.Contains(note, "couldn't save ~/studio's unpushed work to wip/c-1") || !strings.Contains(note, "push to wip/c-1 refused, 1 problem") {
		t.Errorf("note: %q", note)
	}
	if again := studioSessionStart(ctx, HookOptions{Home: s.home}); strings.Contains(again, "couldn't save") {
		t.Errorf("told twice: %q", again)
	}
	// A rescue that lands takes the note away.
	if err := os.Remove(hook); err != nil {
		t.Fatal(err)
	}
	if err := studioRescue(ctx, HookOptions{Home: s.home, Chat: "c-1"}, ""); err != nil {
		t.Fatal(err)
	}
	if note := studioSessionStart(ctx, HookOptions{Home: s.home}); strings.Contains(note, "couldn't save") {
		t.Errorf("note after a rescue landed: %q", note)
	}
	// A session started by hand with an upper-case id gets a lower-case branch.
	s.write("memory/y.md", "y\n")
	if err := studioRescue(ctx, HookOptions{Home: s.home}, "AbC"); err != nil {
		t.Fatal(err)
	}
	s.git(s.bare, "rev-parse", "--verify", "refs/heads/wip/session-abc")
}

// The stop hook has the time a push takes: the harnesses allow it 15 seconds.
func TestStopHookDeadline(t *testing.T) {
	o := HookOptions{}
	o.defaults(agenthook.Stop)
	if o.Deadline != stopDeadline || stopDeadline >= 15*time.Second || stopDeadline <= HookDeadline {
		t.Errorf("stop deadline %s", o.Deadline)
	}
}
