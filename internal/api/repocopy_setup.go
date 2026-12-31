package api

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"path"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/danielgtaylor/huma/v2"
	"github.com/go-git/go-git/v5/plumbing/object"

	"github.com/lukaskoebe/sandbox-studio/internal/gitreview"
	"github.com/lukaskoebe/sandbox-studio/internal/store"
	"github.com/lukaskoebe/sandbox-studio/internal/studiorepo"
	"github.com/lukaskoebe/sandbox-studio/internal/teammates"
)

// Setting an environment up from the copy of its Studio repositories
// (docs/design/studio-repository.md#start-from-the-copy): the file on the copy's setup branch
// makes the environment, its providers and its teammates, as an environment file does, and the
// repositories bring the rest, applied as a push of the user's would be.

const (
	copySetupFormat  = "sandbox-studio-copy"
	copySetupVersion = 1
)

// copySetup is the file on the copy's setup branch.
type copySetup struct {
	Format      string          `json:"format"`
	Version     int             `json:"version"`
	Environment EnvironmentFile `json:"environment"`
	// Settings is whether the environment's settings live in the branch environment.
	Settings  bool                `json:"settings"`
	Teammates []copySetupTeammate `json:"teammates"`
}

// copySetupTeammate is what a teammate has in the copy.
type copySetupTeammate struct {
	Name string `json:"name"`
	// Branch is its repository's; empty when it has none, or none was copied yet.
	Branch string `json:"branch,omitempty"`
	// Settings and Memory are whether they live in it.
	Settings bool `json:"settings,omitempty"`
	Memory   bool `json:"memory,omitempty"`
}

// CopySetup is the setup file of envID (gitreview.Service.CopySetup).
func (s *Server) CopySetup(ctx context.Context, envID string, branches map[string]string) ([]byte, error) {
	env, err := s.Store.Environment(ctx, envID)
	if err != nil {
		return nil, err
	}
	f, err := s.buildEnvironmentFile(ctx, envID)
	if err != nil {
		return nil, err
	}
	f.ExportedAt = time.Time{} // the commit has the time; the file changes only with what it says
	c := copySetup{Format: copySetupFormat, Version: copySetupVersion, Environment: f, Teammates: []copySetupTeammate{},
		Settings: env.SettingsStorage == store.SettingsInRepository && branches[""] != ""}
	tms, err := s.Store.Teammates(ctx, envID)
	if err != nil {
		return nil, err
	}
	for _, tm := range tms {
		b := branches[tm.ID]
		if !tm.StudioRepo {
			b = ""
		}
		c.Teammates = append(c.Teammates, copySetupTeammate{Name: tm.Name, Branch: b,
			Settings: b != "" && tm.SettingsStorage == store.SettingsInRepository, Memory: b != "" && tm.MemoryStorage == store.MemoryInRepository})
	}
	b, err := json.MarshalIndent(c, "", "  ")
	return append(b, '\n'), err
}

var (
	teammateTitle    = regexp.MustCompile(`(?m)^# (.+)'s Studio repository$`)
	environmentTitle = regexp.MustCompile(`(?m)^# (.+): the environment's settings$`)
)

// readCopySetup is the setup of a fetched copy. A copy without the file, from before Studio
// wrote it, gives the names its READMEs say; whole is false then.
func readCopySetup(f *gitreview.CopyFetch) (c copySetup, whole bool, err error) {
	if f.Setup != nil {
		dec := json.NewDecoder(bytes.NewReader(f.Setup))
		if err := dec.Decode(&c); err != nil {
			return c, false, huma.Error422UnprocessableEntity("the copy's studio.json doesn't read: " + err.Error())
		}
		if c.Format != copySetupFormat || c.Environment.Format != environmentFormat {
			return c, false, huma.Error422UnprocessableEntity("the copy's studio.json isn't Studio's")
		}
		if c.Version > copySetupVersion || c.Environment.Version > environmentVersion {
			return c, false, huma.Error422UnprocessableEntity("a newer Studio made this copy; update this one first")
		}
		c.Settings = c.Settings && f.Environment
		for i, tm := range c.Teammates {
			if !slices.Contains(f.Teammates, tm.Branch) {
				c.Teammates[i] = copySetupTeammate{Name: tm.Name}
			}
		}
		return c, true, nil
	}
	title := func(branch string, re *regexp.Regexp, or string) (string, error) {
		b, err := f.File(branch, "README.md")
		if m := re.FindSubmatch(b); m != nil {
			return string(m[1]), nil
		}
		return or, err
	}
	c.Settings = f.Environment
	c.Environment = EnvironmentFile{Name: path.Base(f.Where), Format: environmentFormat, Version: environmentVersion}
	if f.Environment {
		if c.Environment.Name, err = title(gitreview.CopyEnvironmentBranch, environmentTitle, c.Environment.Name); err != nil {
			return c, false, err
		}
	}
	for _, branch := range f.Teammates {
		name, err := title(branch, teammateTitle, path.Base(branch))
		if err != nil {
			return c, false, err
		}
		name = uniqueName(name, func(n string) bool {
			return slices.ContainsFunc(c.Teammates, func(t copySetupTeammate) bool { return t.Name == n })
		})
		tm := copySetupTeammate{Name: name, Branch: branch}
		tree, err := f.Tree(branch)
		if err != nil {
			return c, false, err
		}
		_, err = tree.FindEntry(studiorepo.SettingsFile)
		tm.Settings = err == nil
		if dir, err := tree.Tree("memory"); err == nil {
			tm.Memory = slices.ContainsFunc(dir.Entries, func(e object.TreeEntry) bool { return e.Name != "README.md" })
		}
		c.Teammates = append(c.Teammates, tm)
		c.Environment.Teammates = append(c.Environment.Teammates, FileTeammate{Name: name, Harness: teammates.HarnessClaude})
	}
	return c, false, nil
}

// pausedFiles are the changes that keep branch's schedules from running: each schedule paused,
// and the check-ins' schedule, which has no pause, removed. runs is how many would run.
func pausedFiles(f *gitreview.CopyFetch, branch string) (files map[string][]byte, runs int, err error) {
	tree, err := f.Tree(branch)
	if err != nil {
		return nil, 0, err
	}
	files = map[string][]byte{}
	dir, err := tree.Tree("tasks")
	if errors.Is(err, object.ErrDirectoryNotFound) {
		return files, 0, nil
	}
	if err != nil {
		return nil, 0, err
	}
	for _, e := range dir.Entries {
		if e.Mode.IsFile() {
			continue
		}
		p := path.Join("tasks", e.Name, "schedule")
		b, err := f.File(branch, p)
		if err != nil {
			return nil, 0, err
		}
		if b == nil {
			continue
		}
		if p == studiorepo.CheckInsFile {
			files[p] = nil
			runs++
			continue
		}
		sched, ds := studiorepo.ParseSchedule(p, b, false)
		if studiorepo.Errors(ds) > 0 || sched.Paused {
			continue // one that doesn't read doesn't run either
		}
		// A done task's schedule is over.
		if md, err := f.File(branch, path.Join("tasks", e.Name, "task.md")); err != nil {
			return nil, 0, err
		} else if t, _ := studiorepo.ParseTask("task.md", md); t.Status == store.TaskDone {
			continue
		}
		sched.Paused = true
		files[p] = studiorepo.FormatSchedule(sched, false)
		runs++
	}
	return files, runs, nil
}

// CopyLook is what a copy would set up.
type CopyLook struct {
	Name       string             `json:"name" doc:"The environment's name; a number follows when one here has it"`
	Teammates  []CopyLookTeammate `json:"teammates" nullable:"false"`
	Settings   bool               `json:"settings" doc:"The environment's settings are in the copy"`
	Whole      bool               `json:"whole" doc:"The copy says which agent and provider each teammate uses. One an older Studio made doesn't: they are to be chosen again"`
	Schedules  int                `json:"schedules" doc:"Schedules and check-ins that would run"`
	ChangedAt  time.Time          `json:"changedAt" doc:"When the newest commit in the copy was made"`
	Repository string             `json:"repository"`
}

// CopyLookTeammate is a teammate of a copy.
type CopyLookTeammate struct {
	Name       string `json:"name"`
	Avatar     string `json:"avatar,omitempty"`
	Repository bool   `json:"repository" doc:"Its repository is in the copy"`
	Memory     bool   `json:"memory" doc:"Its memory is in it"`
}

// SetUpEnvironment is an environment set up from a copy, and what is left to do.
type SetUpEnvironment struct {
	ImportedEnvironment
	Problems []string `json:"problems" nullable:"false" doc:"What of the copy didn't apply, and why"`
}

func (s *Server) registerCopySetup(api huma.API) {
	const base = "/api/environments/{env}/settings/repository/setup"
	tags := []string{"environments"}
	type lookIn struct {
		Env  string `path:"env" doc:"The environment whose forge the copy is on"`
		Body struct {
			ForgeID    string `json:"forgeId" doc:"One of the environment's forges"`
			Repository string `json:"repository" minLength:"1" maxLength:"800" doc:"The copy's path there, such as owner/repo"`
		}
	}
	type lookOut struct{ Body CopyLook }
	huma.Register(api, huma.Operation{
		OperationID: "lookAtRepositoryCopy", Method: http.MethodPost, Path: base + "/look", Tags: tags,
		Summary:     "What a copy of Studio repositories on a forge would set up",
		Description: "Reads the copy and changes nothing. Only on this computer.",
	}, func(ctx context.Context, in *lookIn) (*lookOut, error) {
		f, err := s.fetchCopy(ctx, in.Env, in.Body.ForgeID, in.Body.Repository)
		if err != nil {
			return nil, err
		}
		defer f.Close()
		c, whole, err := readCopySetup(f)
		if err != nil {
			return nil, err
		}
		if _, err := s.checkEnvironmentFile(c.Environment); err != nil {
			return nil, err
		}
		look := CopyLook{Name: c.Environment.Name, Settings: c.Settings, Whole: whole, ChangedAt: f.At, Repository: f.Where, Teammates: []CopyLookTeammate{}}
		avatars := map[string]string{}
		for _, tm := range c.Environment.Teammates {
			avatars[tm.Name] = tm.Avatar
		}
		for _, tm := range c.Teammates {
			if tm.Settings {
				_, n, err := pausedFiles(f, tm.Branch)
				if err != nil {
					return nil, apiError(err)
				}
				look.Schedules += n
			}
			look.Teammates = append(look.Teammates, CopyLookTeammate{Name: tm.Name, Avatar: avatars[tm.Name], Repository: tm.Branch != "", Memory: tm.Memory})
		}
		return &lookOut{look}, nil
	})

	type setUpIn struct {
		Env  string `path:"env" doc:"The environment whose forge the copy is on"`
		Body struct {
			ForgeID        string `json:"forgeId" doc:"One of the environment's forges"`
			Repository     string `json:"repository" minLength:"1" maxLength:"800" doc:"The copy's path there, such as owner/repo"`
			PauseSchedules bool   `json:"pauseSchedules,omitempty" doc:"Pause every schedule and turn check-ins off, while the Studio that made the copy still runs them"`
		}
	}
	type setUpOut struct{ Body SetUpEnvironment }
	huma.Register(api, huma.Operation{
		OperationID: "setUpFromRepositoryCopy", Method: http.MethodPost, Path: base, Tags: tags, DefaultStatus: http.StatusCreated,
		Summary: "Set an environment up from a copy of its Studio repositories",
		Description: "Makes a new environment with the copy's teammates, settings, tasks and memory, and the repositories with their history. The answer lists " +
			"what a copy never holds: keys, secret values and sign-ins. Nothing on the forge changes, and the new environment has no copy of its own yet. " +
			"Only on this computer.",
	}, func(ctx context.Context, in *setUpIn) (*setUpOut, error) {
		out, err := s.setUpFromCopy(ctx, in.Env, in.Body.ForgeID, in.Body.Repository, in.Body.PauseSchedules)
		if err != nil {
			return nil, err
		}
		return &setUpOut{out}, nil
	})
}

func (s *Server) fetchCopy(ctx context.Context, env, forge, repository string) (*gitreview.CopyFetch, error) {
	if s.Git == nil || s.EnvRepo == nil || s.SettingsRepo == nil || s.MemRepo == nil {
		return nil, huma.Error503ServiceUnavailable("this Studio keeps no repositories")
	}
	f, err := s.Git.FetchCopy(ctx, env, forge, repository)
	if err != nil {
		return nil, copyAPIError(err)
	}
	return f, nil
}

func (s *Server) setUpFromCopy(ctx context.Context, fromEnv, forge, repository string, pause bool) (SetUpEnvironment, error) {
	var out SetUpEnvironment
	f, err := s.fetchCopy(ctx, fromEnv, forge, repository)
	if err != nil {
		return out, err
	}
	defer f.Close()
	c, _, err := readCopySetup(f)
	if err != nil {
		return out, err
	}
	plan, err := s.checkEnvironmentFile(c.Environment)
	if err != nil {
		return out, err
	}
	ids := map[string]string{}
	for _, tm := range plan.teammates {
		ids[tm.Name] = tm.ID
	}
	settingsOf := map[string]bool{"": c.Settings} // by teammate ID, the environment's under ""
	for _, tm := range c.Teammates {
		if ids[tm.Name] == "" {
			return out, huma.Error422UnprocessableEntity(fmt.Sprintf("the copy's studio.json lists no teammate %q", tm.Name))
		}
		settingsOf[ids[tm.Name]] = tm.Settings
	}
	// The rules the repositories keep come from their files.
	plan.rules = slices.DeleteFunc(plan.rules, func(r store.Rule) bool { return settingsOf[r.TeammateID] && studiorepo.Kept(r, r.TeammateID) })

	// The user's request going away doesn't leave half an environment.
	ctx = context.WithoutCancel(ctx)
	env := store.Environment{ID: store.NewID()}
	made := false
	defer func() {
		if !made {
			if err := s.Git.RemoveStudioRepos(env.ID); err != nil {
				s.Log.Warn("a set-up that failed", "environment", env.ID, "err", err)
			}
		}
	}()
	if c.Settings {
		if err := f.Place(env.ID, "", gitreview.CopyEnvironmentBranch, nil, ""); err != nil {
			return out, apiError(err)
		}
	}
	if f.Setup != nil {
		if err := f.Place(env.ID, "", gitreview.CopySetupBranch, nil, ""); err != nil {
			return out, apiError(err)
		}
	}
	for _, tm := range c.Teammates {
		if tm.Branch == "" {
			continue
		}
		var files map[string][]byte
		if pause && tm.Settings {
			if files, _, err = pausedFiles(f, tm.Branch); err != nil {
				return out, apiError(err)
			}
		}
		if err := f.Place(env.ID, ids[tm.Name], tm.Branch, files, "Pause the schedules\n\nThe Studio this copy came from may still run them."); err != nil {
			return out, apiError(err)
		}
	}
	if env.Name, err = s.freeEnvironmentName(ctx, plan.name); err != nil {
		return out, err
	}
	if env, err = s.Store.ImportEnvironment(ctx, env, plan.providers, plan.teammates, plan.rules); err != nil {
		return out, apiError(err)
	}
	made = true

	out.ImportedEnvironment = ImportedEnvironment{Environment: env, ToAdd: plan.toAdd, Suggests: plan.suggests, Templates: plan.templates}
	out.Problems = []string{}
	// From here on the environment is there: what doesn't work is said, and Studio tries what
	// waits again with every later change and at its next start.
	problem := func(what string, err error) {
		if err != nil {
			s.Log.Warn("setting up from a copy", "environment", env.ID, "what", what, "err", err)
			out.Problems = append(out.Problems, what+": "+err.Error())
		}
	}
	for _, tm := range c.Teammates {
		if tm.Branch != "" {
			problem(tm.Name, s.adoptTeammate(ctx, env.ID, ids[tm.Name], tm))
		}
	}
	if c.Settings {
		if env, err := s.Store.SetEnvironmentSettingsStorage(ctx, env.ID, store.SettingsInRepository); err != nil {
			problem("The environment's settings", err)
		} else {
			applied, err := s.EnvRepo.Adopt(ctx, env)
			problem("The environment's settings", err)
			out.Environment = env
			s.addWaiting(f, applied, plan.providers, &out)
		}
	}
	if now, err := s.Store.Environment(ctx, env.ID); err == nil {
		out.Environment = now // the files set its level
	}
	s.GitDefault.Kick()
	return out, nil
}

// adoptTeammate turns the placed repository on and applies its files.
func (s *Server) adoptTeammate(ctx context.Context, env, id string, c copySetupTeammate) error {
	tm, err := s.Store.SetTeammateStudioRepo(ctx, env, id, true)
	if err != nil {
		return err
	}
	if c.Settings {
		if tm, err = s.Store.SetTeammateSettingsStorage(ctx, env, id, store.SettingsInRepository); err != nil {
			return err
		}
	}
	if c.Memory {
		if tm, err = s.Store.SetTeammateMemoryStorage(ctx, env, id, store.MemoryInRepository); err != nil {
			return err
		}
	}
	var errs []error
	if c.Settings {
		errs = append(errs, s.SettingsRepo.Adopt(ctx, tm))
	}
	if c.Memory {
		errs = append(errs, s.MemRepo.Adopt(ctx, tm))
	}
	return errors.Join(errs...)
}

// addWaiting adds to out what of the environment's files waits: forges and MCP servers to sign
// in to, and the rest as problems. The secrets are listed already.
func (s *Server) addWaiting(f *gitreview.CopyFetch, a store.SettingsApplied, providers []store.Provider, out *SetUpEnvironment) {
	for _, p := range a.Pending {
		switch slug := studiorepo.MCPSlugOf(p); {
		case slug != "":
			out.ToAdd = append(out.ToAdd, ToAdd{Kind: "mcp", Name: slug})
		case p == studiorepo.EnvForgesFile:
			b, err := f.File(gitreview.CopyEnvironmentBranch, p)
			if err != nil {
				s.Log.Warn("setting up from a copy: the forges", "err", err)
			}
			fs, _ := studiorepo.ParseEnvForges(b)
			for _, x := range fs.Forges {
				if x.Kind != gitreview.KindLocal {
					out.ToAdd = append(out.ToAdd, ToAdd{Kind: "forge", Name: x.Name, Hosts: []string{x.URL}})
				}
			}
		case p == studiorepo.EnvSecretsFile:
			b, err := f.File(gitreview.CopyEnvironmentBranch, p)
			if err != nil {
				s.Log.Warn("setting up from a copy: the secrets", "err", err)
			}
			ss, _ := studiorepo.ParseEnvSecrets(b)
			for _, x := range ss.Secrets {
				// A provider's key or login comes back with the provider, not as a secret.
				if i := slices.IndexFunc(providers, func(p store.Provider) bool { return x.Name == teammates.SecretName(p.Name, p.ID) }); i >= 0 {
					if k, ok := teammates.LookupKind(providers[i].Kind); ok && !k.APIKey {
						out.ToAdd = append(out.ToAdd, ToAdd{Kind: "providerLogin", Name: providers[i].Name, ProviderID: providers[i].ID})
					}
					continue
				}
				if !slices.ContainsFunc(out.ToAdd, func(t ToAdd) bool { return t.Kind == "secret" && t.Name == x.Name }) {
					out.ToAdd = append(out.ToAdd, ToAdd{Kind: "secret", Name: x.Name, Hosts: x.Hosts, Teammates: x.Teammates})
				}
			}
		default:
			why := ""
			for _, line := range strings.Split(a.Problem, "; ") {
				if rest, ok := strings.CutPrefix(line, p+": "); ok {
					why = rest
				}
			}
			out.Problems = append(out.Problems, p+": "+why)
		}
	}
}
