package harnessupdates

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/lukaskoebe/sandbox-studio/internal/npmrelease"
	"github.com/lukaskoebe/sandbox-studio/internal/store"
)

const settingKey = "harness-updates"

// saved is what the service keeps in the settings, under one key.
type saved struct {
	Mode     string                    `json:"mode,omitempty"`
	Releases map[string]*savedRelease  `json:"releases,omitempty"` // by harness
	Skipped  map[string][]string       `json:"skipped,omitempty"`  // harness → versions that didn't work
	Failures []AgentFailure            `json:"failures,omitempty"`
	Boxes    map[string]*savedComputer `json:"computers,omitempty"` // by sandbox ID; one that was seen has an entry
}

// savedRelease is what the last look at a harness's releases found.
type savedRelease struct {
	Version   string    `json:"version,omitempty"`
	Published time.Time `json:"published,omitzero"`
	CheckedAt time.Time `json:"checkedAt,omitzero"`
	Error     string    `json:"error,omitempty"`
}

// savedComputer is what was chosen for a computer, by harness.
type savedComputer struct {
	Harnesses map[string]*choice `json:"harnesses,omitempty"`
}

// choice is the version of a harness a computer has by the user's or Studio's doing, rather than its
// base image's: a rebase, which brings a new root disk, gets it again.
type choice struct {
	Version    string `json:"version,omitempty"`
	Generation int    `json:"generation,omitempty"` // the sandbox's when Version was installed
	Keep       bool   `json:"keep,omitempty"`       // the user keeps this version
	// Trying is the version being installed or tried: with it set after a restart, Studio stopped
	// in between, and the guest may still keep the old one, From. Disk is the generation it was
	// installed in.
	Trying string `json:"trying,omitempty"`
	From   string `json:"from,omitempty"`
	Disk   int    `json:"disk,omitempty"`
}

// The modes.
const (
	ModeOff     = "off"     // look for nothing
	ModeTell    = "tell"    // look once a day and say which computers are behind; the default
	ModeInstall = "install" // also install, in idle computers
)

// State is what the UI shows.
type State struct {
	Mode      string          `json:"mode" enum:"off,tell,install"`
	CheckedAt *time.Time      `json:"checkedAt,omitempty" doc:"When Studio last looked for releases"`
	Error     string          `json:"error,omitempty" doc:"Why the last look failed"`
	Releases  []AgentRelease  `json:"releases" nullable:"false" doc:"The newest stable release of each agent the teammates run that has been out for a day"`
	Computers []AgentComputer `json:"computers" nullable:"false" doc:"The teammates' computers, but for those whose agent updates itself"`
	Failures  []AgentFailure  `json:"failures" nullable:"false" doc:"Versions Studio installed that didn't work. It put the old version back and installs them nowhere else"`
}

// AgentRelease is a harness's release.
type AgentRelease struct {
	Harness     string    `json:"harness" enum:"claude,codex,opencode"`
	Version     string    `json:"version"`
	PublishedAt time.Time `json:"publishedAt"`
	Skipped     bool      `json:"skipped,omitempty" doc:"It didn't work, so Studio waits for the next one"`
}

// What a computer's harness is to the newest release (AgentComputer.State).
const (
	StateCurrent   = "current"
	StateAvailable = "available"
	StateKept      = "kept"
	StateUpdating  = "updating"
	StateRestart   = "restart"
	StateOff       = "off"
)

// AgentComputer is a harness in a computer.
type AgentComputer struct {
	SandboxID     string `json:"sandboxId"`
	EnvironmentID string `json:"environmentId"`
	Name          string `json:"name"`
	Harness       string `json:"harness" enum:"claude,codex,opencode"`
	Version       string `json:"version,omitempty" doc:"The version it has, as far as Studio knows"`
	State         string `json:"state" enum:"current,available,kept,updating,restart,off" doc:"current: it has the newest release; available: it has an older one; kept: the user keeps its version; updating: Studio updates it now; restart: its guest agent is from before Studio could update it by itself, until it restarts; off: it doesn't run"`
	Note          string `json:"note,omitempty" doc:"Why Studio hasn't updated it yet"`
}

// AgentFailure is a version that didn't work in a computer.
type AgentFailure struct {
	Harness       string    `json:"harness" enum:"claude,codex,opencode"`
	Version       string    `json:"version"`
	Previous      string    `json:"previous" doc:"The version the computer had before"`
	SandboxID     string    `json:"sandboxId"`
	EnvironmentID string    `json:"environmentId"`
	Name          string    `json:"name" doc:"The computer's name"`
	Why           string    `json:"why"`
	Stuck         string    `json:"stuck,omitempty" doc:"Why the old version couldn't be put back; absent when it is back"`
	At            time.Time `json:"at"`
}

// load reads the saved state; s.mu is held.
func (s *Service) load(ctx context.Context) (saved, error) {
	d := saved{}
	b, err := s.Store.Setting(ctx, settingKey)
	if err == nil {
		err = json.Unmarshal(b, &d)
	} else if errors.Is(err, store.ErrNotFound) {
		err = nil
	}
	d.Mode = cmp.Or(d.Mode, s.Unset, ModeTell)
	if d.Releases == nil {
		d.Releases = map[string]*savedRelease{}
	}
	if d.Skipped == nil {
		d.Skipped = map[string][]string{}
	}
	if d.Boxes == nil {
		d.Boxes = map[string]*savedComputer{}
	}
	return d, err
}

// read returns the saved state.
func (s *Service) read(ctx context.Context) (saved, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.load(ctx)
}

// edit changes the saved state. Its write outlives ctx: what was done in a computer must be known.
func (s *Service) edit(ctx context.Context, change func(*saved)) error {
	ctx = context.WithoutCancel(ctx)
	s.mu.Lock()
	defer s.mu.Unlock()
	d, err := s.load(ctx)
	if err != nil {
		return err
	}
	change(&d)
	b, err := json.Marshal(d)
	if err != nil {
		return err
	}
	return s.Store.SetSetting(ctx, settingKey, b)
}

// has records that a computer has version since its root disk of generation, and nothing being tried.
func (c *choice) has(version string, generation int) {
	*c = choice{Version: version, Generation: generation, Keep: c.Keep}
}

// choice is harness's in computer id, or nil.
func (d saved) choice(id, harness string) *choice {
	if c := d.Boxes[id]; c != nil {
		return c.Harnesses[harness]
	}
	return nil
}

// choose is choice, made when there is none.
func (d *saved) choose(id, harness string) *choice {
	c := d.Boxes[id]
	if c == nil {
		c = &savedComputer{}
		d.Boxes[id] = c
	}
	if c.Harnesses == nil {
		c.Harnesses = map[string]*choice{}
	}
	if c.Harnesses[harness] == nil {
		c.Harnesses[harness] = &choice{}
	}
	return c.Harnesses[harness]
}

// newer is the release a computer with version of harness is behind of, or "".
func (d saved) newer(harness, version string) string {
	r := d.Releases[harness]
	if d.Mode == ModeOff || r == nil || r.Version == "" || version == "" ||
		slices.Contains(d.Skipped[harness], r.Version) || npmrelease.Compare(r.Version, version) <= 0 {
		return ""
	}
	return r.Version
}

// State describes the setting, the releases and the computers.
func (s *Service) State(ctx context.Context) (State, error) {
	d, err := s.read(ctx)
	out := State{Mode: d.Mode, Releases: []AgentRelease{}, Computers: []AgentComputer{}, Failures: []AgentFailure{}}
	if err != nil || d.Mode == ModeOff {
		return out, err
	}
	out.Failures = append(out.Failures, d.Failures...)
	all, err := s.Store.AllSandboxes(ctx)
	if err != nil {
		return out, err
	}
	used := map[string]bool{}
	for _, sb := range all {
		for _, h := range s.agents(ctx, sb) {
			used[h] = true
			out.Computers = append(out.Computers, s.describe(d, sb, h))
		}
	}
	var problems []string
	for h, r := range d.Releases {
		if !used[h] {
			continue
		}
		if at := r.CheckedAt; !at.IsZero() && (out.CheckedAt == nil || at.After(*out.CheckedAt)) {
			out.CheckedAt = &at
		}
		if r.Error != "" {
			problems = append(problems, r.Error)
		}
		if r.Version != "" {
			out.Releases = append(out.Releases, AgentRelease{Harness: h, Version: r.Version, PublishedAt: r.Published, Skipped: slices.Contains(d.Skipped[h], r.Version)})
		}
	}
	slices.Sort(problems)
	out.Error = strings.Join(problems, "; ")
	slices.SortFunc(out.Releases, func(a, b AgentRelease) int { return cmp.Compare(a.Harness, b.Harness) })
	return out, nil
}

func (s *Service) describe(d saved, sb store.Sandbox, harness string) AgentComputer {
	c := AgentComputer{SandboxID: sb.ID, EnvironmentID: sb.EnvironmentID, Name: sb.Name, Harness: harness, State: StateCurrent}
	s.mem.Lock()
	seen, note := s.seen[sb.ID], s.notes[key{sb.ID, harness}]
	updating := s.updating == key{sb.ID, harness}
	s.mem.Unlock()
	if seen == nil || !s.Computers.Running(sb.ID) {
		c.State = StateOff
		return c
	}
	c.Version = seen.versions[harness]
	ch := d.choice(sb.ID, harness)
	switch {
	case updating:
		c.State = StateUpdating
	case ch != nil && ch.Keep:
		c.State = StateKept
	case !seen.keeps && (d.Mode == ModeInstall || c.Version == ""):
		c.State = StateRestart
	case d.newer(harness, c.Version) != "":
		c.State = StateAvailable
		if d.Mode == ModeInstall {
			c.Note = note
		}
	}
	return c
}

// Harness is what a computer's tools say of a harness's updates.
type Harness struct {
	Keep  bool   // the user keeps its version
	Newer string // the release it is behind of, "" for none or when Studio looks for none
}

// Of describes harness at version in computer id.
func (s *Service) Of(ctx context.Context, id, harness, version string) Harness {
	d, err := s.read(ctx)
	if err != nil {
		return Harness{}
	}
	c := d.choice(id, harness)
	return Harness{Keep: c != nil && c.Keep, Newer: d.newer(harness, version)}
}
