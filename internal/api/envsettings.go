package api

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/danielgtaylor/huma/v2"
	git "github.com/go-git/go-git/v5"

	"github.com/lukaskoebe/sandbox-studio/internal/agentmem"
	"github.com/lukaskoebe/sandbox-studio/internal/envrepo"
	"github.com/lukaskoebe/sandbox-studio/internal/gitreview"
	"github.com/lukaskoebe/sandbox-studio/internal/remote"
	"github.com/lukaskoebe/sandbox-studio/internal/store"
	"github.com/lukaskoebe/sandbox-studio/internal/studiorepo"
)

// An environment's settings in its own repository (docs/design/studio-repository.md#phase-5):
// network/, mcp/<slug>.yaml, forges.yaml, secrets.yaml, notify.yaml, templates/<name>/ and
// pricing.yaml. While the switch is on,
// a settings page's change writes the rows and commits the files it changed as the user, under
// the repository's lock (envEditOps, and settingsEdit for the routes that use it); the user's
// clone pushes to /git/environments/<env>/environment.git with a password only the host has.

// envEditOps are the routes that change the environment's settings files and don't go through
// settingsEdit: wrapped whole, their answer held back until the commit is made, so that a
// change the files refuse is a 422 and nothing changed.
var envEditOps = map[string]bool{
	"setSecurityLevel": true, "setUnknown": true, "setTrackers": true, "setCurated": true,
	"setPrivateHosts": true, "setHostPorts": true,
	"createMCPServer": true, "updateMCPServer": true, "deleteMCPServer": true, "setMCPAssignments": true, "setMCPToolPolicy": true, "setMCPToolNote": true,
	"createForge": true, "deleteForge": true, "setForgeAuth": true, "setForgeAPI": true, "removeForgeAPI": true,
	"createSecret": true, "updateSecret": true, "deleteSecret": true,
	// a provider's key is a secret of the environment's
	"createProvider": true, "updateProvider": true, "deleteProvider": true, "switchProviderToTerminal": true,
	"setNotifyElsewhere": true, "revokeGrant": true,
	"setTemplateSource": true, "deleteTemplateSource": true, "setModelPrices": true,
}

// envEditBound is how long a route of envEditOps may hold the environment's lock.
var envEditBound = 90 * time.Second

// errHandlerFailed: the wrapped route answered an error, so nothing is committed.
var errHandlerFailed = errors.New("the route failed")

// envEditMiddleware runs the routes of envEditOps inside envrepo's Edit.
func (s *Server) envEditMiddleware(api huma.API) func(huma.Context, func(huma.Context)) {
	return func(hc huma.Context, next func(huma.Context)) {
		op := hc.Operation()
		env := hc.Param("env")
		if s.EnvRepo == nil || op == nil || !envEditOps[op.OperationID] || env == "" {
			next(hc)
			return
		}
		buf := &bufferedContext{humaContext: hc, header: http.Header{}}
		err := s.EnvRepo.Edit(hc.Context(), env, nil, func(ctx context.Context) error {
			// The route runs under the environment's lock, and some reach out over the network
			// first (an MCP server is connected and its tools listed before it is stored): it
			// gets envEditBound, so that no hung server holds every other edit up.
			ctx, cancel := context.WithTimeout(ctx, envEditBound)
			defer cancel()
			buf.ctx = ctx
			next(buf)
			if buf.status >= 400 {
				return errHandlerFailed
			}
			return nil
		})
		if err != nil && !errors.Is(err, errHandlerFailed) {
			s.Log.Warn("environment settings: an edit's commit", "environment", env, "operation", op.OperationID, "err", err)
			status, msg := http.StatusInternalServerError, "The change couldn't be committed to the environment's repository, so Studio put it back: "+err.Error()
			if errors.Is(err, envrepo.ErrRefused) {
				status, msg = http.StatusUnprocessableEntity, "The environment's repository refuses the change, so Studio put it back: "+err.Error()
			}
			_ = huma.WriteErr(api, hc, status, msg)
			return
		}
		buf.replay(hc)
	}
}

// humaContext is huma.Context under a name that isn't one of its methods, to embed.
type humaContext interface{ huma.Context }

// bufferedContext holds a route's answer back.
type bufferedContext struct {
	humaContext
	ctx    context.Context
	status int
	header http.Header
	body   bytes.Buffer
}

func (b *bufferedContext) Context() context.Context {
	if b.ctx != nil {
		return b.ctx
	}
	return b.humaContext.Context()
}
func (b *bufferedContext) SetStatus(code int)              { b.status = code }
func (b *bufferedContext) Status() int                     { return b.status }
func (b *bufferedContext) SetHeader(name, value string)    { b.header.Set(name, value) }
func (b *bufferedContext) AppendHeader(name, value string) { b.header.Add(name, value) }
func (b *bufferedContext) BodyWriter() io.Writer           { return &b.body }

func (b *bufferedContext) replay(hc huma.Context) {
	for k, vs := range b.header {
		for i, v := range vs {
			if i == 0 {
				hc.SetHeader(k, v)
			} else {
				hc.AppendHeader(k, v)
			}
		}
	}
	if b.status != 0 {
		hc.SetStatus(b.status)
	}
	if b.body.Len() > 0 {
		_, _ = hc.BodyWriter().Write(b.body.Bytes())
	}
}

// EnvRepoStatus is where an environment's settings live, and what Studio applied of its files.
type EnvRepoStatus struct {
	Storage string                `json:"storage" enum:"database,repository"`
	Applied store.SettingsApplied `json:"applied" doc:"With storage repository: main's commit Studio last applied, and the files that didn't apply, with why"`
}

// EnvRepoRemote is how the user clones the environment's repository on this computer.
type EnvRepoRemote struct {
	URL     string `json:"url" doc:"The repository's address on this computer: only this computer's Studio serves it, and only to it. It holds no password"`
	Command string `json:"command" doc:"A git clone of it that asks helper for the password"`
	Helper  string `json:"helper" doc:"The clone's credential helper: studio git-credential, which reads the password from Studio's data folder, so the clone never holds it. For a clone made before, set it with git config credential.helper and credential.useHttpPath true"`
}

// EnvPlan is what an edit of an environment file would do.
type EnvPlan struct {
	Problems []studiorepo.Diagnostic `json:"problems" doc:"What the checks find; an error refuses the edit"`
	Items    []studiorepo.PlanItem   `json:"items" doc:"What changes in Studio"`
	Relaxes  bool                    `json:"relaxes" doc:"It lets more through: saving it needs a passkey check on a paired device"`
}

func (s *Server) registerEnvironmentRepo(api huma.API, mux *http.ServeMux) {
	tags := []string{"environments"}
	type envIn struct {
		Env string `path:"env" doc:"Environment ID"`
	}
	huma.Register(api, huma.Operation{
		OperationID: "getEnvironmentSettingsRepository", Method: http.MethodGet, Path: "/api/environments/{env}/settings/repository", Tags: tags,
		Summary:     "Where the environment's settings live",
		Description: "database, or repository: the environment's own repository, whose files Studio applies. With repository, what Studio last applied and what it couldn't.",
	}, func(ctx context.Context, in *envIn) (*struct{ Body EnvRepoStatus }, error) {
		e, err := s.Store.Environment(ctx, in.Env)
		if err != nil {
			return nil, apiError(err)
		}
		out := EnvRepoStatus{Storage: e.SettingsStorage, Applied: store.SettingsApplied{Pending: []string{}}}
		if s.EnvRepo != nil && envrepo.InRepository(e) {
			if out.Applied, err = s.EnvRepo.Applied(ctx, in.Env); err != nil {
				return nil, apiError(err)
			}
		}
		return &struct{ Body EnvRepoStatus }{out}, nil
	})

	type storageIn struct {
		Env  string `path:"env" doc:"Environment ID"`
		Body struct {
			Storage string `json:"storage" enum:"database,repository" doc:"repository moves the settings into the environment's repository; database is the way back"`
		}
	}
	huma.Register(api, huma.Operation{
		OperationID: "setEnvironmentSettingsStorage", Method: http.MethodPut, Path: "/api/environments/{env}/settings/storage", Tags: tags,
		Summary: "Move the environment's settings into its repository, or back (an experiment)",
		Description: "repository commits the environment's settings as files of its own repository, by Studio: network/ (the level, what becomes " +
			"of unknown requests, its lasting rules, the local network list and this computer's ports), mcp/<server>.yaml, forges.yaml, " +
			"secrets.yaml (names, never values), notify.yaml, templates/<name>/ (what a template's next build is made of) and pricing.yaml. From then on the files on main are the truth: Studio applies them as they " +
			"change, an edit in Studio is a commit by you, and you may push to it from a clone on this computer. No computer reaches it. " +
			"database is the way back: the rows are what the files said, and the files stay. Only on this computer.",
	}, func(ctx context.Context, in *storageIn) (*struct{ Body store.Environment }, error) {
		e, err := s.Store.Environment(ctx, in.Env)
		if err != nil {
			return nil, apiError(err)
		}
		if s.EnvRepo == nil {
			return nil, huma.Error503ServiceUnavailable("this Studio keeps no repositories")
		}
		switch in.Body.Storage {
		case store.SettingsInRepository:
			e, err = s.EnvRepo.Move(ctx, e)
		case store.SettingsInDatabase:
			e, err = s.EnvRepo.MoveBack(ctx, e)
		}
		if err != nil {
			return nil, storageError(err)
		}
		s.publishRules(in.Env)
		return &struct{ Body store.Environment }{e}, nil
	})

	s.registerRepositoryCopy(api)
	huma.Register(api, huma.Operation{
		OperationID: "getEnvironmentRepositoryRemote", Method: http.MethodGet, Path: "/api/environments/{env}/settings/repository/remote", Tags: tags,
		Summary:     "Clone the environment's repository",
		Description: "The address of the environment's repository on this computer, with its password, and a git clone of it. Only on this computer.",
	}, func(ctx context.Context, in *envIn) (*struct{ Body EnvRepoRemote }, error) {
		out, err := s.envRepoRemote(ctx, in.Env, false)
		return &struct{ Body EnvRepoRemote }{out}, err
	})

	huma.Register(api, huma.Operation{
		OperationID: "rotateEnvironmentRepositoryPassword", Method: http.MethodPost, Path: "/api/environments/{env}/settings/repository/remote/password", Tags: tags,
		Summary:     "Change the clone's password",
		Description: "Gives the environment repository's clones a new password: whatever read the old one signs in no more. A clone with Studio's credential helper takes the new one by itself. Only on this computer.",
	}, func(ctx context.Context, in *envIn) (*struct{ Body EnvRepoRemote }, error) {
		out, err := s.envRepoRemote(ctx, in.Env, true)
		return &struct{ Body EnvRepoRemote }{out}, err
	})

	type repoIn struct {
		Env string `path:"env" doc:"Environment ID"`
		Ref string `query:"ref" maxLength:"250" doc:"main, or a full commit hash; main when empty"`
	}
	huma.Register(api, huma.Operation{
		OperationID: "getEnvironmentRepository", Method: http.MethodGet, Path: "/api/environments/{env}/settings/repository/tree", Tags: tags,
		Summary:     "The files of the environment's repository",
		Description: "Lists the files of the environment's repository at main or a commit. 404 for an environment that never had one.",
	}, func(ctx context.Context, in *repoIn) (*struct{ Body RepoTree }, error) {
		var out RepoTree
		err := s.readEnvRepo(ctx, in.Env, func(repo *git.Repository) error {
			c, err := studiorepo.Resolve(repo, in.Ref)
			if err != nil {
				return err
			}
			out = RepoTree{Ref: orDefault(in.Ref, studiorepo.Branch), Commit: c.Hash.String()}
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
		Ref  string `query:"ref" maxLength:"250" doc:"main, or a full commit hash; main when empty"`
		Path string `query:"path" required:"true" minLength:"1" maxLength:"4096" doc:"The file's path in the repository"`
	}
	huma.Register(api, huma.Operation{
		OperationID: "readEnvironmentRepositoryFile", Method: http.MethodGet, Path: "/api/environments/{env}/settings/repository/file", Tags: tags,
		Summary: "A file of the environment's repository",
	}, func(ctx context.Context, in *fileIn) (*struct{ Body RepoFile }, error) {
		var out RepoFile
		err := s.readEnvRepo(ctx, in.Env, func(repo *git.Repository) error {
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
		Path  string `query:"path" maxLength:"4096" doc:"A file or folder; the whole repository when empty"`
		Skip  int    `query:"skip" minimum:"0" maximum:"10000" doc:"Commits to skip, for the next page"`
		Limit int    `query:"limit" minimum:"0" maximum:"200" doc:"At most this many; 50 when 0"`
	}
	huma.Register(api, huma.Operation{
		OperationID: "getEnvironmentRepositoryLog", Method: http.MethodGet, Path: "/api/environments/{env}/settings/repository/log", Tags: tags,
		Summary: "The history of the environment's repository",
	}, func(ctx context.Context, in *logIn) (*struct{ Body RepoLog }, error) {
		limit := in.Limit
		if limit == 0 {
			limit = 50
		}
		host := strings.ToLower(s.hostGitIdentity(ctx).Email)
		var out RepoLog
		err := s.readEnvRepo(ctx, in.Env, func(repo *git.Repository) error {
			c, err := studiorepo.Resolve(repo, "")
			if err != nil {
				return err
			}
			entries, more, err := studiorepo.Log(repo, c, strings.Trim(in.Path, "/"), in.Skip, limit)
			if err != nil {
				return err
			}
			out = RepoLog{Commits: make([]RepoCommit, 0, len(entries)), More: more}
			for _, e := range entries {
				by := "other"
				switch email := strings.ToLower(e.AuthorEmail); {
				case email == studiorepo.Studio.Email:
					by = "studio"
				case email == studiorepo.User.Email, host != "" && email == host:
					by = "you"
				}
				out.Commits = append(out.Commits, RepoCommit{CommitEntry: e, By: by})
			}
			return nil
		})
		return &struct{ Body RepoLog }{out}, err
	})

	type planIn struct {
		Env  string `path:"env" doc:"Environment ID"`
		Body struct {
			Path string `json:"path" minLength:"1" maxLength:"4096" doc:"The file's path in the repository"`
			Text string `json:"text,omitempty" maxLength:"1048576" doc:"Its new contents"`
			// Remove plans the file's deletion.
			Remove bool `json:"remove,omitempty" doc:"What deleting the file would do; text is ignored"`
		}
	}
	huma.Register(api, huma.Operation{
		OperationID: "planEnvironmentRepositoryFile", Method: http.MethodPost, Path: "/api/environments/{env}/settings/repository/plan", Tags: tags,
		Summary: "What an edit of an environment file would do",
		Description: "Checks new contents of a file of the environment's repository against main's, a file that isn't there yet or the deletion of one " +
			"among them, as the commit will be checked, and says what would change in Studio. Changes nothing.",
	}, func(ctx context.Context, in *planIn) (*struct{ Body EnvPlan }, error) {
		file := strings.Trim(in.Body.Path, "/")
		out := EnvPlan{Problems: []studiorepo.Diagnostic{}, Items: []studiorepo.PlanItem{}}
		err := s.readEnvRepo(ctx, in.Env, func(repo *git.Repository) error {
			c, err := studiorepo.Resolve(repo, "")
			if err != nil {
				return err
			}
			old, _, _ := studiorepo.ReadFile(c, file, studiorepo.MaxFileSize)
			text := []byte(in.Body.Text)
			if in.Body.Remove {
				if old == nil {
					return studiorepo.ErrNotFound
				}
				text = nil
			}
			if t, ok := studiorepo.EnvTypeOf(file); ok && (t.Class == studiorepo.Generated || t.Class == studiorepo.Ignored) {
				return huma.Error422UnprocessableEntity(fmt.Sprintf("Studio writes %s (%s); it isn't edited by hand", file, t.About))
			}
			if (old == nil) != (text == nil) || !bytes.Equal(old, text) {
				ds, err := studiorepo.CheckEnvEdit(c, file, old, text)
				if err != nil {
					return err
				}
				out.Problems = append(out.Problems, ds...)
			}
			items, _ := studiorepo.PlanFile(file, old, text)
			if file == studiorepo.EnvPricingFile {
				used, err := agentmem.PricedModels(ctx, s.Store, in.Env)
				if err != nil {
					return err
				}
				items = studiorepo.MarkUnusedPrices(items, func(m string) bool { return used[m] })
			}
			if items != nil {
				out.Items = items
			}
			out.Relaxes = studiorepo.Relaxes(items)
			return nil
		})
		return &struct{ Body EnvPlan }{out}, err
	})

	type editIn struct {
		Env  string `path:"env" doc:"Environment ID"`
		Body struct {
			Path    string `json:"path" minLength:"1" maxLength:"4096" doc:"The file's path in the repository"`
			Text    string `json:"text" maxLength:"1048576" doc:"Its new contents"`
			Base    string `json:"base" maxLength:"64" doc:"The blob the edit started from (RepoFile.blob); empty for a new file"`
			Message string `json:"message,omitempty" maxLength:"2000" doc:"The commit message; Studio writes one when empty"`
		}
	}
	huma.Register(api, huma.Operation{
		OperationID: "editEnvironmentRepositoryFile", Method: http.MethodPut, Path: "/api/environments/{env}/settings/repository/file", Tags: tags,
		Summary: "Create or edit a file of the environment's repository",
		Description: "Commits your edit of a file on main, or a new file of the layout with an empty base, by you, through the checks a push gets, and applies it. A secret's value is refused: " +
			"secrets.yaml names secrets, and their values stay in Studio. A paired device needs a passkey check, as the settings do. " +
			"409 when the file changed since base or the settings live in the database; 422 with the checks' findings when they refuse it.",
	}, func(ctx context.Context, in *editIn) (*struct{ Body envEditOut }, error) {
		if s.EnvRepo == nil {
			return nil, huma.Error503ServiceUnavailable("this Studio keeps no repositories")
		}
		if !utf8.ValidString(in.Body.Text) {
			return nil, huma.Error422UnprocessableEntity("the text is not UTF-8")
		}
		file, err := mayEditEnvFile(ctx, in.Body.Path)
		if err != nil {
			return nil, err
		}
		commit, applied, err := s.EnvRepo.EditFile(ctx, in.Env, file, []byte(in.Body.Text), in.Body.Base, in.Body.Message)
		return envEdited(commit, applied, err)
	})

	type deleteIn struct {
		Env     string `path:"env" doc:"Environment ID"`
		Path    string `query:"path" required:"true" minLength:"1" maxLength:"4096" doc:"The file's path in the repository"`
		Base    string `query:"base" required:"true" minLength:"1" maxLength:"64" doc:"The blob you saw (RepoFile.blob)"`
		Message string `query:"message" maxLength:"2000" doc:"The commit message; Studio writes one when empty"`
	}
	huma.Register(api, huma.Operation{
		OperationID: "deleteEnvironmentRepositoryFile", Method: http.MethodDelete, Path: "/api/environments/{env}/settings/repository/file", Tags: tags,
		Summary: "Delete a file of the environment's repository",
		Description: "Commits the file's deletion on main, by you, through the checks a push gets, and applies it: what the file held goes from Studio, " +
			"such as a server, a template's source or a secret with its value, as planEnvironmentRepositoryFile says with remove. The network's level " +
			"and switches stay. A paired device needs what editing the file needs. 409 when the file changed since base; 422 when the checks refuse it, " +
			"as for a template.yaml whose setup.sh stays.",
	}, func(ctx context.Context, in *deleteIn) (*struct{ Body envEditOut }, error) {
		if s.EnvRepo == nil {
			return nil, huma.Error503ServiceUnavailable("this Studio keeps no repositories")
		}
		file, err := mayEditEnvFile(ctx, in.Path)
		if err != nil {
			return nil, err
		}
		commit, applied, err := s.EnvRepo.EditFile(ctx, in.Env, file, nil, in.Base, in.Message)
		return envEdited(commit, applied, err)
	})

	// The user's clone pulls and pushes here: on Studio's own address, never the computers'
	// git.studio.internal, with a password only the host can read (gitreview.EnvClonePassword).
	// It has no tier, so a paired device never reaches it (RouteTiers).
	mux.HandleFunc("GET /git/environments/{env}/environment.git/{rest...}", s.serveEnvironmentGit)
	mux.HandleFunc("POST /git/environments/{env}/environment.git/{rest...}", s.serveEnvironmentGit)
}

// envEditOut is what a commit of a file of the environment's repository did.
type envEditOut struct {
	Commit  string                `json:"commit" doc:"The commit on main, empty when nothing changed"`
	Applied store.SettingsApplied `json:"applied" doc:"What Studio applied, and the files that didn't apply, with why"`
}

func envEdited(commit string, applied store.SettingsApplied, err error) (*struct{ Body envEditOut }, error) {
	switch {
	case errors.Is(err, envrepo.ErrNotInRepository):
		return nil, huma.Error409Conflict(err.Error())
	case err != nil:
		return nil, storageError(apiError(err))
	}
	if applied.Pending == nil {
		applied.Pending = []string{}
	}
	return &struct{ Body envEditOut }{envEditOut{Commit: commit, Applied: applied}}, nil
}

// mayEditEnvFile says whether the caller may create, edit or delete p in the environment's
// repository, and returns its clean path: never a file Studio writes, and from a paired device
// only what it may change through the settings' own routes.
func mayEditEnvFile(ctx context.Context, p string) (string, error) {
	file := strings.Trim(p, "/")
	if file == "" || path.Clean(file) != file || strings.HasPrefix(file, "../") || strings.Contains(file, "\\") {
		return "", huma.Error422UnprocessableEntity("give the file's path in the repository, such as network/settings.yaml")
	}
	if t, ok := studiorepo.EnvTypeOf(file); ok && (t.Class == studiorepo.Generated || t.Class == studiorepo.Ignored) {
		return "", huma.Error422UnprocessableEntity(fmt.Sprintf("Studio writes %s (%s); it isn't edited by hand", file, t.About))
	}
	// The file is the settings it stands for: a device may edit it only where it may change
	// them through their own routes.
	switch envFileTier(file) {
	case remote.Local:
		if _, device := remote.DeviceFrom(ctx); device {
			return "", huma.Error403Forbidden(file + " opens this computer or its network to computers: edit it on this computer")
		}
	default:
		if pr := remote.StepUpProblem(ctx); pr != nil {
			return "", &huma.ErrorModel{Type: pr.Type, Status: pr.Status, Title: pr.Title, Detail: pr.Detail}
		}
	}
	return file, nil
}

// envFileOps are the routes that change what each file of the environment's repository holds.
var envFileOps = []struct {
	prefix string
	ops    []string
}{
	{studiorepo.EnvNetworkFile, []string{"setSecurityLevel", "setUnknown", "setTrackers", "setCurated"}},
	{studiorepo.EnvRulesFile, []string{"createRule", "updateRule", "deleteRule"}},
	{studiorepo.EnvPrivateHostsFile, []string{"setPrivateHosts", "setHostPorts"}},
	{studiorepo.EnvForgesFile, []string{"createForge", "deleteForge", "setForgeAuth", "setForgeAPI", "removeForgeAPI"}},
	{studiorepo.EnvSecretsFile, []string{"createSecret", "updateSecret", "deleteSecret", "revokeGrant"}},
	{studiorepo.EnvNotifyFile, []string{"setNotifyElsewhere"}},
	{studiorepo.EnvMCPDir, []string{"createMCPServer", "updateMCPServer", "deleteMCPServer", "setMCPAssignments", "setMCPToolPolicy", "setMCPToolNote"}},
	{studiorepo.EnvTemplatesDir, []string{"setTemplateSource", "deleteTemplateSource"}},
	{studiorepo.EnvPricingFile, []string{"setModelPrices"}},
}

var tierRank = map[remote.Tier]int{remote.Read: 0, remote.Steer: 1, remote.StepUp: 2, remote.Local: 3}

// envFileTier is the tier editing p needs: the strictest of the routes that change what it
// holds. A file no route stands for is local only.
func envFileTier(p string) remote.Tier {
	for _, f := range envFileOps {
		if p == f.prefix || strings.HasSuffix(f.prefix, "/") && strings.HasPrefix(p, f.prefix) {
			t := remote.Read
			for _, op := range f.ops {
				if ot := TierOf(op); tierRank[ot] > tierRank[t] {
					t = ot
				}
			}
			return t
		}
	}
	return remote.Local
}

// envRepoRemote is the clone's address and command, with a new password first when rotate.
func (s *Server) envRepoRemote(ctx context.Context, env string, rotate bool) (EnvRepoRemote, error) {
	if _, err := s.Store.Environment(ctx, env); err != nil {
		return EnvRepoRemote{}, apiError(err)
	}
	if s.Git == nil || s.Git.RepoDir == "" || s.Addr == "" {
		return EnvRepoRemote{}, huma.Error503ServiceUnavailable("this Studio serves no repositories to clone")
	}
	var err error
	if rotate {
		_, err = s.Git.RotateEnvClonePassword(env)
	} else {
		_, err = s.Git.EnvClonePassword(env)
	}
	if err != nil {
		return EnvRepoRemote{}, apiError(err)
	}
	exe, err := os.Executable()
	if err != nil {
		exe = "studio"
	}
	helper := "!" + innerQuote(filepath.ToSlash(exe)) + " git-credential " + innerQuote(filepath.ToSlash(s.Git.RepoDir))
	u := "http://" + clientAddr(s.Addr) + "/git/environments/" + env + "/environment.git"
	cmd := "git clone -c credential.helper= -c " + shellQuote("credential.helper="+helper) + " -c credential.useHttpPath=true " + u + " studio-environment"
	return EnvRepoRemote{URL: u, Command: cmd, Helper: helper}, nil
}

// innerQuote quotes a path inside the helper's command, which itself goes in single quotes:
// in double quotes where nothing in it means anything there, so the command reads plainly.
func innerQuote(p string) string {
	if !strings.ContainsAny(p, "\"$`\\'") {
		return `"` + p + `"`
	}
	return shellQuote(p)
}

// shellQuote quotes s for a POSIX shell.
func shellQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

// serveEnvironmentGit serves the environment's repository to the user's clone.
func (s *Server) serveEnvironmentGit(w http.ResponseWriter, r *http.Request) {
	env := r.PathValue("env")
	if s.Git == nil {
		http.Error(w, "Sandbox Studio keeps no repositories.", http.StatusNotFound)
		return
	}
	_, password, ok := r.BasicAuth()
	if !ok || !s.Git.CheckEnvClonePassword(env, password) {
		w.Header().Set("WWW-Authenticate", `Basic realm="Sandbox Studio environment repository"`)
		http.Error(w, "Sandbox Studio: the environment repository's password is wrong; clone it with the command from Settings → Environment, which asks Studio for it.", http.StatusUnauthorized)
		return
	}
	s.Git.ServeEnvironmentGit(w, r, env, r.PathValue("rest"))
}

// readEnvRepo runs read on the environment's repository.
func (s *Server) readEnvRepo(ctx context.Context, env string, read func(*git.Repository) error) error {
	if err := s.checkEnvironment(ctx, env); err != nil {
		return err
	}
	if s.Git == nil {
		return huma.Error404NotFound(gitreview.ErrNoEnvRepo.Error())
	}
	err := s.Git.ReadEnvRepo(env, read)
	switch {
	case errors.Is(err, gitreview.ErrNoEnvRepo), errors.Is(err, studiorepo.ErrNotFound):
		return huma.Error404NotFound(err.Error())
	case err != nil:
		return apiError(err)
	}
	return nil
}

// clientAddr is addr as a client dials it: a listener on every address is reached on loopback.
func clientAddr(addr string) string {
	switch {
	case strings.HasPrefix(addr, ":"):
		return "127.0.0.1" + addr
	case strings.HasPrefix(addr, "0.0.0.0:"):
		return "127.0.0.1" + strings.TrimPrefix(addr, "0.0.0.0")
	case strings.HasPrefix(addr, "[::]:"):
		return "127.0.0.1" + strings.TrimPrefix(addr, "[::]")
	}
	return addr
}
