package api

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"slices"
	"strings"

	"github.com/danielgtaylor/huma/v2"

	"github.com/lukaskoebe/sandbox-studio/internal/agentmem"
	"github.com/lukaskoebe/sandbox-studio/internal/store"
	"github.com/lukaskoebe/sandbox-studio/internal/studiorepo"
	"github.com/lukaskoebe/sandbox-studio/internal/templatespec"
)

// Template sources and model prices: what templates/<name>/ and pricing.yaml of an environment's
// repository hold (docs/design/studio-repository.md#phase-5), and their settings pages' routes.
// A template source is what the template's next build is made of: changing it, here or in its
// file, marks it as needing a build, which the user starts (buildTemplateSource). A model's
// price takes the place of Studio's own for the cost of its model calls (agentmem.Priced).

// Statuses of a template source.
const (
	SourceBuilt      = "built"
	SourceBuilding   = "building"
	SourceNeedsBuild = "needs-build"
	SourceInvalid    = "invalid"
)

// TemplateSourceView is a template source and whether it needs a build.
type TemplateSourceView struct {
	Name  string `json:"name"`
	Spec  string `json:"spec" doc:"template.yaml as written"`
	Setup string `json:"setup,omitempty" doc:"The setup script, when it is a file of its own (setup.sh)"`
	// Source is what a build of it submits: Spec, with Setup as its setup when it has one.
	Source string `json:"source,omitempty" doc:"The build source: the spec, with setup.sh as its setup; empty when they don't make one"`
	Stack  string `json:"stack,omitempty" doc:"Its tool pins, such as node-22+python-3.13"`
	Status string `json:"status" enum:"built,building,needs-build,invalid" doc:"built: a ready template on the current base image is made of it; building: a build of it runs; needs-build: neither, as after a change; invalid: it makes no build source (Problem says why)"`
	// TemplateID is the ready template made of it, when Status is built.
	TemplateID string `json:"templateId,omitempty"`
	Problem    string `json:"problem,omitempty"`
}

// templateSourceViews are the environment's template sources with their status, worked out
// from the templates and builds of the same canonical spec.
func (s *Server) templateSourceViews(ctx context.Context, env string) ([]TemplateSourceView, error) {
	srcs, err := s.Store.TemplateSources(ctx, env)
	if err != nil {
		return nil, err
	}
	templates, err := s.Store.Templates(ctx, env)
	if err != nil {
		return nil, err
	}
	jobs, err := s.Store.BuildJobs(ctx, env, maxBuildJobsLimit)
	if err != nil {
		return nil, err
	}
	out := make([]TemplateSourceView, 0, len(srcs))
	for _, src := range srcs {
		v := TemplateSourceView{Name: src.Name, Spec: src.Spec, Setup: src.Setup, Status: SourceInvalid}
		source, canonical, spec, err := composeTemplateSource(src)
		if err != nil {
			v.Problem = problemText(err)
			out = append(out, v)
			continue
		}
		v.Source, v.Stack, v.Status = string(source), templatespec.Stack(spec), SourceNeedsBuild
		for _, t := range templates {
			if t.State == store.TemplateStateReady && t.Spec == string(canonical) && (s.Sandboxes == nil || !s.Sandboxes.BaseOutdated(t.BaseRef)) {
				v.Status, v.TemplateID = SourceBuilt, t.ID
			}
		}
		if v.Status != SourceBuilt {
			for _, j := range jobs {
				if j.Spec == string(canonical) && !slices.Contains([]string{"ready", "failed", "cancelled"}, j.Status) {
					v.Status = SourceBuilding
				}
			}
		}
		out = append(out, v)
	}
	return out, nil
}

// composeTemplateSource is a template source's build source, its canonical spec and the spec.
func composeTemplateSource(src store.TemplateSource) ([]byte, []byte, templatespec.Spec, error) {
	if src.Spec == "" {
		return nil, nil, templatespec.Spec{}, errors.New("setup.sh has no template.yaml beside it")
	}
	source, err := templatespec.Source([]byte(src.Spec), []byte(src.Setup))
	if err != nil {
		return nil, nil, templatespec.Spec{}, err
	}
	spec, err := templatespec.ParseYAML(source)
	if err != nil {
		return nil, nil, spec, err
	}
	canonical, err := templatespec.CanonicalJSON(spec)
	return source, canonical, spec, err
}

// ModelPricesView is the environment's model prices.
type ModelPricesView struct {
	Currency string             `json:"currency" enum:"USD" doc:"The currency of the prices: Studio counts costs in US dollars"`
	Prices   []store.ModelPrice `json:"prices" doc:"By model, in US dollars per million tokens"`
	Models   []string           `json:"models" doc:"The models of the environment's providers a price of its own applies to; a price for another model changes nothing"`
}

func (s *Server) modelPricesView(ctx context.Context, env string) (ModelPricesView, error) {
	prices, err := s.Store.ModelPrices(ctx, env)
	if err != nil {
		return ModelPricesView{}, err
	}
	models, err := agentmem.PricedModels(ctx, s.Store, env)
	if err != nil {
		return ModelPricesView{}, err
	}
	return ModelPricesView{Currency: studiorepo.PricingCurrency, Prices: prices, Models: slices.Sorted(maps.Keys(models))}, nil
}

func (s *Server) registerTemplateSources(api huma.API) {
	tags := []string{"templates"}
	huma.Register(api, huma.Operation{
		OperationID: "listTemplateSources", Method: http.MethodGet, Path: "/api/environments/{env}/template-sources", Tags: tags,
		Summary:     "The environment's template sources",
		Description: "Named build sources of templates, and whether each needs a build: a change of one, here or in templates/<name>/ of the environment's repository, marks it so until a build of it is ready on the current base image.",
	}, func(ctx context.Context, in *envPath) (*struct{ Body []TemplateSourceView }, error) {
		if err := s.checkEnvironment(ctx, in.Env); err != nil {
			return nil, err
		}
		out, err := s.templateSourceViews(ctx, in.Env)
		return &struct{ Body []TemplateSourceView }{out}, apiError(err)
	})

	type nameIn struct {
		Env  string `path:"env" doc:"Environment ID"`
		Name string `path:"name" minLength:"1" maxLength:"40" doc:"The template's name: lower-case letters, digits and dashes"`
	}
	type setIn struct {
		Env  string `path:"env" doc:"Environment ID"`
		Name string `path:"name" minLength:"1" maxLength:"40" doc:"The template's name: lower-case letters, digits and dashes"`
		New  bool   `query:"new" doc:"Make a new template only: 409 when there is one of the name"`
		Body struct {
			Spec string `json:"spec" minLength:"1" maxLength:"65536" doc:"The template's spec in YAML, as a build takes it (template.yaml)"`
		}
	}
	huma.Register(api, huma.Operation{
		OperationID: "setTemplateSource", Method: http.MethodPut, Path: "/api/environments/{env}/template-sources/{name}", Tags: tags,
		Summary:     "Keep a template's spec under a name",
		Description: "Makes or changes a template source. Nothing is built: the source needs a build, which buildTemplateSource starts. A source whose setup script is a file of its own (setup.sh) keeps it, and its spec then has no setup of its own. A spec with credential-shaped text is refused, as the environment's repository would refuse it.",
	}, func(ctx context.Context, in *setIn) (*struct{ Body TemplateSourceView }, error) {
		if err := s.checkEnvironment(ctx, in.Env); err != nil {
			return nil, err
		}
		if !studiorepo.TemplateName(in.Name) {
			return nil, huma.Error422UnprocessableEntity("a template's name is lower-case letters, digits and dashes, at most 40, starting with a letter or a digit")
		}
		cur, err := s.Store.TemplateSource(ctx, in.Env, in.Name)
		if err != nil && !errors.Is(err, store.ErrNotFound) {
			return nil, apiError(err)
		}
		if _, err := templatespec.Source([]byte(in.Body.Spec), []byte(cur.Setup)); err != nil {
			return nil, huma.Error422UnprocessableEntity("the template spec is invalid: " + problemText(err))
		}
		// Kept in the database too, so that the spec can always move into the repository.
		if ds := studiorepo.CheckSecretText(studiorepo.TemplatePath(in.Name, studiorepo.EnvTemplateSpec), []byte(in.Body.Spec)); len(ds) > 0 {
			return nil, huma.Error422UnprocessableEntity(ds[0].String())
		}
		switch err := s.Store.PutTemplateSpec(ctx, in.Env, in.Name, in.Body.Spec, in.New); {
		case errors.Is(err, store.ErrTemplateLimit):
			return nil, huma.Error422UnprocessableEntity(err.Error())
		case errors.Is(err, store.ErrConflict):
			return nil, huma.Error409Conflict(fmt.Sprintf("there is a template named %s already: open it to change it, or keep this one under another name", in.Name))
		case err != nil:
			return nil, apiError(err)
		}
		v, err := s.templateSourceView(ctx, in.Env, in.Name)
		return &struct{ Body TemplateSourceView }{v}, err
	})

	huma.Register(api, huma.Operation{
		OperationID: "deleteTemplateSource", Method: http.MethodDelete, Path: "/api/environments/{env}/template-sources/{name}", Tags: tags,
		Summary:     "Forget a template source",
		Description: "Takes the template source away, spec and setup script. The templates built from it, and computers made from them, stay.",
	}, func(ctx context.Context, in *nameIn) (*struct{}, error) {
		if err := s.checkEnvironment(ctx, in.Env); err != nil {
			return nil, err
		}
		return nil, apiError(s.Store.DeleteTemplateSource(ctx, in.Env, in.Name))
	})

	huma.Register(api, huma.Operation{
		OperationID: "buildTemplateSource", Method: http.MethodPost, Path: "/api/environments/{env}/template-sources/{name}/build", Tags: []string{"templates", "builds"},
		DefaultStatus: http.StatusAccepted,
		Summary:       "Build a template source",
		Description:   "Submits a build of the source, its setup.sh as its setup, as submitBuildJob does.",
	}, func(ctx context.Context, in *nameIn) (*struct{ Body BuildJobView }, error) {
		if err := s.checkBuildEnvironment(ctx, in.Env); err != nil {
			return nil, err
		}
		src, err := s.Store.TemplateSource(ctx, in.Env, in.Name)
		if err != nil {
			return nil, apiError(err)
		}
		if err := s.templateApplied(ctx, in.Env, in.Name); err != nil {
			return nil, err
		}
		source, _, _, err := composeTemplateSource(src)
		if err != nil {
			return nil, huma.Error422UnprocessableEntity("the template source makes no build: " + problemText(err))
		}
		if s.Builds == nil {
			return nil, huma.Error503ServiceUnavailable("template builds are unavailable")
		}
		job, _, err := s.Builds.Submit(ctx, in.Env, string(source))
		if err != nil {
			return nil, buildOperationError(err)
		}
		names, err := s.Store.TemplateNames(ctx, in.Env)
		if err != nil {
			return nil, buildOperationError(err)
		}
		return &struct{ Body BuildJobView }{publicBuildJob(job, names)}, nil
	})

	huma.Register(api, huma.Operation{
		OperationID: "listModelPrices", Method: http.MethodGet, Path: "/api/environments/{env}/model-prices", Tags: []string{"providers"},
		Summary:     "The environment's model prices",
		Description: "Prices of models for Studio's own model calls (memory, the network reviewer, Lead), in US dollars per million tokens. A model listed takes its price instead of Studio's own.",
	}, func(ctx context.Context, in *envPath) (*struct{ Body ModelPricesView }, error) {
		if err := s.checkEnvironment(ctx, in.Env); err != nil {
			return nil, err
		}
		v, err := s.modelPricesView(ctx, in.Env)
		return &struct{ Body ModelPricesView }{v}, apiError(err)
	})

	type pricesIn struct {
		Env  string `path:"env" doc:"Environment ID"`
		Body struct {
			Prices []store.ModelPrice `json:"prices" maxItems:"200" doc:"Every model's price: a model left out has none of its own"`
		}
	}
	huma.Register(api, huma.Operation{
		OperationID: "setModelPrices", Method: http.MethodPut, Path: "/api/environments/{env}/model-prices", Tags: []string{"providers"},
		Summary:     "Set the environment's model prices",
		Description: "Replaces the environment's model prices, in US dollars per million tokens, from 0.01 to 1000. A subscription's calls stay capped by number.",
	}, func(ctx context.Context, in *pricesIn) (*struct{ Body ModelPricesView }, error) {
		if err := s.checkEnvironment(ctx, in.Env); err != nil {
			return nil, err
		}
		want := map[string]store.ModelPrice{}
		for _, p := range in.Body.Prices {
			p.Model = strings.TrimSpace(p.Model)
			switch {
			case !studiorepo.ModelName(p.Model):
				return nil, huma.Error422UnprocessableEntity(fmt.Sprintf("model %q: a model's ID, at most 128 characters without spaces", p.Model))
			case !studiorepo.ValidPrice(p.Input) || !studiorepo.ValidPrice(p.Output):
				return nil, huma.Error422UnprocessableEntity(fmt.Sprintf("model %s: prices are US dollars per million tokens, at least %g and at most %g", p.Model, studiorepo.MinPrice, studiorepo.MaxPrice))
			}
			if _, dup := want[p.Model]; dup {
				return nil, huma.Error422UnprocessableEntity("model " + p.Model + " has two prices")
			}
			want[p.Model] = p
		}
		cur, err := s.Store.ModelPrices(ctx, in.Env)
		if err != nil {
			return nil, apiError(err)
		}
		var remove []string
		for _, p := range cur {
			if _, ok := want[p.Model]; !ok {
				remove = append(remove, p.Model)
			}
		}
		set := slices.Collect(maps.Values(want))
		if err := s.Store.SetModelPrices(ctx, in.Env, set, remove); err != nil {
			return nil, apiError(err)
		}
		v, err := s.modelPricesView(ctx, in.Env)
		return &struct{ Body ModelPricesView }{v}, apiError(err)
	})
}

// templateApplied refuses a build of a template whose files on the repository's main didn't
// apply: the source in the database is not what main says, and building it would build neither
// what the user pushed nor what they see in the files.
func (s *Server) templateApplied(ctx context.Context, env, name string) error {
	e, err := s.Store.Environment(ctx, env)
	if err != nil {
		return apiError(err)
	}
	if e.SettingsStorage != store.SettingsInRepository {
		return nil
	}
	applied, err := s.Store.SettingsAppliedOf(ctx, env, "")
	if err != nil {
		return apiError(err)
	}
	dir := studiorepo.TemplatePath(name, "")
	for _, p := range applied.Pending {
		if strings.HasPrefix(p, dir) {
			msg := p + " changed on the repository's main but didn't apply"
			if applied.Problem != "" {
				msg += " (" + applied.Problem + ")"
			}
			return huma.Error409Conflict(msg + "; fix it there first, and build once it applies")
		}
	}
	return nil
}

func (s *Server) templateSourceView(ctx context.Context, env, name string) (TemplateSourceView, error) {
	views, err := s.templateSourceViews(ctx, env)
	if err != nil {
		return TemplateSourceView{}, apiError(err)
	}
	for _, v := range views {
		if v.Name == name {
			return v, nil
		}
	}
	return TemplateSourceView{}, huma.Error404NotFound("no template source " + name)
}

// --- as files ---------------------------------------------------------------------------------

// exportTemplatesAndPrices adds templates/<name>/ and pricing.yaml to an export: each source's
// spec and setup script as written, and the prices.
func (f EnvFiles) exportTemplatesAndPrices(ctx context.Context, env string, out map[string][]byte) error {
	srcs, err := f.S.Store.TemplateSources(ctx, env)
	if err != nil {
		return err
	}
	for _, t := range srcs {
		if t.Spec != "" {
			out[studiorepo.TemplatePath(t.Name, studiorepo.EnvTemplateSpec)] = []byte(t.Spec)
		}
		if t.Setup != "" {
			out[studiorepo.TemplatePath(t.Name, studiorepo.EnvTemplateSetup)] = []byte(t.Setup)
		}
	}
	prices, err := f.S.Store.ModelPrices(ctx, env)
	if err != nil {
		return err
	}
	pr := studiorepo.EnvPricing{Currency: studiorepo.PricingCurrency, Models: map[string]studiorepo.EnvPrice{}}
	for _, p := range prices {
		pr.Models[p.Model] = studiorepo.EnvPrice{Input: p.Input, Output: p.Output}
	}
	out[studiorepo.EnvPricingFile] = studiorepo.FormatEnv(studiorepo.EnvPricingFile, pr)
	return nil
}

// applyTemplate applies a change of a template's file: the spec or setup script of that
// template alone, as the file now has it. A removed file takes that part away; the source goes
// with its last part. Nothing is built.
func (f EnvFiles) applyTemplate(ctx context.Context, env, p string, newB []byte) error {
	name, file := studiorepo.TemplateFile(p)
	if !studiorepo.TemplateName(name) {
		return fmt.Errorf("%s is not a template's file", p)
	}
	set := f.S.Store.SetTemplateSpec
	if file == studiorepo.EnvTemplateSetup {
		set = f.S.Store.SetTemplateSetup
	}
	return set(ctx, env, name, string(newB))
}

// applyPricing applies a change of pricing.yaml: the prices it adds or changes are set, those it
// takes away go. A model's price the file never had stays.
func (f EnvFiles) applyPricing(ctx context.Context, env string, oldB, newB []byte) error {
	var o, n studiorepo.EnvPricing
	if oldB != nil {
		o, _ = studiorepo.ParseEnvPricing(oldB)
	}
	if newB != nil {
		n, _ = studiorepo.ParseEnvPricing(newB)
	}
	var set []store.ModelPrice
	var remove []string
	for _, m := range slices.Sorted(maps.Keys(n.Models)) {
		if was, had := o.Models[m]; !had || was != n.Models[m] {
			set = append(set, store.ModelPrice{Model: m, Input: n.Models[m].Input, Output: n.Models[m].Output})
		}
	}
	for _, m := range slices.Sorted(maps.Keys(o.Models)) {
		if _, ok := n.Models[m]; !ok {
			remove = append(remove, m)
		}
	}
	if len(set) == 0 && len(remove) == 0 {
		return nil
	}
	return f.S.Store.SetModelPrices(ctx, env, set, remove)
}
