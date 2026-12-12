package memrepo

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"sort"
	"strings"
	"time"

	git "github.com/go-git/go-git/v5"

	"github.com/lukaskoebe/sandbox-studio/internal/memfile"
	"github.com/lukaskoebe/sandbox-studio/internal/memory"
	"github.com/lukaskoebe/sandbox-studio/internal/store"
	"github.com/lukaskoebe/sandbox-studio/internal/studiorepo"
)

// The move of a teammate's memory into its repository (docs/memory.md, "Memory in the
// repository"): Check exports the rows as files, indexes them into a scratch database and runs
// the retrieval eval on both; Move does it for real when recall holds; MoveBack flips back.

// Holding: the files' recall@5 may be at most RecallSlack under the database's: the move may
// not cost findability. MRR is shown beside it but doesn't decide: with a few dozen queries one
// near tie that swaps ranks 1 and 2 moves it by several hundredths.
const RecallSlack = 0.01

// Score is the retrieval eval of one side.
type Score struct {
	RecallAt5 float64 `json:"recallAt5" doc:"Share of the queries whose item is among the first five hits"`
	MRR       float64 `json:"mrr" doc:"Mean reciprocal rank of the item, within the first ten hits"`
}

// Miss is a query the files answer worse than the database.
type Miss struct {
	Query    string `json:"query"`
	Want     string `json:"want" doc:"The fact's text or the page's title"`
	Database int    `json:"database" doc:"Rank in the database, 0 when not in the first ten"`
	Files    int    `json:"files" doc:"Rank in the files, 0 when not in the first ten"`
}

// CheckResult is the check before a move.
type CheckResult struct {
	CheckedAt   time.Time `json:"checkedAt"`
	Facts       int       `json:"facts" doc:"Facts the move writes into files"`
	Pages       int       `json:"pages" doc:"Pages the move writes into files"`
	Files       []string  `json:"files" doc:"The memory files the move writes"`
	Removes     []string  `json:"removes" doc:"Files in memory/ the move removes: no page of the teammate's memory is there; git keeps them"`
	Queries     int       `json:"queries" doc:"Queries of the eval, made from the teammate's own facts and pages"`
	Vectors     bool      `json:"vectors" doc:"Both sides were searched with the embedding model too; otherwise by keywords"`
	KeywordsWhy string    `json:"keywordsWhy,omitempty" doc:"Why both sides were searched by keywords although the embedding model is loaded, such as chunks of the teammate's memory not embedded yet"`
	Database    Score     `json:"database"`
	InFiles     Score     `json:"inFiles"`
	Misses      []Miss    `json:"misses" doc:"Up to ten queries the files answer worse"`
	Problems    []string  `json:"problems" doc:"What keeps the move from happening besides recall"`
	Notes       []string  `json:"notes" doc:"What the move leaves behind, such as facts that look like credentials, which stay set aside"`
	TooLittle   bool      `json:"tooLittle" doc:"Fewer queries than the eval needs to compare (MinEvalQueries): the move may go, as there is little to lose, and the scores say nothing"`
	Holds       bool      `json:"holds" doc:"Recall holds: the files' recall@5 is at most 1 point and their MRR at most 2 points under the database's, or there is too little memory to compare, and nothing else is in the way"`
}

// MinEvalQueries is the fewest queries whose scores say something: under it, the check says
// there is too little memory to compare.
const MinEvalQueries = 10

// ErrDoesNotHold is a move whose check failed.
var ErrDoesNotHold = errors.New("recall doesn't hold with the files")

// CheckTimeout bounds a check. With the embedding model it embeds the files and every query,
// one at a time beside the background embedding of new memory: on a busy host that can take
// minutes, and past this the check gives up and says so rather than keep the request open.
var CheckTimeout = 5 * time.Minute

// ErrCheckTooLong is a check that ran past CheckTimeout.
var ErrCheckTooLong = errors.New("the check took too long")

// Check runs the check of a move for tm and keeps its result.
func (s *Service) Check(ctx context.Context, tm store.Teammate) (CheckResult, error) {
	unlock, err := s.moveLock(ctx, tm.ID)
	if err != nil {
		return CheckResult{}, err
	}
	defer unlock()
	tm, err = s.current(ctx, tm)
	if err != nil {
		return CheckResult{}, err
	}
	res, _, err := s.check(ctx, tm)
	if err != nil {
		return res, err
	}
	raw, _ := json.Marshal(res)
	_, err = s.Store.DB().ExecContext(ctx, "INSERT INTO memory_storage_checks (id, environment_id, teammate_id, created_at, result) VALUES (?, ?, ?, ?, ?)",
		store.NewID(), tm.EnvironmentID, tm.ID, res.CheckedAt.Unix(), string(raw))
	return res, err
}

// LastCheck is the latest check of tm, if any.
func (s *Service) LastCheck(ctx context.Context, tm store.Teammate) (*CheckResult, error) {
	var raw string
	err := s.Store.DB().QueryRowContext(ctx, `SELECT result FROM memory_storage_checks WHERE environment_id = ? AND teammate_id = ?
		ORDER BY created_at DESC, rowid DESC LIMIT 1`, tm.EnvironmentID, tm.ID).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var res CheckResult
	return &res, json.Unmarshal([]byte(raw), &res)
}

// check exports tm's memory and measures it, within CheckTimeout; it returns the export too.
func (s *Service) check(ctx context.Context, tm store.Teammate) (CheckResult, rendered, error) {
	cctx, cancel := context.WithTimeoutCause(ctx, CheckTimeout, ErrCheckTooLong)
	defer cancel()
	res, exp, err := s.measure(cctx, tm)
	if err != nil && ctx.Err() == nil && errors.Is(context.Cause(cctx), ErrCheckTooLong) {
		why := "Studio is busy"
		if res.Vectors {
			why = "the embedding model answers slowly while Studio is busy"
		}
		limit := CheckTimeout.String()
		if CheckTimeout%time.Minute == 0 {
			limit = studiorepo.Plural(int(CheckTimeout/time.Minute), "minute", "minutes")
		}
		err = fmt.Errorf("%w: it ran for more than %s, as %s; try again later", ErrCheckTooLong, limit, why)
	}
	return res, exp, err
}

// measure is check without its time limit.
func (s *Service) measure(ctx context.Context, tm store.Teammate) (CheckResult, rendered, error) {
	res := CheckResult{CheckedAt: s.clock().UTC().Truncate(time.Second), Files: []string{}, Removes: []string{}, Misses: []Miss{}, Problems: []string{}, Notes: []string{}}
	var exp rendered
	if !tm.StudioRepo {
		return res, exp, fmt.Errorf("%w: turn the teammate's Studio repository on first", memory.ErrInvalid)
	}
	if tm.MemoryStorage == store.MemoryInRepository {
		return res, exp, fmt.Errorf("%w: the teammate's memory is in its repository already", memory.ErrExists)
	}
	scope := memory.TeammateScope(tm.ID)
	pages, err := s.Mem.Pages(ctx, tm.EnvironmentID, scope)
	if err != nil {
		return res, exp, err
	}
	for _, p := range pages {
		if memfile.Reserved(p.Slug) {
			res.Problems = append(res.Problems, fmt.Sprintf("The page %q has a name the repository keeps for itself: rename it first.", p.Slug))
		}
	}
	if n, err := s.openConflicts(ctx, tm); err != nil {
		return res, exp, err
	} else if n > 0 {
		res.Problems = append(res.Problems, fmt.Sprintf("%d open conflicts in the teammate's memory: resolve them first.", n))
	}
	err = s.Repos.WriteStudioRepo(tm, func(repo *git.Repository, _ studiorepo.CommitFunc) error {
		exp, err = s.render(ctx, tm, repo, true)
		return err
	})
	if err != nil {
		return res, exp, err
	}
	res.Removes = append(res.Removes, exp.Removes...)
	for p, d := range exp.Docs {
		res.Files = append(res.Files, p)
		res.Facts += len(d.Facts)
		if d.Page != nil {
			res.Pages++
		}
		for _, pr := range d.Problems {
			res.Problems = append(res.Problems, fmt.Sprintf("%s:%d: %s", p, pr.Line, pr.Message))
		}
	}
	sort.Strings(res.Files)
	facts, err := s.Mem.LiveFacts(ctx, tm.EnvironmentID, scope)
	if err != nil {
		return res, exp, err
	}
	secret := 0
	for _, f := range facts {
		if memory.LooksSecret(f.Text) {
			secret++
		}
	}
	if secret > 0 {
		res.Notes = append(res.Notes, fmt.Sprintf("%s like credentials: the files never keep them, so they stay set aside and leave the "+
			"teammate's memory. Forget them first if they matter.", studiorepo.Plural(secret, "fact looks", "facts look")))
	}
	if err := s.evaluate(ctx, tm, exp.Docs, &res); err != nil {
		return res, exp, err
	}
	res.TooLittle = res.Queries < MinEvalQueries
	res.Holds = len(res.Problems) == 0 && (res.TooLittle || Holds(res.Database, res.InFiles))
	return res, exp, nil
}

// Holds says whether files keep recall: see RecallSlack.
func Holds(db, files Score) bool {
	const eps = 1e-9
	return files.RecallAt5+RecallSlack+eps >= db.RecallAt5
}

func (s *Service) openConflicts(ctx context.Context, tm store.Teammate) (int, error) {
	var n int
	err := s.Store.DB().QueryRowContext(ctx, `SELECT COUNT(*) FROM memory_conflicts c JOIN memory_facts f ON f.id IN (c.fact_a, c.fact_b)
		WHERE c.environment_id = ? AND c.status = 'open' AND f.scope = ?`, tm.EnvironmentID, memory.TeammateScope(tm.ID)).Scan(&n)
	return n, err
}

// Move moves tm's memory into its repository when the check holds: the files in a commit by
// Studio, the rows set aside as they are (the way back), the index read from the files with
// the facts' statistics carried over, and the switch flipped.
func (s *Service) Move(ctx context.Context, tm store.Teammate) (CheckResult, error) {
	unlock, err := s.moveLock(ctx, tm.ID)
	if err != nil {
		return CheckResult{}, err
	}
	defer unlock()
	tm, err = s.current(ctx, tm)
	if err != nil {
		return CheckResult{}, err
	}
	if InRepository(tm) {
		// Moved already, by another request meanwhile: that is the state asked for.
		last, err := s.LastCheck(ctx, tm)
		if err != nil || last == nil {
			return CheckResult{}, err
		}
		return *last, nil
	}
	res, exp, err := s.check(ctx, tm)
	if err != nil {
		return res, err
	}
	raw, _ := json.Marshal(res)
	if _, err := s.Store.DB().ExecContext(ctx, "INSERT INTO memory_storage_checks (id, environment_id, teammate_id, created_at, result) VALUES (?, ?, ?, ?, ?)",
		store.NewID(), tm.EnvironmentID, tm.ID, res.CheckedAt.Unix(), string(raw)); err != nil {
		return res, err
	}
	if !res.Holds {
		return res, ErrDoesNotHold
	}
	err = s.Repos.WriteStudioRepo(tm, func(repo *git.Repository, commit studiorepo.CommitFunc) error {
		if tm, err = s.current(ctx, tm); err != nil {
			return err
		}
		if !tm.StudioRepo || tm.MemoryStorage == store.MemoryInRepository {
			return fmt.Errorf("%w: the teammate changed while its memory was checked; check again", memory.ErrExists)
		}
		// What changed since the check: the export again, under the lock.
		exp, err = s.render(ctx, tm, repo, true)
		if err != nil {
			return err
		}
		sig := studiorepo.Studio
		sig.When = s.clock()
		if len(exp.Files) > 0 {
			msg := fmt.Sprintf("Move %s's memory into the repository\n\n%s and %s from the database; the database keeps them as they were, for the way back.",
				tm.Name, studiorepo.Plural(res.Pages, "page", "pages"), studiorepo.Plural(res.Facts, "fact", "facts"))
			if _, err := commit(studiorepo.CommitRequest{Files: exp.Files, Author: sig, Message: msg, Memory: true}); err != nil {
				return err
			}
		}
		return s.switchIn(ctx, tm, repo)
	})
	if err != nil {
		return res, err
	}
	tm.MemoryStorage = store.MemoryInRepository
	if s.Repos != nil {
		go s.Repos.StudioMemoryMoved(context.WithoutCancel(ctx), tm)
	}
	return res, nil
}

// switchIn flips tm to the repository, under the repository's lock: the switch first, so a
// write meanwhile waits for the lock and goes into the files; then the rows aside and the
// index from the files. A failure flips back.
func (s *Service) switchIn(ctx context.Context, tm store.Teammate, repo *git.Repository) (err error) {
	env := tm.EnvironmentID
	// Rows set aside already (a move that didn't finish) stop it before anything changes.
	if rows, err := s.Mem.ArchivedFacts(ctx, env, tm.ID); err != nil {
		return err
	} else if pages, err := s.Mem.ArchivedPages(ctx, env, tm.ID); err != nil {
		return err
	} else if len(rows)+len(pages) > 0 {
		return fmt.Errorf("%w: the teammate's database memory is set aside already", memory.ErrExists)
	}
	if _, err := s.Store.SetTeammateMemoryStorage(ctx, env, tm.ID, store.MemoryInRepository); err != nil {
		return err
	}
	archived := false
	defer func() {
		if err == nil {
			return
		}
		if archived {
			if rerr := s.Mem.RestoreScope(ctx, env, tm.ID); rerr != nil {
				s.log().Error("memory: restoring the rows after a failed move", "teammate", tm.ID, "err", rerr)
			}
		}
		_, _ = s.Store.SetTeammateMemoryStorage(ctx, env, tm.ID, store.MemoryInDatabase)
		_, _ = s.Store.DB().ExecContext(ctx, "DELETE FROM memory_repo_index WHERE environment_id = ? AND teammate_id = ?", env, tm.ID)
	}()
	if err = s.Mem.ArchiveScope(ctx, env, tm.ID); err != nil {
		return err
	}
	archived = true
	carry, err := s.carry(ctx, tm)
	if err != nil {
		return err
	}
	tip, err := mainTip(repo)
	if err != nil {
		return err
	}
	docs, err := memoryDocs(tip)
	if err != nil {
		return err
	}
	files := make([]memory.IndexFile, 0, len(docs))
	for _, d := range docs {
		files = append(files, memory.IndexFile{Path: d.Path, Doc: d})
	}
	if _, err = s.Mem.IndexFiles(ctx, env, memory.TeammateScope(tm.ID), files,
		memory.IndexOptions{Tier: memory.TierInferred, At: tip.Author.When, Full: true, Carry: carry, Trusted: true}); err != nil {
		return err
	}
	return s.setIndexed(ctx, tm, tip.Hash)
}

// carry are the set-aside rows by normalized text, and pages by "page:<slug>", whose times and
// support the index gives the facts it reads.
func (s *Service) carry(ctx context.Context, tm store.Teammate) (map[string]memory.Fact, error) {
	facts, err := s.Mem.ArchivedFacts(ctx, tm.EnvironmentID, tm.ID)
	if err != nil {
		return nil, err
	}
	out := map[string]memory.Fact{}
	for _, f := range facts {
		if f.Status != memory.StatusActive && f.Status != memory.StatusDisputed {
			continue
		}
		k := memfile.Normalize(f.Text)
		if _, ok := out[k]; !ok {
			out[k] = f
		}
	}
	pages, err := s.Mem.ArchivedPages(ctx, tm.EnvironmentID, tm.ID)
	if err != nil {
		return nil, err
	}
	for _, p := range pages {
		out["page:"+p.Slug] = memory.Fact{CreatedAt: p.CreatedAt}
	}
	return out, nil
}

// MoveBack is the way back: the rows set aside at the move are the teammate's memory again,
// as they were then, and its files stay in the repository as notes. What it learned since
// the move is in the files and their history, not in the database.
func (s *Service) MoveBack(ctx context.Context, tm store.Teammate) error {
	unlock, err := s.moveLock(ctx, tm.ID)
	if err != nil {
		return err
	}
	defer unlock()
	back := func(tm store.Teammate) error {
		if tm.MemoryStorage != store.MemoryInRepository {
			return nil // back already, by another request meanwhile
		}
		env := tm.EnvironmentID
		// The switch first: a write that waited for the lock then finds the rows its own.
		if _, err := s.Store.SetTeammateMemoryStorage(ctx, env, tm.ID, store.MemoryInDatabase); err != nil {
			return err
		}
		if err := s.Mem.RestoreScope(ctx, env, tm.ID); err != nil {
			_, _ = s.Store.SetTeammateMemoryStorage(ctx, env, tm.ID, store.MemoryInRepository)
			return err
		}
		if _, err := s.Store.DB().ExecContext(ctx, "DELETE FROM memory_repo_index WHERE environment_id = ? AND teammate_id = ?", env, tm.ID); err != nil {
			return err
		}
		return s.Mem.Committed(ctx, memory.TeammateScope(tm.ID), math.MaxInt64) // nothing waits for the files now
	}
	cur, err := s.current(ctx, tm)
	if err != nil {
		return err
	}
	if !cur.StudioRepo {
		// The repository is off: nothing reads the files, so nothing races the way back.
		return back(cur)
	}
	// Under the repository's lock, as a flush or a push's index reads the rows under it.
	return s.Repos.WriteStudioRepo(cur, func(*git.Repository, studiorepo.CommitFunc) error {
		cur, err := s.current(ctx, tm)
		if err != nil {
			return err
		}
		return back(cur)
	})
}

// --- the eval -------------------------------------------------------------------------

// evalQuery is a query and the item it should find: "f:" and a fact's normalized text, or
// "p:" and a page's slug.
type evalQuery struct {
	query, want, label string
}

// maxEvalQueries caps the queries; over it, every nth item is asked for.
const maxEvalQueries = 400

// queries are made from the teammate's own memory, as one who half remembers would ask: from
// each fact a few of its words (of four letters or more, every other one when it has four or
// more, at most three), so the query isn't the fact itself; and each page's title.
func queries(facts []memory.Fact, pages []memory.Page) []evalQuery {
	var out []evalQuery
	seen := map[string]bool{}
	for _, f := range facts {
		var all []string
		for _, w := range strings.Fields(memfile.Normalize(f.Text)) {
			w = strings.Trim(w, ".,;:!?()[]\"'`*")
			if len([]rune(w)) >= 4 && !stopWords[w] {
				all = append(all, w)
			}
		}
		words := all
		if len(all) >= 4 {
			words = nil
			for i := 1; i < len(all) && len(words) < 3; i += 2 {
				words = append(words, all[i])
			}
		}
		key := "f:" + memfile.Normalize(f.Text)
		if len(words) < 2 || seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, evalQuery{query: strings.Join(words, " "), want: key, label: f.Text})
	}
	for _, p := range pages {
		if strings.TrimSpace(p.Title) == "" {
			continue
		}
		out = append(out, evalQuery{query: p.Title, want: "p:" + p.Slug, label: p.Title})
	}
	if len(out) > maxEvalQueries {
		step := float64(len(out)) / maxEvalQueries
		var picked []evalQuery
		for i := 0; i < maxEvalQueries; i++ {
			picked = append(picked, out[int(float64(i)*step)])
		}
		out = picked
	}
	return out
}

var stopWords = map[string]bool{"that": true, "this": true, "with": true, "from": true, "have": true, "when": true, "they": true,
	"their": true, "there": true, "what": true, "which": true, "were": true, "will": true, "into": true, "than": true, "then": true,
	"also": true, "only": true, "does": true, "should": true, "would": true, "about": true}

// searcher searches one side.
type searcher interface {
	Search(ctx context.Context, envID string, req memory.SearchRequest) ([]memory.Hit, error)
}

// rank is where q's item is among the teammate's own hits, 1-based, 0 when not in the first ten.
func rank(ctx context.Context, m searcher, env, teammate string, q evalQuery) (int, error) {
	hits, err := m.Search(ctx, env, memory.SearchRequest{Query: q.query, Teammate: teammate, Limit: 50})
	if errors.Is(err, memory.ErrInvalid) {
		return 0, nil // no words a search takes
	}
	if err != nil {
		return 0, err
	}
	scope := memory.TeammateScope(teammate)
	n := 0
	for _, h := range hits {
		if h.Scope != scope {
			continue
		}
		n++
		if n > 10 {
			break
		}
		key := ""
		switch {
		case h.Fact != nil:
			key = "f:" + memfile.Normalize(h.Fact.Text)
		case h.Page != nil:
			key = "p:" + h.Page.Slug
		}
		if key == q.want {
			return n, nil
		}
	}
	return 0, nil
}

// score sums ranks into a Score.
func score(ranks []int) Score {
	if len(ranks) == 0 {
		return Score{} // nothing measured: TooLittle says so
	}
	var sc Score
	for _, r := range ranks {
		if r > 0 && r <= 5 {
			sc.RecallAt5++
		}
		if r > 0 {
			sc.MRR += 1 / float64(r)
		}
	}
	n := float64(len(ranks))
	sc.RecallAt5, sc.MRR = round3(sc.RecallAt5/n), round3(sc.MRR/n)
	return sc
}

func round3(v float64) float64 { return float64(int(v*1000+0.5)) / 1000 }

// evaluate indexes docs into a scratch database and runs the eval there and on the live rows.
func (s *Service) evaluate(ctx context.Context, tm store.Teammate, docs map[string]*memfile.Doc, res *CheckResult) error {
	scope := memory.TeammateScope(tm.ID)
	facts, err := s.Mem.LiveFacts(ctx, tm.EnvironmentID, scope)
	if err != nil {
		return err
	}
	pages, err := s.Mem.Pages(ctx, tm.EnvironmentID, scope)
	if err != nil {
		return err
	}
	qs := queries(facts, pages)
	res.Queries = len(qs)
	if len(qs) == 0 {
		res.Database, res.InFiles = score(nil), score(nil)
		return nil
	}
	scratch, err := store.Open(ctx, ":memory:")
	if err != nil {
		return err
	}
	defer scratch.Close()
	env, err := scratch.CreateEnvironment(ctx, "check")
	if err != nil {
		return err
	}
	// Both sides search the live rows' way: by keywords, and with the model's vectors when it
	// is loaded and has embedded both. The model embeds each query once for both, which
	// halves the queries' share of a check's time.
	var emb memory.Embedder
	res.Vectors = s.Embedder != nil && s.Embedder.Ready()
	if res.Vectors {
		emb = &queryMemo{Embedder: s.Embedder, got: map[string]memoQuery{}}
	}
	files := memory.New(scratch.DB(), emb, s.Log)
	carry := map[string]memory.Fact{}
	for _, f := range facts {
		carry[memfile.Normalize(f.Text)] = f
	}
	for _, p := range pages {
		carry["page:"+p.Slug] = memory.Fact{CreatedAt: p.CreatedAt}
	}
	var in []memory.IndexFile
	for p, d := range docs {
		in = append(in, memory.IndexFile{Path: p, Doc: d})
	}
	sort.Slice(in, func(i, j int) bool { return in[i].Path < in[j].Path })
	if _, err := files.IndexFiles(ctx, env.ID, scope, in, memory.IndexOptions{Tier: memory.TierInferred, Full: true, Carry: carry, Trusted: true}); err != nil {
		return err
	}
	if res.Vectors {
		if res.KeywordsWhy, err = s.embedBoth(ctx, tm, emb, files); err != nil {
			return err
		}
		if res.KeywordsWhy != "" {
			res.Vectors, emb = false, nil
		}
	}
	db := memory.New(s.Store.DB(), emb, s.Log)
	files = memory.New(scratch.DB(), emb, s.Log)
	var dbRanks, fileRanks []int
	for _, q := range qs {
		a, err := rank(ctx, db, tm.EnvironmentID, tm.ID, q)
		if err != nil {
			return err
		}
		b, err := rank(ctx, files, env.ID, tm.ID, q)
		if err != nil {
			return err
		}
		dbRanks, fileRanks = append(dbRanks, a), append(fileRanks, b)
		if worse(a, b) && len(res.Misses) < 10 {
			res.Misses = append(res.Misses, Miss{Query: q.query, Want: q.label, Database: a, Files: b})
		}
	}
	res.Database, res.InFiles = score(dbRanks), score(fileRanks)
	return nil
}

// embedBoth embeds what the eval searches by vectors: the teammate's live chunks the worker
// hasn't embedded yet, else the database would be searched partly by keywords and the files
// wholly by meaning, and the files' chunks. It has half the check's time left; when that or
// the model fails, it says why both sides search by keywords instead.
func (s *Service) embedBoth(ctx context.Context, tm store.Teammate, emb memory.Embedder, files *memory.Service) (string, error) {
	budget := CheckTimeout / 2
	if d, ok := ctx.Deadline(); ok {
		budget = time.Until(d) / 2
	}
	bctx, cancel := context.WithTimeout(ctx, budget)
	defer cancel()
	live := memory.New(s.Store.DB(), emb, s.Log)
	scope := memory.TeammateScope(tm.ID)
	_, err := live.EmbedScopePending(bctx, tm.EnvironmentID, scope)
	if err == nil {
		_, err = files.EmbedPending(bctx)
	}
	switch {
	case err == nil:
		return "", nil
	case ctx.Err() != nil:
		return "", ctx.Err()
	case bctx.Err() == nil:
		return "the embedding model failed: " + err.Error(), nil
	}
	n, err := live.PendingInScope(ctx, tm.EnvironmentID, scope)
	if err != nil {
		return "", err
	}
	if n == 0 {
		return "the files weren't embedded in time", nil
	}
	if n == 1 {
		return "1 of its chunks wasn't embedded yet", nil
	}
	return fmt.Sprintf("%d of its chunks weren't embedded yet", n), nil
}

// queryMemo embeds each query once for both sides of the eval, which search one after the
// other. A failure is kept too, so both sides search that query by keywords alike; a caller
// giving up is not kept.
type queryMemo struct {
	memory.Embedder
	got map[string]memoQuery
}

type memoQuery struct {
	vec []float32
	err error
}

func (m *queryMemo) EmbedQuery(ctx context.Context, text string) ([]float32, error) {
	if q, ok := m.got[text]; ok {
		return q.vec, q.err
	}
	vec, err := m.Embedder.EmbedQuery(ctx, text)
	if ctx.Err() == nil {
		m.got[text] = memoQuery{vec, err}
	}
	return vec, err
}

// worse says whether rank b is worse than a.
func worse(a, b int) bool {
	switch {
	case a == 0:
		return false
	case b == 0:
		return true
	}
	return b > a
}
