package memory

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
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

	path   string // the file of its repository it was in, if any
	commit string // the push's commit that removed it; "" for a fact it forgot
	kept   string // a page as it was: keptPage as JSON
}

// keptPage is a page a commit removed, with its timeline and the texts of the facts on it.
type keptPage struct {
	Page
	Facts []string `json:"facts,omitempty"`
}

// RemovalWarning is what a teammate removed that the user should look at.
type RemovalWarning struct {
	TeammateID string    `json:"teammateId"`
	Removed    []Removal `json:"removed" doc:"Newest first, without what is back in its memory"`
	Left       int       `json:"left" doc:"The facts and pages its memory still has"`
}

// stillGone holds for a removal r whose fact or page isn't in the teammate's memory again, also
// as another row with the same words. What a move of the memory set aside is in no scope of the
// teammate's, so nothing is said of it until it is back.
const stillGone = `CASE r.kind
	WHEN 'page' THEN NOT EXISTS (SELECT 1 FROM memory_pages p
		WHERE p.environment_id = r.environment_id AND p.scope = 'teammate:' || r.teammate_id AND p.slug = r.item)
	ELSE EXISTS (SELECT 1 FROM memory_facts f WHERE f.id = r.item AND f.status = 'retracted' AND f.scope = 'teammate:' || r.teammate_id AND NOT EXISTS (SELECT 1 FROM memory_facts o
		WHERE o.environment_id = f.environment_id AND o.scope = f.scope AND o.status IN ('active', 'disputed') AND o.text = f.text))
	END`

// Forgot records that teammateID retracted its fact f itself.
func (s *Service) Forgot(ctx context.Context, envID, teammateID string, f Fact) error {
	return s.recordRemovals(ctx, s.db, envID, teammateID, []Removal{{Kind: RemovedFact, Item: f.ID, Title: f.Text, path: f.RepoPath}})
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
		if _, err := tx.ExecContext(ctx, `INSERT INTO memory_removals (environment_id, teammate_id, at, kind, item, title, path, commit_hash, kept)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`, envID, teammateID, now.Unix(), r.Kind, r.Item, r.Title, r.path, r.commit, r.kept); err != nil {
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
	rows, err := s.db.QueryContext(ctx, `SELECT r.teammate_id, r.id, r.kind, r.item, r.title, r.at FROM memory_removals r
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
		if err := rows.Scan(&teammate, &r.ID, &r.Kind, &r.Item, &r.Title, &at); err != nil {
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

// RestoreRemovals brings back what a teammate removed, for the user: the rows as they were, a
// page with its timeline and the facts that left with it, so who said what, when and how often
// stays. Whatever of the teammate's warning is back with them counts as answered too.
func (s *Service) RestoreRemovals(ctx context.Context, envID, teammateID string, ids []int64) error {
	scope := TeammateScope(teammateID)
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	gone, err := removals(ctx, tx, "r.environment_id = ? AND r.teammate_id = ? AND r.settled = 0 AND "+stillGone+" ORDER BY r.id DESC", envID, teammateID)
	if err != nil {
		return err
	}
	pages := map[string]keptPage{}
	back := map[[2]string]bool{} // the files of pages brought back, with the commit they left by
	for _, r := range gone {
		if _, ok := pages[r.Item]; ok || r.Kind != RemovedPage || !slices.Contains(ids, r.ID) {
			continue // one removed twice comes back as it was last
		}
		p, err := s.restorePage(ctx, tx, envID, scope, r)
		if err != nil {
			return err
		}
		// Its facts that came back before it, into the inbox, go home with it.
		if _, err := tx.ExecContext(ctx, `UPDATE memory_facts SET repo_path = ? WHERE scope = ? AND status IN ('active', 'disputed') AND (repo_path IS NULL OR repo_path = ?) AND id IN (
			SELECT item FROM memory_removals WHERE environment_id = ? AND teammate_id = ? AND kind = 'fact' AND path = ? AND commit_hash = ?)`,
			r.path, scope, memfile.Inbox, envID, teammateID, r.path, r.commit); err != nil {
			return err
		}
		pages[r.Item] = p
		back[[2]string{r.path, r.commit}] = true
	}
	live := map[string]bool{}
	for _, r := range gone {
		if r.Kind != RemovedFact || (!slices.Contains(ids, r.ID) && (r.commit == "" || !back[[2]string{r.path, r.commit}])) {
			continue
		}
		if live[r.Title] {
			continue // removed twice: one of them says it
		}
		live[r.Title] = true
		// Onto its page, if there is one; else it goes where a new fact does. So does one of a
		// core page, which may have no room for it by now.
		path := sql.NullString{}
		if slug, ok := memfile.SlugOf(r.path); ok {
			var core bool
			err := tx.QueryRowContext(ctx, "SELECT always_load FROM memory_pages WHERE environment_id = ? AND scope = ? AND slug = ?", envID, scope, slug).Scan(&core)
			if err != nil && !errors.Is(err, sql.ErrNoRows) {
				return err
			}
			if err == nil && (!core || back[[2]string{r.path, r.commit}]) {
				path = sql.NullString{String: r.path, Valid: true}
			}
		}
		if _, err := tx.ExecContext(ctx, "UPDATE memory_facts SET status = ?, repo_path = ?, updated_at = ? WHERE id = ?", StatusActive, path, s.unix(), r.Item); err != nil {
			return err
		}
	}
	var chunks []int64
	for _, p := range pages {
		cs, err := s.refoldPage(ctx, tx, envID, scope, p)
		if err != nil {
			return err
		}
		chunks = append(chunks, cs...)
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	s.enqueue(chunks...)
	// Answered once the files have them too: a commit the checks refuse takes the rows back.
	if err := s.touched(ctx, envID, scope); err != nil {
		return err
	}
	_, err = s.db.ExecContext(ctx, "UPDATE memory_removals AS r SET settled = 1 WHERE r.environment_id = ? AND r.teammate_id = ? AND r.warned = 1 AND r.settled = 0 AND NOT "+stillGone,
		envID, teammateID)
	return err
}

// restorePage writes the page r kept, with its timeline; refoldPage finishes it.
func (s *Service) restorePage(ctx context.Context, tx execer, envID, scope string, r Removal) (keptPage, error) {
	var p keptPage
	if err := json.Unmarshal([]byte(r.kept), &p); err != nil {
		return p, fmt.Errorf("reading the kept page %s: %w", r.Item, err)
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO memory_pages (id, environment_id, scope, slug, title, kind, compiled, always_load, tier, author_teammate, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`, p.ID, envID, scope, p.Slug, p.Title, p.Kind, p.Compiled, p.AlwaysLoad, p.Tier, p.AuthorTeammate, p.CreatedAt.Unix(), s.unix()); err != nil {
		return p, err
	}
	for _, e := range p.Timeline {
		// Its fact and source may have gone for good meanwhile.
		if _, err := tx.ExecContext(ctx, `INSERT INTO memory_timeline (id, environment_id, page_id, at, text, fact_id, source_id, author_teammate, created_at)
			VALUES (?, ?, ?, ?, ?, (SELECT id FROM memory_facts WHERE id = ?), (SELECT id FROM memory_sources WHERE id = ?), ?, ?)`,
			e.ID, envID, p.ID, e.At.Unix(), e.Text, e.FactID, e.SourceID, e.AuthorTeammate, e.CreatedAt.Unix()); err != nil {
			return p, err
		}
	}
	return p, nil
}

// refoldPage leaves in the text of a page brought back the facts that are on it again, each on
// a line its file is written from, and takes out those that live on elsewhere or in other words.
// Without the room it had among the core pages, it is one like any other.
func (s *Service) refoldPage(ctx context.Context, tx execer, envID, scope string, p keptPage) ([]int64, error) {
	on, err := factsTx(ctx, tx, "scope = ? AND status IN ('active', 'disputed') AND repo_path = ?", envID, scope, memfile.PagePath(p.Slug))
	if err != nil {
		return nil, err
	}
	var keep []string
	for _, f := range on {
		keep = append(keep, f.Text)
	}
	p.Compiled = memfile.Refold(p.Compiled, keep, p.Facts)
	if p.AlwaysLoad {
		if err := checkCoreBudget(ctx, tx, envID, scope, p.ID, p.Compiled); errors.Is(err, ErrCoreBudget) {
			p.AlwaysLoad = false
		} else if err != nil {
			return nil, err
		}
	}
	if _, err := tx.ExecContext(ctx, "UPDATE memory_pages SET compiled = ?, always_load = ? WHERE id = ?", p.Compiled, p.AlwaysLoad, p.ID); err != nil {
		return nil, err
	}
	chunks, err := s.chunkPage(ctx, tx, envID, p.ID, scope, p.Title, p.Compiled)
	if err != nil {
		return nil, err
	}
	for _, e := range p.Timeline {
		c, err := insertChunk(ctx, tx, envID, scope, "timeline_id", e.ID, p.Title, e.Text)
		if err != nil {
			return nil, err
		}
		chunks = append(chunks, c)
	}
	return chunks, nil
}

// removals reads the removals that match where, with all that was kept of them.
func removals(ctx context.Context, tx execer, where string, args ...any) ([]Removal, error) {
	rows, err := tx.QueryContext(ctx, "SELECT r.id, r.kind, r.item, r.title, r.path, r.commit_hash, r.kept FROM memory_removals r WHERE "+where, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Removal
	for rows.Next() {
		var r Removal
		if err := rows.Scan(&r.ID, &r.Kind, &r.Item, &r.Title, &r.path, &r.commit, &r.kept); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// dropPage deletes a page whose file commit removed, and keeps it as it was, with the facts its
// file had; false when there was none.
func dropPage(ctx context.Context, tx execer, envID, scope, slug, commit string, facts []string) (Removal, bool, error) {
	r := Removal{Kind: RemovedPage, Item: slug, path: memfile.PagePath(slug), commit: commit}
	p, err := scanPage(tx.QueryRowContext(ctx, "SELECT "+pageCols+" FROM memory_pages WHERE environment_id = ? AND scope = ? AND slug = ?", envID, scope, slug))
	if errors.Is(err, ErrNotFound) {
		return r, false, nil
	}
	if err != nil {
		return r, false, err
	}
	if p.Timeline, err = timeline(ctx, tx, envID, p.ID); err != nil {
		return r, false, err
	}
	b, err := json.Marshal(keptPage{Page: p, Facts: facts})
	if err != nil {
		return r, false, err
	}
	r.Title, r.kept = p.Title, string(b)
	_, err = tx.ExecContext(ctx, "DELETE FROM memory_pages WHERE id = ?", p.ID)
	return r, err == nil, err
}

// notMoved leaves out of the pages a commit dropped those it has under another name. Each new
// page stands for one: the one with its text, or with its title and most of its words.
func notMoved(lost []Removal, added []*memfile.Doc) []Removal {
	used := make([]bool, len(added))
	return slices.DeleteFunc(lost, func(r Removal) bool {
		var p keptPage
		if err := json.Unmarshal([]byte(r.kept), &p); err != nil {
			return false
		}
		old := wordSet(p.Compiled)
		for i, d := range added {
			if used[i] || (d.Page != nil && strings.EqualFold(d.Page.Title, p.Title) && 2*shared(old, wordSet(d.Compiled)) < len(old)) ||
				((d.Page == nil || !strings.EqualFold(d.Page.Title, p.Title)) && (len(old) == 0 || memfile.Normalize(d.Compiled) != memfile.Normalize(p.Compiled))) {
				continue
			}
			used[i] = true
			return true
		}
		return false
	})
}

// fillers are words a merged fact may lose and still say the same.
var fillers = wordSet("a an and are as at by for in is it its of on or that the this to was were with")

// notReworded leaves out of the facts a commit dropped those it says in other words: a fact it
// added has all the words of the old one that matter, as when several become one; or the two
// share most of theirs, where each added fact stands for one that went.
func notReworded(lost []Removal, added []string) []Removal {
	words := make([]map[string]bool, len(added))
	for i, t := range added {
		words[i] = wordSet(t)
	}
	lost = slices.DeleteFunc(lost, func(r Removal) bool {
		old := wordSet(r.Title)
		maps.DeleteFunc(old, func(w string, _ bool) bool { return fillers[w] })
		return len(old) > 0 && slices.ContainsFunc(words, func(w map[string]bool) bool { return shared(old, w) == len(old) })
	})
	used := make([]bool, len(added))
	return slices.DeleteFunc(lost, func(r Removal) bool {
		old := wordSet(r.Title)
		best, most := -1, 0
		for i, w := range words {
			if n := shared(old, w); !used[i] && n > most && 2*n >= len(old)+len(w)-n {
				best, most = i, n
			}
		}
		if best >= 0 {
			used[best] = true
		}
		return best >= 0
	})
}

func shared(a, b map[string]bool) int {
	n := 0
	for w := range a {
		if b[w] {
			n++
		}
	}
	return n
}

func wordSet(text string) map[string]bool {
	out := map[string]bool{}
	for _, w := range strings.Fields(memfile.Normalize(text)) {
		out[strings.Trim(w, ".,;:!?()\"'`")] = true
	}
	delete(out, "")
	return out
}
