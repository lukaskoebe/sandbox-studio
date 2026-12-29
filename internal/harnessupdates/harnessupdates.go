// Package harnessupdates keeps the coding agents in teammates' computers up to date: Claude Code,
// Codex and OpenCode (docs/harnesses.md#updating-by-itself). Once a day it looks for the newest
// stable release that has been out for a day. By default it only tells which computers are behind;
// "Install when idle" installs it in running computers where nothing works, one at a time. Each
// install is tried before the old version goes, and undone when the new one doesn't work.
//
// It also remembers which version a computer was given, by hand or by itself, and installs it again
// after a rebase brought the base image's.
package harnessupdates

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"math/rand/v2"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/lukaskoebe/sandbox-studio/internal/agentproto"
	"github.com/lukaskoebe/sandbox-studio/internal/chat"
	"github.com/lukaskoebe/sandbox-studio/internal/events"
	"github.com/lukaskoebe/sandbox-studio/internal/npmrelease"
	"github.com/lukaskoebe/sandbox-studio/internal/sandboxes"
	"github.com/lukaskoebe/sandbox-studio/internal/store"
	"github.com/lukaskoebe/sandbox-studio/internal/teammates"
)

const (
	// Age is how long a release must be out: a bad one is usually withdrawn within a day.
	Age         = 24 * time.Hour
	interval    = 24 * time.Hour // between two looks for releases
	retryLook   = time.Hour      // after one that failed
	seenFor     = time.Hour      // how long what a computer has installed is trusted
	retryUpdate = 24 * time.Hour // after an install that failed, as for a download
	retryChat   = 6 * time.Hour  // after no chat started before the install
)

// Pace is how often the service looks at the computers and how long it waits.
type Pace struct {
	Every time.Duration // between two looks at the computers
	Delay time.Duration // the longest wait before an install, picked at random
	Quiet time.Duration // how long a computer's chats must have been quiet
}

// DefaultPace is a running Studio's.
var DefaultPace = Pace{Every: time.Minute, Delay: 30 * time.Minute, Quiet: 10 * time.Minute}

// Releases finds a harness's newest stable release from before a time (npmrelease.Finder).
type Releases interface {
	Aged(ctx context.Context, harness string, by time.Time) (npmrelease.Release, error)
}

// Computers is what the service needs of the computers (sandboxes.Manager).
type Computers interface {
	HarnessComputers(ctx context.Context) ([]store.Sandbox, error)
	Running(id string) bool
	Tools(ctx context.Context, envID, id string) (sandboxes.Tools, error)
	HarnessBusy(ctx context.Context, sb store.Sandbox, harness string) (string, error)
	BeginHarnessUpdate(id, harness string) (done func(), ok bool)
	InstallHarness(ctx context.Context, sb store.Sandbox, harness, version string) (sandboxes.Tools, error)
	SettleHarness(ctx context.Context, id, harness string, restore bool) (sandboxes.Tools, error)
}

// Chats is what the service needs of the chats (chat.Service).
type Chats interface {
	Working(ctx context.Context, sb store.Sandbox, quiet time.Duration) (string, error)
	CheckAgent(ctx context.Context, sb store.Sandbox, launch chat.Launch) error
	HarnessUpdated(sandboxID, harness string) bool
}

// Service updates the harnesses.
type Service struct {
	Store     *store.Store
	Releases  Releases
	Computers Computers
	Chats     Chats
	// Launch plans the agent of a chat on harness in a computer (api.Server.HarnessLaunch).
	Launch func(ctx context.Context, sb store.Sandbox, harness string) (chat.Launch, error)
	Bus    *events.Bus
	Log    *slog.Logger
	Pace   Pace             // DefaultPace when zero
	Unset  string           // the mode until the user picks one; ModeTell when empty
	Now    func() time.Time // time.Now when nil
	// Rand picks a wait below its argument; nil picks at random.
	Rand func(time.Duration) time.Duration

	mu      sync.Mutex // guards the saved state
	passing sync.Mutex // held by a pass: one install runs at a time
	kick    chan struct{}
	once    sync.Once

	mem      sync.Mutex // guards the rest
	seen     map[string]*seen
	notes    map[key]string    // why a computer waits
	later    map[key]time.Time // when to try again after a failure that isn't the version's
	updating key
	next     time.Time // when the next install may start; zero with nothing to install
}

type key struct{ sandbox, harness string }

// seen is what a computer had installed when it was last asked.
type seen struct {
	at         time.Time
	generation int
	versions   map[string]string
	keeps      bool // its guest agent keeps a version it replaces
}

func (s *Service) now() time.Time {
	if s.Now != nil {
		return s.Now()
	}
	return time.Now()
}

func (s *Service) pace() Pace {
	if s.Pace == (Pace{}) {
		return DefaultPace
	}
	return s.Pace
}

func (s *Service) wait() time.Duration {
	d := s.pace().Delay
	switch {
	case d <= 0:
		return 0
	case s.Rand != nil:
		return s.Rand(d)
	}
	return rand.N(d)
}

func (s *Service) kicks() chan struct{} {
	s.once.Do(func() { s.kick = make(chan struct{}, 1) })
	return s.kick
}

func (s *Service) wake() {
	select {
	case s.kicks() <- struct{}{}:
	default:
	}
}

// Run looks at the computers every now and then until ctx ends.
func (s *Service) Run(ctx context.Context) {
	t := time.NewTicker(s.pace().Every)
	defer t.Stop()
	for {
		if err := s.Pass(ctx); err != nil && ctx.Err() == nil {
			s.Log.Warn("updating coding agents", "err", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		case <-s.kicks():
		}
	}
}

// ErrMode is a mode there isn't.
var ErrMode = errors.New("the mode is off, tell or install")

// SetMode sets the mode and has the next pass start now.
func (s *Service) SetMode(ctx context.Context, mode string) (State, error) {
	if mode != ModeOff && mode != ModeTell && mode != ModeInstall {
		return State{}, ErrMode
	}
	if err := s.edit(ctx, func(d *saved) { d.Mode = mode }); err != nil {
		return State{}, err
	}
	s.wake()
	return s.State(ctx)
}

// SetKeep has a computer keep the version of harness it has, or no longer.
func (s *Service) SetKeep(ctx context.Context, sb store.Sandbox, harness string, keep bool) (sandboxes.Tools, error) {
	t, err := s.Computers.Tools(ctx, sb.EnvironmentID, sb.ID)
	if err != nil {
		return t, err
	}
	version := versionOf(t, harness)
	if version == "" {
		return t, fmt.Errorf("%w: the computer has no %s", sandboxes.ErrInvalidHarnessUpdate, harness)
	}
	err = s.edit(ctx, func(d *saved) {
		c := d.choose(sb.ID, harness)
		c.Keep = keep
		if c.Trying == "" {
			c.Version, c.Generation = version, sb.Generation
		}
	})
	s.wake()
	return t, err
}

// Chosen records the version of harness the user installed in a computer.
func (s *Service) Chosen(ctx context.Context, sb store.Sandbox, harness, version string) {
	s.Connected(sb.ID)
	if err := s.edit(ctx, func(d *saved) {
		d.choose(sb.ID, harness).has(version, sb.Generation)
	}); err != nil {
		s.Log.Warn("recording a coding agent's version", "sandbox", sb.ID, "err", err)
	}
}

// Connected is told that a computer's guest agent connected: it may have another version now.
func (s *Service) Connected(id string) {
	s.mem.Lock()
	delete(s.seen, id)
	s.mem.Unlock()
	s.wake()
}

// agents are the harnesses Studio updates in computer sb: those its teammate runs on. Others in the computer
// can't be tried, as they aren't set up. A terminal-only teammate's Claude Code updates itself.
func (s *Service) agents(ctx context.Context, sb store.Sandbox) []string {
	if !sandboxes.Public(sb) || sb.TeammateID == "" {
		return nil
	}
	t, err := s.Store.Teammate(ctx, sb.EnvironmentID, sb.TeammateID)
	if err != nil {
		return nil
	}
	if t.ProviderID != "" {
		if p, err := s.Store.Provider(ctx, sb.EnvironmentID, t.ProviderID); err != nil || teammates.TerminalOnly(p.Kind) {
			return nil
		}
	}
	runs := []string{t.Harness}
	for _, h := range t.Harnesses {
		runs = append(runs, h.Harness)
	}
	return slices.DeleteFunc(slices.Clone(agentproto.UpdatableHarnesses), func(h string) bool { return !slices.Contains(runs, h) })
}

// Pass looks for releases when that is due and at each running computer, and updates at most one.
func (s *Service) Pass(ctx context.Context) error {
	s.passing.Lock()
	defer s.passing.Unlock()
	if err := s.look(ctx); err != nil {
		return err
	}
	boxes, err := s.Computers.HarnessComputers(ctx)
	if err != nil {
		return err
	}
	for _, sb := range boxes {
		s.survey(ctx, sb)
	}
	rand.Shuffle(len(boxes), func(i, j int) { boxes[i], boxes[j] = boxes[j], boxes[i] })
	d, err := s.read(ctx)
	if err != nil {
		return err
	}
	for _, sb := range boxes {
		if done, err := s.goOn(ctx, d, sb); done || err != nil {
			return err
		}
	}
	return s.installNext(ctx, d, boxes)
}

// look asks for the releases of the harnesses the teammates run whose last look is a day old, and
// forgets the computers that are gone.
func (s *Service) look(ctx context.Context) error {
	d, err := s.read(ctx)
	if err != nil {
		return err
	}
	all, err := s.Store.AllSandboxes(ctx)
	if err != nil {
		return err
	}
	exists, used := map[string]bool{}, map[string]bool{}
	for _, sb := range all {
		exists[sb.ID] = true
		for _, h := range s.agents(ctx, sb) {
			used[h] = true
		}
	}
	for id := range d.Boxes {
		if !exists[id] {
			if err := s.edit(ctx, func(d *saved) {
				for id := range d.Boxes {
					if !exists[id] {
						delete(d.Boxes, id)
					}
				}
			}); err != nil {
				return err
			}
			break
		}
	}
	if d.Mode == ModeOff {
		return nil
	}
	now := s.now()
	for _, h := range agentproto.UpdatableHarnesses {
		r := d.Releases[h]
		if !used[h] {
			continue
		}
		if r != nil {
			due := interval
			if r.Error != "" {
				due = retryLook
			}
			if since := now.Sub(r.CheckedAt); since >= 0 && since < due {
				continue
			}
		}
		found, ferr := s.Releases.Aged(ctx, h, now.Add(-Age))
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err := s.edit(ctx, func(d *saved) {
			r := d.Releases[h]
			if r == nil {
				r = &savedRelease{}
				d.Releases[h] = r
			}
			r.CheckedAt, r.Error = now, ""
			switch {
			case errors.Is(ferr, npmrelease.ErrNoneAged): // the last one found stays
			case ferr != nil:
				r.Error = ferr.Error()
			default:
				r.Version, r.Published = found.Version, found.Published
				// What a version did is news until the next one is there.
				d.Failures = slices.DeleteFunc(d.Failures, func(f AgentFailure) bool {
					return f.Harness == h && npmrelease.Compare(found.Version, f.Version) > 0
				})
			}
		}); err != nil {
			return err
		}
		if ferr != nil && !errors.Is(ferr, npmrelease.ErrNoneAged) {
			s.Log.Warn("looking for a coding agent's releases", "harness", h, "err", ferr)
		}
		s.changed(store.Sandbox{})
	}
	return nil
}

// survey asks computer sb what it has, unless that is known, and brings its choices up to date.
func (s *Service) survey(ctx context.Context, sb store.Sandbox) {
	s.mem.Lock()
	was := s.seen[sb.ID]
	s.mem.Unlock()
	if was != nil && was.generation == sb.Generation && s.now().Sub(was.at) < seenFor {
		return
	}
	t, err := s.Computers.Tools(ctx, sb.EnvironmentID, sb.ID)
	if err != nil && !errors.Is(err, sandboxes.ErrGuestTooOld) {
		s.Log.Debug("asking a computer for its coding agents", "sandbox", sb.ID, "err", err)
		return
	}
	s.note(sb, t)
	if err := s.edit(ctx, func(d *saved) { d.adopt(sb, t) }); err != nil {
		s.Log.Warn("recording a computer's coding agents", "sandbox", sb.ID, "err", err)
	}
	if was == nil {
		s.changed(sb)
	}
}

// note remembers what computer sb has installed.
func (s *Service) note(sb store.Sandbox, t sandboxes.Tools) {
	n := &seen{at: s.now(), generation: sb.Generation, versions: map[string]string{}, keeps: t.Keeps}
	for _, h := range t.Harnesses {
		n.versions[h.Harness] = h.Version
	}
	s.mem.Lock()
	if s.seen == nil {
		s.seen = map[string]*seen{}
	}
	s.seen[sb.ID] = n
	s.mem.Unlock()
}

// adopt brings the choices for computer sb in line with what it has: a version somebody installed
// in the computer itself is the choice now, and so is a new base image's newer one. A new fork, whose
// root disk is the base image's too, has its source's choices.
func (d *saved) adopt(sb store.Sandbox, t sandboxes.Tools) {
	if d.Boxes[sb.ID] == nil {
		c := &savedComputer{}
		d.Boxes[sb.ID] = c
		if from := d.Boxes[sb.ForkedFromID]; sb.ForkedFromID != "" && from != nil {
			for h, ch := range from.Harnesses {
				if ch.Version != "" {
					*d.choose(sb.ID, h) = choice{Version: ch.Version, Generation: -1, Keep: ch.Keep}
				}
			}
		}
	}
	for h, c := range d.Boxes[sb.ID].Harnesses {
		has := versionOf(t, h)
		if has == "" || c.Trying != "" {
			continue
		}
		if c.Generation == sb.Generation || has == c.Version || !c.Keep && npmrelease.Compare(has, c.Version) > 0 {
			c.Version, c.Generation = has, sb.Generation
		}
	}
}

func versionOf(t sandboxes.Tools, harness string) string {
	for _, h := range t.Harnesses {
		if h.Harness == harness {
			return h.Version
		}
	}
	return ""
}

// goOn finishes in computer sb what Studio's stop cut off, and installs what a rebase took away.
// done says that it worked on the computer.
func (s *Service) goOn(ctx context.Context, d saved, sb store.Sandbox) (done bool, err error) {
	box := d.Boxes[sb.ID]
	s.mem.Lock()
	has := s.seen[sb.ID]
	s.mem.Unlock()
	if box == nil || has == nil || !has.keeps {
		return false, nil
	}
	for h, c := range box.Harnesses {
		switch {
		case c.Trying != "":
			if done := s.finish(ctx, sb, h, *c); done {
				return true, nil
			}
		case c.Generation != sb.Generation && c.Version != "" && has.versions[h] != "" && !s.waiting(sb, h):
			if done, err := s.update(ctx, sb, h, has.versions[h], c.Version, false); done || err != nil {
				return done, err
			}
		}
	}
	return false, nil
}

// waiting says whether an earlier failure keeps harness in sb from being tried now.
func (s *Service) waiting(sb store.Sandbox, harness string) bool {
	s.mem.Lock()
	defer s.mem.Unlock()
	return s.now().Before(s.later[key{sb.ID, harness}])
}

// installNext updates one of the computers that are behind, once a wait picked at random is over.
func (s *Service) installNext(ctx context.Context, d saved, boxes []store.Sandbox) error {
	type job struct {
		sb            store.Sandbox
		harness       string
		from, version string
	}
	var jobs []job
	if d.Mode == ModeInstall {
		for _, sb := range boxes {
			s.mem.Lock()
			has := s.seen[sb.ID]
			s.mem.Unlock()
			if has == nil || !has.keeps {
				continue
			}
			for _, h := range s.agents(ctx, sb) {
				c := d.choice(sb.ID, h)
				if v := d.newer(h, has.versions[h]); v != "" && (c == nil || !c.Keep) && !s.waiting(sb, h) {
					jobs = append(jobs, job{sb, h, has.versions[h], v})
				}
			}
		}
	}
	s.mem.Lock()
	switch now := s.now(); {
	case len(jobs) == 0:
		s.next = time.Time{}
	case s.next.IsZero():
		s.next = now.Add(s.wait())
	}
	due := !s.next.IsZero() && !s.now().Before(s.next)
	s.mem.Unlock()
	if !due {
		return nil
	}
	for _, j := range jobs {
		done, err := s.update(ctx, j.sb, j.harness, j.from, j.version, true)
		if done {
			s.mem.Lock()
			s.next = s.now().Add(s.wait())
			s.mem.Unlock()
		}
		if done || err != nil {
			return err
		}
	}
	return nil
}

// say keeps why harness in sb isn't updated, for the UI, and when to try again.
func (s *Service) say(sb store.Sandbox, harness, why string, again time.Duration) {
	k := key{sb.ID, harness}
	s.mem.Lock()
	defer s.mem.Unlock()
	if s.notes == nil {
		s.notes, s.later = map[key]string{}, map[key]time.Time{}
	}
	s.notes[k] = why
	delete(s.later, k)
	if again > 0 {
		s.later[k] = s.now().Add(again)
	}
}

// update installs version of harness in computer sb in place of from, tries it, and puts from back
// when it doesn't work. mustChat installs it only where a chat can try it; what a rebase took away
// ran there before and is installed anyway. done is false when the computer is busy, which leaves
// the turn to another.
func (s *Service) update(ctx context.Context, sb store.Sandbox, harness, from, version string, mustChat bool) (done bool, err error) {
	busy, err := s.busy(ctx, sb, harness)
	if err != nil {
		s.Log.Debug("looking whether a computer is idle", "sandbox", sb.ID, "err", err)
		return false, nil // it may just have stopped
	}
	if busy != "" {
		s.say(sb, harness, "Waiting: "+busy+".", 0)
		return false, nil
	}
	end, ok := s.begin(sb, harness)
	if !ok {
		return false, nil
	}
	defer end()
	// The user may have installed another one since the last look.
	if t, err := s.Computers.Tools(ctx, sb.EnvironmentID, sb.ID); err != nil || versionOf(t, harness) != from {
		if err == nil {
			s.note(sb, t)
		}
		return false, nil
	}
	launch, chats, why := s.launch(ctx, sb, harness)
	if mustChat && !chats {
		s.say(sb, harness, "No chat can try it: "+why, retryLook)
		return false, nil
	}
	if chats {
		// One that doesn't start now would say nothing about the new version.
		if err := s.Chats.CheckAgent(ctx, sb, launch); err != nil {
			if ctx.Err() != nil {
				return true, ctx.Err()
			}
			s.Log.Info("not updating a coding agent: no chat starts with the version it has", "sandbox", sb.ID, "harness", harness, "err", err)
			s.say(sb, harness, "No chat starts there with the version it has: "+err.Error(), retryChat)
			return true, nil
		}
	}
	if err := s.edit(ctx, func(d *saved) {
		c := d.choose(sb.ID, harness)
		c.Trying, c.From, c.Disk = version, from, sb.Generation
	}); err != nil {
		return true, err
	}
	s.Log.Info("updating a coding agent", "sandbox", sb.ID, "harness", harness, "from", from, "to", version)
	t, err := s.Computers.InstallHarness(ctx, sb, harness, version)
	if err != nil {
		if ctx.Err() != nil || !s.answers(ctx, sb) {
			return true, ctx.Err() // finish sees what became of it
		}
		s.Log.Warn("updating a coding agent", "sandbox", sb.ID, "harness", harness, "version", version, "err", err)
		s.say(sb, harness, err.Error(), retryUpdate)
		return true, s.edit(ctx, func(d *saved) {
			c := d.choose(sb.ID, harness)
			if c.Version == "" {
				c.has(from, sb.Generation)
			}
			c.Trying = ""
		})
	}
	return true, s.try(ctx, sb, harness, from, version, t.Broken, launch, chats)
}

// begin marks the computer as being updated.
func (s *Service) begin(sb store.Sandbox, harness string) (end func(), ok bool) {
	done, ok := s.Computers.BeginHarnessUpdate(sb.ID, harness)
	if !ok {
		return nil, false
	}
	s.mem.Lock()
	s.updating = key{sb.ID, harness}
	s.mem.Unlock()
	return func() {
		s.mem.Lock()
		s.updating = key{}
		s.mem.Unlock()
		done()
		s.changed(sb)
	}, true
}

// changed has the UI read the state again.
func (s *Service) changed(sb store.Sandbox) {
	if s.Bus != nil {
		s.Bus.Publish(events.Event{Topic: events.TopicSandboxes, EnvironmentID: sb.EnvironmentID, SandboxID: sb.ID})
	}
}

func (s *Service) busy(ctx context.Context, sb store.Sandbox, harness string) (string, error) {
	why, err := s.Chats.Working(ctx, sb, s.pace().Quiet)
	if err != nil || why != "" {
		return why, err
	}
	return s.Computers.HarnessBusy(ctx, sb, harness)
}

// launch plans the chat agent that tries harness in sb. ok is false, with why, when none can start,
// as while the provider needs a sign-in or the teammate runs on its fallback.
func (s *Service) launch(ctx context.Context, sb store.Sandbox, harness string) (l chat.Launch, ok bool, why string) {
	if !slices.Contains(s.agents(ctx, sb), harness) {
		return l, false, "the computer's teammate has no chats on it."
	}
	l, err := s.Launch(ctx, sb, harness)
	switch {
	case err != nil:
		return l, false, err.Error()
	case l.Harness == nil || l.Harness.Name() != harness:
		return l, false, "its teammate runs something else now."
	}
	return l, true, ""
}

// answers says whether computer sb still runs: a check that fails as it stops says nothing about
// the version.
func (s *Service) answers(ctx context.Context, sb store.Sandbox) bool {
	_, err := s.Computers.Tools(ctx, sb.EnvironmentID, sb.ID)
	return err == nil
}

// try checks the version just installed and settles it. broken says it doesn't even run.
func (s *Service) try(ctx context.Context, sb store.Sandbox, harness, from, version, broken string, launch chat.Launch, chats bool) error {
	for i := 0; broken == "" && chats; i++ {
		err := s.Chats.CheckAgent(ctx, sb, launch)
		if err == nil {
			break
		}
		if ctx.Err() != nil || !s.answers(ctx, sb) {
			return ctx.Err()
		}
		if i == 1 { // twice, so a hiccup doesn't condemn it
			broken = "no chat starts with it: " + err.Error()
		}
	}
	t, err := s.Computers.SettleHarness(ctx, sb.ID, harness, broken != "")
	if err != nil {
		if ctx.Err() != nil || !s.answers(ctx, sb) {
			return ctx.Err()
		}
		s.Log.Warn("settling a coding agent's update", "sandbox", sb.ID, "harness", harness, "restore", broken != "", "err", err)
	} else {
		s.note(sb, t)
	}
	s.say(sb, harness, "", 0)
	if broken == "" {
		s.Log.Info("updated a coding agent", "sandbox", sb.ID, "harness", harness, "version", version)
		err = s.edit(ctx, func(d *saved) {
			d.choose(sb.ID, harness).has(version, sb.Generation)
		})
	} else {
		f := AgentFailure{Harness: harness, Version: version, Previous: from, SandboxID: sb.ID, EnvironmentID: sb.EnvironmentID, Name: sb.Name, Why: clip(broken), At: s.now().UTC()}
		if err != nil {
			f.Stuck = clip(err.Error())
		}
		s.Log.Warn("a coding agent's update didn't work; the old version is back", "sandbox", sb.ID, "harness", harness, "version", version, "previous", from, "why", broken, "stuck", f.Stuck)
		err = s.edit(ctx, func(d *saved) {
			d.choose(sb.ID, harness).has(from, sb.Generation)
			if !slices.Contains(d.Skipped[harness], version) {
				d.Skipped[harness] = append(d.Skipped[harness], version)
			}
			d.Failures = append(slices.DeleteFunc(d.Failures, func(o AgentFailure) bool { return o.Harness == harness && o.Version == version }), f)
		})
	}
	s.Chats.HarnessUpdated(sb.ID, harness)
	return err
}

func clip(why string) string {
	why = strings.TrimSpace(why)
	if len(why) > 500 {
		why = strings.ToValidUTF8(why[:500], "") + "…"
	}
	return why
}

// finish goes on with an update that Studio's or the computer's stop cut off, once the computer is
// idle: it tries the version when that is installed, and else forgets it, with the old one in place.
func (s *Service) finish(ctx context.Context, sb store.Sandbox, harness string, c choice) (done bool) {
	if busy, err := s.busy(ctx, sb, harness); err != nil || busy != "" {
		return false
	}
	end, ok := s.begin(sb, harness)
	if !ok {
		return false
	}
	defer end()
	t, err := s.Computers.Tools(ctx, sb.EnvironmentID, sb.ID)
	if err == nil && versionOf(t, harness) == c.Trying && c.Disk == sb.Generation {
		launch, chats, _ := s.launch(ctx, sb, harness)
		err = s.try(ctx, sb, harness, c.From, c.Trying, "", launch, chats)
	} else if err == nil {
		if versionOf(t, harness) == "" { // cut off between the two: only the kept one is left
			_, err = s.Computers.SettleHarness(ctx, sb.ID, harness, true)
			if err != nil && strings.Contains(err.Error(), agentproto.NoKeptHarness) {
				err = nil
			}
		}
		// Only once the kept one is back may it be forgotten: it may be the last.
		if err == nil {
			t, err = s.Computers.SettleHarness(ctx, sb.ID, harness, false)
		}
		if err == nil {
			s.note(sb, t)
			err = s.edit(ctx, func(d *saved) { d.choose(sb.ID, harness).Trying = "" })
		}
	}
	if err != nil {
		// The guest may still install it: the next pass looks again.
		s.Log.Info("finishing a coding agent's update", "sandbox", sb.ID, "harness", harness, "err", err)
		return false
	}
	return true
}
