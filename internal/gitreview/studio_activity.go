package gitreview

import (
	"context"
	"errors"
	"fmt"
	"time"

	git "github.com/go-git/go-git/v5"
	"github.com/go-git/go-git/v5/plumbing/object"

	"github.com/lukaskoebe/sandbox-studio/internal/store"
	"github.com/lukaskoebe/sandbox-studio/internal/studiorepo"
)

// The activity log (docs/design/studio-repository.md, phase 4): every decision on a request of a
// teammate's computers is taken into a pending store the moment it is made (store.ActivityRow,
// by the approvals' triggers), and Studio commits a teammate's rows to activity/<yyyy-mm>.csv
// once a day, as Studio: the first time it looks after midnight, for rows of an earlier day. So
// a year is at most 365 commits, not one per decision. Studio also commits them as it stops,
// and before a teammate's repository is turned off. Rows of a teammate without a repository
// any more are dropped.

const (
	activityEvery = time.Hour
	// activityBatch is the most rows one commit takes; more go in the next.
	activityBatch = 5000
	// activityNoteWait is how long a row waits for its answer's note (store.ActivityRow.Noted)
	// before it is committed without one.
	activityNoteWait = 2 * time.Minute
)

// RunStudioActivity commits the teammates' activity once a day, and what waits as ctx ends.
func (s *Service) RunStudioActivity(ctx context.Context) {
	t := time.NewTicker(activityEvery)
	defer t.Stop()
	first := time.NewTimer(time.Minute)
	defer first.Stop()
	for {
		select {
		case <-ctx.Done():
			// Studio stops: what waits is committed now, with a little time of its own.
			stop, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
			s.FlushActivity(stop, time.Time{})
			cancel()
			return
		case <-first.C:
		case <-t.C:
		}
		s.FlushActivity(ctx, startOfDay(time.Now()))
	}
}

func startOfDay(t time.Time) time.Time {
	y, m, d := t.Date()
	return time.Date(y, m, d, 0, 0, 0, 0, t.Location())
}

// FlushActivity commits the activity of every teammate whose oldest row waiting was decided
// before before; with a zero before, of every teammate with rows waiting.
func (s *Service) FlushActivity(ctx context.Context, before time.Time) {
	owners, err := s.Store.ActivityOwners(ctx)
	if err != nil {
		s.Log.Warn("studio repository: activity", "err", err)
		return
	}
	for _, o := range owners {
		if ctx.Err() != nil {
			return
		}
		if !before.IsZero() && !o.Oldest.Before(before) {
			continue
		}
		if err := s.flushActivityOf(ctx, o.EnvironmentID, o.TeammateID); err != nil {
			s.Log.Warn("studio repository: committing activity", "teammate", o.TeammateID, "err", err)
		}
	}
}

// TurnStudioRepoOff turns tm's repository off: what waits of its activity is committed first,
// all under the repository's lock, so no decision's row is left between.
func (s *Service) TurnStudioRepoOff(ctx context.Context, tm store.Teammate) (store.Teammate, error) {
	out := tm
	err := s.WriteStudioRepo(tm, func(repo *git.Repository, commit studiorepo.CommitFunc) error {
		if err := s.flushHeld(ctx, tm, repo, commit, true); err != nil {
			s.Log.Warn("studio repository: activity before turning it off", "teammate", tm.ID, "err", err)
		}
		var err error
		if out, err = s.Store.SetTeammateStudioRepo(ctx, tm.EnvironmentID, tm.ID, false); err != nil {
			return err
		}
		// Rows the commit couldn't take: there is no log any more.
		return s.Store.ClearActivity(ctx, tm.EnvironmentID, tm.ID, 1<<62)
	})
	if errors.Is(err, ErrNoStudioRepo) {
		return s.Store.SetTeammateStudioRepo(ctx, tm.EnvironmentID, tm.ID, false)
	}
	if err == nil {
		s.liveOff(ctx, out)
	}
	return out, err
}

// flushActivityOf commits the rows waiting of one teammate, under its repository's lock.
func (s *Service) flushActivityOf(ctx context.Context, envID, teammateID string) error {
	tm, err := s.Store.Teammate(ctx, envID, teammateID)
	if errors.Is(err, store.ErrNotFound) || err == nil && (!tm.StudioRepo || s.RepoDir == "") {
		// Nowhere to commit them any more.
		return s.Store.ClearActivity(ctx, envID, teammateID, 1<<62)
	}
	if err != nil {
		return err
	}
	return s.WriteStudioRepo(tm, func(repo *git.Repository, commit studiorepo.CommitFunc) error {
		return s.flushHeld(ctx, tm, repo, commit, false)
	})
}

// flushHeld commits tm's rows waiting, a batch at a time; the caller holds the lock. A row
// still waiting for its answer's note stops it there, unless force; rows the file has already
// (a commit whose rows weren't cleared) aren't added again.
func (s *Service) flushHeld(ctx context.Context, tm store.Teammate, repo *git.Repository, commit studiorepo.CommitFunc, force bool) error {
	for {
		rows, err := s.Store.PendingActivity(ctx, tm.EnvironmentID, tm.ID, activityBatch)
		if err != nil || len(rows) == 0 {
			return err
		}
		full := len(rows) == activityBatch
		if !force {
			rows = settledRows(rows, time.Now())
			if len(rows) == 0 {
				return nil
			}
		}
		files, n, err := activityFiles(repo, rows)
		if err != nil {
			return err
		}
		if n > 0 {
			sig := studiorepo.Studio
			sig.When = time.Now()
			if _, err := commit(studiorepo.CommitRequest{Files: files, Author: sig, Generated: true, Message: activityMessage(rows, n)}); err != nil {
				return err
			}
		}
		if err := s.Store.ClearActivity(ctx, tm.EnvironmentID, tm.ID, rows[len(rows)-1].Seq); err != nil {
			return err
		}
		if !full || len(rows) < activityBatch {
			return nil
		}
	}
}

// settledRows are the rows up to the first that may still get its answer's note: one decided
// a moment ago without it.
func settledRows(rows []store.ActivityRow, now time.Time) []store.ActivityRow {
	for i, r := range rows {
		if !r.Noted && now.Sub(r.DecidedAt) < activityNoteWait {
			return rows[:i]
		}
	}
	return rows
}

// activityMessage is the message of a commit of rows, n of them new to the file.
func activityMessage(rows []store.ActivityRow, n int) string {
	first, last := rows[0].DecidedAt.Local(), rows[len(rows)-1].DecidedAt.Local()
	days := first.Format(time.DateOnly)
	if d := last.Format(time.DateOnly); d != days {
		days += " to " + d
	}
	what := "1 decision"
	if n != 1 {
		what = fmt.Sprintf("%d decisions", n)
	}
	return "Activity of " + days + "\n\n" + what + " on your requests."
}

// activityFiles are the month files rows go in, by path, as main has them with the rows added:
// each row in its month's file, in local time, a month's next part once one would pass
// studiorepo.MaxActivityFile. A row a file of its month has already is left out; n is how many
// went in.
func activityFiles(repo *git.Repository, rows []store.ActivityRow) (out map[string][]byte, n int, err error) {
	tree, err := mainTreeOf(repo)
	if err != nil {
		return nil, 0, err
	}
	read := func(p string) ([]byte, error) {
		f, err := tree.File(p)
		if err != nil {
			return nil, nil
		}
		c, err := f.Contents()
		return []byte(c), err
	}
	out = map[string][]byte{}
	part := map[string]int{}             // by month, the part rows go in
	have := map[string]map[string]bool{} // by month, the keys of the rows its files have
	for _, r := range rows {
		at := r.DecidedAt.Local()
		month := at.Format("2006-01")
		if part[month] == 0 {
			have[month] = map[string]bool{}
			// The month's last part, and the rows of all its parts.
			for {
				b, err := read(studiorepo.ActivityPath(at, part[month]+1))
				if err != nil {
					return nil, 0, err
				}
				if b == nil && part[month] > 0 {
					break
				}
				part[month]++
				for _, row := range studiorepo.ReadActivity(b) {
					have[month][studiorepo.ActivityKey(row)] = true
				}
			}
		}
		e := activityEntry(r)
		if have[month][e.Key()] {
			continue // committed before, its rows not cleared
		}
		have[month][e.Key()] = true
		n++
		for {
			p := studiorepo.ActivityPath(at, part[month])
			cur, ok := out[p]
			if !ok {
				if cur, err = read(p); err != nil {
					return nil, 0, err
				}
			}
			next := studiorepo.AppendActivity(cur, []studiorepo.ActivityEntry{e})
			if len(next) > studiorepo.MaxActivityFile && len(cur) > 0 {
				part[month]++
				continue
			}
			out[p] = next
			break
		}
	}
	return out, n, nil
}

// activityEntry is a row as the file has it.
func activityEntry(r store.ActivityRow) studiorepo.ActivityEntry {
	by := r.By
	if by == "" {
		by = "studio"
	}
	return studiorepo.ActivityEntry{Time: r.DecidedAt.Local(), Kind: r.Kind, Subject: r.Subject, Computer: r.Computer, Decision: r.Decision,
		Lifetime: r.Lifetime, Scope: r.Scope, By: by, Note: r.Note, Approval: r.ApprovalID, Commit: r.Commit}
}

// ActivityMonth is month's activity of tm, as activity/<yyyy-mm>.csv on main has it (all its
// parts) with the rows not yet committed added: what Settings → Activity downloads.
func (s *Service) ActivityMonth(ctx context.Context, tm store.Teammate, month time.Time) ([]byte, error) {
	var out []byte
	var pending []store.ActivityRow
	have := map[string]bool{}
	// Main and the rows waiting under the lock: a commit of the day's rows isn't half seen.
	err := s.ReadStudioRepo(tm, func(repo *git.Repository) error {
		var err error
		if pending, err = s.Store.PendingActivity(ctx, tm.EnvironmentID, tm.ID, 1<<20); err != nil {
			return err
		}
		tree, err := mainTreeOf(repo)
		if err != nil {
			return err
		}
		for part := 1; ; part++ {
			f, err := tree.File(studiorepo.ActivityPath(month, part))
			if err != nil {
				return nil
			}
			c, err := f.Contents()
			if err != nil {
				return err
			}
			rows := studiorepo.ReadActivity([]byte(c))
			for _, row := range rows {
				have[studiorepo.ActivityKey(row)] = true
			}
			if out == nil {
				out = studiorepo.AppendActivity(nil, nil)
			}
			out = studiorepo.AppendActivityRows(out, rows)
		}
	})
	if err != nil {
		return nil, err
	}
	if out == nil {
		out = studiorepo.AppendActivity(nil, nil)
	}
	var more []studiorepo.ActivityEntry
	key := month.Format("2006-01")
	for _, r := range pending {
		if e := activityEntry(r); r.DecidedAt.Local().Format("2006-01") == key && !have[e.Key()] {
			more = append(more, e)
		}
	}
	return studiorepo.AppendActivity(out, more), nil
}

// mainTreeOf is the tree of main's tip.
func mainTreeOf(repo *git.Repository) (*object.Tree, error) {
	c, err := studiorepo.Resolve(repo, "")
	if err != nil {
		return nil, err
	}
	return c.Tree()
}
