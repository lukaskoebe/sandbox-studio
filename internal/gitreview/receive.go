package gitreview

import (
	"bufio"
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync"

	git "github.com/go-git/go-git/v5"
	"github.com/go-git/go-git/v5/plumbing"
	"github.com/go-git/go-git/v5/plumbing/format/packfile"
	"github.com/go-git/go-git/v5/plumbing/format/pktline"
	"github.com/go-git/go-git/v5/plumbing/protocol/packp"
	"github.com/go-git/go-git/v5/plumbing/protocol/packp/capability"
	"github.com/go-git/go-git/v5/plumbing/protocol/packp/sideband"
	"github.com/go-git/go-git/v5/plumbing/revlist"
	"github.com/go-git/go-git/v5/storage"

	"github.com/lukaskoebe/sandbox-studio/internal/store"
)

// receivePack stages a push. The advertisement is the forge's current branches and tags,
// fetched into the staging repository first, so the sandbox sends only what the forge
// lacks and the staged commits can be checked and diffed on the host.
func (s *Service) receivePack(w http.ResponseWriter, r *http.Request, t target) {
	ctx := r.Context()
	token, err := s.token(ctx, t.forge)
	if err != nil {
		s.Log.Error("git remote: forge credential", "forge", t.forge.Name, "err", err)
		refuse(w, http.StatusInternalServerError, "Sandbox Studio could not read the forge's credential.")
		return
	}
	rm, err := s.remote(t, token)
	if err != nil {
		refuse(w, http.StatusNotImplemented, err.Error())
		return
	}
	path := s.stagingPath(t)
	if t.op == "info/refs" {
		// Rate-limited per mirror (fetchLimiter): a fresh mirror is advertised as it is.
		err := s.fetches.fetch(ctx, path, mirrorKey(t), func(ctx context.Context) error {
			unlock := s.lock(path)
			defer unlock()
			repo, err := openStaging(path)
			if err != nil {
				return &stagingError{err}
			}
			return s.fetchMirror(ctx, rm, repo)
		})
		var se *stagingError
		switch {
		case errors.As(err, &se):
			s.Log.Error("git remote: staging", "path", path, "err", se.err)
			refuse(w, http.StatusInternalServerError, "Sandbox Studio could not open its staging repository.")
			return
		case err != nil:
			refuse(w, http.StatusBadGateway, "Sandbox Studio could not fetch the repository from the forge: "+mask(err.Error(), token))
			return
		}
	}
	unlock := sync.OnceFunc(s.lock(path))
	defer unlock()
	repo, err := openStaging(path)
	if err != nil {
		s.Log.Error("git remote: staging", "path", path, "err", err)
		refuse(w, http.StatusInternalServerError, "Sandbox Studio could not open its staging repository.")
		return
	}
	if t.op == "info/refs" {
		s.advertise(w, repo)
		return
	}
	s.stage(w, r, t, repo, rm, unlock)
}

// stagingError is a mirror fetch that failed because the staging repository didn't open.
type stagingError struct{ err error }

func (e *stagingError) Error() string { return "staging repository: " + e.err.Error() }
func (e *stagingError) Unwrap() error { return e.err }

// noThin asks git not to send thin packs; go-git has no constant for it.
const noThin = capability.Capability("no-thin")

func receiveCaps() *capability.List {
	// Set fails only on a capability's arguments, and these are fixed.
	c := capability.NewList()
	_ = c.Set(capability.Agent, "sandbox-studio")
	_ = c.Set(capability.ReportStatus)
	_ = c.Set(capability.Sideband64k)
	_ = c.Set(capability.OFSDelta)
	_ = c.Set(noThin) // the pack must be complete on its own, so the connectivity check is meaningful
	return c
}

func (s *Service) advertise(w http.ResponseWriter, repo *git.Repository) {
	refs, err := mirrorRefs(repo)
	if err != nil {
		refuse(w, http.StatusInternalServerError, "Sandbox Studio could not read its staging repository.")
		return
	}
	ar := packp.NewAdvRefs()
	ar.Prefix = [][]byte{[]byte("# service=git-receive-pack"), pktline.Flush}
	ar.Capabilities = receiveCaps()
	for name, h := range refs {
		ar.References[name.String()] = h
	}
	var buf bytes.Buffer
	if err := ar.Encode(&buf); err != nil {
		refuse(w, http.StatusInternalServerError, "Sandbox Studio could not encode its advertisement.")
		return
	}
	w.Header().Set("Content-Type", "application/x-git-receive-pack-advertisement")
	w.Header().Set("Cache-Control", "no-cache")
	_, _ = w.Write(buf.Bytes())
}

// errTooLarge reports a push over the size limit.
var errTooLarge = errors.New("too large")

// limitedBody reads at most n bytes of the request body (after gzip, if any).
type limitedBody struct {
	r io.Reader
	n int64
}

func (l *limitedBody) Read(p []byte) (int, error) {
	if l.n <= 0 {
		return 0, errTooLarge
	}
	if int64(len(p)) > l.n {
		p = p[:l.n]
	}
	n, err := l.r.Read(p)
	l.n -= int64(n)
	return n, err
}

// ingestPack first copies and validates a bounded incoming pack in a scratch file, then
// gives go-git's filesystem pack writer a complete, seekable input. In go-git v5.19.3,
// PackWriter.Close returns before closing its pack descriptors when its asynchronous
// parser sees malformed or truncated input. Preflight uses the same parser before that
// writer is opened, so untrusted input errors cannot leave its descriptors behind.
func (s *Service) ingestPack(into storage.Storer, src io.Reader) (retErr error) {
	// A new Studio that reads a copy of its repositories has staged nothing yet.
	if err := os.MkdirAll(s.Dir, 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(s.Dir, "studio-receive-pack-*")
	if err != nil {
		return err
	}
	name := tmp.Name()
	defer func() {
		if err := tmp.Close(); err != nil {
			retErr = errors.Join(retErr, fmt.Errorf("close staged pack: %w", err))
		}
		if err := os.Remove(name); err != nil && !errors.Is(err, os.ErrNotExist) {
			retErr = errors.Join(retErr, fmt.Errorf("remove staged pack: %w", err))
		}
	}()

	if _, err := io.Copy(tmp, src); err != nil {
		return err
	}
	if _, err := tmp.Seek(0, io.SeekStart); err != nil {
		return err
	}

	if err := validatePack(tmp); errors.Is(err, packfile.ErrEmptyPackfile) {
		return nil
	} else if err != nil {
		return err
	}
	if _, err := tmp.Seek(0, io.SeekStart); err != nil {
		return err
	}
	return packfile.UpdateObjectStorage(into, tmp)
}

// validatePack scopes go-git's parser state to the validation pass so it can be
// collected before UpdateObjectStorage parses the file again to build the pack index.
func validatePack(r io.ReadSeeker) error {
	parser, err := packfile.NewParser(packfile.NewScanner(r))
	if err != nil {
		return err
	}
	_, err = parser.Parse()
	return err
}

// readPush reads a push's ref updates and its push options, and takes its pack into the
// storage into. On a refusal it has answered the client and returns false.
func (s *Service) readPush(w http.ResponseWriter, r *http.Request, t target, into storage.Storer) (*packp.ReferenceUpdateRequest, []string, bool) {
	if r.Header.Get("Content-Type") != "application/x-git-receive-pack-request" {
		refuse(w, http.StatusUnsupportedMediaType, "Expected a git receive-pack request.")
		return nil, nil, false
	}
	// Reject known oversized bodies without writing them to the bounded scratch file.
	if r.ContentLength > s.Limits.MaxPack {
		s.refuseLarge(w)
		return nil, nil, false
	}
	var body io.Reader = http.MaxBytesReader(w, r.Body, s.Limits.MaxPack)
	if r.Header.Get("Content-Encoding") == "gzip" {
		gz, err := gzip.NewReader(body)
		if err != nil {
			refuse(w, http.StatusBadRequest, "The request body is not valid gzip.")
			return nil, nil, false
		}
		body = gz
	}
	body = &limitedBody{r: body, n: s.Limits.MaxPack}
	br := bufio.NewReader(body)
	// git probes with a lone flush-pkt before sending a large request.
	if head, err := br.Peek(4); err == nil && string(head) == "0000" {
		if _, err := br.Peek(5); errors.Is(err, io.EOF) {
			w.WriteHeader(http.StatusOK)
			return nil, nil, false
		}
	}
	req := packp.NewReferenceUpdateRequest()
	if err := req.Decode(br); err != nil {
		if tooLarge(err) {
			s.refuseLarge(w)
			return nil, nil, false
		}
		refuse(w, http.StatusBadRequest, "Malformed push request.")
		return nil, nil, false
	}
	if len(req.Commands) > s.Limits.MaxCommands {
		refuse(w, http.StatusBadRequest, fmt.Sprintf("A push may update at most %d branches.", s.Limits.MaxCommands))
		return nil, nil, false
	}
	var opts []string
	if req.Capabilities.Supports(capability.PushOptions) && req.Packfile != nil {
		// git sends the options of `git push -o` after the commands, up to a flush.
		sc := pktline.NewScanner(req.Packfile)
		for sc.Scan() && len(sc.Bytes()) > 0 {
			if len(opts) == maxPushOptions {
				refuse(w, http.StatusBadRequest, fmt.Sprintf("A push takes at most %d push options.", maxPushOptions))
				return nil, nil, false
			}
			opts = append(opts, strings.TrimSuffix(string(sc.Bytes()), "\n"))
		}
		if sc.Err() != nil {
			refuse(w, http.StatusBadRequest, "Malformed push options.")
			return nil, nil, false
		}
	}
	if req.Packfile != nil {
		if err := s.ingestPack(into, req.Packfile); err != nil {
			if tooLarge(err) {
				s.refuseLarge(w)
				return nil, nil, false
			}
			s.Log.Info("git remote: bad pack", "sandbox", t.sb.ID, "err", err)
			s.reply(w, req, "unpack failed", nil, nil)
			return nil, nil, false
		}
	}
	return req, opts, true
}

// maxPushOptions bounds the options of one push.
const maxPushOptions = 16

// stage receives a push into the staging repository and raises a git.push approval for
// each update that passes the checks. rm is the forge, for the files a review shows. What the
// repository's rules allow goes on to the forge before it answers, once unlock let go of the
// staging repository.
func (s *Service) stage(w http.ResponseWriter, r *http.Request, t target, repo *git.Repository, rm *remote, unlock func()) {
	ctx := r.Context()
	req, _, ok := s.readPush(w, r, t, repo.Storer)
	if !ok {
		return
	}
	upstream, err := mirrorRefs(repo)
	if err != nil {
		refuse(w, http.StatusInternalServerError, "Sandbox Studio could not read its staging repository.")
		return
	}
	statuses := make([]string, len(req.Commands))
	var messages []string
	pushes := make([]*staged, len(req.Commands))
	for i, cmd := range req.Commands {
		if pushes[i], err = s.stageCommand(ctx, t, repo, rm, upstream, cmd); err != nil {
			statuses[i] = err.Error()
		}
	}
	unlock()
	for i, st := range pushes {
		if st == nil {
			continue
		}
		name := st.review.Branch
		if !st.allowed {
			why := ""
			if st.review.Asks != "" {
				why = " The repository's rules allow such a push, but " + st.review.Asks + "."
			}
			messages = append(messages, fmt.Sprintf("Sandbox Studio: %s queued for review (approval %s). It reaches the forge once the user approves it.%s", name, st.approval.ID, why))
			if hint := proposeHint(st.review); hint != "" {
				messages = append(messages, hint)
			}
			continue
		}
		p, err := s.pushByRule(ctx, st)
		if err != nil {
			statuses[i] = err.Error()
			continue
		}
		messages = append(messages, fmt.Sprintf("Sandbox Studio: %s is on the forge: the repository's rules allow it without asking.", name))
		if hint := allowedHint(st.review, p); hint != "" {
			messages = append(messages, hint)
		}
	}
	s.reply(w, req, "ok", statuses, messages)
}

// staged is a push that passed the checks and has its approval. allowed says that its
// repository's rules let it through without asking.
type staged struct {
	approval store.Approval
	review   PushReview
	allowed  bool
}

// pushByRule sends a staged push that the rules allow to the forge, and says why it didn't get
// there if it didn't. The agent hears that from git right away, so no later note repeats it.
func (s *Service) pushByRule(ctx context.Context, st *staged) (store.GitPush, error) {
	a := st.approval
	// The pull request the agent wrote for the push this one replaces is still asked for. One of
	// Studio's own wording isn't: the agent proposes its own.
	var o PushOptions
	if !st.review.PullRequestWritten {
		o.PullRequest = &PullRequestChoice{}
	}
	if _, err := s.byRule(ctx, a, s.decidePush, o); err != nil {
		s.Log.Error("git remote: push by rule", "approval", a.ID, "err", err)
		return store.GitPush{}, refusal("internal error: Sandbox Studio could not push it; it may wait for the user's review")
	}
	ctx = context.WithoutCancel(ctx)
	p, err := s.Store.GitPushByApproval(ctx, a.EnvironmentID, a.ID)
	if err != nil {
		return p, refusal("internal error: Sandbox Studio lost the push")
	}
	if p.State == store.PushPushed {
		return p, nil
	}
	for _, mark := range []func(context.Context, string, string) error{s.Store.MarkGitPushDelivered, s.Store.MarkGitPushNotified} {
		if err := mark(ctx, p.EnvironmentID, p.ID); err != nil {
			s.Log.Error("git remote: mark a failed push told", "push", p.ID, "err", err)
		}
	}
	return p, refusal("the forge did not take it: " + truncate(strings.Join(strings.Fields(p.Result), " "), 300))
}

func tooLarge(err error) bool {
	var mb *http.MaxBytesError
	return errors.Is(err, errTooLarge) || errors.As(err, &mb)
}

func (s *Service) refuseLarge(w http.ResponseWriter) {
	w.Header().Set("Connection", "close")
	refuse(w, http.StatusRequestEntityTooLarge, fmt.Sprintf("The push is larger than Sandbox Studio accepts (%d MiB). Push fewer or smaller commits.", s.Limits.MaxPack>>20))
}

// reply sends the report-status, with messages on the progress band when the client
// asked for side-band, which git shows as "remote: ..." lines.
func (s *Service) reply(w http.ResponseWriter, req *packp.ReferenceUpdateRequest, unpack string, statuses, messages []string) {
	rs := packp.NewReportStatus()
	rs.UnpackStatus = unpack
	for i, cmd := range req.Commands {
		st := "ok"
		if unpack != "ok" {
			st = "unpacker error"
		} else if statuses[i] != "" {
			st = statuses[i]
		}
		rs.CommandStatuses = append(rs.CommandStatuses, &packp.CommandStatus{ReferenceName: cmd.Name, Status: st})
	}
	w.Header().Set("Content-Type", "application/x-git-receive-pack-result")
	w.Header().Set("Cache-Control", "no-cache")
	var report bytes.Buffer
	if req.Capabilities.Supports(capability.ReportStatus) {
		if err := rs.Encode(&report); err != nil {
			s.Log.Error("git remote: report status", "err", err)
		}
	}
	typ := sideband.Type(-1)
	switch {
	case req.Capabilities.Supports(capability.Sideband64k):
		typ = sideband.Sideband64k
	case req.Capabilities.Supports(capability.Sideband):
		typ = sideband.Sideband
	}
	if typ < 0 {
		_, _ = w.Write(report.Bytes())
		return
	}
	m := sideband.NewMuxer(typ, w)
	for _, msg := range messages {
		_, _ = m.WriteChannel(sideband.ProgressMessage, []byte(msg+"\n"))
	}
	if report.Len() > 0 {
		_, _ = m.WriteChannel(sideband.PackData, report.Bytes())
	}
	pktline.NewEncoder(w).Flush()
}

// refusal is a reason a ref update is refused, as git prints it after "! [remote rejected]".
type refusal string

func (r refusal) Error() string { return string(r) }

// fastForwardOnly says whether branch takes only fast-forward pushes: the repository's
// default branch, or main and master while the default is unknown.
func fastForwardOnly(branch, defaultBranch string) bool {
	if defaultBranch != "" {
		return branch == defaultBranch
	}
	return branch == "main" || branch == "master"
}

// stageCommand checks one ref update and stages it. Anything the sandbox sent is untrusted:
// names, hashes and objects are all checked against what the host has.
func (s *Service) stageCommand(ctx context.Context, t target, repo *git.Repository, rm *remote, upstream map[plumbing.ReferenceName]plumbing.Hash, cmd *packp.Command) (*staged, error) {
	isTag := cmd.Name.IsTag()
	if !cmd.Name.IsBranch() && !isTag || cmd.Name.Validate() != nil {
		return nil, refusal("only branches (refs/heads/...) and tags (refs/tags/...) can be pushed through Sandbox Studio")
	}
	if cmd.New.IsZero() {
		return nil, refusal("deleting branches and tags is not supported through Sandbox Studio")
	}
	current := upstream[cmd.Name]
	if isTag && !current.IsZero() {
		return nil, refusal("the forge has this tag already, and Sandbox Studio doesn't move tags; use another name")
	}
	if cmd.Old != current {
		return nil, refusal("stale info: the branch changed on the forge; fetch first")
	}
	if isTag {
		return s.stageTag(ctx, t, repo, rm, upstream, cmd)
	}
	newCommit, err := repo.CommitObject(cmd.New)
	if err != nil {
		return nil, refusal("missing objects: the pushed commit was not received")
	}
	objs, err := revlist.Objects(repo.Storer, []plumbing.Hash{cmd.New}, hashes(upstream))
	if err != nil {
		return nil, refusal("missing objects: the push is incomplete")
	}
	if carries, err := carriesClaudeSignIn(repo.Storer, objs); err != nil {
		return nil, refusal("missing objects: Sandbox Studio could not read the push")
	} else if carries {
		return nil, refusal("the push carries what looks like Claude Code's sign-in (sk-ant-o…), which stays in the computer; remove it from the commits and push again")
	}
	forced := false
	if !current.IsZero() {
		oldCommit, err := repo.CommitObject(current)
		if err != nil {
			return nil, refusal("internal error: the forge's commit is missing")
		}
		ok, err := oldCommit.IsAncestor(newCommit)
		if err != nil {
			return nil, refusal("internal error: Sandbox Studio could not compare the push with the forge's branch")
		}
		forced = !ok
	}
	base := s.defaultBranch(ctx, t.forge, t.owner, t.repo)
	if forced && fastForwardOnly(cmd.Name.Short(), base) {
		return nil, refusal("non-fast-forward: the default branch takes only fast-forward pushes through Sandbox Studio; fetch, rebase and push again, or push the new history to another branch")
	}
	// A rewritten branch's diff starts where its new history forks from the forge's, as a
	// new branch's does.
	diffFrom := current
	if forced {
		diffFrom = plumbing.ZeroHash
	}
	rv, err := s.review(ctx, repo, rm, diffFrom, cmd.New, objs)
	if err == nil && forced {
		err = s.rewrite(ctx, repo, &rv, current, cmd.New, objs)
	}
	if err != nil {
		return nil, s.reviewRefusal(t, rm, err)
	}
	// Name the branch the new history builds on: the default branch if it's its tip.
	var tips []string
	for name, h := range upstream {
		if name.IsBranch() && rv.Base != "" && h.String() == rv.Base {
			tips = append(tips, name.Short())
		}
	}
	slices.Sort(tips)
	if slices.Contains(tips, base) {
		rv.BaseBranch = base
	} else if len(tips) > 0 {
		rv.BaseBranch = tips[0]
	}
	rv.Branch = cmd.Name.Short()
	if t.forge.Kind == KindLocal {
		rv.CheckedOut = checkedOut(ctx, t, cmd.Name.String())
	}
	rv.New = cmd.New.String()
	if !current.IsZero() {
		rv.Old = current.String()
	}
	if rv.CIFiles, err = ciChanged(repo, objs); err != nil {
		s.Log.Error("git remote: changed CI files", "sandbox", t.sb.ID, "err", err)
		return nil, refusal("internal error: Sandbox Studio could not describe the push")
	}
	switch {
	case forced:
		rv.Action = ActionForcePush
	case isDefaultBranch(cmd.Name.Short(), base, upstream):
		rv.Action = ActionPushDefault
	default:
		rv.Action = ActionPushBranch
	}
	if rv.Action == ActionPushDefault && !current.IsZero() {
		// Commits another branch of the forge has aren't new, but what they change in CI is to
		// this one, which its jobs run from.
		if rv.CIFiles, err = ciBetween(repo, current, cmd.New, rv.CIFiles); err != nil {
			s.Log.Error("git remote: changed CI files", "sandbox", t.sb.ID, "err", err)
			return nil, refusal("internal error: Sandbox Studio could not describe the push")
		}
	}
	if len(rv.CIFiles) > 0 {
		rv.Asks = "it changes CI files (" + listed(rv.CIFiles, 3) + ")"
	}
	// The pull request it proposes says who pushed, and where to.
	s.pushedBy(ctx, t, &rv)
	s.pullRequestFor(ctx, t.forge, &rv, base)
	return s.queue(ctx, t, repo, cmd, current, base, rv)
}

// pushedBy fills in whose push it is and where it goes.
func (s *Service) pushedBy(ctx context.Context, t target, rv *PushReview) {
	rv.Sandbox, rv.Forge, rv.Owner, rv.Repo = t.sb.Name, t.forge.Name, t.owner, t.repo
	rv.Upstream = upstreamDescription(t.forge, t.path())
	if t.sb.TeammateID != "" {
		if p, err := s.Store.Teammate(ctx, t.sb.EnvironmentID, t.sb.TeammateID); err == nil {
			rv.Teammate = p.Name
		}
	}
}

// isDefaultBranch says whether a push to branch counts as one to the default branch. While the
// default is unknown, as on a forge without an API, main and master do, and in a repository with
// neither every branch does: any of them may be it.
func isDefaultBranch(branch, defaultBranch string, upstream map[plumbing.ReferenceName]plumbing.Hash) bool {
	if fastForwardOnly(branch, defaultBranch) {
		return true
	}
	if defaultBranch != "" {
		return false
	}
	return upstream[plumbing.Main].IsZero() && upstream[plumbing.Master].IsZero()
}

// listed names the first n of a list and how many more there are.
func listed(list []string, n int) string {
	if len(list) <= n {
		return strings.Join(list, ", ")
	}
	return fmt.Sprintf("%s and %d more", strings.Join(list[:n], ", "), len(list)-n)
}

// stageTag stages a new tag.
func (s *Service) stageTag(ctx context.Context, t target, repo *git.Repository, rm *remote, upstream map[plumbing.ReferenceName]plumbing.Hash, cmd *packp.Command) (*staged, error) {
	if repo.Storer.HasEncodedObject(cmd.New) != nil {
		return nil, refusal("missing objects: the pushed tag was not received")
	}
	objs, err := revlist.Objects(repo.Storer, []plumbing.Hash{cmd.New}, hashes(upstream))
	if err != nil {
		return nil, refusal("missing objects: the push is incomplete")
	}
	if carries, err := carriesClaudeSignIn(repo.Storer, objs); err != nil {
		return nil, refusal("missing objects: Sandbox Studio could not read the push")
	} else if carries {
		return nil, refusal("the push carries what looks like Claude Code's sign-in (sk-ant-o…), which stays in the computer; remove it from the tag and its commits and push again")
	}
	rv, err := s.reviewTag(ctx, repo, rm, cmd.Name.Short(), cmd.New, objs, upstream)
	if errors.Is(err, errTagTarget) {
		return nil, refusal(err.Error())
	}
	if err == nil {
		rv.CIFiles, err = ciChanged(repo, objs)
	}
	if err != nil {
		return nil, s.reviewRefusal(t, rm, err)
	}
	s.pushedBy(ctx, t, &rv)
	rv.Branch, rv.Action = "tag "+cmd.Name.Short(), ActionPushTag
	if rv.Tag.Unpushed > 0 {
		// Let through, commits the user has yet to see would reach the forge under a tag.
		rv.Asks = "the tag brings commits that aren't on the forge yet, so a push of their branch first saves asking"
	}
	return s.queue(ctx, t, repo, cmd, plumbing.ZeroHash, s.defaultBranch(ctx, t.forge, t.owner, t.repo), rv)
}

// reviewRefusal is why a push that couldn't be described is refused.
func (s *Service) reviewRefusal(t target, rm *remote, err error) error {
	var control *controlNameError
	if errors.As(err, &control) {
		return refusal("the push names a file with a control character, such as a newline, which its review couldn't show: " +
			strconv.Quote(control.path) + "; rename it and push again")
	}
	var fetch *fetchError
	if errors.As(err, &fetch) {
		// The forge didn't hand out the files the push changes: the next push asks again.
		s.Log.Warn("git remote: fetch the changed files", "sandbox", t.sb.ID, "forge", t.forge.Name, "repo", t.path(), "err", rm.hide(fetch.err.Error()))
		why := truncate(strings.Join(strings.Fields(rm.hide(fetch.err.Error())), " "), 300)
		return refusal("Sandbox Studio could not fetch the files the push changes from the forge (" + why + "); push again")
	}
	s.Log.Error("git remote: review", "sandbox", t.sb.ID, "err", err)
	return refusal("internal error: Sandbox Studio could not describe the push")
}

// queue raises the approval of a push that passed the checks, whose review is rv, and records it.
// What the repository's rules refuse is refused here.
func (s *Service) queue(ctx context.Context, t target, repo *git.Repository, cmd *packp.Command, current plumbing.Hash, base string, rv PushReview) (*staged, error) {
	rule, err := s.ruleFor(ctx, t.sb.EnvironmentID, t.forge.ID, t.path(), rv.Action)
	if err != nil {
		s.Log.Error("git remote: rule", "err", err)
		return nil, refusal("internal error: Sandbox Studio could not read the repository's rules")
	}
	if rule == RuleDeny {
		return nil, refusal(refusedByRule(rv.Action))
	}
	if rule == RuleAsk {
		rv.Asks = ""
	}
	if len(rv.CIFiles) > maxCIFiles {
		rv.CIFiles = append(rv.CIFiles[:maxCIFiles:maxCIFiles], fmt.Sprintf("and %d more", len(rv.CIFiles)-maxCIFiles))
	}
	// A newer push to the same branch replaces any still waiting. One approved meanwhile is
	// going upstream and finishes; this one waits beside it, and the forge refuses it if that
	// one moved the branch first.
	pending, err := s.Store.PendingGitPushes(ctx, t.sb.EnvironmentID, t.sb.ID, t.forge.ID, t.owner, t.repo, cmd.Name.String())
	if err != nil {
		return nil, refusal("internal error")
	}
	for _, p := range pending {
		s.carryWritten(ctx, &rv, p)
		switch err := s.Store.SupersedeGitPush(ctx, p.EnvironmentID, p.ID, p.ApprovalID); {
		case err == nil:
			s.publish(p.EnvironmentID, p.ApprovalID)
		case !errors.Is(err, store.ErrNotFound):
			s.Log.Warn("git remote: replace a waiting push", "push", p.ID, "err", err)
		}
	}

	payload, err := json.Marshal(rv)
	if err != nil {
		return nil, refusal("internal error")
	}
	// A card left pending by a crash or a lost connection has no push of its own, and an Allow
	// on it mustn't ship what it doesn't show. This replaces it.
	a, _, err := s.Store.RequestExactApproval(ctx, store.Approval{
		EnvironmentID: t.sb.EnvironmentID, SandboxID: t.sb.ID, Kind: KindPush,
		Subject: fmt.Sprintf("%s/%s:%s", t.forge.Name, t.path(), rv.Branch), Payload: payload,
	})
	if err != nil {
		s.Log.Error("git remote: approval", "err", err)
		return nil, refusal("internal error: Sandbox Studio could not queue the push")
	}
	// The client may be gone by now, which mustn't leave the card behind.
	dismiss := func() {
		if err := s.Store.DecideApproval(context.WithoutCancel(ctx), a.EnvironmentID, a.ID, store.StatusDismissed, ""); err != nil {
			s.Log.Warn("git remote: dismiss an unrecorded push's approval", "approval", a.ID, "err", err)
		}
	}
	id := store.NewID()
	if err := repo.Storer.SetReference(plumbing.NewHashReference(plumbing.ReferenceName("refs/studio/push/"+id), cmd.New)); err != nil {
		dismiss()
		return nil, refusal("internal error: Sandbox Studio could not stage the push")
	}
	_, err = s.Store.CreateGitPush(ctx, store.GitPush{
		ID: id, EnvironmentID: t.sb.EnvironmentID, SandboxID: t.sb.ID, ChatID: s.pushChat(ctx, t), TeammateName: rv.Teammate,
		ForgeID: t.forge.ID, ForgeName: t.forge.Name, Owner: t.owner, Repo: t.repo, Ref: cmd.Name.String(),
		OldSHA: current.String(), NewSHA: cmd.New.String(), DefaultBranch: base, ApprovalID: a.ID,
	})
	if err != nil {
		s.Log.Error("git remote: record push", "err", err)
		dismiss()
		return nil, refusal("internal error: Sandbox Studio could not record the push")
	}
	st := &staged{approval: a, review: rv, allowed: rule == RuleAllow && rv.Asks == ""}
	if !st.allowed {
		s.publish(t.sb.EnvironmentID, a.ID)
	}
	return st, nil
}

// pushChat is the chat whose agent pushed: the one the push's git names (the guest agent has
// each chat's git send agentproto.GitChatHeader), if it is the sandbox's. "" when it names none
// or another sandbox's: anything in the sandbox can send the header, but only for its own
// chats.
func (s *Service) pushChat(ctx context.Context, t target) string {
	if t.chat == "" || len(t.chat) > 64 {
		return ""
	}
	c, err := s.Store.Chat(ctx, t.sb.EnvironmentID, t.chat)
	if err != nil || c.SandboxID != t.sb.ID {
		return ""
	}
	return c.ID
}
