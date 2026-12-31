// Package memrepo keeps a teammate's memory in its Studio repository
// (docs/design/studio-repository.md#memory-as-files): the memory/ files are the memory, and the
// rows of its scope in the database are their index.
//
//   - Studio's writers (the UI, the memory tools, extraction, the dream) keep writing rows
//     through memory.Service. After each write, or at the end of a run's Batch, the hook here
//     writes what changed into the files (memfile.Reconcile, which keeps every line it can)
//     and commits it through studiorepo.CommitChecked, by the context's Committer. A commit the
//     checks refuse leaves the files as they were, and the rows are read back from them.
//   - After a push lands, and after each of Studio's commits, the index reads the memory files
//     the new commits changed (memory.IndexFiles), commit by commit, with the committer's tier
//     for what a file adds without a source= mark.
//   - memory/shared/ is a copy of the shared memory Studio writes (RefreshShared).
package memrepo

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"time"

	git "github.com/go-git/go-git/v5"
	"github.com/go-git/go-git/v5/plumbing"
	"github.com/go-git/go-git/v5/plumbing/object"

	"github.com/lukaskoebe/sandbox-studio/internal/memfile"
	"github.com/lukaskoebe/sandbox-studio/internal/memory"
	"github.com/lukaskoebe/sandbox-studio/internal/store"
	"github.com/lukaskoebe/sandbox-studio/internal/studiorepo"
)

// Repos is the Studio repository side (gitreview.Service).
type Repos interface {
	// WriteStudioRepo runs write on the teammate's repository under its lock.
	WriteStudioRepo(tm store.Teammate, write func(*git.Repository, studiorepo.CommitFunc) error) error
	// StudioMemoryMoved points ~/memory of the teammate's computers at ~/studio/memory.
	StudioMemoryMoved(ctx context.Context, tm store.Teammate)
}

// Service is the repository side of memory: memory.RepoHook, the index, the move.
type Service struct {
	Store *store.Store
	Mem   *memory.Service
	Repos Repos
	// Embedder embeds the check's scratch index when it is ready; nil or not ready, the check
	// compares keyword search on both sides.
	Embedder memory.Embedder
	// HostIdentity is the user's git name and email; nil or empty, the user commits as
	// studiorepo.User.
	HostIdentity func(ctx context.Context) (name, email string)
	Log          *slog.Logger
	// SettingsLanded applies main's settings files after the user edited one, where the
	// teammate's settings live in the repository (configrepo.Service.Landed); nil: none do.
	SettingsLanded func(ctx context.Context, tm store.Teammate, repo *git.Repository)

	now    func() time.Time
	shared sharedCache
	moves  sync.Map // teammate ID → chan struct{} of 1: one check, move or way back at a time
}

// moveLock holds the teammate's move lock until the returned func is called.
// A caller that gives up stops waiting: a check can take minutes.
func (s *Service) moveLock(ctx context.Context, teammateID string) (func(), error) {
	m, _ := s.moves.LoadOrStore(teammateID, make(chan struct{}, 1))
	slot := m.(chan struct{})
	select {
	case slot <- struct{}{}:
		return func() { <-slot }, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

// current is tm as the store has it now: read under the repository's lock, it can't change
// storage under the reader, as the move and the way back flip it under that lock.
func (s *Service) current(ctx context.Context, tm store.Teammate) (store.Teammate, error) {
	return s.Store.Teammate(ctx, tm.EnvironmentID, tm.ID)
}

func (s *Service) log() *slog.Logger {
	if s.Log == nil {
		return slog.New(slog.DiscardHandler)
	}
	return s.Log
}

func (s *Service) clock() time.Time {
	if s.now != nil {
		return s.now()
	}
	return time.Now()
}

var memOptions = memfile.Options{ValidContext: memory.ValidateContext}

// teammateOf is the teammate of a teammate scope.
func teammateOf(scope string) (string, bool) {
	return strings.CutPrefix(scope, "teammate:")
}

// InRepository says whether tm's memory lives in its repository.
func InRepository(tm store.Teammate) bool {
	return tm.StudioRepo && tm.MemoryStorage == store.MemoryInRepository
}

// Backed is memory.RepoHook's: whether scope's memory lives in a repository.
func (s *Service) Backed(ctx context.Context, envID, scope string) bool {
	id, ok := teammateOf(scope)
	if !ok || s.Repos == nil {
		return false
	}
	tm, err := s.Store.Teammate(ctx, envID, id)
	return err == nil && InRepository(tm)
}

// Touched is memory.RepoHook's: a write changed scope. A repository scope's files get the
// change now, or when the context's Batch ends.
func (s *Service) Touched(ctx context.Context, envID, scope string) error {
	id, ok := teammateOf(scope)
	if !ok || !s.Backed(ctx, envID, scope) {
		return nil
	}
	if b, ok := ctx.Value(batchKey{}).(*batch); ok {
		b.add(envID, id)
		return nil
	}
	return s.flush(ctx, envID, id, committerOf(ctx))
}

// flush writes the teammate's memory rows into its files in one commit by c, and reads the
// files back.
func (s *Service) flush(ctx context.Context, envID, teammateID string, c Committer) error {
	tm, err := s.Store.Teammate(ctx, envID, teammateID)
	if err != nil {
		return err
	}
	if !InRepository(tm) {
		return nil
	}
	sig, msg, trailers := s.commitOf(ctx, tm, c)
	return s.Repos.WriteStudioRepo(tm, func(repo *git.Repository, commit studiorepo.CommitFunc) error {
		if tm, err = s.current(ctx, tm); err != nil || !InRepository(tm) {
			return err // moved back while this waited: the rows are the memory again
		}
		if err := s.catchUp(ctx, tm, repo); err != nil {
			return err
		}
		scope := memory.TeammateScope(tm.ID)
		mark, err := s.Mem.PendingMark(ctx, scope)
		if err != nil {
			return err
		}
		files, err := s.render(ctx, tm, repo, false)
		if err != nil {
			return err
		}
		if len(files.Files) == 0 {
			return s.Mem.Committed(ctx, scope, mark)
		}
		req := studiorepo.CommitRequest{Files: files.Files, Author: sig, Message: msg, Trailers: trailers, Memory: true}
		_, err = commit(req)
		var refused *studiorepo.Refused
		if errors.As(err, &refused) {
			return s.refused(ctx, tm, repo, commit, req, files, mark, refused)
		}
		if err != nil {
			return err
		}
		// Committed first: the index of Studio's own commit then reads the rows it wrote.
		if err := s.Mem.Committed(ctx, scope, mark); err != nil {
			return err
		}
		return s.catchUp(ctx, tm, repo)
	})
}

// refused handles a flush the checks refused: the files they found nothing in are committed
// alone, and the rows of the others go back to what main's files say, the facts Studio
// placed into them leaving. What Studio wrote into other files stays, and is committed.
func (s *Service) refused(ctx context.Context, tm store.Teammate, repo *git.Repository, commit studiorepo.CommitFunc,
	req studiorepo.CommitRequest, files rendered, mark int64, refused *studiorepo.Refused) error {
	scope := memory.TeammateScope(tm.ID)
	bad := map[string]bool{}
	for _, d := range refused.Diagnostics {
		if d.Severity == studiorepo.Error {
			if _, ok := req.Files[d.Path]; ok {
				bad[d.Path] = true
			} else {
				bad = nil // a finding of the whole commit: none of it goes
				break
			}
		}
	}
	good := map[string][]byte{}
	for p, b := range req.Files {
		if bad != nil && !bad[p] {
			good[p] = b
		}
	}
	if len(good) > 0 {
		req.Files = good
		if _, err := commit(req); err != nil {
			s.log().Warn("memory: committing the files a refused commit had no finding in", "teammate", tm.ID, "err", err)
			good = nil // the rest alone doesn't pass either: all of it goes back
		}
	}
	if err := s.catchUp(ctx, tm, repo); err != nil {
		return err
	}
	tip, err := mainTip(repo)
	if err != nil {
		return err
	}
	var back []memory.IndexFile
	for p := range files.Files {
		if _, ok := good[p]; ok {
			continue
		}
		f := memory.IndexFile{Path: p}
		if file, err := tip.File(p); err == nil {
			b, err := file.Contents()
			if err != nil {
				return err
			}
			f.Doc = memfile.Parse(p, []byte(b), memOptions)
		}
		back = append(back, f)
	}
	var retract []string
	for id, p := range files.Placed {
		if _, ok := good[p]; !ok {
			retract = append(retract, id)
		}
	}
	o := s.options(ctx, tm, tip)
	o.Revert, o.Retract, o.Trusted = true, retract, true
	if _, err := s.Mem.IndexFiles(ctx, tm.EnvironmentID, scope, back, o); err != nil {
		s.log().Warn("memory: reading files back after a refused commit", "teammate", tm.ID, "err", err)
	}
	if err := s.Mem.Committed(ctx, scope, mark); err != nil {
		return err
	}
	return fmt.Errorf("%w: the teammate's memory files refuse the change: %s", memory.ErrInvalid, refusalText(refused))
}

func refusalText(r *studiorepo.Refused) string {
	var lines []string
	for _, d := range r.Diagnostics {
		if d.Severity == studiorepo.Error {
			lines = append(lines, d.String())
		}
	}
	return strings.Join(lines, "; ")
}

// Signature is who commits as by (ByUser, ByTeammate, ByStudio or ByMemory) for teammate tm,
// as memory's own commits do: the user as the host's git identity where it has one.
func (s *Service) Signature(ctx context.Context, tm store.Teammate, by string) object.Signature {
	sig, _, _ := s.commitOf(ctx, tm, Committer{By: by})
	return sig
}

// CommitterOf is who commits the writes ctx makes: the committer WithCommitter gave it, or
// fallback.
func CommitterOf(ctx context.Context, fallback string) string {
	if c, ok := ctx.Value(committerKey{}).(Committer); ok && c.By != "" {
		return c.By
	}
	return fallback
}

// commitOf is the author, message and trailers of a commit by c.
func (s *Service) commitOf(ctx context.Context, tm store.Teammate, c Committer) (object.Signature, string, [][2]string) {
	var sig object.Signature
	msg := c.Message
	switch c.By {
	case ByUser:
		sig = studiorepo.User
		// The user's own identity, unless the teammate commits as it too: then the index
		// couldn't tell the user's commits from the teammate's.
		if name, email := s.host(ctx); name != "" && email != "" && !tm.UseHostGitIdentity && !strings.EqualFold(email, tm.GitEmail) {
			sig = object.Signature{Name: name, Email: email}
		}
		if msg == "" {
			msg = "Edit memory"
		}
	case ByTeammate:
		sig = object.Signature{Name: tm.Name, Email: tm.GitEmail}
		if tm.GitName != "" {
			sig.Name = tm.GitName
		}
		if name, email := s.host(ctx); tm.UseHostGitIdentity && name != "" && email != "" {
			sig = object.Signature{Name: name, Email: email}
		}
		if sig.Email == "" {
			sig.Email = tm.ID + "@teammates.studio.internal"
		}
		if msg == "" {
			msg = "Update memory"
		}
	case ByStudio:
		sig = studiorepo.Studio
		if msg == "" {
			msg = "Update memory"
		}
	default:
		sig = studiorepo.Memory
		if msg == "" {
			msg = "Remember what a session taught"
			if c.Source == SourceConsolidation {
				msg = "Tidy memory"
			}
		}
	}
	sig.When = s.clock()
	var trailers [][2]string
	if c.Session != "" {
		trailers = append(trailers, [2]string{"Session", c.Session})
	}
	if c.By == ByMemory {
		src := c.Source
		if src == "" {
			src = SourceInferred
		}
		trailers = append(trailers, [2]string{"Source", src})
	}
	return sig, msg, trailers
}

func (s *Service) host(ctx context.Context) (string, string) {
	if s.HostIdentity == nil {
		return "", ""
	}
	return s.HostIdentity(ctx)
}

// --- the index ------------------------------------------------------------------------

// Landed is gitreview's: a push moved main of tm's repository, which the caller holds
// locked. The index reads the memory files it changed.
func (s *Service) Landed(ctx context.Context, tm store.Teammate, repo *git.Repository) {
	tm, err := s.current(ctx, tm)
	if err != nil || !InRepository(tm) {
		return
	}
	if err := s.catchUp(ctx, tm, repo); err != nil {
		s.log().Warn("memory: indexing a push", "teammate", tm.ID, "err", err)
	}
}

// maxCatchUp is the most commits read one by one; behind more, the index is rebuilt.
var maxCatchUp = 200

// indexed is the commit the teammate's index has read, zero if none.
func (s *Service) indexed(ctx context.Context, tm store.Teammate) (plumbing.Hash, error) {
	var h string
	err := s.Store.DB().QueryRowContext(ctx, "SELECT commit_hash FROM memory_repo_index WHERE environment_id = ? AND teammate_id = ?",
		tm.EnvironmentID, tm.ID).Scan(&h)
	if errors.Is(err, sql.ErrNoRows) {
		return plumbing.ZeroHash, nil
	}
	return plumbing.NewHash(h), err
}

func (s *Service) setIndexed(ctx context.Context, tm store.Teammate, h plumbing.Hash) error {
	_, err := s.Store.DB().ExecContext(ctx, `INSERT INTO memory_repo_index (environment_id, teammate_id, commit_hash, indexed_at) VALUES (?, ?, ?, ?)
		ON CONFLICT (environment_id, teammate_id) DO UPDATE SET commit_hash = excluded.commit_hash, indexed_at = excluded.indexed_at`,
		tm.EnvironmentID, tm.ID, h.String(), s.clock().Unix())
	return err
}

func mainTip(repo *git.Repository) (*object.Commit, error) {
	ref, err := repo.Reference(plumbing.NewBranchReferenceName(studiorepo.Branch), true)
	if err != nil {
		return nil, err
	}
	return repo.CommitObject(ref.Hash())
}

// Adopt indexes the memory in tm's repository, which came from elsewhere with its history
// (gitreview.CopyFetch). It reads commit by commit where it can, so each fact keeps the trust
// of whoever committed it, not the last commit's.
func (s *Service) Adopt(ctx context.Context, tm store.Teammate) error {
	return s.Repos.WriteStudioRepo(tm, func(repo *git.Repository, _ studiorepo.CommitFunc) error {
		c, err := mainTip(repo)
		if err != nil {
			return err
		}
		n := 1
		for ; len(c.ParentHashes) > 0 && n <= maxCatchUp; n++ {
			if c, err = repo.CommitObject(c.ParentHashes[0]); err != nil {
				return err
			}
		}
		if n <= maxCatchUp {
			if err := s.rebuildAt(ctx, tm, c, nil); err != nil {
				return err
			}
		}
		return s.catchUp(ctx, tm, repo)
	})
}

// catchUp brings the index to main: the memory files each new commit changed are read, with
// that commit's author, oldest first.
func (s *Service) catchUp(ctx context.Context, tm store.Teammate, repo *git.Repository) error {
	tip, err := mainTip(repo)
	if err != nil {
		return err
	}
	last, err := s.indexed(ctx, tm)
	if err != nil || last == tip.Hash {
		return err
	}
	var chain []*object.Commit
	for c := tip; ; {
		chain = append(chain, c)
		if last.IsZero() {
			return s.rebuildAt(ctx, tm, tip, nil)
		}
		if len(c.ParentHashes) == 0 || len(chain) > maxCatchUp {
			others, err := s.removedByOthers(ctx, tm, repo, tip, last)
			if err != nil {
				return err
			}
			return s.rebuildAt(ctx, tm, tip, others)
		}
		if c.ParentHashes[0] == last {
			break
		}
		if c, err = repo.CommitObject(c.ParentHashes[0]); err != nil {
			return err
		}
	}
	slices.Reverse(chain)
	scope := memory.TeammateScope(tm.ID)
	for _, c := range chain {
		parent, err := c.Parent(0)
		if err != nil {
			return err
		}
		files, err := changedFiles(parent, c)
		if err != nil {
			return err
		}
		if len(files) > 0 {
			if _, err := s.Mem.IndexFiles(ctx, tm.EnvironmentID, scope, files, s.options(ctx, tm, c)); err != nil {
				return err
			}
		}
		if err := s.setIndexed(ctx, tm, c.Hash); err != nil {
			return err
		}
	}
	return nil
}

// removedByOthers is what the user's and Studio's commits took out of memory on the way to tip
// since last was read (memory.IndexOptions.Others), so a rebuild doesn't put it down to the
// teammate. A push may go around last, with a merge for one: the way ends where last's begins.
func (s *Service) removedByOthers(ctx context.Context, tm store.Teammate, repo *git.Repository, tip *object.Commit, last plumbing.Hash) (map[string]bool, error) {
	read := map[plumbing.Hash]bool{}
	for h := last; ; {
		read[h] = true
		c, err := repo.CommitObject(h)
		if errors.Is(err, plumbing.ErrObjectNotFound) {
			break
		}
		if err != nil {
			return nil, err
		}
		if len(c.ParentHashes) == 0 {
			break
		}
		h = c.ParentHashes[0]
	}
	out := map[string]bool{}
	for c := tip; !read[c.Hash] && len(c.ParentHashes) > 0; {
		parent, err := c.Parent(0)
		if err != nil {
			return nil, err
		}
		if s.options(ctx, tm, c).Trusted {
			files, err := changedFiles(parent, c)
			if err != nil {
				return nil, err
			}
			for _, f := range files {
				if f.Prev == nil {
					continue
				}
				stays := map[string]bool{}
				if f.Doc != nil {
					for _, x := range f.Doc.Facts {
						stays[memfile.Normalize(x.Text)] = true
					}
				} else if f.Prev.Slug != "" {
					out["page:"+f.Prev.Slug] = true
				}
				for _, x := range f.Prev.Facts {
					if n := memfile.Normalize(x.Text); !stays[n] {
						out[n] = true
					}
				}
			}
		}
		c = parent
	}
	return out, ctx.Err()
}

// rebuildAt reads all of the teammate's memory files at c into its rows; others is what left
// since by others than the teammate, nil when that isn't known.
func (s *Service) rebuildAt(ctx context.Context, tm store.Teammate, c *object.Commit, others map[string]bool) error {
	docs, err := memoryDocs(c)
	if err != nil {
		return err
	}
	files := make([]memory.IndexFile, 0, len(docs))
	for _, d := range docs {
		files = append(files, memory.IndexFile{Path: d.Path, Doc: d})
	}
	o := s.options(ctx, tm, c)
	o.Full, o.Others = true, others
	if _, err := s.Mem.IndexFiles(ctx, tm.EnvironmentID, memory.TeammateScope(tm.ID), files, o); err != nil {
		return err
	}
	return s.setIndexed(ctx, tm, c.Hash)
}

// options are how the index reads what commit c wrote. Studio's and Studio Memory's own
// commits, written from memory's rows, and the user's are trusted: their marks are memory's
// word, and a fact without a source= mark is the user's in the user's commit, else inferred.
// Anything else is the teammate's: a commit of its push (whose author the push checks hold to
// the teammate, and never to an address of Studio's or the user's), and Studio's merge of a
// push, which brings the teammate's commits.
func (s *Service) options(ctx context.Context, tm store.Teammate, c *object.Commit) memory.IndexOptions {
	o := memory.IndexOptions{Tier: memory.TierInferred, At: c.Author.When, SessionRef: trailer(c.Message, "Session")}
	email := strings.ToLower(c.Author.Email)
	teammate := tm.GitEmail != "" && email == strings.ToLower(tm.GitEmail) && !tm.UseHostGitIdentity
	switch {
	case len(c.ParentHashes) > 1, teammate:
	case email == studiorepo.Studio.Email, email == studiorepo.Memory.Email:
		o.Trusted = true
		return o
	case email == studiorepo.User.Email:
		o.Tier, o.Trusted = memory.TierUser, true
		return o
	default:
		if _, host := s.host(ctx); host != "" && email == strings.ToLower(host) && !tm.UseHostGitIdentity {
			o.Tier, o.Trusted = memory.TierUser, true
			return o
		}
	}
	o.Author, o.Commit = tm.ID, c.Hash.String()
	return o
}

// trailer is the value of the last trailer key in msg.
func trailer(msg, key string) string {
	val := ""
	for _, line := range strings.Split(msg, "\n") {
		if v, ok := strings.CutPrefix(line, key+": "); ok {
			val = strings.TrimSpace(v)
		}
	}
	return val
}

// changedFiles are the memory files c changed against parent, parsed; a removed one has no Doc.
func changedFiles(parent, c *object.Commit) ([]memory.IndexFile, error) {
	pt, err := parent.Tree()
	if err != nil {
		return nil, err
	}
	ct, err := c.Tree()
	if err != nil {
		return nil, err
	}
	changes, err := object.DiffTree(pt, ct)
	if err != nil {
		return nil, err
	}
	var out []memory.IndexFile
	for _, ch := range changes {
		for _, p := range []string{ch.From.Name, ch.To.Name} {
			if p == "" || !memfile.IsMemoryFile(p) || slices.ContainsFunc(out, func(f memory.IndexFile) bool { return f.Path == p }) {
				continue
			}
			f := memory.IndexFile{Path: p}
			if file, err := ct.File(p); err == nil {
				b, err := file.Contents()
				if err != nil {
					return nil, err
				}
				f.Doc = memfile.Parse(p, []byte(b), memOptions)
			}
			if file, err := pt.File(p); err == nil {
				b, err := file.Contents()
				if err != nil {
					return nil, err
				}
				f.Prev = memfile.Parse(p, []byte(b), memOptions)
			}
			out = append(out, f)
		}
	}
	return out, nil
}

// memoryDocs are the memory files of c, parsed.
func memoryDocs(c *object.Commit) ([]*memfile.Doc, error) {
	t, err := c.Tree()
	if err != nil {
		return nil, err
	}
	var out []*memfile.Doc
	err = t.Files().ForEach(func(f *object.File) error {
		if !memfile.IsMemoryFile(f.Name) {
			return nil
		}
		b, err := f.Contents()
		if err != nil {
			return err
		}
		out = append(out, memfile.Parse(f.Name, []byte(b), memOptions))
		return nil
	})
	return out, err
}

// ErrStale is an edit of a file that changed since it was read.
var ErrStale = errors.New("the file changed since it was opened; open it again")

// EditFile commits the user's edit of a file of tm's repository from Studio's UI: content
// replaces the file whose blob was base ("" for a new file). A memory file of a teammate whose
// memory lives in the repository is checked as memory, and the index reads it at once.
func (s *Service) EditFile(ctx context.Context, tm store.Teammate, path string, content []byte, base string) (plumbing.Hash, error) {
	var h plumbing.Hash
	sig, _, _ := s.commitOf(ctx, tm, Committer{By: ByUser})
	err := s.Repos.WriteStudioRepo(tm, func(repo *git.Repository, commit studiorepo.CommitFunc) error {
		var err error
		if tm, err = s.current(ctx, tm); err != nil {
			return err
		}
		tip, err := mainTip(repo)
		if err != nil {
			return err
		}
		cur := ""
		if f, err := tip.File(path); err == nil {
			cur = f.Hash.String()
		}
		if cur != base {
			return ErrStale
		}
		// Where the settings live in the repository, the user's edit changes a gated file on
		// main (the API asked for the step-up), and Studio applies it.
		settings := studiorepo.SettingsInRepository(tm)
		if h, err = commit(studiorepo.CommitRequest{Files: map[string][]byte{path: content}, Author: sig, Message: "Edit " + path,
			Memory: InRepository(tm), Settings: settings, Gated: settings, Facts: studiorepo.Facts{Models: append(slices.Clone(tm.Models), tm.Model)}}); err != nil {
			return err
		}
		if settings && s.SettingsLanded != nil && !h.IsZero() {
			s.SettingsLanded(studiorepo.WithLanding(ctx, studiorepo.Landing{By: studiorepo.ByUser, From: tip.Hash}), tm, repo)
		}
		if InRepository(tm) {
			if err := s.catchUp(ctx, tm, repo); err != nil {
				// The commit landed: the next write or push reads it into the index.
				s.log().Warn("memory: indexing the user's edit", "teammate", tm.ID, "commit", h.String(), "err", err)
			}
		}
		return nil
	})
	return h, err
}
