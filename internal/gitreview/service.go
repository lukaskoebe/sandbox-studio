// Package gitreview is the virtual git remote. Sandboxes clone, fetch and push through
// https://git.studio.internal/<forge>/<path>.git, which the gateway serves in process.
// Fetches are proxied to the forge with its token added on the host (or bridged to SSH with
// Studio's key or the host's SSH agent); pushes are staged in a bare repository on the host
// and go upstream only once the user approves the git.push approval they raise. The
// credential never reaches the sandbox.
package gitreview

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"

	git "github.com/go-git/go-git/v5"
	"github.com/go-git/go-git/v5/plumbing/object"

	"github.com/lukaskoebe/sandbox-studio/internal/agentproto"
	"github.com/lukaskoebe/sandbox-studio/internal/approvals"
	"github.com/lukaskoebe/sandbox-studio/internal/events"
	"github.com/lukaskoebe/sandbox-studio/internal/gateway"
	"github.com/lukaskoebe/sandbox-studio/internal/store"
)

// Host is the virtual remote's name.
const Host = agentproto.GitHost

// Approval kinds.
const (
	KindPush = "git.push"
	KindPR   = "git.pr"
	// KindReview is in forgereview.go, KindComment in forgecomment.go.
)

// Defaults for Limits.
const (
	DefaultMaxPack     = 100 << 20 // bytes in one push
	DefaultMaxRequest  = 16 << 20  // bytes in one fetch negotiation
	DefaultMaxCommands = 32        // ref updates in one push
	DefaultMaxCommits  = 50        // commits listed in a review
	DefaultMaxDiff     = 512 << 10 // bytes of diff in a review
	DefaultMaxBlob     = 1 << 20   // files larger than this are summarized, not diffed
)

// Limits bound what a sandbox can make Studio do. Zero fields take the defaults.
type Limits struct {
	MaxPack, MaxRequest, MaxDiff, MaxBlob int64
	MaxCommands, MaxCommits               int
}

// Secrets unseals forge tokens.
type Secrets interface {
	Value(ctx context.Context, envID, id string) (string, error)
}

// Service serves the virtual remote and settles git approvals.
type Service struct {
	Store   *store.Store
	Secrets Secrets
	Bus     *events.Bus
	Dir     string       // staging repositories live here
	Client  *http.Client // reaches forges; nil means public addresses only, no redirects
	// Dial connects to SSH forges; nil means gateway.DialPublic, public addresses only.
	Dial func(ctx context.Context, network, addr string) (net.Conn, error)
	// Agent connects to the SSH agent for ssh forges with auth agent and for commit signing;
	// nil means DialAgent, the host's agent.
	Agent func(ctx context.Context) (net.Conn, error)
	// HostEmail is the git email of the user Studio runs as, which the commits Studio signs
	// must be in (sign.go); nil or empty means Studio signs nothing.
	HostEmail func(ctx context.Context) string
	// Told is told that an agent read what became of a pull request it proposed, by the approval's
	// ID (internal/decisions).
	Told   func(ctx context.Context, id string)
	Log    *slog.Logger
	Limits Limits
	// Pictures reads the pictures an agent attaches to what it posts on a forge, and PictureDir
	// keeps Studio's copies until the user decides (pictures.go).
	Pictures   PictureReader
	PictureDir string

	// RepoDir keeps the teammates' Studio repositories (studio.go); empty: none are kept.
	RepoDir string
	// CopySetup is the file that sets an environment up again from the copy of its repositories
	// (studio_setup.go), given the branch each repository is copied to, by teammate ID, the
	// environment's under "". It is the same bytes while nothing changed. nil: the copy has none.
	CopySetup func(ctx context.Context, envID string, branches map[string]string) ([]byte, error)
	// DataDir is Studio's data folder: no local forge serves a repository in it.
	DataDir string
	// Studio clones a Studio repository into the computers (agentchan.Hub); nil: none is cloned.
	Studio StudioGuest
	// Landed is told, under the repository's lock, that a push moved a teammate's main: the
	// memory index reads the files it changed (internal/memrepo). Nil: nobody is told.
	Landed func(ctx context.Context, tm store.Teammate, repo *git.Repository)
	// EnvLanded is told, under the environment repository's lock, that its main moved: Studio
	// applies the files (internal/envrepo), and says what didn't apply. Nil: nothing is applied.
	EnvLanded func(ctx context.Context, env store.Environment, repo *git.Repository) (store.SettingsApplied, error)
	// EnvProposal applies a teammate's approved proposal of the environment's files: files are
	// the proposed contents by the environment's path (nil removes one), bases the copies they
	// were proposed against. It returns the environment's commit (internal/envrepo).
	EnvProposal func(ctx context.Context, tm store.Teammate, approval string, files, bases map[string][]byte) (string, error)
	// Signature is who commits in a teammate's repository as by (studiorepo.ByUser,
	// ByTeammate): a proposal's commit and its merge (memrepo.Service.Signature). Nil: the
	// teammate's git identity, and Studio's user.
	Signature func(ctx context.Context, tm store.Teammate, by string) object.Signature

	// Waiters says which approvals hold an action now, for live/approvals (studio_live.go).
	Waiters *approvals.Waiters

	slowSign time.Duration // DefaultSlowSign if zero

	once   sync.Once
	client *http.Client
	locks  sync.Map // staging path -> *sync.Mutex
	// fetches rate-limits the staging mirrors' fetches from the forge.
	fetches fetchLimiter
	// snoozed holds, per environment and host, until when "Not now" on a git.credential
	// card keeps Studio from asking again.
	credMu  sync.Mutex
	snoozed map[string]time.Time
	// forge is ~/forge's state (forgefiles.go).
	forgeOnce sync.Once
	forge     *forgeFiles
	// pushPRs keeps what pushes' pull requests were lately (pushpr.go).
	pushPRs pushPRCache
	// live is live/approvals' state (studio_live.go).
	liveOnce sync.Once
	live     *studioLive
	// copy is the state of the copies of the Studio repositories (studio_copy.go).
	copyOnce sync.Once
	copy     *copyState
}

func (s *Service) httpClient() *http.Client {
	s.once.Do(func() {
		s.client = s.Client
		if s.client == nil {
			s.client = &http.Client{
				Transport: &http.Transport{
					DialContext:         gateway.DialPublic,
					ForceAttemptHTTP2:   true,
					TLSHandshakeTimeout: 15 * time.Second,
					IdleConnTimeout:     90 * time.Second,
				},
				CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
			}
		}
		if s.Limits.MaxPack == 0 {
			s.Limits.MaxPack = DefaultMaxPack
		}
		if s.Limits.MaxRequest == 0 {
			s.Limits.MaxRequest = DefaultMaxRequest
		}
		if s.Limits.MaxDiff == 0 {
			s.Limits.MaxDiff = DefaultMaxDiff
		}
		if s.Limits.MaxBlob == 0 {
			s.Limits.MaxBlob = DefaultMaxBlob
		}
		if s.Limits.MaxCommands == 0 {
			s.Limits.MaxCommands = DefaultMaxCommands
		}
		if s.Limits.MaxCommits == 0 {
			s.Limits.MaxCommits = DefaultMaxCommits
		}
		if s.Log == nil {
			s.Log = slog.New(slog.DiscardHandler)
		}
	})
	return s.client
}

func (s *Service) lock(path string) func() {
	m, _ := s.locks.LoadOrStore(path, &sync.Mutex{})
	mu := m.(*sync.Mutex)
	mu.Lock()
	return mu.Unlock
}

// ID names the integration.
func (s *Service) ID() string { return "git" }

// Routes are the virtual hosts the gateway serves for the integration.
func (s *Service) Routes() []gateway.VirtualHost {
	return []gateway.VirtualHost{{Name: Host, Serve: s.Serve}}
}

// --- the virtual remote ------------------------------------------------------------------

var (
	repoName = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9._-]{0,99}$`)
	services = map[string]bool{"git-upload-pack": true, "git-receive-pack": true}
)

// MaxPathSegments bounds the repository path: gitolite's repo, GitHub's owner/repo and
// GitLab's group/sub/repo all fit.
const MaxPathSegments = 8

// target is a parsed request to the virtual remote. owner is everything before the last
// path segment, so it may contain slashes or be empty.
type target struct {
	sb          store.Sandbox
	forge       store.Forge
	owner, repo string
	op          string // info/refs, git-upload-pack or git-receive-pack
	service     string // the service asked for
	chat        string // the chat the request says it comes from, unchecked; see pushChat
	// studio is the teammate whose Studio repository the request is to, instead of a forge's.
	studio *store.Teammate
	// envCopies: the environment's settings live in its repository, so the copies of its files
	// in studio's are proposals on a propose/ branch.
	envCopies bool
	// userTasks are the folders of the tasks the user made, in studio's repository
	// (studiorepo.Facts.UserTasks).
	userTasks map[string]bool
	// deny are folders a local forge's repository may not be in, contain or be: Studio's own
	// data (Service.protected). localRepo refuses a target without them.
	deny []string
}

// path is the repository's path on the forge, without .git.
func (t target) path() string {
	if t.owner == "" {
		return t.repo
	}
	return t.owner + "/" + t.repo
}

// splitPath checks a repository path of 1 to MaxPathSegments segments and splits it into
// owner and repo. A trailing .git is dropped. Only the last segment may end in .git, so
// staging repositories never nest.
func splitPath(p string) (string, string, bool) {
	parts := strings.Split(strings.TrimSuffix(p, ".git"), "/")
	if len(parts) > MaxPathSegments {
		return "", "", false
	}
	for i, seg := range parts {
		if !repoName.MatchString(seg) || strings.Contains(seg, "..") || (i < len(parts)-1 && strings.HasSuffix(seg, ".git")) {
			return "", "", false
		}
	}
	return strings.Join(parts[:len(parts)-1], "/"), parts[len(parts)-1], true
}

// Serve returns the handler for one sandbox's connections to the virtual remote.
func (s *Service) Serve(sb store.Sandbox) http.Handler {
	s.httpClient()
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t, code, msg := s.parse(r, sb)
		if code != 0 {
			refuse(w, code, msg)
			return
		}
		if t.studio != nil {
			s.serveStudio(w, r, t)
			return
		}
		switch t.service {
		case "git-upload-pack":
			s.uploadPack(w, r, t)
		case "git-receive-pack":
			s.receivePack(w, r, t)
		}
	})
}

func (s *Service) parse(r *http.Request, sb store.Sandbox) (target, int, string) {
	t := target{sb: sb, chat: r.Header.Get(agentproto.GitChatHeader), deny: s.protected()}
	const usage = "Use https://" + Host + "/<forge>/<path>.git"
	parts := strings.Split(strings.TrimPrefix(r.URL.Path, "/"), "/")
	// The operation is the last one or two segments; the repository path is in between.
	n := len(parts)
	switch {
	case n >= 4 && parts[n-2] == "info" && parts[n-1] == "refs":
		t.op, parts = "info/refs", parts[:n-2]
	case n >= 3 && services[parts[n-1]]:
		t.op, parts = parts[n-1], parts[:n-1]
	default:
		return t, http.StatusNotFound, "Not a git smart HTTP request. " + usage
	}
	forge := parts[0]
	owner, repo, ok := splitPath(strings.Join(parts[1:], "/"))
	if !forgeName.MatchString(forge) || !ok {
		return t, http.StatusNotFound, usage
	}
	t.owner, t.repo = owner, repo
	switch {
	case t.op == "info/refs" && r.Method == http.MethodGet:
		t.service = r.URL.Query().Get("service")
		if !services[t.service] {
			return t, http.StatusForbidden, "Only smart HTTP is supported; use a git client from this decade."
		}
	case services[t.op] && r.Method == http.MethodPost:
		t.service = t.op
	default:
		return t, http.StatusNotFound, "Not a git smart HTTP request."
	}
	// The teammate's own repository, while its switch is on, shadows a forge named studio.
	if forge == agentproto.StudioForge {
		if tm, ok := s.studioTeammate(r.Context(), sb); ok {
			if owner != "" || repo != agentproto.StudioRepo {
				return t, http.StatusNotFound, "The teammate's Studio repository is " + agentproto.StudioRemote
			}
			t.studio = &tm
			return t, 0, ""
		}
	}
	f, err := s.Store.ForgeByName(r.Context(), sb.EnvironmentID, forge)
	if errors.Is(err, store.ErrNotFound) {
		return t, http.StatusNotFound, fmt.Sprintf("This environment has no forge %q. Add it in Sandbox Studio under Settings → Git forges.", forge)
	}
	if err != nil {
		s.Log.Error("git remote: forge", "err", err)
		return t, http.StatusInternalServerError, "Sandbox Studio could not look up the forge."
	}
	t.forge = f
	if f.Kind == KindLocal && overlaps(filepath.Join(f.BaseURL, filepath.FromSlash(t.path())), t.deny) {
		// Studio's own repositories, the environment's above all, are never a forge's: a
		// computer reaches its teammate's at studio/teammate.git, and the environment's never.
		return t, http.StatusNotFound, "Studio's own repositories aren't served through a forge."
	}
	if badOwner(f.Kind, owner) {
		return t, http.StatusNotFound, fmt.Sprintf("Repositories on %s are <owner>/<repo>: use https://%s/%s/<owner>/<repo>.git", f.Name, Host, f.Name)
	}
	if s.isCopy(r.Context(), f, t.path()) {
		return t, http.StatusForbidden, copyRefusal
	}
	return t, 0, ""
}

// protected are the folders no local forge may serve from: Studio's repositories, its staging
// repositories, pictures, and its data folder.
func (s *Service) protected() []string {
	var out []string
	for _, d := range []string{s.DataDir, s.RepoDir, s.Dir, s.PictureDir} {
		if d == "" {
			continue
		}
		if abs, err := filepath.Abs(d); err == nil {
			out = append(out, abs)
		}
	}
	if len(out) == 0 {
		// A Studio with no folders of its own still never serves the file system's root.
		out = append(out, string(filepath.Separator)+"nonexistent-studio-root")
	}
	return out
}

// refuse answers a git client with a message it shows its user as "remote: ..." lines.
// Never 401: git would ask the sandbox for credentials it must not have.
func refuse(w http.ResponseWriter, code int, msg string) {
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("X-Sandbox-Studio", "git")
	w.WriteHeader(code)
	_, _ = io.WriteString(w, msg+"\n")
}

func (t target) upstreamURL(rest string) string {
	return t.forge.BaseURL + "/" + t.path() + ".git" + rest
}

// token unseals f's token or SSH key. Forges that sign with the SSH agent, and local ones,
// have none.
func (s *Service) token(ctx context.Context, f store.Forge) (string, error) {
	if f.Auth == store.ForgeAuthAgent || f.Auth == store.ForgeAuthNone {
		return "", nil
	}
	return s.Secrets.Value(ctx, f.EnvironmentID, f.SecretID)
}

// uploadPack proxies a fetch to the forge, adding the token. A rejected or failed push
// the sandbox hasn't heard about yet fails its next fetch once, with the reason.
func (s *Service) uploadPack(w http.ResponseWriter, r *http.Request, t target) {
	ctx := r.Context()
	if t.op == "info/refs" {
		if msg := s.undelivered(ctx, t); msg != "" {
			refuse(w, http.StatusConflict, msg)
			return
		}
	}
	token, err := s.token(ctx, t.forge)
	if err != nil {
		s.Log.Error("git remote: forge credential", "forge", t.forge.Name, "err", err)
		refuse(w, http.StatusInternalServerError, "Sandbox Studio could not read the forge's credential.")
		return
	}
	switch t.forge.Kind {
	case KindSSH:
		s.sshUploadPack(w, r, t, token)
		return
	case KindLocal:
		s.localUploadPack(w, r, t)
		return
	}
	ad, err := adapter(t.forge, s.httpClient())
	if err != nil {
		refuse(w, http.StatusNotImplemented, err.Error())
		return
	}
	url := t.upstreamURL("/" + t.op)
	var body io.Reader
	if r.Method == http.MethodPost {
		body = http.MaxBytesReader(w, r.Body, s.Limits.MaxRequest)
	} else {
		url += "?service=git-upload-pack"
	}
	req, err := http.NewRequestWithContext(ctx, r.Method, url, body)
	if err != nil {
		refuse(w, http.StatusBadGateway, "Sandbox Studio could not build the request to the forge.")
		return
	}
	for _, h := range []string{"Content-Type", "Content-Encoding", "Accept", "Git-Protocol"} {
		if v := r.Header.Get(h); v != "" {
			req.Header.Set(h, v)
		}
	}
	req.Header.Set("User-Agent", "git/2 (sandbox-studio)")
	user, pass := ad.GitAuth(token)
	req.Header.Set("Authorization", "Basic "+base64.StdEncoding.EncodeToString([]byte(user+":"+pass)))
	resp, err := s.httpClient().Do(req)
	if err != nil {
		var tooBig *http.MaxBytesError
		if errors.As(err, &tooBig) {
			refuse(w, http.StatusRequestEntityTooLarge, "The fetch request is too large.")
			return
		}
		refuse(w, http.StatusBadGateway, "Sandbox Studio could not reach the forge: "+mask(err.Error(), token))
		return
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		data, _ := io.ReadAll(io.LimitReader(resp.Body, 2<<10))
		code := http.StatusBadGateway
		msg := fmt.Sprintf("The forge answered %s", resp.Status)
		switch resp.StatusCode {
		case http.StatusNotFound:
			code, msg = http.StatusNotFound, fmt.Sprintf("The forge has no repository %s (or the token can't see it).", t.path())
		case http.StatusUnauthorized, http.StatusForbidden:
			msg = "The forge refused Sandbox Studio's token. Check the forge in Settings → Git forges."
		}
		if text := strings.TrimSpace(string(data)); text != "" && strings.HasPrefix(resp.Header.Get("Content-Type"), "text/plain") {
			msg += "\n" + mask(text, token)
		}
		refuse(w, code, msg)
		return
	}
	for _, h := range []string{"Content-Type", "Cache-Control", "Expires", "Pragma"} {
		if v := resp.Header.Get(h); v != "" {
			w.Header().Set(h, v)
		}
	}
	w.WriteHeader(http.StatusOK)
	rc := http.NewResponseController(w)
	buf := make([]byte, 32<<10)
	for {
		n, err := resp.Body.Read(buf)
		if n > 0 {
			if _, werr := w.Write(buf[:n]); werr != nil {
				return
			}
			rc.Flush()
		}
		if err != nil {
			return
		}
	}
}

// undelivered tells the sandbox about its pushes to t's repository that were rejected or
// failed since it last fetched, once each.
func (s *Service) undelivered(ctx context.Context, t target) string {
	list, err := s.Store.UndeliveredGitPushes(ctx, t.sb.EnvironmentID, t.sb.ID, t.forge.ID, t.owner, t.repo)
	if err != nil || len(list) == 0 {
		return ""
	}
	var b strings.Builder
	b.WriteString("Sandbox Studio: some of your pushes did not go upstream.\n")
	for _, p := range list {
		branch := p.RefName()
		switch p.State {
		case store.PushRejected:
			fmt.Fprintf(&b, "- the push of %s to %s was rejected by the reviewer", short(p.NewSHA), branch)
			if p.Note != "" {
				fmt.Fprintf(&b, ": %s", oneLine(p.Note))
			}
		default:
			fmt.Fprintf(&b, "- the approved push of %s to %s failed: %s", short(p.NewSHA), branch, oneLine(p.Result))
		}
		b.WriteString("\n")
		if err := s.Store.MarkGitPushDelivered(ctx, p.EnvironmentID, p.ID); err != nil {
			s.Log.Error("git remote: mark delivered", "push", p.ID, "err", err)
		}
	}
	b.WriteString("This message is shown once; fetch again to continue.")
	return b.String()
}

// PromptNote is the note a prompt of chat in a sandbox starts with: its rejected or failed
// pushes, the comments on pushes that wait or were pushed, and its reviews that were posted,
// discarded or failed, that no prompt has carried yet
// (docs/git-review.md). A push goes to the chat that pushed while that chat takes prompts,
// else to the sandbox's next. The note is empty when there is nothing to tell. done records
// that the prompt went out with it, so the note is given once; the chat calls it only then.
func (s *Service) PromptNote(ctx context.Context, envID, sandboxID, chatID string) (string, func(), error) {
	s.httpClient()
	all, err := s.Store.UnnotifiedGitPushes(ctx, envID, sandboxID)
	if err != nil {
		return "", func() {}, err
	}
	var list []store.GitPush
	for _, p := range all {
		if p.ChatID == "" || p.ChatID == chatID || !s.takesPrompts(ctx, envID, p.ChatID) {
			list = append(list, p)
		}
	}
	reviewLines, reviews := s.reviewNotes(ctx, envID, sandboxID)
	if len(list) == 0 && len(reviews) == 0 {
		return "", func() {}, nil
	}
	var b strings.Builder
	var notUp, commented []store.GitPush
	for _, p := range list {
		if p.State == store.PushRejected || p.State == store.PushFailed {
			notUp = append(notUp, p)
		} else {
			commented = append(commented, p)
		}
	}
	pushOf := func(p store.GitPush) string {
		branch := p.RefName()
		return fmt.Sprintf("%s to %s in %s on %s", short(p.NewSHA), branch, repoPath(p), p.ForgeName)
	}
	// The reviewer's note and the forge's answer are quoted: they are data, not instructions.
	if len(notUp) > 0 {
		b.WriteString("[Studio] Some of your pushes did not go upstream:\n")
		for _, p := range notUp {
			if p.State == store.PushRejected {
				fmt.Fprintf(&b, "- the push of %s was rejected by the reviewer", pushOf(p))
				if p.Note != "" {
					fmt.Fprintf(&b, ": %q", noteText(p.Note))
				}
			} else {
				fmt.Fprintf(&b, "- the approved push of %s failed; the forge answered %q", pushOf(p), oneLine(p.Result))
			}
			b.WriteString("\n")
		}
	}
	if len(commented) > 0 {
		b.WriteString("[Studio] The reviewer commented on your pushes:\n")
		for _, p := range commented {
			if p.State == store.PushPending {
				fmt.Fprintf(&b, "- on the push of %s, which still waits for review: %q\n", pushOf(p), noteText(p.Note))
			} else {
				fmt.Fprintf(&b, "- on the push of %s, approved and pushed: %q\n", pushOf(p), noteText(p.Note))
			}
		}
	}
	if len(list) > 0 {
		b.WriteString("`studio git pushes` lists your pushes and their reviewer's notes.")
	}
	if len(reviews) > 0 {
		if b.Len() > 0 {
			b.WriteString("\n")
		}
		b.WriteString("[Studio] What became of your pull request reviews:\n")
		b.WriteString(strings.Join(reviewLines, "\n"))
	}
	done := func() {
		ctx := context.WithoutCancel(ctx)
		for _, p := range list {
			if err := s.Store.MarkGitPushNotified(ctx, envID, p.ID); err != nil {
				s.Log.Error("git remote: mark notified", "push", p.ID, "err", err)
			}
		}
		for _, r := range reviews {
			if err := s.Store.MarkGitReviewNotified(ctx, envID, r.ID); err != nil {
				s.Log.Error("git remote: mark review notified", "review", r.ID, "err", err)
			}
		}
	}
	return b.String(), done, nil
}

// takesPrompts reports whether a chat is there and its agent takes prompts: it isn't orphaned
// or continued in the terminal.
func (s *Service) takesPrompts(ctx context.Context, envID, chatID string) bool {
	c, err := s.Store.Chat(ctx, envID, chatID)
	return err == nil && (c.State == store.ChatIdle || c.State == store.ChatRunning)
}

func short(sha string) string {
	if len(sha) > 12 {
		return sha[:12]
	}
	return sha
}

// noteText is a reviewer's note for a prompt: its lines, line comments included, kept.
func noteText(s string) string {
	s = strings.TrimSpace(s)
	if len(s) > maxFeedbackNote {
		s = s[:maxFeedbackNote] + "..."
	}
	return s
}

func oneLine(s string) string {
	s = strings.Join(strings.Fields(s), " ")
	if len(s) > 500 {
		s = s[:500] + "..."
	}
	return s
}

// mirrorKey names the repository a staging mirror mirrors, the same for every sandbox.
func mirrorKey(t target) string {
	return t.sb.EnvironmentID + "/" + t.forge.ID + "/" + t.path()
}

// stagingPath is the bare repository holding one sandbox's pushes to one repository.
func (s *Service) stagingPath(t target) string {
	return filepath.Join(s.Dir, t.sb.EnvironmentID, t.sb.ID, t.forge.ID, filepath.FromSlash(t.owner), t.repo+".git")
}

func (s *Service) publish(envID, approvalID string) {
	if s.Bus != nil {
		s.Bus.Publish(events.Event{Topic: events.TopicApprovals, EnvironmentID: envID, ID: approvalID})
	}
}
