package memory

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/lukaskoebe/sandbox-studio/internal/memfile"
)

// Memory kept in a teammate's Studio repository (docs/design/studio-repository.md#memory-as-files).
// For such a scope the memory/ files of the repository are the memory, and the rows of the
// scope are their index: IndexFiles rebuilds them per changed file, and search, the session
// pack and the prompt hook read them as for any scope. Studio's own writers (the UI, the
// memory tools, extraction, the dream) keep writing rows; after each write the RepoHook
// writes the change into the files in one commit (internal/memrepo), and the indexer then
// reads the files back, so what holds is what the files say.

// RepoHook is what memory needs of the repository side.
type RepoHook interface {
	// Backed says whether scope's memory lives in a repository.
	Backed(ctx context.Context, envID, scope string) bool
	// Touched is told after a write changed scope; for a repository scope it writes the change
	// into the files, or notes it for the batch the context carries.
	Touched(ctx context.Context, envID, scope string) error
}

// SetRepoHook sets the repository side. Set it before the service is used.
func (s *Service) SetRepoHook(h RepoHook) { s.repo = h }

// backed says whether scope lives in a repository.
func (s *Service) backed(ctx context.Context, envID, scope string) bool {
	return s.repo != nil && scope != SharedScope && s.repo.Backed(ctx, envID, scope)
}

// touched tells the repository side that scopes changed.
func (s *Service) touched(ctx context.Context, envID string, scopes ...string) error {
	if s.repo == nil {
		return nil
	}
	var errs []error
	seen := map[string]bool{}
	for _, sc := range scopes {
		if sc == "" || sc == SharedScope || seen[sc] {
			continue
		}
		seen[sc] = true
		if err := s.repo.Touched(ctx, envID, sc); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

// fitsFiles refuses, for a repository scope, what its files can't hold: text with a
// credential in it, which the repository's checks refuse, and a page slug the repository keeps
// for itself (memory/inbox.md, memory/shared/).
func (s *Service) fitsFiles(ctx context.Context, envID, scope, slug string, texts ...string) error {
	if !s.backed(ctx, envID, scope) {
		return nil
	}
	if slug != "" && memfile.Reserved(slug) {
		return fmt.Errorf("%w: the slug %q names a file the teammate's repository keeps for itself", ErrInvalid, slug)
	}
	for _, t := range texts {
		if CredentialLike.MatchString(t) {
			return fmt.Errorf("%w: the text looks like it holds a credential, which memory files never keep", ErrInvalid)
		}
	}
	return nil
}

// ArchivedScope is where the rows of a teammate's memory wait while it lives in its
// repository: no API names it, so nothing reads them, and moving back renames them back.
func ArchivedScope(teammateID string) string { return "archived:" + TeammateScope(teammateID) }

// archiveTables are the tables with a scope column.
var archiveTables = []string{"memory_sources", "memory_facts", "memory_pages", "memory_chunks"}

// ArchiveScope sets a teammate's rows aside as they are, before its memory moves into the
// repository: their scope becomes ArchivedScope. Suggestions, conflicts, sources and vectors
// stay attached to them. Refused when rows are archived already.
func (s *Service) ArchiveScope(ctx context.Context, envID, teammateID string) error {
	live, archived := TeammateScope(teammateID), ArchivedScope(teammateID)
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var n int
	if err := tx.QueryRowContext(ctx, "SELECT COUNT(*) FROM memory_facts WHERE environment_id = ? AND scope = ?", envID, archived).Scan(&n); err != nil {
		return err
	}
	if n == 0 {
		if err := tx.QueryRowContext(ctx, "SELECT COUNT(*) FROM memory_pages WHERE environment_id = ? AND scope = ?", envID, archived).Scan(&n); err != nil {
			return err
		}
	}
	if n > 0 {
		return fmt.Errorf("%w: the teammate's database memory is set aside already", ErrExists)
	}
	for _, t := range archiveTables {
		if _, err := tx.ExecContext(ctx, "UPDATE "+t+" SET scope = ? WHERE environment_id = ? AND scope = ?", archived, envID, live); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// RestoreScope is the way back: the index of the files goes, and the rows ArchiveScope set
// aside are the teammate's memory again, as they were.
func (s *Service) RestoreScope(ctx context.Context, envID, teammateID string) error {
	live, archived := TeammateScope(teammateID), ArchivedScope(teammateID)
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var approvals []string
	rows, err := tx.QueryContext(ctx, "SELECT id FROM memory_facts WHERE environment_id = ? AND scope = ?", envID, live)
	if err != nil {
		return err
	}
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return err
		}
		ids = append(ids, id)
	}
	rows.Close()
	now := s.unix()
	for _, id := range ids {
		a, err := withdrawConflicts(ctx, tx, id, "", now)
		if err != nil {
			return err
		}
		approvals = append(approvals, a...)
	}
	for _, q := range []string{
		"DELETE FROM memory_facts WHERE environment_id = ? AND scope = ?",
		"DELETE FROM memory_pages WHERE environment_id = ? AND scope = ?",
		"DELETE FROM memory_sources WHERE environment_id = ? AND scope = ?",
		"DELETE FROM memory_chunks WHERE environment_id = ? AND scope = ?",
	} {
		if _, err := tx.ExecContext(ctx, q, envID, live); err != nil {
			return err
		}
	}
	for _, t := range archiveTables {
		if _, err := tx.ExecContext(ctx, "UPDATE "+t+" SET scope = ? WHERE environment_id = ? AND scope = ?", live, envID, archived); err != nil {
			return err
		}
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	s.tellWithdrawn(ctx, envID, approvals)
	s.requestSweep()
	return nil
}

// ArchivedFacts are the facts set aside for a teammate, for the eval and the carry-over of
// statistics.
func (s *Service) ArchivedFacts(ctx context.Context, envID, teammateID string) ([]Fact, error) {
	return s.queryFacts(ctx, "scope = ? ORDER BY observed_at DESC, created_at DESC, id", envID, ArchivedScope(teammateID))
}

// ArchivedPages are the pages set aside for a teammate.
func (s *Service) ArchivedPages(ctx context.Context, envID, teammateID string) ([]Page, error) {
	rows, err := s.db.QueryContext(ctx, "SELECT "+pageCols+" FROM memory_pages WHERE environment_id = ? AND scope = ? ORDER BY slug", envID, ArchivedScope(teammateID))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Page
	for rows.Next() {
		p, err := scanPage(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

// IndexFile is a memory file of a repository scope as the indexer reads it; Doc is nil for a
// file that was removed.
type IndexFile struct {
	Path string
	Doc  *memfile.Doc
	// Prev is the file before the commit, if it was there and is known: an untrusted commit
	// keeps a page of the user's theirs only while its prose stays (memfile.Doc.Prose).
	Prev *memfile.Doc
}

// IndexOptions say who wrote what IndexFiles reads.
type IndexOptions struct {
	// Tier is what a fact the files add without a source= gets: the committer's word.
	Tier string
	// Author is the teammate that committed; "" for the user, Studio and Studio Memory.
	Author string
	// SessionRef is the session the commit came from, if it names one.
	SessionRef string
	// At is the commit's time: when a fact the files add without observed= was observed.
	At time.Time
	// Full says the files are all of the scope's memory (a rebuild): rows no file holds
	// leave, also those Studio wrote and no file has yet.
	Full bool
	// Trusted says the commit is Studio's own (written from memory's rows) or the user's: its
	// source= marks are memory's word. A commit by the teammate, or a merge of its push, is
	// not: it may keep a fact or page of the user's as it is, but one it changes, or marks
	// source=user anew, is its own word, at Tier.
	Trusted bool
	// Carry, when set, gives a fact the files add the statistics of an archived fact with the
	// same text: its creation and observation times and its support (the move into the
	// repository).
	Carry map[string]Fact
}

// IndexStats counts what IndexFiles did.
type IndexStats struct {
	Files   int `json:"files"`
	Added   int `json:"added"`
	Changed int `json:"changed"`
	Removed int `json:"removed"`
	Pages   int `json:"pages"`
}

type parsedFact struct {
	path string
	slug string // the page the file is, "" for the inbox
	f    memfile.Fact
}

// IndexFiles brings the rows of a repository scope to what files say: per file, its page with
// the compiled truth and timeline, and its facts. A fact keeps its row (its ID, support count,
// conflicts) as long as some file has its text, also when it moved between files; a fact the
// files lost is retracted, and one they gained is new. A field a fact's mark leaves out is
// its default, except its source and the day it was observed, which stay what the row has.
func (s *Service) IndexFiles(ctx context.Context, envID, scope string, files []IndexFile, opt IndexOptions) (IndexStats, error) {
	var st IndexStats
	if err := ValidateScope(scope); err != nil || scope == SharedScope {
		return st, fmt.Errorf("%w: scope %q has no files", ErrInvalid, scope)
	}
	if opt.Tier == "" {
		opt.Tier = TierInferred
	}
	if opt.At.IsZero() {
		opt.At = s.now()
	}
	st.Files = len(files)
	paths := map[string]bool{}
	var parsed []parsedFact
	for _, file := range files {
		paths[file.Path] = true
		if file.Doc == nil {
			continue
		}
		for _, f := range file.Doc.Facts {
			parsed = append(parsed, parsedFact{path: file.Path, slug: file.Doc.Slug, f: f})
		}
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return st, err
	}
	defer tx.Rollback()
	now := s.unix()

	// Candidates: the live facts of the files, and those Studio wrote that no file has yet.
	q := "scope = ? AND status IN ('active', 'disputed')"
	if !opt.Full {
		q += " AND (repo_path IS NULL OR repo_path IN (" + strings.TrimSuffix(strings.Repeat("?,", max(len(paths), 1)), ",") + "))"
	}
	args := []any{envID, scope}
	if !opt.Full {
		if len(paths) == 0 {
			args = append(args, "")
		}
		for p := range paths {
			args = append(args, p)
		}
	}
	cands, err := factsTx(ctx, tx, q, args...)
	if err != nil {
		return st, err
	}
	used := make([]bool, len(cands))
	match := make([]int, len(parsed))
	for i := range match {
		match[i] = -1
	}
	// First the same words (memfile.Key), then the same text as matched across rewordings
	// (memfile.Normalize); each first in the same file, then anywhere: a fact moved between
	// files keeps its row, and so does one reworded, though as a change.
	for pass := 0; pass < 4; pass++ {
		norm := memfile.Key
		if pass >= 2 {
			norm = memfile.Normalize
		}
		for i, p := range parsed {
			if match[i] >= 0 {
				continue
			}
			n := norm(p.f.Text)
			for j, c := range cands {
				if used[j] || norm(c.Text) != n || (pass%2 == 0 && c.RepoPath != p.path) {
					continue
				}
				used[j], match[i] = true, j
				break
			}
		}
	}
	var chunks []int64
	var withdrawn []string
	for i, p := range parsed {
		if match[i] < 0 {
			id, cs, err := s.indexNewFact(ctx, tx, envID, scope, p, opt, now)
			if err != nil {
				return st, err
			}
			_ = id
			chunks = append(chunks, cs...)
			st.Added++
			continue
		}
		old := cands[match[i]]
		nf := fileFact(p, old, opt)
		changed := nf.Text != old.Text || nf.Kind != old.Kind || nf.Tier != old.Tier || !nf.ObservedAt.Equal(old.ObservedAt) ||
			!timeEq(nf.ValidFrom, old.ValidFrom) || !timeEq(nf.ValidUntil, old.ValidUntil) || nf.Context != old.Context ||
			!slices.Equal(nf.EntityIDs, old.EntityIDs) || nf.Attribute != old.Attribute
		if !changed && old.RepoPath == p.path {
			continue
		}
		entities, _ := json.Marshal(nf.EntityIDs)
		if _, err := tx.ExecContext(ctx, `UPDATE memory_facts SET text = ?, kind = ?, tier = ?, observed_at = ?, valid_from = ?, valid_until = ?,
			context = ?, entity_ids = ?, attribute = ?, repo_path = ?, updated_at = CASE WHEN ? THEN ? ELSE updated_at END WHERE id = ?`,
			nf.Text, nf.Kind, nf.Tier, nf.ObservedAt.Unix(), nullTime(nf.ValidFrom), nullTime(nf.ValidUntil), nf.Context, string(entities),
			nf.Attribute, p.path, changed, now, old.ID); err != nil {
			return st, err
		}
		if nf.Text != old.Text || nf.Attribute != old.Attribute {
			if _, err := tx.ExecContext(ctx, "DELETE FROM memory_chunks WHERE fact_id = ?", old.ID); err != nil {
				return st, err
			}
			c, err := s.chunkFact(ctx, tx, envID, old.ID, scope, nf.Attribute, nf.Text)
			if err != nil {
				return st, err
			}
			chunks = append(chunks, c)
		}
		if changed {
			st.Changed++
		}
	}
	// What the files lost leaves memory: retracted, so its ID still reads in the session log.
	for j, c := range cands {
		if used[j] || (c.RepoPath == "" && !opt.Full) {
			continue
		}
		if _, err := tx.ExecContext(ctx, "UPDATE memory_facts SET status = ?, repo_path = NULL, updated_at = ? WHERE id = ?", StatusRetracted, now, c.ID); err != nil {
			return st, err
		}
		a, err := withdrawConflicts(ctx, tx, c.ID, "", now)
		if err != nil {
			return st, err
		}
		withdrawn = append(withdrawn, a...)
		st.Removed++
	}

	// Pages and their timelines.
	for _, file := range files {
		slug, isPage := memfile.SlugOf(file.Path)
		if !isPage {
			continue
		}
		if file.Doc == nil {
			res, err := tx.ExecContext(ctx, "DELETE FROM memory_pages WHERE environment_id = ? AND scope = ? AND slug = ?", envID, scope, slug)
			if err != nil {
				return st, err
			}
			if n, _ := res.RowsAffected(); n > 0 {
				st.Pages++
			}
			continue
		}
		cs, changed, err := s.indexPage(ctx, tx, envID, scope, slug, file.Doc, file.Prev, opt, now)
		if err != nil {
			return st, err
		}
		chunks = append(chunks, cs...)
		if changed {
			st.Pages++
		}
	}
	if opt.Full {
		// Pages no file has leave too.
		rows, err := tx.QueryContext(ctx, "SELECT slug FROM memory_pages WHERE environment_id = ? AND scope = ?", envID, scope)
		if err != nil {
			return st, err
		}
		var gone []string
		for rows.Next() {
			var slug string
			if err := rows.Scan(&slug); err != nil {
				rows.Close()
				return st, err
			}
			if !paths[memfile.PagePath(slug)] {
				gone = append(gone, slug)
			}
		}
		rows.Close()
		for _, slug := range gone {
			if _, err := tx.ExecContext(ctx, "DELETE FROM memory_pages WHERE environment_id = ? AND scope = ? AND slug = ?", envID, scope, slug); err != nil {
				return st, err
			}
			st.Pages++
		}
	}
	if err := tx.Commit(); err != nil {
		return st, err
	}
	s.enqueue(chunks...)
	s.tellWithdrawn(ctx, envID, withdrawn)
	return st, nil
}

func timeEq(a, b *time.Time) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	return a.Equal(*b)
}

func factsTx(ctx context.Context, tx execer, where string, args ...any) ([]Fact, error) {
	rows, err := tx.QueryContext(ctx, "SELECT "+factCols+" FROM memory_facts WHERE environment_id = ? AND "+where, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Fact
	for rows.Next() {
		f, err := scanFact(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, f)
	}
	return out, rows.Err()
}

// fileFact is the fact p reads as, over old, the row it matched (zero for a new fact).
func fileFact(p parsedFact, old Fact, opt IndexOptions) Fact {
	m := p.f.Mark
	f := old
	f.Text = p.f.Text
	f.Kind = KindFact
	if m.Has[memfile.KeyKind] {
		f.Kind = m.Kind
	}
	switch {
	case m.Has[memfile.KeySource]:
		f.Tier = m.Source
	case old.ID == "":
		f.Tier = opt.Tier
	}
	switch {
	case m.Has[memfile.KeyObserved]:
		if old.ID == "" || old.ObservedAt.UTC().Format(time.DateOnly) != m.Observed.Format(time.DateOnly) {
			f.ObservedAt = m.Observed.UTC()
		}
	case old.ID == "":
		f.ObservedAt = opt.At.UTC().Truncate(time.Second)
	}
	f.ValidFrom, f.ValidUntil = nil, nil
	if m.Has[memfile.KeyValidFrom] {
		t := m.ValidFrom.UTC()
		f.ValidFrom = &t
	}
	if m.Has[memfile.KeyValidUntil] {
		t := m.ValidUntil.UTC()
		f.ValidUntil = &t
	}
	f.Context = ""
	if m.Has[memfile.KeyContext] {
		f.Context = m.Context
	}
	f.Attribute = ""
	if m.Has[memfile.KeyAttr] {
		f.Attribute = m.Attr
	}
	switch {
	case m.Has[memfile.KeyEntity]:
		f.EntityIDs = slices.Clone(m.Entities)
	case p.slug == "":
		f.EntityIDs = []string{}
	case old.ID != "" && FactPageSlug(Fact{EntityIDs: old.EntityIDs, Attribute: f.Attribute}) == p.slug:
		// the row's own way of naming the page, which the judge's cache keys on
	default:
		f.EntityIDs = []string{p.slug}
	}
	if f.EntityIDs == nil {
		f.EntityIDs = []string{}
	}
	if !opt.Trusted && f.Tier == TierUser && (old.ID == "" || old.Tier != TierUser || !sameClaim(f, old)) {
		// The user's word only as the user said it: a changed one is the committer's.
		f.Tier = opt.Tier
	}
	return f
}

// sameClaim says whether a and b state the same: the same words with their links, kind,
// validity, context, attribute and entities. When it was observed may differ.
func sameClaim(a, b Fact) bool {
	return memfile.Key(a.Text) == memfile.Key(b.Text) && a.Kind == b.Kind && timeEq(a.ValidFrom, b.ValidFrom) &&
		timeEq(a.ValidUntil, b.ValidUntil) && a.Context == b.Context && a.Attribute == b.Attribute && slices.Equal(a.EntityIDs, b.EntityIDs)
}

func (s *Service) indexNewFact(ctx context.Context, tx execer, envID, scope string, p parsedFact, opt IndexOptions, now int64) (string, []int64, error) {
	f := fileFact(p, Fact{}, opt)
	created := now
	support := 1
	if c, ok := opt.Carry[memfile.Normalize(f.Text)]; ok {
		created, support = c.CreatedAt.Unix(), max(c.SupportCount, 1)
		if !p.f.Mark.Has[memfile.KeyObserved] || c.ObservedAt.UTC().Format(time.DateOnly) == f.ObservedAt.UTC().Format(time.DateOnly) {
			f.ObservedAt = c.ObservedAt
		}
	}
	if err := oneOf("kind", f.Kind, factKinds); err != nil {
		return "", nil, err
	}
	if err := oneOf("tier", f.Tier, tiers); err != nil {
		return "", nil, err
	}
	o := Origin{Tier: f.Tier, AuthorTeammate: opt.Author, SessionRef: opt.SessionRef, Evidence: "written in " + p.path}
	sourceID, err := s.insertSource(ctx, tx, envID, scope, o)
	if err != nil {
		return "", nil, err
	}
	entities, _ := json.Marshal(f.EntityIDs)
	id := newID()
	if _, err := tx.ExecContext(ctx, `INSERT INTO memory_facts (id, environment_id, scope, kind, entity_ids, attribute, text, observed_at,
		valid_from, valid_until, confidence, tier, support_count, status, author_teammate, created_at, updated_at, context, repo_path)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, 1, ?, ?, 'active', ?, ?, ?, ?, ?)`,
		id, envID, scope, f.Kind, string(entities), f.Attribute, f.Text, f.ObservedAt.Unix(), nullTime(f.ValidFrom), nullTime(f.ValidUntil),
		f.Tier, support, opt.Author, created, now, f.Context, p.path); err != nil {
		return "", nil, err
	}
	if _, err := tx.ExecContext(ctx, "INSERT INTO memory_fact_sources (fact_id, source_id) VALUES (?, ?)", id, sourceID); err != nil {
		return "", nil, err
	}
	c, err := s.chunkFact(ctx, tx, envID, id, scope, f.Attribute, f.Text)
	if err != nil {
		return "", nil, err
	}
	return id, []int64{c}, nil
}

// indexPage brings a page's row and timeline to what its file says.
func (s *Service) indexPage(ctx context.Context, tx execer, envID, scope, slug string, d, prev *memfile.Doc, opt IndexOptions, now int64) ([]int64, bool, error) {
	pg := memfile.Page{Title: slug, Kind: slugKind(slug)}
	if d.Page != nil {
		pg = *d.Page
	}
	if pg.Title == "" {
		pg.Title = slug
	}
	if !slices.Contains(pageKinds, pg.Kind) {
		pg.Kind = slugKind(slug)
	}
	old, err := scanPage(tx.QueryRowContext(ctx, "SELECT "+pageCols+" FROM memory_pages WHERE environment_id = ? AND scope = ? AND slug = ?", envID, scope, slug))
	isNew := errors.Is(err, ErrNotFound)
	if err != nil && !isNew {
		return nil, false, err
	}
	tier := old.Tier
	if pg.Source != "" {
		tier = pg.Source
	} else if isNew {
		tier = opt.Tier
	}
	proseChanged := old.Compiled != d.Compiled // without the file before, any change counts
	if prev != nil {
		proseChanged = prev.Prose() != d.Prose()
	}
	if !opt.Trusted && tier == TierUser && (isNew || old.Tier != TierUser || pg.Source != TierUser || old.Title != pg.Title || proseChanged) {
		// A page the user wrote stays theirs only as they left it (the push checks refuse
		// changing its text); anything else claiming to be theirs is the committer's.
		tier = opt.Tier
	} else if !opt.Trusted && old.Tier == TierUser && pg.Source != TierUser {
		tier = opt.Tier
	}
	var chunks []int64
	changed := false
	id := old.ID
	if isNew {
		id = newID()
		created := now
		if c, ok := opt.Carry["page:"+slug]; ok {
			created = c.CreatedAt.Unix()
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO memory_pages (id, environment_id, scope, slug, title, kind, compiled, always_load, tier, author_teammate, created_at, updated_at)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`, id, envID, scope, slug, pg.Title, pg.Kind, d.Compiled, pg.Core, tier, opt.Author, created, now); err != nil {
			return nil, false, err
		}
		cs, err := s.chunkPage(ctx, tx, envID, id, scope, pg.Title, d.Compiled)
		if err != nil {
			return nil, false, err
		}
		chunks, changed = cs, true
	} else if old.Title != pg.Title || old.Kind != pg.Kind || old.Compiled != d.Compiled || old.AlwaysLoad != pg.Core || old.Tier != tier {
		if _, err := tx.ExecContext(ctx, `UPDATE memory_pages SET title = ?, kind = ?, compiled = ?, always_load = ?, tier = ?, updated_at = ? WHERE id = ?`,
			pg.Title, pg.Kind, d.Compiled, pg.Core, tier, now, id); err != nil {
			return nil, false, err
		}
		if old.Title != pg.Title || old.Compiled != d.Compiled {
			if _, err := tx.ExecContext(ctx, "DELETE FROM memory_chunks WHERE page_id = ?", id); err != nil {
				return nil, false, err
			}
			cs, err := s.chunkPage(ctx, tx, envID, id, scope, pg.Title, d.Compiled)
			if err != nil {
				return nil, false, err
			}
			chunks = cs
		}
		changed = true
	}
	// The timeline: an entry keeps its row (and its exact time) while the file has it.
	type entryRow struct {
		id   string
		at   time.Time
		text string
	}
	rows, err := tx.QueryContext(ctx, "SELECT id, at, text FROM memory_timeline WHERE page_id = ? ORDER BY at, created_at, rowid", id)
	if err != nil {
		return nil, false, err
	}
	var have []entryRow
	for rows.Next() {
		var e entryRow
		var at int64
		if err := rows.Scan(&e.id, &at, &e.text); err != nil {
			rows.Close()
			return nil, false, err
		}
		e.at = time.Unix(at, 0).UTC()
		have = append(have, e)
	}
	rows.Close()
	usedE := make([]bool, len(have))
	for _, e := range d.Timeline {
		n := memfile.Normalize(e.Text)
		found := false
		for j, h := range have {
			if !usedE[j] && h.at.Format(time.DateOnly) == e.Date.Format(time.DateOnly) && memfile.Normalize(h.text) == n {
				usedE[j], found = true, true
				break
			}
		}
		if found {
			continue
		}
		eid := newID()
		if _, err := tx.ExecContext(ctx, `INSERT INTO memory_timeline (id, environment_id, page_id, at, text, author_teammate, created_at)
			VALUES (?, ?, ?, ?, ?, ?, ?)`, eid, envID, id, e.Date.UTC().Unix(), e.Text, opt.Author, now); err != nil {
			return nil, false, err
		}
		c, err := insertChunk(ctx, tx, envID, scope, "timeline_id", eid, pg.Title, e.Text)
		if err != nil {
			return nil, false, err
		}
		chunks = append(chunks, c)
		changed = true
	}
	for j, h := range have {
		if usedE[j] {
			continue
		}
		if _, err := tx.ExecContext(ctx, "DELETE FROM memory_timeline WHERE id = ?", h.id); err != nil {
			return nil, false, err
		}
		changed = true
	}
	return chunks, changed, nil
}

// PageFacts are the live facts of a repository scope, with the files they are in; the
// repository side places those not in a file yet.
func (s *Service) LiveFacts(ctx context.Context, envID, scope string) ([]Fact, error) {
	return s.queryFacts(ctx, "scope = ? AND status IN ('active', 'disputed') ORDER BY created_at, id", envID, scope)
}

// PlaceFact sets the file a fact of a repository scope goes to, before the repository side
// writes it there: the dream files the inbox's facts of an entity onto its page this way.
func (s *Service) PlaceFact(ctx context.Context, envID, id, path string) error {
	return oneRow(s.db.ExecContext(ctx, "UPDATE memory_facts SET repo_path = ? WHERE environment_id = ? AND id = ?", path, envID, id))
}

// Timeline is a page's timeline, oldest first.
func (s *Service) Timeline(ctx context.Context, envID, pageID string) ([]TimelineEntry, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT id, page_id, at, text, IFNULL(fact_id, ''), IFNULL(source_id, ''), author_teammate, created_at
		FROM memory_timeline WHERE environment_id = ? AND page_id = ? ORDER BY at, created_at, rowid`, envID, pageID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []TimelineEntry
	for rows.Next() {
		var e TimelineEntry
		var at, created int64
		if err := rows.Scan(&e.ID, &e.PageID, &at, &e.Text, &e.FactID, &e.SourceID, &e.AuthorTeammate, &created); err != nil {
			return nil, err
		}
		e.At, e.CreatedAt = time.Unix(at, 0).UTC(), time.Unix(created, 0).UTC()
		out = append(out, e)
	}
	return out, rows.Err()
}
