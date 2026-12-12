package gitreview

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"sort"
	"sync"
	"time"

	"github.com/lukaskoebe/sandbox-studio/internal/agentproto"
	"github.com/lukaskoebe/sandbox-studio/internal/events"
	"github.com/lukaskoebe/sandbox-studio/internal/store"
	"github.com/lukaskoebe/sandbox-studio/internal/studiorepo"
)

// live/approvals in the computers' checkouts (docs/design/studio-repository.md, phase 4): what
// of a teammate's waits for the user, written into ~/studio/live/approvals/<kind>/open.md of
// each of its computers whose ~/studio is a clone. Studio writes them once the clone is there
// (CloneStudioRepo, also after a restart or a reconnect, when the clone already exists), a
// moment after any approval of the environment changes (approval events, debounced), and every
// 30 seconds, since how long an action is held changes without an event. A computer gets the
// files only when they differ from what it got last; one that is off or unreachable is skipped
// and gets them when it connects again. The files go as home files (agentproto.HomeFile), as
// the clone's hooks do: every kind's file every time, so none is left behind.

const (
	liveDebounce = 2 * time.Second
	liveEvery    = 30 * time.Second
	liveListMax  = 500 // pending approvals read per environment
)

// studioLive is the state of live/ across computers.
type studioLive struct {
	mu sync.Mutex
	// cloned are the computers whose ~/studio is a clone, by ID, with their environment.
	cloned map[string]string
	// written is the digest of what each computer got last.
	written map[string][sha256.Size]byte
	// dirty are the environments to write again, and since when.
	dirty map[string]time.Time
	wake  chan struct{}
}

func (s *Service) liveState() *studioLive {
	s.liveOnce.Do(func() {
		s.live = &studioLive{cloned: map[string]string{}, written: map[string][sha256.Size]byte{}, dirty: map[string]time.Time{},
			wake: make(chan struct{}, 1)}
	})
	return s.live
}

// liveCloned notes that sb's ~/studio is a clone, and writes its live/ now.
func (s *Service) liveCloned(ctx context.Context, sb store.Sandbox) {
	l := s.liveState()
	l.mu.Lock()
	l.cloned[sb.ID] = sb.EnvironmentID
	delete(l.written, sb.ID) // a computer that connects again gets them again
	l.mu.Unlock()
	if err := s.writeLive(ctx, sb.EnvironmentID, []string{sb.ID}); err != nil {
		s.Log.Info("studio repository: live/approvals", "sandbox", sb.ID, "err", err)
	}
}

// RunStudioLive keeps live/approvals current in the computers until ctx ends.
func (s *Service) RunStudioLive(ctx context.Context) {
	tick := time.NewTicker(liveEvery)
	defer tick.Stop()
	for ctx.Err() == nil {
		var ch <-chan events.Event
		unsubscribe := func() {}
		if s.Bus != nil {
			ch, unsubscribe = s.Bus.Subscribe()
		}
		s.followLive(ctx, ch, tick.C)
		unsubscribe()
		// Dropped for falling behind: write every environment once more.
		s.liveDirtyAll()
	}
}

// followLive writes live/ as events come, until ctx ends or ch closes.
func (s *Service) followLive(ctx context.Context, ch <-chan events.Event, tick <-chan time.Time) {
	l := s.liveState()
	debounce := time.NewTimer(liveDebounce)
	defer debounce.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case e, ok := <-ch:
			if !ok {
				return
			}
			if (e.Topic == events.TopicApprovals || e.Topic == events.TopicTeammates) && e.EnvironmentID != "" {
				l.mu.Lock()
				if _, ok := l.dirty[e.EnvironmentID]; !ok {
					l.dirty[e.EnvironmentID] = time.Now()
				}
				l.mu.Unlock()
				debounce.Reset(liveDebounce)
			}
		case <-debounce.C:
			s.liveFlush(ctx)
		case <-tick:
			s.liveDirtyAll()
			s.liveFlush(ctx)
		}
	}
}

func (s *Service) liveDirtyAll() {
	l := s.liveState()
	l.mu.Lock()
	defer l.mu.Unlock()
	for _, env := range l.cloned {
		if _, ok := l.dirty[env]; !ok {
			l.dirty[env] = time.Now()
		}
	}
}

// liveFlush writes live/ in the computers of the environments marked dirty.
func (s *Service) liveFlush(ctx context.Context) {
	l := s.liveState()
	l.mu.Lock()
	byEnv := map[string][]string{}
	for id, env := range l.cloned {
		if _, ok := l.dirty[env]; ok {
			byEnv[env] = append(byEnv[env], id)
		}
	}
	l.dirty = map[string]time.Time{}
	l.mu.Unlock()
	envs := make([]string, 0, len(byEnv))
	for env := range byEnv {
		envs = append(envs, env)
	}
	sort.Strings(envs)
	for _, env := range envs {
		if ctx.Err() != nil {
			return
		}
		if err := s.writeLive(ctx, env, byEnv[env]); err != nil {
			s.Log.Info("studio repository: live/approvals", "environment", env, "err", err)
		}
	}
}

// writeLive writes live/approvals in the computers ids of environment env, those connected and
// of a teammate whose repository is on, where they differ from what each got last.
func (s *Service) writeLive(ctx context.Context, env string, ids []string) error {
	if s.Studio == nil {
		return nil
	}
	sandboxes, err := s.Store.Sandboxes(ctx, env)
	if err != nil {
		return err
	}
	byID := map[string]store.Sandbox{}
	for _, sb := range sandboxes {
		byID[sb.ID] = sb
	}
	l := s.liveState()
	var targets []store.Sandbox
	for _, id := range ids {
		sb, ok := byID[id]
		if !ok {
			l.mu.Lock()
			delete(l.cloned, id) // removed
			delete(l.written, id)
			l.mu.Unlock()
			continue
		}
		if _, connected := s.Studio.Connected(id); connected && sb.TeammateID != "" {
			targets = append(targets, sb)
		}
	}
	if len(targets) == 0 {
		return nil
	}
	pending, err := s.Store.Approvals(ctx, env, store.StatusPending, liveListMax)
	if err != nil {
		return err
	}
	names := map[string]string{}
	for _, sb := range sandboxes {
		names[sb.ID] = sb.Name
	}
	files := map[string]map[string][]byte{} // by teammate
	for _, sb := range targets {
		if _, ok := files[sb.TeammateID]; !ok {
			tm, err := s.Store.Teammate(ctx, env, sb.TeammateID)
			if err != nil || !tm.StudioRepo {
				files[sb.TeammateID] = nil
				continue
			}
			var reqs []studiorepo.LiveRequest
			for _, a := range pending {
				if owner, ok := byID[a.SandboxID]; ok && owner.TeammateID == tm.ID && !liveNotice(a.Kind) {
					reqs = append(reqs, s.liveRequest(a, names[a.SandboxID]))
				}
			}
			sort.SliceStable(reqs, func(i, j int) bool { return reqs[i].Since.Before(reqs[j].Since) })
			files[sb.TeammateID] = studiorepo.LiveFiles(reqs, studiorepo.SettingsInRepository(tm))
		}
		fs := files[sb.TeammateID]
		if fs == nil {
			continue
		}
		digest := liveDigest(fs)
		l.mu.Lock()
		same := l.written[sb.ID] == digest
		l.mu.Unlock()
		if same {
			continue
		}
		home := make([]agentproto.HomeFile, 0, len(fs))
		for p, c := range fs {
			home = append(home, agentproto.HomeFile{Path: agentproto.StudioDir + "/" + p, Content: string(c), Mode: 0o644})
		}
		sort.Slice(home, func(i, j int) bool { return home[i].Path < home[j].Path })
		wctx, cancel := context.WithTimeout(ctx, 20*time.Second)
		err := s.Studio.WriteHomeFiles(wctx, sb.ID, home)
		cancel()
		if err != nil {
			s.Log.Info("studio repository: writing live/approvals", "sandbox", sb.ID, "err", err)
			continue
		}
		l.mu.Lock()
		l.written[sb.ID] = digest
		l.mu.Unlock()
	}
	return nil
}

// liveDigest is a digest of the files: a computer gets them again only when they changed.
func liveDigest(fs map[string][]byte) [sha256.Size]byte {
	paths := make([]string, 0, len(fs))
	for p := range fs {
		paths = append(paths, p)
	}
	sort.Strings(paths)
	h := sha256.New()
	for _, p := range paths {
		h.Write([]byte(p + "\x00"))
		h.Write(fs[p])
		h.Write([]byte{0})
	}
	var out [sha256.Size]byte
	copy(out[:], h.Sum(nil))
	return out
}

// liveNotice reports whether a kind is a notice or a record rather than a request that waits for
// the user: a reminder still to come, a job that ended.
func liveNotice(kind string) bool {
	switch kind {
	case "chat.reminder", "job.ended", "git.sign", "mcp.watched", "mcp.limited":
		return true
	}
	return false
}

// liveRequest is a pending approval as live/approvals lists it.
func (s *Service) liveRequest(a store.Approval, computer string) studiorepo.LiveRequest {
	r := studiorepo.LiveRequest{ID: a.ID, Kind: a.Kind, Subject: a.Subject, Computer: computer, Since: a.CreatedAt.Local(), Attempts: a.Attempts}
	if until, held := s.Waiters.HeldUntil(a.ID); held {
		r.Held, r.HeldUntil = true, until
		if !until.IsZero() {
			r.HeldUntil = until.Local()
		}
	}
	switch studiorepo.LiveKindOf(a.Kind) {
	case "network":
		var n struct {
			Host string `json:"host"`
			Port int    `json:"port"`
		}
		if json.Unmarshal(a.Payload, &n) == nil {
			r.Host, r.Port = n.Host, n.Port
		}
	case "mcp":
		var c struct {
			Slug string `json:"mcp"`
			Tool string `json:"tool"`
		}
		if json.Unmarshal(a.Payload, &c) == nil {
			r.Server, r.Tool = c.Slug, c.Tool
		}
	case "proposals":
		if a.Kind == KindProposal {
			if p, err := ReadProposal(a); err == nil {
				r.Branch, r.Files = p.Branch, p.Files
			}
		}
	}
	return r
}
