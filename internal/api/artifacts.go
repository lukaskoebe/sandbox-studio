package api

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base32"
	"encoding/hex"
	"html"
	"mime"
	"net/http"
	"net/url"
	"path"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/danielgtaylor/huma/v2"
	git "github.com/go-git/go-git/v5"

	"github.com/lukaskoebe/sandbox-studio/internal/artifacts"
	"github.com/lukaskoebe/sandbox-studio/internal/inner"
	"github.com/lukaskoebe/sandbox-studio/internal/remote"
	"github.com/lukaskoebe/sandbox-studio/internal/store"
	"github.com/lukaskoebe/sandbox-studio/internal/studiorepo"
	"github.com/lukaskoebe/sandbox-studio/internal/webauth"
)

// Artifacts (docs/design/studio-repository.md#artifacts): the pages, markdown, SVG, pictures,
// tables and JSON a teammate writes in its Studio repository, listed with their versions and
// the chats and turns they came from, and served for Studio's viewer from one commit at a time
// under /a/<token>/: the token is a grant for (teammate, commit) that lasts as long as the web
// session or paired device that asked for it, so an artifact's relative files load without a
// cookie. Each file goes out with a Content-Security-Policy whose sandbox gives the page an
// opaque origin: no cookies, no storage, no Studio API, no network past its own version.

// ArtifactsPrefix is where artifacts are served: /a/<token>/<path>.
const ArtifactsPrefix = "/a/"

// ArtifactVersion is a version of an artifact: a commit that changed it.
type ArtifactVersion struct {
	studiorepo.ArtifactVersion
	By string `json:"by" enum:"teammate,studio,you,other" doc:"Who committed it"`
	// Turn is the turn of the chat asked for that made it: the last one started before it.
	Turn string `json:"turn,omitempty" doc:"With chat: the turn of that chat it came from"`
}

// Artifact is an artifact and its versions.
type Artifact struct {
	Path     string            `json:"path"`
	Kind     string            `json:"kind" enum:"html,markdown,svg,image,table,json"`
	Title    string            `json:"title" doc:"The page's <title> or first heading, else the file's name"`
	Wip      bool              `json:"wip" doc:"Only on a wip/ branch: saved at the end of a turn, not pushed to main"`
	When     time.Time         `json:"when" doc:"Its newest version's time"`
	Versions []ArtifactVersion `json:"versions" nullable:"false" doc:"Newest first"`
}

// ArtifactFile is one file of a version, ready for the viewer.
type ArtifactFile struct {
	Path   string `json:"path"`
	Kind   string `json:"kind" enum:"html,markdown,svg,image,table,json"`
	Title  string `json:"title"`
	Commit string `json:"commit" doc:"The commit it is read at"`
	Size   int64  `json:"size"`
	// Base is where the version's files are served, /a/<token>/; Src is this file there.
	Base string `json:"base" doc:"Where this version's files are served for the viewer: /a/<token>/"`
	Src  string `json:"src" doc:"This file under base"`
	// Links are its relative links that don't resolve in this version.
	Links []ArtifactLink `json:"links" nullable:"false" doc:"Its links that don't resolve in this version, as the push's link check says"`
}

// ArtifactLink is a link that doesn't resolve.
type ArtifactLink struct {
	Line     int    `json:"line"`
	Severity string `json:"severity" enum:"error,warning"`
	Message  string `json:"message"`
}

func (s *Server) registerArtifacts(api huma.API, mux *http.ServeMux) {
	type listIn struct {
		Env  string `path:"env" doc:"Environment ID"`
		ID   string `path:"id" doc:"Teammate ID"`
		Chat string `query:"chat" maxLength:"100" doc:"Only the artifacts a version of came from this chat, each of its versions with the turn it came from"`
	}
	type listOut struct {
		Body struct {
			Artifacts []Artifact `json:"artifacts" nullable:"false" doc:"Newest first"`
			Truncated bool       `json:"truncated" doc:"main's history is longer than Studio reads for this; the oldest versions may be missing"`
		}
	}
	huma.Register(api, huma.Operation{
		OperationID: "listTeammateArtifacts", Method: http.MethodGet, Path: "/api/environments/{env}/teammates/{id}/artifacts", Tags: []string{"teammates"},
		Summary: "The artifacts of a teammate's Studio repository",
		Description: "Pages, markdown, SVG, pictures, tables and JSON in one-time/, projects/ and tasks/<name>/notes/, newest first, each with its versions: " +
			"the commits that changed it, main's and those of wip/ branches main doesn't have. With chat, only those a version of came from that chat.",
	}, func(ctx context.Context, in *listIn) (*listOut, error) {
		var turns []store.ChatTurn
		if in.Chat != "" {
			chat, err := s.Store.Chat(ctx, in.Env, in.Chat)
			if err != nil {
				return nil, apiError(err)
			}
			if chat.TeammateID != in.ID {
				return nil, huma.Error404NotFound("the chat isn't this teammate's")
			}
			if turns, err = s.Store.ChatTurns(ctx, in.Chat); err != nil {
				return nil, apiError(err)
			}
		}
		host := s.hostGitIdentity(ctx).Email
		out := &listOut{}
		out.Body.Artifacts = []Artifact{}
		err := s.readRepo(ctx, in.Env, in.ID, func(tm store.Teammate, repo *git.Repository) error {
			list, truncated, err := studiorepo.Artifacts(repo)
			if err != nil {
				return err
			}
			out.Body.Truncated = truncated
			for _, e := range list {
				a := Artifact{Path: e.Path, Kind: e.Kind, Title: e.Title, Wip: e.Wip, When: e.When, Versions: make([]ArtifactVersion, 0, len(e.Versions))}
				mine := false
				for _, v := range e.Versions {
					av := ArtifactVersion{ArtifactVersion: v, By: committedBy(v.CommitEntry, tm, host)}
					if in.Chat != "" && v.Chat == in.Chat {
						mine = true
						av.Turn = turnAt(turns, v.When)
					}
					a.Versions = append(a.Versions, av)
				}
				if in.Chat == "" || mine {
					out.Body.Artifacts = append(out.Body.Artifacts, a)
				}
			}
			return nil
		})
		return out, err
	})

	type fileIn struct {
		Env  string `path:"env" doc:"Environment ID"`
		ID   string `path:"id" doc:"Teammate ID"`
		Path string `query:"path" required:"true" minLength:"1" maxLength:"4096" doc:"The file's path in the repository"`
		Ref  string `query:"ref" maxLength:"250" doc:"A branch, or a full commit hash; main when empty"`
	}
	huma.Register(api, huma.Operation{
		OperationID: "getTeammateArtifact", Method: http.MethodGet, Path: "/api/environments/{env}/teammates/{id}/artifact", Tags: []string{"teammates"},
		Summary: "Open an artifact of a teammate's Studio repository",
		Description: "A file Studio shows rendered (a page, markdown, SVG, picture, table or JSON) at a branch or commit: its title, the links of it that don't resolve, " +
			"and the address its version is served at for the viewer, /a/<token>/, good for as long as this session or paired device is.",
	}, func(ctx context.Context, in *fileIn) (*struct{ Body ArtifactFile }, error) {
		kind := studiorepo.FileKind(in.Path)
		if kind == "" {
			return nil, huma.Error422UnprocessableEntity("Studio shows pages, markdown, SVG, pictures, tables and JSON rendered; read other files as they are")
		}
		var out ArtifactFile
		err := s.readRepo(ctx, in.Env, in.ID, func(tm store.Teammate, repo *git.Repository) error {
			c, err := studiorepo.Resolve(repo, in.Ref)
			if err != nil {
				return err
			}
			content, size, err := studiorepo.ReadFile(c, in.Path, studiorepo.MaxFileSize)
			if err != nil {
				return err
			}
			token, err := s.artifactGrants.grant(ctx, in.Env, tm.ID, c.Hash.String())
			if err != nil {
				return err
			}
			base := ArtifactsPrefix + token + "/"
			out = ArtifactFile{Path: in.Path, Kind: kind, Title: path.Base(in.Path), Commit: c.Hash.String(), Size: size,
				Base: base, Src: base + escapePath(in.Path), Links: []ArtifactLink{}}
			if t := studiorepo.Title(kind, content[:min(len(content), 256<<10)]); t != "" {
				out.Title = t
			}
			tree, err := c.Tree()
			if err != nil {
				return err
			}
			for _, d := range studiorepo.BrokenLinks(studiorepo.TreeOf(tree), in.Path, content) {
				out.Links = append(out.Links, ArtifactLink{Line: d.Line, Severity: string(d.Severity), Message: d.Message})
			}
			return nil
		})
		return &struct{ Body ArtifactFile }{out}, err
	})

	mux.HandleFunc("GET /api/environments/{env}/teammates/{id}/artifact/download", s.downloadArtifact)
	api.OpenAPI().AddOperation(&huma.Operation{
		OperationID: "downloadTeammateArtifact", Method: http.MethodGet,
		Path: "/api/environments/{env}/teammates/{id}/artifact/download", Tags: []string{"teammates"},
		Summary: "Download an artifact as one file",
		Description: "An HTML artifact as one plain HTML file: the stylesheets and scripts it links, Studio's and its own, written in, its pictures as data: addresses, " +
			"and the files of its version its scripts name, up to 1 MB each, as data its fetch() calls get; larger ones are named in a comment at the top. " +
			"Any other file as it is.",
		Parameters: []*huma.Param{
			{Name: "env", In: "path", Required: true, Description: "Environment ID", Schema: &huma.Schema{Type: "string"}},
			{Name: "id", In: "path", Required: true, Description: "Teammate ID", Schema: &huma.Schema{Type: "string"}},
			{Name: "path", In: "query", Required: true, Description: "The file's path in the repository", Schema: &huma.Schema{Type: "string", MaxLength: new(4096)}},
			{Name: "ref", In: "query", Description: "A branch, or a full commit hash; main when empty", Schema: &huma.Schema{Type: "string", MaxLength: new(250)}},
		},
		Responses: map[string]*huma.Response{
			"200": {Description: "The file", Content: map[string]*huma.MediaType{
				"application/octet-stream": {Schema: &huma.Schema{Type: "string", Format: "binary"}},
			}},
			"default": {Description: "Error", Content: map[string]*huma.MediaType{
				"application/problem+json": {Schema: &huma.Schema{Ref: "#/components/schemas/ErrorModel"}},
			}},
		},
	})

	mux.HandleFunc("GET "+ArtifactsPrefix+"{token}/{path...}", s.serveArtifact)
	mux.HandleFunc("GET "+artifacts.Prefix+"{name...}", serveStudioAsset)
}

// turnAt is the turn of turns (in order) that a commit made at when came from: the last one
// started at or before it, else the first.
func turnAt(turns []store.ChatTurn, when time.Time) string {
	id := ""
	for _, t := range turns {
		// Git keeps whole seconds: a commit in the second a turn started is that turn's.
		if t.StartedAt.Truncate(time.Second).After(when) {
			break
		}
		id = t.ID
	}
	if id == "" && len(turns) > 0 {
		id = turns[0].ID
	}
	return id
}

// escapePath escapes each segment of a repository path for a URL.
func escapePath(p string) string {
	parts := strings.Split(p, "/")
	for i, s := range parts {
		parts[i] = url.PathEscape(s)
	}
	return strings.Join(parts, "/")
}

// downloadArtifact serves an artifact as one file.
func (s *Server) downloadArtifact(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	p := q.Get("path")
	if p == "" || len(p) > 4096 || len(q.Get("ref")) > 250 {
		s.writeProblem(w, "", huma.Error422UnprocessableEntity("path is required, at most 4096 bytes; ref at most 250"))
		return
	}
	var out []byte
	err := s.readRepo(r.Context(), r.PathValue("env"), r.PathValue("id"), func(_ store.Teammate, repo *git.Repository) error {
		c, err := studiorepo.Resolve(repo, q.Get("ref"))
		if err != nil {
			return err
		}
		content, _, err := studiorepo.ReadFile(c, p, studiorepo.MaxFileSize)
		if err == nil && content == nil {
			err = huma.Error422UnprocessableEntity("the file is larger than the repository takes")
		}
		if err != nil {
			return err
		}
		if !artifacts.IsHTML(p) {
			out = content
			return nil
		}
		out = artifacts.Download(content, p, c.Hash.String(), func(f string) ([]byte, bool) {
			b, size, err := studiorepo.ReadFile(c, f, artifacts.MaxInlined)
			if err != nil {
				return nil, false
			}
			if b == nil && size > 0 {
				return nil, true
			}
			return b, true
		})
		return nil
	})
	if err != nil {
		s.writeProblem(w, "download an artifact", err)
		return
	}
	h := w.Header()
	h.Set("Content-Type", "application/octet-stream")
	h.Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": path.Base(p)}))
	h.Set("Content-Length", strconv.Itoa(len(out)))
	h.Set("Cache-Control", "no-store")
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Content-Security-Policy", "default-src 'none'")
	_, _ = w.Write(out)
}

// requestOrigin is the scheme and host a request came to, which Guard (loopback) or the remote
// listener's guard (its own names) checked, or the outer Studio's preview it came through.
func requestOrigin(r *http.Request) string {
	if o := inner.Origin(r); o != "" {
		return o
	}
	scheme := "http"
	if r.TLS != nil {
		scheme = "https"
	}
	return scheme + "://" + r.Host
}

// serveArtifact serves a file of a version under its grant's token, with the artifact policy.
// An HTML page gets Studio's frame script; theme= and style= say what look it asks for.
func (s *Server) serveArtifact(w http.ResponseWriter, r *http.Request) {
	token := r.PathValue("token")
	p := r.PathValue("path")
	h := w.Header()
	base := ArtifactsPrefix + token + "/"
	h.Set("Content-Security-Policy", artifacts.Policy(requestOrigin(r), base, inner.Around(r)...))
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Referrer-Policy", "no-referrer")
	// The page's own origin is opaque: its fetch() of a file beside it is a cross-origin
	// request, without credentials, that the token alone allows.
	h.Set("Access-Control-Allow-Origin", "*")
	g, ok := s.artifactGrants.lookup(token, s.grantLive)
	if !ok {
		artifactPage(w, http.StatusNotFound, "This address has expired",
			"Artifact addresses last as long as the Studio session that opened them. Open the artifact from Studio again.")
		return
	}
	if name, isStudio := strings.CutPrefix(p, "_studio/"); isStudio {
		writeStudioAsset(w, r, name)
		return
	}
	// The frame's csp attribute asks the page to keep a policy; it keeps a stricter one.
	h.Set("Allow-CSP-From", requestOrigin(r))
	theme, style := "", ""
	if artifacts.IsHTML(p) {
		q := r.URL.Query()
		if theme = q.Get("theme"); theme != "light" && theme != "dark" {
			theme = ""
		}
		if style = q.Get("style"); style != "pixel" && style != "quiet" {
			style = ""
		}
	}
	// A commit's file never changes, but the browser asks each time, so an address that ended
	// (a logout, an unpaired device) is never served from its cache: the grant is looked up above.
	sum := sha256.Sum256([]byte(g.commit + "\x00" + p + "\x00" + base + "\x00" + theme + "\x00" + style))
	tag := `"` + hex.EncodeToString(sum[:12]) + `"`
	h.Set("ETag", tag)
	h.Set("Cache-Control", "private, no-cache")
	if r.Header.Get("If-None-Match") == tag {
		w.WriteHeader(http.StatusNotModified)
		return
	}
	var content []byte
	err := s.readRepo(r.Context(), g.env, g.teammate, func(_ store.Teammate, repo *git.Repository) error {
		c, err := studiorepo.Resolve(repo, g.commit)
		if err != nil {
			return err
		}
		content, _, err = studiorepo.ReadFile(c, p, studiorepo.MaxFileSize)
		if err == nil && content == nil {
			err = studiorepo.ErrNotFound
		}
		return err
	})
	if err != nil {
		artifactPage(w, http.StatusNotFound, "Not in this version",
			p+" isn't in this version of the teammate's Studio repository ("+g.commit[:7]+").")
		return
	}
	if artifacts.IsHTML(p) {
		content = artifacts.Inject(content, base, theme, style)
	}
	h.Set("Content-Type", artifacts.ContentType(p))
	h.Set("Content-Length", strconv.Itoa(len(content)))
	if r.Method != http.MethodHead {
		_, _ = w.Write(content)
	}
}

// artifactPage answers an artifact's address with a short page of Studio's.
func artifactPage(w http.ResponseWriter, status int, title, detail string) {
	h := w.Header()
	h.Set("Content-Type", "text/html; charset=utf-8")
	h.Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_, _ = w.Write([]byte(`<!doctype html><meta charset="utf-8"><meta name="viewport" content="width=device-width">` +
		`<title>` + html.EscapeString(title) + `</title><style>body{font:14px/1.5 system-ui,sans-serif;margin:3rem auto;max-width:32rem;padding:0 1rem;color:#56636b}` +
		`h1{font-size:1rem;color:#172024}@media (prefers-color-scheme:dark){body{background:#0f1416;color:#93a1a9}h1{color:#e1e7ea}}</style>` +
		`<h1>` + html.EscapeString(title) + `</h1><p>` + html.EscapeString(detail) + `</p>`))
}

// serveStudioAsset serves Studio's files for artifacts, /_studio/<name>: the same for everyone,
// no cookie needed, cached for good (a name never changes what it holds).
func serveStudioAsset(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Access-Control-Allow-Origin", "*")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Content-Security-Policy", artifacts.AssetPolicy)
	writeStudioAsset(w, r, r.PathValue("name"))
}

func writeStudioAsset(w http.ResponseWriter, r *http.Request, name string) {
	a, ok := artifacts.Get(name)
	if !ok {
		http.NotFound(w, r)
		return
	}
	h := w.Header()
	h.Set("Content-Type", a.Type)
	h.Set("Vary", "Accept-Encoding")
	if name == artifacts.FrameScript {
		h.Set("Cache-Control", "no-cache")
	} else {
		h.Set("Cache-Control", "public, max-age=31536000, immutable")
	}
	body := a.Content
	if a.Gzip != nil && acceptsGzip(r) {
		h.Set("Content-Encoding", "gzip")
		body = a.Gzip
	}
	h.Set("Content-Length", strconv.Itoa(len(body)))
	if r.Method != http.MethodHead {
		_, _ = w.Write(body)
	}
}

func acceptsGzip(r *http.Request) bool {
	for _, part := range strings.Split(r.Header.Get("Accept-Encoding"), ",") {
		enc, q, _ := strings.Cut(strings.TrimSpace(part), ";")
		if strings.EqualFold(strings.TrimSpace(enc), "gzip") && strings.TrimSpace(q) != "q=0" {
			return true
		}
	}
	return false
}

// artifactGrant lets /a/<token>/ serve the files of one commit of one teammate's repository,
// for as long as the session or device it was given to is on.
type artifactGrant struct {
	env, teammate, commit string
	session, device       string
	// seq orders the grants by when they were given: the clock can give thousands the same
	// time, on Windows above all.
	seq uint64
}

// maxArtifactGrants bounds the grants kept; past it the oldest goes.
const maxArtifactGrants = 4096

// artifactGrants are the grants given, in memory: a restart ends them, and the viewer asks
// again.
type artifactGrants struct {
	mu      sync.Mutex
	byToken map[string]*artifactGrant
	byKey   map[string]string
	seq     uint64
}

// grant returns the token of a grant for (teammate, commit) to the session or device of ctx:
// the same one while it lasts.
func (gs *artifactGrants) grant(ctx context.Context, env, teammate, commit string) (string, error) {
	g := &artifactGrant{env: env, teammate: teammate, commit: commit}
	if d, ok := remote.DeviceFrom(ctx); ok {
		g.device = d.ID
	} else if id, ok := webauth.SessionFrom(ctx); ok {
		g.session = id
	}
	key := strings.Join([]string{g.session, g.device, env, teammate, commit}, "\x00")
	gs.mu.Lock()
	defer gs.mu.Unlock()
	if gs.byToken == nil {
		gs.byToken, gs.byKey = map[string]*artifactGrant{}, map[string]string{}
	}
	if t, ok := gs.byKey[key]; ok {
		return t, nil
	}
	b := make([]byte, 20)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	token := strings.ToLower(base32.StdEncoding.WithPadding(base32.NoPadding).EncodeToString(b))
	if len(gs.byToken) >= maxArtifactGrants {
		gs.dropOldestLocked()
	}
	gs.seq++
	g.seq = gs.seq
	gs.byToken[token] = g
	gs.byKey[key] = token
	return token, nil
}

func (gs *artifactGrants) dropOldestLocked() {
	type aged struct {
		token string
		seq   uint64
	}
	all := make([]aged, 0, len(gs.byToken))
	for t, g := range gs.byToken {
		all = append(all, aged{t, g.seq})
	}
	sort.Slice(all, func(i, j int) bool { return all[i].seq < all[j].seq })
	for _, a := range all[:len(all)/4+1] {
		gs.removeLocked(a.token)
	}
}

func (gs *artifactGrants) removeLocked(token string) {
	g := gs.byToken[token]
	if g == nil {
		return
	}
	delete(gs.byToken, token)
	delete(gs.byKey, strings.Join([]string{g.session, g.device, g.env, g.teammate, g.commit}, "\x00"))
}

// lookup finds a token's grant while live says its session or device is on; one that isn't
// goes.
func (gs *artifactGrants) lookup(token string, live func(*artifactGrant) bool) (artifactGrant, bool) {
	gs.mu.Lock()
	g := gs.byToken[token]
	gs.mu.Unlock()
	if g == nil {
		return artifactGrant{}, false
	}
	if !live(g) {
		gs.mu.Lock()
		gs.removeLocked(token)
		gs.mu.Unlock()
		return artifactGrant{}, false
	}
	return *g, true
}

// grantLive says whether the session or device a grant was given to is still on. A grant given
// without either, as when Studio runs without sessions in tests, lasts until Studio stops.
func (s *Server) grantLive(g *artifactGrant) bool {
	switch {
	case g.device != "":
		return s.Remote != nil && s.Remote.Devices.Paired(g.device)
	case g.session != "":
		return s.Auth != nil && s.Auth.SessionLive(g.session)
	}
	return true
}
