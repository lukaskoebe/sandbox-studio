package api

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"mime"
	"net/http"
	"path"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/danielgtaylor/huma/v2"
	git "github.com/go-git/go-git/v5"

	"github.com/lukaskoebe/sandbox-studio/internal/gitreview"
	"github.com/lukaskoebe/sandbox-studio/internal/remote"
	"github.com/lukaskoebe/sandbox-studio/internal/store"
	"github.com/lukaskoebe/sandbox-studio/internal/studiorepo"
)

// The Files view of a teammate's Studio repository (docs/design/studio-repository.md): its
// tree and files at a branch or commit, their history and the branches, wip/ ones included.
// Reading only: the teammate and Studio commit, the user reads.

// maxShownFile is the largest file the Files view gets the text of.
const maxShownFile = 1 << 20

// RepoTree is the repository's files at a branch or commit, and its branches.
type RepoTree struct {
	Ref       string                     `json:"ref" doc:"The branch or commit asked for; main when none was"`
	Commit    string                     `json:"commit" doc:"The commit shown"`
	Files     []studiorepo.RepoFileEntry `json:"files" doc:"Every file, by path"`
	Truncated bool                       `json:"truncated" doc:"There are more files than are listed"`
	Branches  []studiorepo.BranchEntry   `json:"branches" doc:"main first, then by their last commit, newest first; wip/<chat> branches hold what a chat's turns left unpushed"`
}

// RepoFile is a file of the repository.
type RepoFile struct {
	Path     string `json:"path"`
	Commit   string `json:"commit" doc:"The commit it is read at"`
	Blob     string `json:"blob" doc:"The hash of its contents, which an edit names as its base"`
	Size     int64  `json:"size"`
	Text     string `json:"text,omitempty" doc:"Its contents, when it is text of at most 1 MiB"`
	Binary   bool   `json:"binary" doc:"Not text: download it"`
	TooLarge bool   `json:"tooLarge" doc:"Larger than 1 MiB"`
}

// RepoCommit is a commit of a history, with who made it as the Files view says it.
type RepoCommit struct {
	studiorepo.CommitEntry
	By string `json:"by" enum:"teammate,studio,memory,you,other" doc:"Who committed it: the teammate, Studio, Studio Memory (what sessions taught and tidying), you (the host's git identity, or Studio user) or someone else"`
}

// RepoLog is a history.
type RepoLog struct {
	Commits []RepoCommit `json:"commits" doc:"Newest first"`
	More    bool         `json:"more" doc:"There are older ones"`
}

type repoPath struct {
	Env string `path:"env" doc:"Environment ID"`
	ID  string `path:"id" doc:"Teammate ID"`
	Ref string `query:"ref" maxLength:"250" doc:"A branch, or a full commit hash; main when empty"`
}

func (s *Server) registerStudioRepo(api huma.API, mux *http.ServeMux) {
	huma.Register(api, huma.Operation{
		OperationID: "getTeammateRepository", Method: http.MethodGet, Path: "/api/environments/{env}/teammates/{id}/repository", Tags: []string{"teammates"},
		Summary:     "The files of a teammate's Studio repository",
		Description: "Lists the files of the teammate's Studio repository at a branch or commit (main by default), and its branches. 404 for a teammate that never had one.",
	}, func(ctx context.Context, in *repoPath) (*struct{ Body RepoTree }, error) {
		var out RepoTree
		err := s.readRepo(ctx, in.Env, in.ID, func(_ store.Teammate, repo *git.Repository) error {
			c, err := studiorepo.Resolve(repo, in.Ref)
			if err != nil {
				return err
			}
			out = RepoTree{Ref: in.Ref, Commit: c.Hash.String()}
			if out.Ref == "" {
				out.Ref = studiorepo.Branch
			}
			if out.Files, out.Truncated, err = studiorepo.List(repo.Storer, c); err != nil {
				return err
			}
			out.Branches, err = studiorepo.Branches(repo)
			return err
		})
		return &struct{ Body RepoTree }{out}, err
	})

	type fileIn struct {
		Env  string `path:"env" doc:"Environment ID"`
		ID   string `path:"id" doc:"Teammate ID"`
		Ref  string `query:"ref" maxLength:"250" doc:"A branch, or a full commit hash; main when empty"`
		Path string `query:"path" required:"true" minLength:"1" maxLength:"4096" doc:"The file's path in the repository"`
	}
	huma.Register(api, huma.Operation{
		OperationID: "readTeammateRepositoryFile", Method: http.MethodGet, Path: "/api/environments/{env}/teammates/{id}/repository/file", Tags: []string{"teammates"},
		Summary:     "A file of a teammate's Studio repository",
		Description: "Reads a file of the teammate's Studio repository at a branch or commit: its text when it is text of at most 1 MiB, else only its size.",
	}, func(ctx context.Context, in *fileIn) (*struct{ Body RepoFile }, error) {
		var out RepoFile
		err := s.readRepo(ctx, in.Env, in.ID, func(_ store.Teammate, repo *git.Repository) error {
			c, err := studiorepo.Resolve(repo, in.Ref)
			if err != nil {
				return err
			}
			content, size, err := studiorepo.ReadFile(c, in.Path, maxShownFile)
			if err != nil {
				return err
			}
			out = RepoFile{Path: in.Path, Commit: c.Hash.String(), Size: size, TooLarge: content == nil}
			if f, err := c.File(in.Path); err == nil {
				out.Blob = f.Hash.String()
			}
			if content != nil {
				if utf8.Valid(content) && bytes.IndexByte(content, 0) < 0 {
					out.Text = string(content)
				} else {
					out.Binary = true
				}
			}
			return nil
		})
		return &struct{ Body RepoFile }{out}, err
	})

	type logIn struct {
		Env   string `path:"env" doc:"Environment ID"`
		ID    string `path:"id" doc:"Teammate ID"`
		Ref   string `query:"ref" maxLength:"250" doc:"A branch, or a full commit hash; main when empty"`
		Path  string `query:"path" maxLength:"4096" doc:"A file or folder; the whole repository when empty"`
		Skip  int    `query:"skip" minimum:"0" maximum:"10000" doc:"Commits to skip, for the next page"`
		Limit int    `query:"limit" minimum:"0" maximum:"200" doc:"At most this many; 50 when 0"`
	}
	huma.Register(api, huma.Operation{
		OperationID: "getTeammateRepositoryLog", Method: http.MethodGet, Path: "/api/environments/{env}/teammates/{id}/repository/log", Tags: []string{"teammates"},
		Summary: "The history of a teammate's Studio repository",
		Description: "The commits from a branch or commit, newest first, or those that change a file or folder, with who made each: the teammate, Studio, you or someone else. " +
			"A commit's chat comes from its Chat: trailer, and its note says which checks a push was let past.",
	}, func(ctx context.Context, in *logIn) (*struct{ Body RepoLog }, error) {
		limit := in.Limit
		if limit == 0 {
			limit = 50
		}
		host := s.hostGitIdentity(ctx).Email
		var out RepoLog
		err := s.readRepo(ctx, in.Env, in.ID, func(tm store.Teammate, repo *git.Repository) error {
			c, err := studiorepo.Resolve(repo, in.Ref)
			if err != nil {
				return err
			}
			entries, more, err := studiorepo.Log(repo, c, strings.Trim(in.Path, "/"), in.Skip, limit)
			if err != nil {
				return err
			}
			out = RepoLog{Commits: make([]RepoCommit, 0, len(entries)), More: more}
			for _, e := range entries {
				out.Commits = append(out.Commits, RepoCommit{CommitEntry: e, By: committedBy(e, tm, host)})
			}
			return nil
		})
		return &struct{ Body RepoLog }{out}, err
	})

	type editIn struct {
		Env  string `path:"env" doc:"Environment ID"`
		ID   string `path:"id" doc:"Teammate ID"`
		Body struct {
			Path string `json:"path" minLength:"1" maxLength:"4096" doc:"The file's path in the repository"`
			Text string `json:"text" maxLength:"1048576" doc:"Its new contents"`
			Base string `json:"base" maxLength:"64" doc:"The blob the edit started from (RepoFile.blob); empty for a new file"`
		}
	}
	type editOut struct {
		Commit string `json:"commit" doc:"The commit on main, empty when nothing changed"`
	}
	huma.Register(api, huma.Operation{
		OperationID: "editTeammateRepositoryFile", Method: http.MethodPut, Path: "/api/environments/{env}/teammates/{id}/repository/file", Tags: []string{"teammates"},
		Summary: "Edit a file of a teammate's Studio repository",
		Description: "Commits your edit of a file on main, by you, through the checks a push gets; a memory page or memory/inbox.md of a teammate " +
			"whose memory lives in the repository is checked as memory and read into the index at once. A file Studio writes is never " +
			"edited here; a gated file, or one only comments may change in, needs a passkey check from a paired device, as the settings " +
			"it stands for do. 409 when the file changed since base; 422 with the checks' findings when they refuse it.",
	}, func(ctx context.Context, in *editIn) (*struct{ Body editOut }, error) {
		tm, err := s.storageTeammate(ctx, in.Env, in.ID)
		if err != nil {
			return nil, err
		}
		if !tm.StudioRepo {
			return nil, huma.Error404NotFound(gitreview.ErrNoStudioRepo.Error())
		}
		if !utf8.ValidString(in.Body.Text) {
			return nil, huma.Error422UnprocessableEntity("the text is not UTF-8")
		}
		file := strings.Trim(in.Body.Path, "/")
		if err := mayEditRepoFile(ctx, file); err != nil {
			return nil, err
		}
		h, err := s.MemRepo.EditFile(ctx, tm, file, []byte(in.Body.Text), in.Body.Base)
		if err != nil {
			return nil, storageError(err)
		}
		out := editOut{}
		if !h.IsZero() {
			out.Commit = h.String()
		}
		return &struct{ Body editOut }{out}, nil
	})

	mux.HandleFunc("GET /api/environments/{env}/teammates/{id}/repository/raw", s.rawRepoFile)
	api.OpenAPI().AddOperation(&huma.Operation{
		OperationID: "downloadTeammateRepositoryFile", Method: http.MethodGet,
		Path: "/api/environments/{env}/teammates/{id}/repository/raw", Tags: []string{"teammates"},
		Summary: "Download a file of a teammate's Studio repository",
		Description: "A file of the teammate's Studio repository at a branch or commit. A PNG, JPEG, GIF or WebP picture is served inline, " +
			"for the pictures of a report; anything else, or with download set, as an attachment.",
		Parameters: []*huma.Param{
			{Name: "env", In: "path", Required: true, Description: "Environment ID", Schema: &huma.Schema{Type: "string"}},
			{Name: "id", In: "path", Required: true, Description: "Teammate ID", Schema: &huma.Schema{Type: "string"}},
			{Name: "path", In: "query", Required: true, Description: "The file's path in the repository", Schema: &huma.Schema{Type: "string", MaxLength: new(4096)}},
			{Name: "ref", In: "query", Description: "A branch, or a full commit hash; main when empty", Schema: &huma.Schema{Type: "string", MaxLength: new(250)}},
			{Name: "download", In: "query", Description: "Serve the file as an attachment, also a picture", Schema: &huma.Schema{Type: "boolean"}},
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
}

// registerActivityDownload is Settings → Activity's download of a teammate's month: what its
// Studio repository has in activity/<yyyy-mm>.csv, with the rows not committed yet.
func (s *Server) registerActivityDownload(api huma.API, mux *http.ServeMux) {
	mux.HandleFunc("GET /api/environments/{env}/teammates/{id}/activity", s.activityCSV)
	api.OpenAPI().AddOperation(&huma.Operation{
		OperationID: "downloadTeammateActivity", Method: http.MethodGet,
		Path: "/api/environments/{env}/teammates/{id}/activity", Tags: []string{"teammates"},
		Summary: "Download a teammate's activity log of a month",
		Description: "For a teammate with a Studio repository: activity/<yyyy-mm>.csv as main has it, with the decisions not committed yet " +
			"(Studio commits them once a day), as CSV: time,kind,subject,computer,decision,lifetime,scope,by,note,approval,commit. " +
			"One row per decision on a request of the teammate's computers. 404 without a repository.",
		Parameters: []*huma.Param{
			{Name: "env", In: "path", Required: true, Description: "Environment ID", Schema: &huma.Schema{Type: "string"}},
			{Name: "id", In: "path", Required: true, Description: "Teammate ID", Schema: &huma.Schema{Type: "string"}},
			{Name: "month", In: "query", Description: "The month, yyyy-mm; this month when empty", Schema: &huma.Schema{Type: "string", Pattern: `^\d{4}-\d{2}$`}},
		},
		Responses: map[string]*huma.Response{
			"200": {Description: "The month's rows as CSV", Content: map[string]*huma.MediaType{
				"text/csv": {Schema: &huma.Schema{Type: "string"}},
			}},
			"default": {Description: "Error", Content: map[string]*huma.MediaType{
				"application/problem+json": {Schema: &huma.Schema{Ref: "#/components/schemas/ErrorModel"}},
			}},
		},
	})
}

// activityCSV serves a teammate's activity log of a month.
func (s *Server) activityCSV(w http.ResponseWriter, r *http.Request) {
	month := time.Now()
	if m := r.URL.Query().Get("month"); m != "" {
		t, err := time.ParseInLocation("2006-01", m, time.Local)
		if err != nil {
			s.writeProblem(w, "", huma.Error422UnprocessableEntity("month is yyyy-mm, such as 2026-01"))
			return
		}
		month = t
	}
	env, id := r.PathValue("env"), r.PathValue("id")
	if err := s.checkEnvironment(r.Context(), env); err != nil {
		s.writeProblem(w, "", err)
		return
	}
	tm, err := s.Store.Teammate(r.Context(), env, id)
	if err != nil {
		s.writeProblem(w, "", apiError(err))
		return
	}
	if s.Git == nil {
		s.writeProblem(w, "", huma.Error404NotFound(gitreview.ErrNoStudioRepo.Error()))
		return
	}
	content, err := s.Git.ActivityMonth(r.Context(), tm, month)
	if errors.Is(err, gitreview.ErrNoStudioRepo) {
		err = huma.Error404NotFound(err.Error())
	}
	if err != nil {
		s.writeProblem(w, "read a teammate's activity", err)
		return
	}
	h := w.Header()
	h.Set("Content-Type", "text/csv; charset=utf-8")
	h.Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": "activity-" + month.Format("2006-01") + ".csv"}))
	h.Set("Content-Length", strconv.Itoa(len(content)))
	h.Set("Cache-Control", "no-store")
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Content-Security-Policy", "default-src 'none'")
	_, _ = w.Write(content)
}

// committedBy says who made a commit: Studio, the teammate (by its git identity), you, or
// someone else.
func committedBy(e studiorepo.CommitEntry, tm store.Teammate, host string) string {
	email := strings.ToLower(e.AuthorEmail)
	host = strings.ToLower(host)
	switch {
	case email == studiorepo.Studio.Email:
		return "studio"
	case email == studiorepo.Memory.Email:
		return "memory"
	case email == studiorepo.User.Email:
		return "you"
	case host != "" && email == host && !tm.UseHostGitIdentity:
		return "you"
	case tm.GitEmail != "" && email == strings.ToLower(tm.GitEmail), host != "" && email == host:
		return "teammate"
	}
	return "other"
}

// readRepo runs read on the teammate's Studio repository.
func (s *Server) readRepo(ctx context.Context, env, id string, read func(store.Teammate, *git.Repository) error) error {
	if err := s.checkEnvironment(ctx, env); err != nil {
		return err
	}
	tm, err := s.Store.Teammate(ctx, env, id)
	if err != nil {
		return apiError(err)
	}
	if s.Git == nil {
		return huma.Error404NotFound(gitreview.ErrNoStudioRepo.Error())
	}
	err = s.Git.ReadStudioRepo(tm, func(repo *git.Repository) error { return read(tm, repo) })
	switch {
	case errors.Is(err, gitreview.ErrNoStudioRepo), errors.Is(err, studiorepo.ErrNotFound):
		return huma.Error404NotFound(err.Error())
	case err != nil:
		return apiError(err)
	}
	return nil
}

// rawRepoFile serves a file of a teammate's Studio repository.
func (s *Server) rawRepoFile(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	p := q.Get("path")
	if p == "" || len(p) > 4096 || len(q.Get("ref")) > 250 {
		s.writeProblem(w, "", huma.Error422UnprocessableEntity("path is required, at most 4096 bytes; ref at most 250"))
		return
	}
	download, _ := strconv.ParseBool(q.Get("download"))
	var content []byte
	err := s.readRepo(r.Context(), r.PathValue("env"), r.PathValue("id"), func(_ store.Teammate, repo *git.Repository) error {
		c, err := studiorepo.Resolve(repo, q.Get("ref"))
		if err != nil {
			return err
		}
		content, _, err = studiorepo.ReadFile(c, p, studiorepo.MaxFileSize)
		if err == nil && content == nil {
			err = huma.Error422UnprocessableEntity("the file is larger than the repository takes")
		}
		return err
	})
	if err != nil {
		s.writeProblem(w, "read a Studio repository file", err)
		return
	}
	h := w.Header()
	mediaType := http.DetectContentType(content)
	inline := !download && shownImages[mediaType]
	disposition := "inline"
	if !inline {
		mediaType, disposition = "application/octet-stream", "attachment"
	}
	h.Set("Content-Type", mediaType)
	h.Set("Content-Disposition", mime.FormatMediaType(disposition, map[string]string{"filename": path.Base(p)}))
	h.Set("Content-Length", strconv.Itoa(len(content)))
	h.Set("Cache-Control", "no-store")
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Content-Security-Policy", "default-src 'none'")
	_, _ = w.Write(content)
}

// mayEditRepoFile says whether the request may edit the repository file p: never a file Studio
// writes, or a path that isn't one the layout names in clean form; a gated file, or one where
// only comments may change, is a setting, so a paired device needs the passkey check its
// setting's own route needs (step-up), though the route is Steer for memory and notes.
func mayEditRepoFile(ctx context.Context, p string) error {
	if p == "" || path.Clean(p) != p || p == ".." || strings.HasPrefix(p, "../") || strings.Contains(p, "\\") {
		return huma.Error422UnprocessableEntity("give the file's path in the repository, such as memory/inbox.md")
	}
	t, ok := studiorepo.TypeOf(p)
	if !ok {
		return nil // the checks refuse it with the layout's hint
	}
	switch t.Class {
	case studiorepo.Generated, studiorepo.Ignored:
		return huma.Error422UnprocessableEntity(fmt.Sprintf("Studio writes %s (%s); it isn't edited by hand", p, t.About))
	case studiorepo.Gated, studiorepo.Comments:
		if pr := remote.StepUpProblem(ctx); pr != nil {
			return &huma.ErrorModel{Type: pr.Type, Status: pr.Status, Title: pr.Title, Detail: pr.Detail}
		}
	}
	return nil
}
