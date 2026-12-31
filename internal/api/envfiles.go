package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/lukaskoebe/sandbox-studio/internal/events"
	"github.com/lukaskoebe/sandbox-studio/internal/gitreview"
	"github.com/lukaskoebe/sandbox-studio/internal/mcp"
	"github.com/lukaskoebe/sandbox-studio/internal/notify"
	"github.com/lukaskoebe/sandbox-studio/internal/policy"
	"github.com/lukaskoebe/sandbox-studio/internal/secrets"
	"github.com/lukaskoebe/sandbox-studio/internal/store"
	"github.com/lukaskoebe/sandbox-studio/internal/studiorepo"
)

// EnvFiles writes an environment's settings as the files of its repository and applies a
// file's change to them (internal/envrepo's Files), through the checks and side effects of
// the settings pages' own routes.
type EnvFiles struct{ S *Server }

// Export is the environment's settings as files, by path.
func (f EnvFiles) Export(ctx context.Context, env string) (map[string][]byte, error) {
	s := f.S
	e, err := s.Store.Environment(ctx, env)
	if err != nil {
		return nil, err
	}
	out := map[string][]byte{}
	out[studiorepo.EnvNetworkFile] = studiorepo.FormatEnv(studiorepo.EnvNetworkFile, studiorepo.EnvNetwork{
		Level: e.SecurityLevel, Unknown: orDefault(e.Unknown, store.UnknownAsk), BlockTrackers: e.BlockTrackers, CuratedOff: sortedCopy(e.CuratedOff)})

	rules, err := s.Store.Rules(ctx, env)
	if err != nil {
		return nil, err
	}
	var kept []studiorepo.Rule
	for _, r := range rules {
		if studiorepo.Kept(r, "") {
			kept = append(kept, studiorepo.RuleOf(r))
		}
	}
	out[studiorepo.EnvRulesFile] = studiorepo.FormatEnvRules(kept)

	hosts, err := s.Store.PrivateHosts(ctx, env)
	if err != nil {
		return nil, err
	}
	ports, err := s.Store.HostPorts(ctx, env)
	if err != nil {
		return nil, err
	}
	ph := studiorepo.EnvPrivateHosts{Hosts: []studiorepo.EnvPrivateHost{}, HostPorts: sortedCopy(ports)}
	if ph.HostPorts == nil {
		ph.HostPorts = []int{}
	}
	for _, h := range hosts {
		ph.Hosts = append(ph.Hosts, studiorepo.EnvPrivateHost{Host: h.Host, Ports: h.Ports})
	}
	out[studiorepo.EnvPrivateHostsFile] = studiorepo.FormatEnv(studiorepo.EnvPrivateHostsFile, ph)

	names, err := f.names(ctx, env)
	if err != nil {
		return nil, err
	}
	servers, err := s.Store.MCPServers(ctx, env)
	if err != nil {
		return nil, err
	}
	for _, m := range servers {
		v, err := f.exportMCP(ctx, m, names)
		if err != nil {
			return nil, err
		}
		p := studiorepo.EnvMCPDir + m.Slug + ".yaml"
		out[p] = studiorepo.FormatEnv(p, v)
	}

	forges, err := s.Store.Forges(ctx, env)
	if err != nil {
		return nil, err
	}
	fs := studiorepo.EnvForges{Forges: []studiorepo.EnvForge{}}
	for _, fg := range forges {
		fs.Forges = append(fs.Forges, studiorepo.EnvForge{Name: fg.Name, Kind: fg.Kind, URL: fg.BaseURL, Username: fg.Username, Auth: fg.Auth,
			APIKind: fg.APIKind, APIURL: fg.APIURL})
	}
	out[studiorepo.EnvForgesFile] = studiorepo.FormatEnv(studiorepo.EnvForgesFile, fs)

	ss := studiorepo.EnvSecrets{Secrets: []studiorepo.EnvSecret{}}
	list, err := s.Store.Secrets(ctx, env)
	if err != nil {
		return nil, err
	}
	for _, sec := range list {
		if !keptSecret(sec) {
			continue
		}
		es := studiorepo.EnvSecret{Name: sec.Name, Hosts: sec.Hosts, Kind: sec.Kind, Note: sec.Note}
		for _, id := range sec.TeammateIDs {
			es.Teammates = append(es.Teammates, names.teammate[id])
		}
		ss.Secrets = append(ss.Secrets, es)
	}
	grants, err := s.Store.CredentialGrants(ctx, env)
	if err != nil {
		return nil, err
	}
	for _, g := range grants {
		if g.SandboxID != "" || g.ExpiresAt != nil || g.TeammateID == "" || names.secret[g.SecretID] == "" || names.teammate[g.TeammateID] == "" {
			continue
		}
		ss.Grants = append(ss.Grants, studiorepo.EnvGrant{Secret: names.secret[g.SecretID], Teammate: names.teammate[g.TeammateID]})
	}
	slices.SortFunc(ss.Grants, func(a, b studiorepo.EnvGrant) int {
		return strings.Compare(a.Secret+"\x00"+a.Teammate, b.Secret+"\x00"+b.Teammate)
	})
	out[studiorepo.EnvSecretsFile] = studiorepo.FormatEnv(studiorepo.EnvSecretsFile, ss)

	if s.Notify != nil {
		st, err := s.Notify.Settings(ctx, env)
		if err != nil {
			return nil, err
		}
		n := studiorepo.EnvNotify{Tool: st.Tool, What: st.What}
		if st.On() {
			if m, err := s.Store.MCPServer(ctx, env, st.MCPID); err == nil {
				n.Server = m.Slug
			}
			if len(st.Arguments) > 0 {
				_ = json.Unmarshal(st.Arguments, &n.Arguments)
			}
		} else {
			n.Tool = ""
		}
		out[studiorepo.EnvNotifyFile] = studiorepo.FormatEnv(studiorepo.EnvNotifyFile, n)
	}
	if err := f.exportTemplatesAndPrices(ctx, env, out); err != nil {
		return nil, err
	}
	return out, nil
}

// keptSecret reports whether secrets.yaml keeps the secret: the environment's and its
// teammates' secrets agents use, not those Studio keeps for itself (a forge's token, an MCP
// server's field it set up), a computer's own or a browser login.
func keptSecret(sec store.Secret) bool {
	return !sec.StudioOnly && sec.SandboxID == "" && !sec.BrowserOnly
}

// envNames are the names the files use for IDs.
type envNames struct {
	teammate, teammateID map[string]string // by ID; by name
	sandbox, sandboxID   map[string]string
	secret               map[string]string
	// mcpSecret and mcpSecretID are the secrets an MCP server's file may name for a field: the
	// environment's own, for everyone. Studio's own (a forge's token), a computer's, a browser
	// login and a secret only some teammates see stay Studio's: a file naming one would hand it
	// to a server every computer may use.
	mcpSecret, mcpSecretID map[string]string
}

func (f EnvFiles) names(ctx context.Context, env string) (envNames, error) {
	s := f.S
	n := envNames{teammate: map[string]string{}, teammateID: map[string]string{}, sandbox: map[string]string{}, sandboxID: map[string]string{},
		secret: map[string]string{}, mcpSecret: map[string]string{}, mcpSecretID: map[string]string{}}
	tms, err := s.Store.Teammates(ctx, env)
	if err != nil {
		return n, err
	}
	for _, tm := range tms {
		n.teammate[tm.ID], n.teammateID[tm.Name] = tm.Name, tm.ID
	}
	sbs, err := s.Store.Sandboxes(ctx, env)
	if err != nil {
		return n, err
	}
	for _, sb := range sbs {
		n.sandbox[sb.ID], n.sandboxID[sb.Name] = sb.Name, sb.ID
	}
	list, err := s.Store.Secrets(ctx, env)
	if err != nil {
		return n, err
	}
	for _, sec := range list {
		if sec.SandboxID == "" {
			n.secret[sec.ID] = sec.Name
		}
		if keptSecret(sec) && len(sec.TeammateIDs) == 0 {
			n.mcpSecret[sec.ID], n.mcpSecretID[sec.Name] = sec.Name, sec.ID
		}
	}
	return n, nil
}

func (f EnvFiles) exportMCP(ctx context.Context, m store.MCPServer, names envNames) (studiorepo.EnvMCP, error) {
	v := studiorepo.EnvMCP{Title: m.Title, Source: m.Source, Target: m.Target, Fields: m.FieldValues, Placeholders: m.PlaceholderHosts,
		Off: m.Status == store.MCPOff, Scripting: m.Scripting, StopIdle: m.StopIdleMinutes,
		Limits: studiorepo.EnvLimits{Reads: m.Limits.Reads, Writes: m.Limits.Writes, Day: m.Limits.Day}}
	if len(m.ServerJSON) > 0 {
		var server any
		if err := json.Unmarshal(m.ServerJSON, &server); err == nil {
			v.Server = server
		}
	}
	if len(m.Secrets) > 0 {
		v.Secrets = map[string]string{}
		for field, id := range m.Secrets {
			// A secret Studio keeps for the field itself has no name a file could give: the
			// field is set up in Studio, and the file says only that it is.
			name := names.mcpSecret[id]
			if name == "" {
				name = studiorepo.SetInStudio
			}
			v.Secrets[field] = name
		}
	}
	for _, e := range m.Extras {
		x := studiorepo.EnvExtra{Secret: e.Secret}
		if e.Kind == store.MCPExtraHeader {
			x.Header = e.Name
		} else {
			x.Env = e.Name
		}
		v.Extras = append(v.Extras, x)
	}
	for _, c := range m.Companions {
		x := studiorepo.EnvCompanion{Name: c.Name, Program: c.Program, URL: c.URL, SHA256: c.SHA256, ChecksumURL: c.ChecksumURL, Path: c.Path,
			Ready: c.ReadyPort, ReadyTimeout: c.ReadyTimeout, KeepRunning: c.Mode == store.CompanionKeep}
		// Empty is left out, as a file that is read has it.
		if len(c.Args) > 0 {
			x.Args = c.Args
		}
		if len(c.Env) > 0 {
			x.Env = c.Env
		}
		for name, id := range c.Secrets {
			if x.Secrets == nil {
				x.Secrets = map[string]string{}
			}
			x.Secrets[name] = orDefault(names.mcpSecret[id], studiorepo.SetInStudio)
		}
		v.Companions = append(v.Companions, x)
	}
	if len(v.Fields) == 0 {
		v.Fields = nil
	}
	if len(v.Placeholders) == 0 {
		v.Placeholders = nil
	}
	if m.AssignAll {
		v.Computers = studiorepo.Computers{All: true}
	} else {
		ids, err := f.S.Store.MCPAssignments(ctx, m.ID)
		if err != nil {
			return v, err
		}
		for _, id := range ids {
			if n := names.sandbox[id]; n != "" {
				v.Computers.Names = append(v.Computers.Names, n)
			}
		}
		slices.Sort(v.Computers.Names)
	}
	tools, err := f.S.Store.MCPTools(ctx, m.ID)
	if err != nil {
		return v, err
	}
	for _, t := range tools {
		if t.State == "removed" {
			continue
		}
		if v.Tools == nil {
			v.Tools = map[string]studiorepo.EnvTool{}
		}
		p := t.Policy
		if t.PolicyUntil != nil && p == store.MCPAllow {
			p = store.MCPReview // allowed for a time: a grant, not the file's
		}
		v.Tools[t.Name] = studiorepo.EnvTool{Policy: p, Note: t.Note, TreatAsRead: t.TreatAsRead}
	}
	return v, nil
}

// ApplyFile applies the change of the environment's file p from old to new to its settings:
// what the change adds, changes or removes, nothing else. A change that can't apply from a file
// is an error that says what to do in Studio; Studio tries it again with the next change.
func (f EnvFiles) ApplyFile(ctx context.Context, env, p string, old, new []byte) error {
	if new != nil {
		if _, ds := studiorepo.ParseEnvFile(p, new); studiorepo.Errors(ds) > 0 {
			return fmt.Errorf("%s", ds[0])
		}
	}
	switch {
	case p == studiorepo.EnvNetworkFile:
		return f.applyNetwork(ctx, env, old, new)
	case p == studiorepo.EnvRulesFile:
		return f.applyRules(ctx, env, old, new)
	case p == studiorepo.EnvPrivateHostsFile:
		return f.applyPrivateHosts(ctx, env, old, new)
	case p == studiorepo.EnvForgesFile:
		return f.applyForges(ctx, env, old, new)
	case p == studiorepo.EnvSecretsFile:
		return f.applySecrets(ctx, env, old, new)
	case p == studiorepo.EnvNotifyFile:
		return f.applyNotify(ctx, env, new)
	case studiorepo.MCPSlugOf(p) != "":
		return f.applyMCP(ctx, env, p, old, new)
	case p == studiorepo.EnvPricingFile:
		return f.applyPricing(ctx, env, old, new)
	}
	if name, _ := studiorepo.TemplateFile(p); name != "" {
		return f.applyTemplate(ctx, env, p, new)
	}
	return nil
}

// Keep adds to after the secrets and forges that main lists and no row had before the edit:
// they wait for a value or a token, and an edit of another one doesn't take them off the list.
func (f EnvFiles) Keep(p string, before, after, main []byte) []byte {
	if after == nil || main == nil {
		return after
	}
	switch p {
	case studiorepo.EnvSecretsFile:
		b, _ := studiorepo.ParseEnvSecrets(before)
		a, _ := studiorepo.ParseEnvSecrets(after)
		m, _ := studiorepo.ParseEnvSecrets(main)
		name := func(x studiorepo.EnvSecret) string { return x.Name }
		waits := waiting(b.Secrets, a.Secrets, m.Secrets, name)
		if len(waits) == 0 {
			return after
		}
		a.Secrets = append(a.Secrets, waits...)
		slices.SortStableFunc(a.Secrets, func(x, y studiorepo.EnvSecret) int { return strings.Compare(x.Name, y.Name) })
		for _, g := range m.Grants {
			if slices.ContainsFunc(waits, func(x studiorepo.EnvSecret) bool { return x.Name == g.Secret }) && !slices.Contains(a.Grants, g) {
				a.Grants = append(a.Grants, g)
			}
		}
		return studiorepo.FormatEnv(p, a)
	case studiorepo.EnvForgesFile:
		b, _ := studiorepo.ParseEnvForges(before)
		a, _ := studiorepo.ParseEnvForges(after)
		m, _ := studiorepo.ParseEnvForges(main)
		waits := waiting(b.Forges, a.Forges, m.Forges, func(x studiorepo.EnvForge) string { return x.Name })
		if len(waits) == 0 {
			return after
		}
		a.Forges = append(a.Forges, waits...)
		return studiorepo.FormatEnv(p, a)
	}
	return after
}

// waiting are the entries of main whose names neither before nor after has.
func waiting[T any](before, after, main []T, name func(T) string) []T {
	var out []T
	for _, x := range main {
		same := func(y T) bool { return name(y) == name(x) }
		if !slices.ContainsFunc(before, same) && !slices.ContainsFunc(after, same) {
			out = append(out, x)
		}
	}
	return out
}

func (f EnvFiles) applyNetwork(ctx context.Context, env string, oldB, newB []byte) error {
	if newB == nil {
		return nil // a removed file changes nothing: the environment keeps a level
	}
	s := f.S
	n, _ := studiorepo.ParseEnvNetwork(newB)
	var o studiorepo.EnvNetwork
	hadOld := oldB != nil
	if hadOld {
		o, _ = studiorepo.ParseEnvNetwork(oldB)
	}
	if !hadOld || o.Level != n.Level {
		if err := s.Store.SetSecurityLevel(ctx, env, n.Level); err != nil {
			return err
		}
	}
	if !hadOld || o.Unknown != n.Unknown {
		if err := s.Store.SetUnknown(ctx, env, orDefault(n.Unknown, store.UnknownAsk)); err != nil {
			return err
		}
	}
	if !hadOld || o.BlockTrackers != n.BlockTrackers {
		if err := s.Store.SetBlockTrackers(ctx, env, n.BlockTrackers); err != nil {
			return err
		}
	}
	if !hadOld || !slices.Equal(sortedCopy(o.CuratedOff), sortedCopy(n.CuratedOff)) {
		_, entries := policy.CuratedList()
		off := []string{}
		for _, id := range n.CuratedOff {
			if !slices.ContainsFunc(entries, func(e policy.CuratedEntry) bool { return e.ID == id }) {
				return fmt.Errorf("%q is not an entry of the curated list", id)
			}
			if !slices.Contains(off, id) {
				off = append(off, id)
			}
		}
		slices.Sort(off)
		if err := s.Store.SetCuratedOff(ctx, env, off); err != nil {
			return err
		}
	}
	s.publishRules(env)
	return nil
}

func (f EnvFiles) applyRules(ctx context.Context, env string, oldB, newB []byte) error {
	s := f.S
	var o, n []studiorepo.Rule
	if oldB != nil {
		o, _ = studiorepo.ParseEnvRules(oldB)
	}
	if newB != nil {
		n, _ = studiorepo.ParseEnvRules(newB)
	}
	added, removed, noted := studiorepo.DiffRules(o, n)
	all, err := s.Store.Rules(ctx, env)
	if err != nil {
		return err
	}
	var have []store.Rule
	for _, r := range all {
		if studiorepo.Kept(r, "") {
			have = append(have, r)
		}
	}
	find := func(want store.Rule) int {
		return slices.IndexFunc(have, func(r store.Rule) bool { return studiorepo.SameRule(r, want) })
	}
	var writes []store.Write
	for _, x := range added {
		want, err := x.StoreRule(env, "")
		if err != nil {
			return fmt.Errorf("%s: %w", x.Host, err)
		}
		if find(want) >= 0 {
			continue // there already: a retry, or a rule made in Studio before
		}
		want.Origin = store.OriginManual
		r := store.NewRule(want)
		have = append(have, r)
		writes = append(writes, func(ctx context.Context, tx store.Tx) error { return store.InsertRuleTx(ctx, tx, r) })
	}
	for _, x := range noted {
		want, err := x.StoreRule(env, "")
		if err != nil {
			return err
		}
		if i := find(want); i >= 0 && have[i].Note != want.Note {
			r := have[i]
			r.Note = want.Note
			writes = append(writes, func(ctx context.Context, tx store.Tx) error { return store.UpdateRuleTx(ctx, tx, r) })
		}
	}
	for _, x := range removed {
		want, err := x.StoreRule(env, "")
		if err != nil {
			continue
		}
		// Only a rule the file had goes: one the file removes that isn't there is gone already.
		if i := find(want); i >= 0 {
			id := have[i].ID
			have = slices.Delete(have, i, i+1)
			writes = append(writes, func(ctx context.Context, tx store.Tx) error { return store.DeleteRuleTx(ctx, tx, env, id) })
		}
	}
	if len(writes) == 0 {
		return nil
	}
	if err := s.Store.Commit(ctx, func(ctx context.Context, tx store.Tx) error {
		for _, w := range writes {
			if err := w(ctx, tx); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		return err
	}
	if s.Policy != nil {
		if err := s.Policy.Settle(ctx, env); err != nil {
			return err
		}
	}
	s.publishRules(env)
	return nil
}

func (f EnvFiles) applyPrivateHosts(ctx context.Context, env string, oldB, newB []byte) error {
	s := f.S
	var o, n studiorepo.EnvPrivateHosts
	if oldB != nil {
		o, _ = studiorepo.ParseEnvPrivateHosts(oldB)
	}
	if newB != nil {
		n, _ = studiorepo.ParseEnvPrivateHosts(newB)
	}
	cur, err := s.Store.PrivateHosts(ctx, env)
	if err != nil {
		return err
	}
	// The list as it is, less the entries the file removed, with those it added or changed.
	byHost := map[string]privateHostInput{}
	for _, h := range cur {
		byHost[h.Host] = privateHostInput{Host: h.Host, Ports: h.Ports}
	}
	newHosts := map[string]bool{}
	for _, h := range n.Hosts {
		newHosts[h.Host] = true
	}
	for _, h := range o.Hosts {
		if !newHosts[h.Host] {
			delete(byHost, h.Host)
		}
	}
	oldByHost := map[string][]int{}
	for _, h := range o.Hosts {
		oldByHost[h.Host] = h.Ports
	}
	changed := false
	for _, h := range n.Hosts {
		if was, ok := oldByHost[h.Host]; !ok || !slices.Equal(was, h.Ports) {
			byHost[h.Host] = privateHostInput{Host: h.Host, Ports: h.Ports}
			changed = true
		}
	}
	if changed || len(byHost) != len(cur) {
		var in []privateHostInput
		for _, k := range sortedMapKeys(byHost) {
			in = append(in, byHost[k])
		}
		list, err := privateHostsFrom(in)
		if err != nil {
			return err
		}
		if err := s.Store.SetPrivateHosts(ctx, env, list); err != nil {
			return err
		}
	}
	ports, err := s.Store.HostPorts(ctx, env)
	if err != nil {
		return err
	}
	next := slices.DeleteFunc(slices.Clone(ports), func(p int) bool { return slices.Contains(o.HostPorts, p) && !slices.Contains(n.HostPorts, p) })
	for _, p := range n.HostPorts {
		if !slices.Contains(o.HostPorts, p) && !slices.Contains(next, p) {
			next = append(next, p)
		}
	}
	slices.Sort(next)
	if !slices.Equal(next, sortedCopy(ports)) {
		if next == nil {
			next = []int{}
		}
		if err := s.Store.SetHostPorts(ctx, env, next); err != nil {
			return err
		}
	}
	s.publishRules(env)
	return nil
}

func (f EnvFiles) applyForges(ctx context.Context, env string, oldB, newB []byte) error {
	s := f.S
	var o, n studiorepo.EnvForges
	if oldB != nil {
		o, _ = studiorepo.ParseEnvForges(oldB)
	}
	if newB != nil {
		n, _ = studiorepo.ParseEnvForges(newB)
	}
	oldBy := map[string]studiorepo.EnvForge{}
	for _, x := range o.Forges {
		oldBy[x.Name] = x
	}
	newBy := map[string]bool{}
	var problems []string
	for _, x := range n.Forges {
		newBy[x.Name] = true
		was, had := oldBy[x.Name]
		if had && was == x {
			continue
		}
		cur, err := s.Store.ForgeByName(ctx, env, x.Name)
		if err == nil {
			if cur.Kind == x.Kind && cur.BaseURL == x.URL && cur.Username == x.Username && cur.Auth == x.Auth && cur.APIKind == x.APIKind && cur.APIURL == x.APIURL {
				continue
			}
			problems = append(problems, "forge "+x.Name+" changed: change it in Studio, under Settings → Git")
			continue
		}
		if !errors.Is(err, store.ErrNotFound) {
			return err
		}
		if x.Kind != gitreview.KindLocal {
			problems = append(problems, "forge "+x.Name+" is new: add it in Studio, under Settings → Git, where its token or host key goes")
			continue
		}
		u, err := gitreview.CheckForge(x.Name, x.Kind, x.URL, "")
		if err != nil {
			problems = append(problems, "forge "+x.Name+": "+err.Error())
			continue
		}
		fg := store.Forge{ID: store.NewID(), EnvironmentID: env, Name: x.Name, Kind: x.Kind, BaseURL: u.Base, Auth: store.ForgeAuthNone}
		if _, err := s.Store.CreateForge(ctx, fg, store.Secret{}); err != nil {
			return err
		}
	}
	for _, x := range o.Forges {
		if newBy[x.Name] {
			continue
		}
		cur, err := s.Store.ForgeByName(ctx, env, x.Name)
		if errors.Is(err, store.ErrNotFound) {
			continue
		}
		if err != nil {
			return err
		}
		if err := s.Store.DeleteForge(ctx, env, cur.ID); err != nil {
			return err
		}
		if s.Git != nil {
			s.Git.Forget(env, cur.ID)
		}
	}
	if s.Vault != nil {
		s.Vault.Changed(env)
	}
	s.publishSecrets(env)
	if len(problems) > 0 {
		return errors.New(strings.Join(problems, "; "))
	}
	return nil
}

func (f EnvFiles) applySecrets(ctx context.Context, env string, oldB, newB []byte) error {
	s := f.S
	if s.Vault == nil {
		return errors.New("this Studio keeps no secrets")
	}
	var o, n studiorepo.EnvSecrets
	if oldB != nil {
		o, _ = studiorepo.ParseEnvSecrets(oldB)
	}
	if newB != nil {
		n, _ = studiorepo.ParseEnvSecrets(newB)
	}
	names, err := f.names(ctx, env)
	if err != nil {
		return err
	}
	list, err := s.Store.Secrets(ctx, env)
	if err != nil {
		return err
	}
	byName := map[string]store.Secret{}
	for _, sec := range list {
		if keptSecret(sec) {
			byName[sec.Name] = sec
		}
	}
	oldBy := map[string]studiorepo.EnvSecret{}
	for _, x := range o.Secrets {
		oldBy[x.Name] = x
	}
	var problems []string
	newBy := map[string]bool{}
	for _, x := range n.Secrets {
		newBy[x.Name] = true
		cur, ok := byName[x.Name]
		if !ok {
			problems = append(problems, "secret "+x.Name+" is new: add its value in Studio, under Settings → Secrets (a value never goes in a file)")
			continue
		}
		if was, had := oldBy[x.Name]; had && slices.Equal(was.Hosts, x.Hosts) && slices.Equal(was.Teammates, x.Teammates) && was.Note == x.Note && was.Kind == x.Kind {
			continue
		}
		if x.Kind != cur.Kind {
			problems = append(problems, "secret "+x.Name+"'s kind changed: make it again in Studio")
			continue
		}
		var ids []string
		for _, name := range x.Teammates {
			id := names.teammateID[name]
			if id == "" {
				problems = append(problems, "secret "+x.Name+": the environment has no teammate "+name)
				ids = nil
				break
			}
			ids = append(ids, id)
		}
		slices.Sort(ids)
		if !slices.Equal(ids, sortedCopy(cur.TeammateIDs)) {
			if _, err := s.Vault.SetScope(ctx, env, cur.ID, cur.Name, ids, ""); err != nil {
				problems = append(problems, "secret "+x.Name+": "+err.Error())
				continue
			}
		}
		hosts := x.Hosts
		if !cur.StudioOnly {
			if hosts, err = secrets.Hosts(x.Hosts); err != nil {
				problems = append(problems, "secret "+x.Name+": "+err.Error())
				continue
			}
		}
		if _, err := s.Vault.Update(ctx, env, cur.ID, nil, hosts, x.Note, nil); err != nil {
			problems = append(problems, "secret "+x.Name+": "+err.Error())
		}
	}
	for _, x := range o.Secrets {
		cur, ok := byName[x.Name]
		if newBy[x.Name] || !ok {
			continue
		}
		if slug, err := s.Store.SecretMCPServer(ctx, env, cur.ID); err != nil {
			return err
		} else if slug != "" {
			problems = append(problems, "secret "+x.Name+" stays: MCP server "+slug+" uses it")
			continue
		}
		if err := s.Vault.Delete(ctx, env, cur.ID); err != nil {
			return err
		}
	}
	// Lasting grants of credentials to a teammate's computers: added and removed, as the file
	// says; a grant for a time, or for one computer, is the card's and stays.
	type grant struct{ secret, teammate string }
	oldG, newG := map[grant]bool{}, map[grant]bool{}
	for _, g := range o.Grants {
		oldG[grant{g.Secret, g.Teammate}] = true
	}
	for _, g := range n.Grants {
		newG[grant{g.Secret, g.Teammate}] = true
	}
	// The secrets as they are now, for the grants: the file may name a secret it just let go.
	if list, err = s.Store.Secrets(ctx, env); err != nil {
		return err
	}
	ids := map[string]string{}
	for _, sec := range list {
		if sec.SandboxID == "" {
			ids[sec.Name] = sec.ID
		}
	}
	for g := range newG {
		if oldG[g] {
			continue
		}
		sid, tid := ids[g.secret], names.teammateID[g.teammate]
		if sid == "" || tid == "" {
			problems = append(problems, "grant of "+g.secret+" to "+g.teammate+": the environment has no such secret or teammate")
			continue
		}
		if err := s.Store.GrantCredential(ctx, store.CredentialGrant{EnvironmentID: env, SecretID: sid, TeammateID: tid, CreatedAt: time.Now()}); err != nil {
			return err
		}
	}
	for g := range oldG {
		if newG[g] {
			continue
		}
		sid, tid := ids[g.secret], names.teammateID[g.teammate]
		if sid == "" || tid == "" {
			continue
		}
		if err := s.Store.RevokeCredentialGrant(ctx, store.CredentialGrant{EnvironmentID: env, SecretID: sid, TeammateID: tid}); err != nil && !errors.Is(err, store.ErrNotFound) {
			return err
		}
	}
	s.Vault.Changed(env)
	s.publishSecrets(env)
	if len(problems) > 0 {
		return errors.New(strings.Join(problems, "; "))
	}
	return nil
}

func (f EnvFiles) applyNotify(ctx context.Context, env string, newB []byte) error {
	s := f.S
	if s.Notify == nil {
		return nil
	}
	st := notify.Settings{What: notify.WhatNeeds}
	if newB != nil {
		n, _ := studiorepo.ParseEnvNotify(newB)
		st.What, st.Tool, st.Arguments = orDefault(n.What, notify.WhatNeeds), n.Tool, n.ArgumentsJSON()
		if n.Server != "" {
			m, err := s.Store.MCPServerBySlug(ctx, env, n.Server)
			if err != nil {
				return fmt.Errorf("notify.yaml: the environment has no MCP server %s", n.Server)
			}
			st.MCPID = m.ID
		}
		if st.On() {
			if err := s.checkNotifyTool(ctx, env, st); err != nil {
				return fmt.Errorf("notify.yaml: %w", err)
			}
		}
	}
	return s.Notify.SetSettings(ctx, env, st)
}

func (f EnvFiles) applyMCP(ctx context.Context, env, p string, oldB, newB []byte) error {
	s := f.S
	svc, err := s.mcpService()
	if err != nil {
		return err
	}
	slug := studiorepo.MCPSlugOf(p)
	m, err := s.Store.MCPServerBySlug(ctx, env, slug)
	exists := err == nil
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		return err
	}
	if newB == nil {
		if exists && oldB != nil {
			return svc.Delete(ctx, s.Vault, m)
		}
		return nil
	}
	n, _ := studiorepo.ParseEnvMCP(p, newB)
	var o studiorepo.EnvMCP
	if oldB != nil {
		o, _ = studiorepo.ParseEnvMCP(p, oldB)
	}
	names, err := f.names(ctx, env)
	if err != nil {
		return err
	}
	if exists && oldB == nil {
		// Made from this file already, which waited for something else: what is left applies.
		if o, err = f.exportMCP(ctx, m, names); err != nil {
			return err
		}
	}
	secretIDs := map[string]string{}
	for field, name := range n.Secrets {
		if name == studiorepo.SetInStudio {
			continue
		}
		id := names.mcpSecretID[name]
		if id == "" {
			return fmt.Errorf("the environment has no secret %s every computer may use, for field %s: add it in Studio first", name, field)
		}
		secretIDs[field] = id
	}
	var sandboxIDs []string
	for _, name := range n.Computers.Names {
		id := names.sandboxID[name]
		if id == "" {
			return fmt.Errorf("the environment has no computer %s", name)
		}
		if err := s.checkMCPSandboxes(ctx, env, []string{id}); err != nil {
			return fmt.Errorf("%s is no agent or plain computer of the environment", name)
		}
		sandboxIDs = append(sandboxIDs, id)
	}
	var extras []store.MCPExtra
	for _, e := range n.Extras {
		kind, name, _ := strings.Cut(e.Field(), ":")
		extras = append(extras, store.MCPExtra{Kind: kind, Name: name, Secret: e.Secret})
	}
	companions, without, err := mcpCompanions(m, n.Companions, names)
	if err != nil {
		return err
	}
	if !exists {
		// A new server, set up from the file's server.json, as one pasted in Studio is.
		if n.ServerJSON() == nil {
			return errors.New("a new server needs its server: (server.json), its target and its fields")
		}
		parsed, source, err := s.mcpSource(ctx, svc, MCPSourceIn{JSON: string(n.ServerJSON())})
		if err != nil {
			return err
		}
		setup := mcp.Setup{EnvironmentID: env, Parsed: parsed, Slug: slug, Title: n.Title, Values: n.Fields, SecretIDs: secretIDs,
			Placeholders: n.Placeholders, AssignAll: n.Computers.All, SandboxIDs: sandboxIDs, Source: source,
			Extras: extras, Companions: companions}
		kind, idx, _ := strings.Cut(n.Target, ":")
		i, _ := strconv.Atoi(idx)
		if kind == "package" {
			setup.Package = &i
		} else {
			setup.Remote = i
		}
		if m, err = svc.Create(ctx, s.Vault, setup); err != nil {
			return mcpError(err)
		}
		o = studiorepo.EnvMCP{} // every tool setting of the file applies now
	} else {
		if string(o.ServerJSON()) != string(n.ServerJSON()) || o.Target != n.Target || o.Source != n.Source {
			return errors.New("its server: or target: changed: set the server up again in Studio; Studio doesn't reinstall a server from a file")
		}
		change := mcp.Change{}
		if o.Title != n.Title {
			change.Title = &n.Title
		}
		if o.Off != n.Off {
			change.Off = &n.Off
		}
		values := map[string]string{}
		for k, v := range n.Fields {
			if o.Fields[k] != v {
				values[k] = v
			}
		}
		for k := range o.Fields {
			gone := slices.ContainsFunc(o.Extras, func(e studiorepo.EnvExtra) bool { return e.Field() == k }) &&
				!slices.ContainsFunc(n.Extras, func(e studiorepo.EnvExtra) bool { return e.Field() == k })
			if _, ok := n.Fields[k]; !ok && !gone { // an extra setting that goes takes its value along
				values[k] = ""
			}
		}
		if !slices.Equal(o.Extras, n.Extras) {
			if extras == nil {
				extras = []store.MCPExtra{}
			}
			change.Extras = &extras
		}
		if len(o.Companions)+len(n.Companions) > 0 && !reflect.DeepEqual(o.Companions, n.Companions) {
			change.Companions = &companions
		}
		if len(values) > 0 {
			change.Values = values
		}
		changedSecrets := map[string]string{}
		for k, id := range secretIDs {
			if m.Secrets[k] != id {
				changedSecrets[k] = id
			}
		}
		if len(changedSecrets) > 0 {
			change.SecretIDs = changedSecrets
		}
		if !mapsOfListsEqual(o.Placeholders, n.Placeholders) {
			change.Placeholders = n.Placeholders
			for k := range o.Placeholders {
				if _, ok := n.Placeholders[k]; !ok {
					if change.Placeholders == nil {
						change.Placeholders = map[string][]string{}
					}
					change.Placeholders[k] = nil
				}
			}
		}
		if change.Title != nil || change.Off != nil || change.Values != nil || change.SecretIDs != nil || change.Placeholders != nil ||
			change.Extras != nil || change.Companions != nil {
			if m, err = svc.Update(ctx, s.Vault, m, change); err != nil {
				return mcpError(err)
			}
		}
		if o.Computers.All != n.Computers.All || !slices.Equal(sortedCopy(o.Computers.Names), sortedCopy(n.Computers.Names)) {
			if err := s.Store.SetMCPAssignments(ctx, env, m.ID, n.Computers.All, sandboxIDs); err != nil {
				return err
			}
			svc.Changed(env, m.ID)
		}
	}
	if o.Scripting != n.Scripting || o.Limits != n.Limits {
		if m, err = svc.SetScripting(ctx, m, n.Scripting, store.MCPLimits{Reads: n.Limits.Reads, Writes: n.Limits.Writes, Day: n.Limits.Day}); err != nil {
			return mcpError(err)
		}
	}
	if o.StopIdle != n.StopIdle {
		if m, err = svc.SetStopIdle(ctx, m, n.StopIdle); err != nil {
			return mcpError(err)
		}
	}
	if err := f.applyTools(ctx, env, m, o.Tools, n.Tools); err != nil {
		return err
	}
	if len(without) > 0 {
		return fmt.Errorf("no value for %s: set it in Studio, in the server's companion programs", strings.Join(without, ", "))
	}
	return nil
}

// mcpCompanions are the companion programs an MCP server's file lists. A variable whose secret
// only Studio has keeps the one the server m has for it; without lists those m has none for,
// which the companion then runs without.
func mcpCompanions(m store.MCPServer, list []studiorepo.EnvCompanion, names envNames) (out []store.MCPCompanion, without []string, err error) {
	out = []store.MCPCompanion{}
	for _, x := range list {
		c := store.MCPCompanion{Name: x.Name, Program: x.Program, URL: x.URL, SHA256: x.SHA256, ChecksumURL: x.ChecksumURL, Path: x.Path,
			Args: x.Args, Env: x.Env, Secrets: map[string]string{}, ReadyPort: x.Ready, ReadyTimeout: x.ReadyTimeout, Mode: store.CompanionWithServer}
		if x.KeepRunning {
			c.Mode = store.CompanionKeep
		}
		had := map[string]string{}
		if i := slices.IndexFunc(m.Companions, func(o store.MCPCompanion) bool { return o.Name == x.Name }); i >= 0 {
			had = m.Companions[i].Secrets
		}
		for _, v := range sortedMapKeys(x.Secrets) {
			name := x.Secrets[v]
			switch id := names.mcpSecretID[name]; {
			case name == studiorepo.SetInStudio && had[v] != "":
				c.Secrets[v] = had[v]
			case name == studiorepo.SetInStudio:
				without = append(without, x.Name+"'s "+v)
			case id == "":
				return nil, nil, fmt.Errorf("the environment has no secret %s every computer may use, for the companion program %s's %s: add it in Studio first", name, x.Name, v)
			default:
				c.Secrets[v] = id
			}
		}
		out = append(out, c)
	}
	return out, without, nil
}

// applyTools sets the tools' policies, notes and reads as the file changed them. A tool the
// server hasn't listed yet waits: Studio tries again with the next change.
func (f EnvFiles) applyTools(ctx context.Context, env string, m store.MCPServer, o, n map[string]studiorepo.EnvTool) error {
	s := f.S
	tools, err := s.Store.MCPTools(ctx, m.ID)
	if err != nil {
		return err
	}
	have := map[string]store.MCPTool{}
	for _, t := range tools {
		have[t.Name] = t
	}
	var missing []string
	for _, name := range sortedMapKeys(n) {
		want, was := n[name], o[name]
		if want == was {
			continue
		}
		t, ok := have[name]
		if !ok {
			missing = append(missing, name)
			continue
		}
		already := t.Policy == want.Policy && t.PolicyUntil == nil
		if want.Policy != "" && want.Policy != was.Policy && !already {
			if err := s.setToolPolicy(ctx, env, m.ID, name, want.Policy, nil); err != nil {
				return err
			}
		}
		if want.Note != was.Note && t.Note != want.Note {
			if _, err := s.setToolNote(ctx, env, m.ID, name, want.Note, store.MCPNoteManual, nil); err != nil {
				return err
			}
		}
		if want.TreatAsRead != was.TreatAsRead && t.TreatAsRead != want.TreatAsRead {
			if err := s.Store.SetMCPToolTreatAsRead(ctx, m.ID, name, want.TreatAsRead); err != nil {
				return err
			}
		}
	}
	if svc, err := s.mcpService(); err == nil {
		svc.Changed(env, m.ID)
	}
	if len(missing) > 0 {
		return fmt.Errorf("the server hasn't listed %s yet", strings.Join(missing, ", "))
	}
	return nil
}

func (s *Server) publishRules(env string) {
	if s.Bus != nil {
		s.Bus.Publish(events.Event{Topic: events.TopicRules, EnvironmentID: env})
	}
}

func orDefault(v, d string) string {
	if v == "" {
		return d
	}
	return v
}

func sortedCopy[T int | string](xs []T) []T {
	if len(xs) == 0 {
		return nil
	}
	out := slices.Clone(xs)
	slices.Sort(out)
	return out
}

func sortedMapKeys[V any](m map[string]V) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	slices.Sort(out)
	return out
}

func mapsOfListsEqual(a, b map[string][]string) bool {
	if len(a) != len(b) {
		return false
	}
	for k, v := range a {
		if w, ok := b[k]; !ok || !slices.Equal(v, w) {
			return false
		}
	}
	return true
}
