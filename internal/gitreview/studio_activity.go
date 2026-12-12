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

// FlushTeammateActivity commits what waits of tm's activity now, such as before its repository
// is turned off.
func (s *Service) FlushTeammateActivity(ctx context.Context, tm store.Teammate) error {
	return s.flushActivityOf(ctx, tm.EnvironmentID, tm.ID)
}

// flushActivityOf commits the rows waiting of one teammate, a batch at a time.
func (s *Service) flushActivityOf(ctx context.Context, envID, teammateID string) error {
	tm, err := s.Store.Teammate(ctx, envID, teammateID)
	if errors.Is(err, store.ErrNotFound) || err == nil && (!tm.StudioRepo || s.RepoDir == "") {
		// Nowhere to commit them any more.
		return s.Store.ClearActivity(ctx, envID, teammateID, 1<<62)
	}
	if err != nil {
		return err
	}
	for {
		rows, err := s.Store.PendingActivity(ctx, envID, teammateID, activityBatch)
		if err != nil || len(rows) == 0 {
			return err
		}
		err = s.WriteStudioRepo(tm, func(repo *git.Repository, commit studiorepo.CommitFunc) error {
			files, err := activityFiles(repo, rows)
			if err != nil {
				return err
			}
			sig := studiorepo.Studio
			sig.When = time.Now()
			_, err = commit(studiorepo.CommitRequest{Files: files, Author: sig, Generated: true, Message: activityMessage(rows)})
			return err
		})
		if err != nil {
			return err
		}
		if err := s.Store.ClearActivity(ctx, envID, teammateID, rows[len(rows)-1].Seq); err != nil {
			return err
		}
		if len(rows) < activityBatch {
			return nil
		}
	}
}

// activityMessage is the message of a commit of rows.
func activityMessage(rows []store.ActivityRow) string {
	first, last := rows[0].DecidedAt.Local(), rows[len(rows)-1].DecidedAt.Local()
	days := first.Format(time.DateOnly)
	if d := last.Format(time.DateOnly); d != days {
		days += " to " + d
	}
	n := "1 decision"
	if len(rows) != 1 {
		n = fmt.Sprintf("%d decisions", len(rows))
	}
	return "Activity of " + days + "\n\n" + n + " on your requests."
}

// activityFiles are the month files rows go in, by path, as main has them with the rows added:
// each row in its month's file, in local time, a month's next part once one would pass
// studiorepo.MaxActivityFile.
func activityFiles(repo *git.Repository, rows []store.ActivityRow) (map[string][]byte, error) {
	tree, err := mainTreeOf(repo)
	if err != nil {
		return nil, err
	}
	read := func(p string) ([]byte, error) {
		f, err := tree.File(p)
		if err != nil {
			return nil, nil
		}
		c, err := f.Contents()
		return []byte(c), err
	}
	out := map[string][]byte{}
	part := map[string]int{} // by month, the part rows go in
	for _, r := range rows {
		at := r.DecidedAt.Local()
		month := at.Format("2006-01")
		if part[month] == 0 {
			part[month] = 1
			// The month's last part.
			for {
				if b, err := read(studiorepo.ActivityPath(at, part[month]+1)); err != nil {
					return nil, err
				} else if b == nil {
					break
				}
				part[month]++
			}
		}
		e := activityEntry(r)
		for {
			p := studiorepo.ActivityPath(at, part[month])
			cur, ok := out[p]
			if !ok {
				if cur, err = read(p); err != nil {
					return nil, err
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
	return out, nil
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
	err := s.ReadStudioRepo(tm, func(repo *git.Repository) error {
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
	pending, err := s.Store.PendingActivity(ctx, tm.EnvironmentID, tm.ID, 1<<20)
	if err != nil {
		return nil, err
	}
	var more []studiorepo.ActivityEntry
	key := month.Format("2006-01")
	for _, r := range pending {
		if r.DecidedAt.Local().Format("2006-01") == key {
			more = append(more, activityEntry(r))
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
