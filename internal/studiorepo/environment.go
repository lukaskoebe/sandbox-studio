package studiorepo

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	git "github.com/go-git/go-git/v5"
	"github.com/go-git/go-git/v5/plumbing"
)

// The environment's repository (docs/design/studio-repository.md#phase-5): the environment's
// settings as files the user owns. Only the user writes it, from Studio (an edit is their
// commit) or by pushing from the host; no computer can reach it. Its files hold what the
// environment's settings pages hold: the network's level and rules, the local network list,
// MCP servers and their tools, forges, secret names and their scopes, and the notifications
// elsewhere, the templates' build sources and the models' prices. Values of secrets never:
// Studio keeps them sealed.

// EnvSchemaVersion is the version of the environment repository's layout and formats.
const EnvSchemaVersion = 2

// Paths of the environment repository's files.
const (
	EnvNetworkFile      = "network/settings.yaml"
	EnvRulesFile        = "network/rules.yaml"
	EnvPrivateHostsFile = "network/private-hosts.yaml"
	EnvForgesFile       = "forges.yaml"
	EnvSecretsFile      = "secrets.yaml"
	EnvNotifyFile       = "notify.yaml"
	// EnvMCPDir holds a file per MCP server, mcp/<slug>.yaml.
	EnvMCPDir = "mcp/"
)

// EnvModules are the environment repository's modules, in the order their types match. Every
// file the user writes is gated: only the user's commits change it, and a commit that relaxes
// what Studio allows needs their passkey on a paired device (PlanFile says which).
var EnvModules = []Module{
	{Name: "repository", Types: []FileType{
		{Match: "README.md", Class: Generated, About: "what this repository is, its layout and rules"},
		{Match: "*/README.md", Class: Generated, About: "what goes in the folder"},
		{Match: ".studio/**", Class: Generated, About: "the schema version"},
	}},
	{Name: "network", Lands: true, Readme: map[string]Readme{"network": {Intro: "The environment's network: its level, its lasting rules and its local network list.", More: envNetworkReadme}},
		Types: []FileType{
			{Match: EnvNetworkFile, Class: Gated, About: "the level (locked, guarded, assisted, open), what happens to a request nothing answers (unknown: ask or deny), the tracker block and the curated entries turned off",
				What: "Network settings", Check: checkEnvFile, Operation: "setSecurityLevel"},
			{Match: EnvRulesFile, Class: Gated, About: "the environment's lasting allow and deny rules, for every computer",
				What: "Network rules", Check: checkEnvFile, Render: renderEnvRules, Operation: "createRule"},
			{Match: EnvPrivateHostsFile, Class: Gated, About: "the local network list (hosts on the LAN or behind a VPN) and the ports of this computer the environment reaches",
				What: "Local network", Check: checkEnvFile, Operation: "setPrivateHosts"},
		}},
	{Name: "mcp", Lands: true, Readme: map[string]Readme{"mcp": {Intro: "One file per MCP server, `mcp/<slug>.yaml`: how it is set up, which computers have it, and its tools' policies and notes.", More: envMCPReadme}},
		Types: []FileType{
			{Match: "mcp/*.yaml", Class: Gated, About: "an MCP server: what it is set up from, its fields (secret ones name a secret), its computers, and its tools' policies and notes",
				What: "MCP server", Check: checkEnvFile, Render: renderEnvMCP, Operation: "updateMCPServer"},
		}},
	{Name: "forges", Lands: true, Types: []FileType{
		{Match: EnvForgesFile, Class: Gated, About: "the git forges: name, kind and address; tokens and keys stay in Studio",
			What: "Git forges", Check: checkEnvFile, Operation: "createForge"},
	}},
	{Name: "secrets", Lands: true, Types: []FileType{
		{Match: EnvSecretsFile, Class: Gated, About: "the secrets' names, the hosts each may be sent to and whom each is for, and the lasting grants of credentials; never a value",
			What: "Secrets", Check: checkEnvFile, Operation: "updateSecret"},
	}},
	{Name: "notify", Lands: true, Types: []FileType{
		{Match: EnvNotifyFile, Class: Gated, About: "where Studio also tells you that something needs you: an MCP server's tool and its arguments",
			What: "Notifications", Check: checkEnvFile, Operation: "setNotifyElsewhere"},
	}},
	{Name: "templates", Lands: true, CheckPush: checkEnvTemplates,
		Readme: map[string]Readme{"templates": {Intro: "One folder per template, `templates/<name>/`: what its next build is made from.", More: envTemplatesReadme}},
		Types: []FileType{
			{Match: EnvTemplatesDir + "*/" + EnvTemplateSpec, Class: Gated, About: "a template's spec, as a build takes it: resources, tools, apt and setup",
				What: "Template", Check: checkEnvFile, Operation: "setTemplateSource"},
			{Match: EnvTemplatesDir + "*/" + EnvTemplateSetup, Class: Gated, About: "the template's setup script, when it is a file of its own instead of setup: in template.yaml",
				What: "Template", Check: checkEnvFile, Operation: "setTemplateSource"},
		}},
	{Name: "pricing", Lands: true, Types: []FileType{
		{Match: EnvPricingFile, Class: Gated, About: "the prices of the models Studio calls itself, in US dollars per million tokens",
			What: "Model prices", Check: checkEnvFile, Operation: "setModelPrices"},
	}},
}

// EnvLayout is the environment repository's file types, in order.
var EnvLayout = typesOf(EnvModules)

var envTypeModule = func() map[string]*Module {
	out := map[string]*Module{}
	for i := range EnvModules {
		for _, t := range EnvModules[i].Types {
			out[t.Match] = &EnvModules[i]
		}
	}
	return out
}()

// EnvTypeOf finds a path's file type in the environment repository.
func EnvTypeOf(p string) (FileType, bool) {
	for _, t := range EnvLayout {
		if Match(t.Match, p) {
			return t, true
		}
	}
	return FileType{}, false
}

// EnvModuleOf is the module of a path of the environment repository.
func EnvModuleOf(p string) (*Module, FileType, bool) {
	t, ok := EnvTypeOf(p)
	if !ok {
		return nil, FileType{}, false
	}
	return envTypeModule[t.Match], t, true
}

// EnvLands reports whether p is a file Studio applies when it changes on the environment's main.
func EnvLands(p string) bool {
	m, _, ok := EnvModuleOf(p)
	return ok && m.Lands
}

// MCPSlugOf is the server a file mcp/<slug>.yaml is of, or "".
func MCPSlugOf(p string) string {
	rest, ok := strings.CutPrefix(p, EnvMCPDir)
	if !ok || strings.Contains(rest, "/") {
		return ""
	}
	slug, ok := strings.CutSuffix(rest, ".yaml")
	if !ok || slug == "" {
		return ""
	}
	return slug
}

// envLayoutHint says what the environment repository takes instead of p.
func envLayoutHint(p string) string {
	if strings.HasPrefix(p, EnvTemplatesDir) {
		return "a template's folder, templates/<name>/, holds template.yaml and, when its setup script is a file of its own, setup.sh"
	}
	return "nothing in the environment's repository goes here; README.md has the layout"
}

// --- the copies in a teammate's repository --------------------------------------------------

// EnvCopy is the path in a teammate's repository of an environment file it may read, or "":
// an MCP server's file goes to tools/mcp/<slug>.yaml, the network's rules and settings to
// network/environment/. The local network list, forges, secrets and the notifications are the
// user's, not the teammate's.
func EnvCopy(p string) string {
	switch p {
	case EnvRulesFile:
		return "network/environment/rules.yaml"
	case EnvNetworkFile:
		return "network/environment/settings.yaml"
	}
	if slug := MCPSlugOf(p); slug != "" {
		return "tools/mcp/" + slug + ".yaml"
	}
	return ""
}

// EnvSource is the environment file a teammate's copy p comes from, for a copy a proposal may
// change (an MCP server's), or "".
func EnvSource(p string) string {
	rest, ok := strings.CutPrefix(p, "tools/mcp/")
	if !ok || strings.Contains(rest, "/") || !strings.HasSuffix(rest, ".yaml") || rest == ".yaml" {
		return ""
	}
	return EnvMCPDir + rest
}

// EnvCopyHeader opens a copy in a teammate's repository: where it comes from, and how to propose
// a change. The copy below it is the environment's file as it is; of an MCP server's, its title
// and tools (EnvMCPCopy).
func EnvCopyHeader(src string) string {
	if EnvSource(EnvCopy(src)) != "" {
		return "# Studio copies the title and tools of the environment's " + src + ". Add a signed comment\n" +
			"# beside a tool (# note (<your name>, <yyyy-mm-dd>): …), which stays yours; to change a tool's\n" +
			"# policy, commit the change on a branch propose/<name>, and the user decides.\n"
	}
	return "# Studio copies this file from the environment's " + src + ": it applies to your computers.\n"
}

// --- generated files ------------------------------------------------------------------------

// EnvFiles are the files Studio generates for the environment repository, by path.
func EnvFiles(env string) map[string][]byte {
	files := map[string][]byte{
		"README.md": []byte(envRootReadme(env)),
		".studio/schema.yaml": []byte(fmt.Sprintf("# Written by Studio: the version of this repository's layout and formats.\n"+
			"environment-layout: %d\n", EnvSchemaVersion)),
	}
	for _, m := range EnvModules {
		for dir := range m.Readme {
			files[dir+"/README.md"] = []byte(envDirReadme(dir))
		}
	}
	return files
}

func envRootReadme(env string) string {
	var b strings.Builder
	fmt.Fprintf(&b, "# %s: the environment's settings\n\n", env)
	b.WriteString(`This repository holds the environment's settings as files. Studio runs what main says: each
change that lands is applied, and Studio's settings pages show and change the same things,
an edit there being your commit here. Only you write it: from Studio, or by pushing from this
computer (Settings → Environment → Settings in a repository shows the clone command). No
computer of the environment can read it or push to it; the files a teammate may read are
copied into its own repository, with the commit they came from.

Studio writes this file and every README.md.

## Where things go

| Path | What |
|---|---|
`)
	for _, t := range EnvLayout {
		if t.Class == Generated {
			continue
		}
		fmt.Fprintf(&b, "| `%s` | %s |\n", t.Match, t.About)
	}
	b.WriteString(`
Secret values, provider keys, forge tokens and passkeys never go here: Studio keeps them sealed,
and a push with one is refused. Remote access, passkeys and web sessions aren't the
environment's settings: Studio keeps them. A template here is what its next build is made of:
a change marks it as needing a build, which you start in Studio.

## Pushing

- A push is checked first; the answer lists what it would change in Studio (the plan), or the
  problems, as ` + "`remote:`" + ` lines. Main moves only with no problems, and Studio applies it then.
- A change Studio can't apply (a secret whose value isn't in Studio yet, a server that doesn't
  answer) is said in the answer and under Settings, and tried again with every later change.
- Studio commits here too, for your edits in Studio: ` + "`git pull --rebase`" + ` before you push.
- No branch is ever force-pushed or deleted.
`)
	return b.String()
}

func envDirReadme(dir string) string {
	var b strings.Builder
	var r Readme
	for _, m := range EnvModules {
		if x, ok := m.Readme[dir]; ok {
			r = x
		}
	}
	fmt.Fprintf(&b, "# %s/\n\nStudio writes this file. %s\n\n", dir, r.Intro)
	for _, t := range EnvLayout {
		if strings.HasPrefix(t.Match, dir+"/") && t.Match != "*/README.md" {
			fmt.Fprintf(&b, "- `%s`: %s.\n", t.Match, t.About)
		}
	}
	if r.More != "" {
		b.WriteString("\n" + r.More)
	}
	return b.String()
}

const envNetworkReadme = "## Example\n\n" +
	"```yaml\n# network/settings.yaml\nlevel: guarded\nunknown: ask\nblock-trackers: true\n```\n\n" +
	"```yaml\n# network/rules.yaml\nrules:\n  - host: api.example.com\n    ports: [443]\n  - host: '*.ads.example.com'\n    action: deny\n```\n\n" +
	"Rules for one teammate live in its own repository (network/rules.yaml there); rules for a time, for one\n" +
	"computer, the reviewer's, and proxy and Caddy rules stay in Studio's network settings.\n"

const envMCPReadme = "## Example\n\n" +
	"```yaml\ntitle: Tickets\nsource: custom\ntarget: remote:0\nserver:\n  name: example/tickets\n  remotes:\n" +
	"    - type: streamable-http\n      url: https://tickets.example.com/mcp\n      headers:\n" +
	"        - name: Authorization\n          isSecret: true\nsecrets:\n  Authorization: TICKETS_TOKEN\ncomputers: all\n" +
	"tools:\n  create_ticket:\n    policy: review\n    note: always create tickets in English\n```\n\n" +
	"A secret field names a secret of secrets.yaml, never its value. A tool not listed keeps the policy it\n" +
	"was pinned with: allowed when the server marks it read-only, at review otherwise.\n\n" +
	"A setting the server.json doesn't declare is listed under `extras` (`- env: LOG_LEVEL`, or\n" +
	"`- header: X-Org`, with `secret: true` for a secret), and its value stands under `fields` or `secrets`\n" +
	"as `env:LOG_LEVEL` or `header:X-Org`. A program that runs beside a package's is under `companions`:\n\n" +
	"```yaml\ncompanions:\n  - name: index\n    program: example-indexer\n    args: [--port, \"9200\"]\n    ready-port: 9200\n```\n"

// InitEnvironment creates the environment's bare repository at dir with Studio's first commit,
// unless it has one.
func InitEnvironment(dir, env string, now time.Time) (*git.Repository, error) {
	if r, err := git.PlainOpen(dir); err == nil {
		return r, nil
	} else if !errors.Is(err, git.ErrRepositoryNotExists) {
		return nil, err
	}
	if err := os.MkdirAll(filepath.Dir(dir), 0o700); err != nil {
		return nil, err
	}
	tmp, err := os.MkdirTemp(filepath.Dir(dir), ".init-*")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(tmp)
	r, err := git.PlainInit(tmp, true)
	if err != nil {
		return nil, err
	}
	if err := r.Storer.SetReference(plumbing.NewSymbolicReference(plumbing.HEAD, plumbing.NewBranchReferenceName(Branch))); err != nil {
		return nil, err
	}
	sig := Studio
	sig.When = now
	h, err := CommitFiles(r.Storer, plumbing.ZeroHash, EnvFiles(env), sig, "Start the environment's repository")
	if err != nil {
		return nil, err
	}
	if err := r.Storer.SetReference(plumbing.NewHashReference(plumbing.NewBranchReferenceName(Branch), h)); err != nil {
		return nil, err
	}
	if err := os.Rename(tmp, dir); err != nil {
		return nil, err
	}
	return git.PlainOpen(dir)
}

// UpgradeEnvironment brings the files Studio generates in the environment's repository to what
// this Studio writes, in one commit as Studio; zero when main has them.
func UpgradeEnvironment(repo *git.Repository, env string, now time.Time) (plumbing.Hash, error) {
	name := plumbing.NewBranchReferenceName(Branch)
	ref, err := repo.Reference(name, false)
	if err != nil {
		return plumbing.ZeroHash, err
	}
	tip, err := repo.CommitObject(ref.Hash())
	if err != nil {
		return plumbing.ZeroHash, err
	}
	tree, err := tip.Tree()
	if err != nil {
		return plumbing.ZeroHash, err
	}
	changes := map[string][]byte{}
	var paths []string
	for p, content := range EnvFiles(env) {
		if e, err := tree.FindEntry(p); err == nil && e.Hash == plumbing.ComputeHash(plumbing.BlobObject, content) {
			continue
		}
		changes[p] = content
		paths = append(paths, p)
	}
	if len(changes) == 0 {
		return plumbing.ZeroHash, nil
	}
	sort.Strings(paths)
	sig := Studio
	sig.When = now
	h, err := CommitFiles(repo.Storer, tip.Hash, changes, sig, "Update the files Studio writes\n\n"+strings.Join(paths, ", "))
	if err != nil {
		return plumbing.ZeroHash, err
	}
	if err := repo.Storer.CheckAndSetReference(plumbing.NewHashReference(name, h), ref); err != nil {
		return plumbing.ZeroHash, err
	}
	return h, nil
}
