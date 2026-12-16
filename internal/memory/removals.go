package memory

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"time"

	"github.com/lukaskoebe/sandbox-studio/internal/memfile"
)

// A teammate removes a memory now and then, and that's its own business. Many at once is worth
// the user's look: ManyRemovals within RemovalWindow, or FewRemovals when they are a quarter or
// more of its memory.
const (
	RemovalWindow = 24 * time.Hour
	ManyRemovals  = 10
	FewRemovals   = 5

	removalDays = 90 // how long a removal is kept
)

// Removal kinds.
const (
	RemovedFact = "fact"
	RemovedPage = "page"
)

// Removal is a fact or a page a teammate took out of its memory.
type Removal struct {
	ID    int64     `json:"id"`
	Kind  string    `json:"kind" enum:"fact,page"`
	Item  string    `json:"item" doc:"The fact's ID or the page's slug"`
	Title string    `json:"title" doc:"The fact's text or the page's title"`
	At    time.Time `json:"at"`
	// Commit is the push's commit that removed it; "" for a fact it forgot.
	Commit string `json:"commit,omitempty" doc:"The commit of its repository that removed it; empty for a fact it forgot"`
}

// RemovalWarning is what a teammate removed that the user should look at.
type RemovalWarning struct {
	TeammateID string    `json:"teammateId"`
	Removed    []Removal `json:"removed" doc:"Newest first, without what is back in its memory"`
	Left       int       `json:"left" doc:"The facts and pages its memory still has"`
}

// stillGone holds for a removal r whose fact or page isn't in the teammate's memory again, also
// as another row with the same words.
const stillGone = `CASE r.kind
	WHEN 'page' THEN NOT EXISTS (SELECT 1 FROM memory_pages p
		WHERE p.environment_id = r.environment_id AND p.scope = 'teammate:' || r.teammate_id AND p.slug = r.item)
	ELSE EXISTS (SELECT 1 FROM memory_facts f WHERE f.id = r.item AND f.status = 'retracted' AND NOT EXISTS (SELECT 1 FROM memory_facts o
		WHERE o.environment_id = f.environment_id AND o.scope = f.scope AND o.status IN ('active', 'disputed') AND o.text = f.text))
	END`

// Forgot records that teammateID retracted its fact f itself.
func (s *Service) Forgot(ctx context.Context, envID, teammateID string, f Fact) error {
	return s.recordRemovals(ctx, s.db, envID, teammateID, []Removal{{Kind: RemovedFact, Item: f.ID, Title: f.Text}})
}

// recordRemovals keeps what a teammate removed, and marks what the user is warned of once it is
// a lot.
func (s *Service) recordRemovals(ctx context.Context, tx execer, envID, teammateID string, list []Removal) error {
	if len(list) == 0 {
		return nil
	}
	now := s.now()
	if _, err := tx.ExecContext(ctx, "DELETE FROM memory_removals WHERE teammate_id = ? AND at < ?", teammateID, now.AddDate(0, 0, -removalDays).Unix()); err != nil {
		return err
	}
	for _, r := range list {
		if _, err := tx.ExecContext(ctx, `INSERT INTO memory_removals (environment_id, teammate_id, at, kind, item, title, commit_hash)
			VALUES (?, ?, ?, ?, ?, ?, ?)`, envID, teammateID, now.Unix(), r.Kind, r.Item, r.Title, r.Commit); err != nil {
			return err
		}
	}
	const recent = "r.environment_id = ? AND r.teammate_id = ? AND r.settled = 0 AND r.at > ? AND " + stillGone
	args := []any{envID, teammateID, now.Add(-RemovalWindow).Unix()}
	var gone int
	if err := tx.QueryRowContext(ctx, "SELECT COUNT(*) FROM memory_removals r WHERE "+recent, args...).Scan(&gone); err != nil {
		return err
	}
	if gone < FewRemovals {
		return nil
	}
	if gone < ManyRemovals {
		left, err := memories(ctx, tx, envID, teammateID)
		if err != nil || gone*4 < left+gone {
			return err
		}
	}
	_, err := tx.ExecContext(ctx, "UPDATE memory_removals AS r SET warned = 1 WHERE "+recent, args...)
	return err
}

// memories counts the live facts and the pages of a teammate's own memory.
func memories(ctx context.Context, tx execer, envID, teammateID string) (int, error) {
	var n int
	scope := TeammateScope(teammateID)
	err := tx.QueryRowContext(ctx, `SELECT (SELECT COUNT(*) FROM memory_facts WHERE environment_id = ?1 AND scope = ?2 AND status IN ('active', 'disputed'))
		+ (SELECT COUNT(*) FROM memory_pages WHERE environment_id = ?1 AND scope = ?2)`, envID, scope).Scan(&n)
	return n, err
}

// RemovalWarnings lists the teammates that removed a lot of their memory since the user last
// answered about them, with what is still gone.
func (s *Service) RemovalWarnings(ctx context.Context, envID string) ([]RemovalWarning, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT r.teammate_id, r.id, r.kind, r.item, r.title, r.commit_hash, r.at FROM memory_removals r
		WHERE r.environment_id = ? AND r.warned = 1 AND r.settled = 0 AND `+stillGone+` ORDER BY r.teammate_id, r.id DESC`, envID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []RemovalWarning{}
	for rows.Next() {
		var teammate string
		var r Removal
		var at int64
		if err := rows.Scan(&teammate, &r.ID, &r.Kind, &r.Item, &r.Title, &r.Commit, &at); err != nil {
			return nil, err
		}
		r.At = time.Unix(at, 0).UTC()
		if len(out) == 0 || out[len(out)-1].TeammateID != teammate {
			out = append(out, RemovalWarning{TeammateID: teammate})
		}
		w := &out[len(out)-1]
		w.Removed = append(w.Removed, r)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	rows.Close()
	for i := range out {
		if out[i].Left, err = memories(ctx, s.db, envID, out[i].TeammateID); err != nil {
			return nil, err
		}
	}
	return out, nil
}

// RemovalWarning is a teammate's, empty when there is none.
func (s *Service) RemovalWarning(ctx context.Context, envID, teammateID string) (RemovalWarning, error) {
	all, err := s.RemovalWarnings(ctx, envID)
	if err != nil {
		return RemovalWarning{}, err
	}
	for _, w := range all {
		if w.TeammateID == teammateID {
			return w, nil
		}
	}
	return RemovalWarning{TeammateID: teammateID, Removed: []Removal{}}, nil
}

// SettleRemovals answers for the removals with these IDs: they are warned of no more, also
// when what came back is removed again, by the user then.
func (s *Service) SettleRemovals(ctx context.Context, envID, teammateID string, ids []int64) error {
	if len(ids) == 0 {
		return nil
	}
	args := []any{envID, teammateID}
	for _, id := range ids {
		args = append(args, id)
	}
	_, err := s.db.ExecContext(ctx, "UPDATE memory_removals SET settled = 1 WHERE environment_id = ? AND teammate_id = ? AND id IN (?"+
		strings.Repeat(", ?", len(ids)-1)+")", args...)
	return err
}

// dropPage deletes a page whose file commit removed, and says what it was; false when there
// was none.
func dropPage(ctx context.Context, tx execer, envID, scope, slug, commit string) (Removal, bool, error) {
	r := Removal{Kind: RemovedPage, Item: slug, Commit: commit}
	err := tx.QueryRowContext(ctx, "DELETE FROM memory_pages WHERE environment_id = ? AND scope = ? AND slug = ? RETURNING title", envID, scope, slug).Scan(&r.Title)
	if errors.Is(err, sql.ErrNoRows) {
		return r, false, nil
	}
	return r, err == nil, err
}

// reworded says whether one of the texts a commit added carries on what old said: the same
// words for the most part, or nearly all of old's among others, as when two facts become one.
func reworded(old string, added []string) bool {
	a := wordSet(old)
	if len(a) == 0 {
		return false
	}
	for _, t := range added {
		b := wordSet(t)
		shared := 0
		for w := range a {
			if b[w] {
				shared++
			}
		}
		if 2*shared >= len(a)+len(b)-shared || 5*shared >= 4*len(a) {
			return true
		}
	}
	return false
}

func wordSet(text string) map[string]bool {
	out := map[string]bool{}
	for _, w := range strings.Fields(memfile.Normalize(text)) {
		out[strings.Trim(w, ".,;:!?()\"'`")] = true
	}
	delete(out, "")
	return out
}
