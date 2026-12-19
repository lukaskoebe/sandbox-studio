package mcp

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"regexp"
	goruntime "runtime"
	"slices"
	"strings"
	"time"

	"github.com/lukaskoebe/sandbox-studio/internal/agentchan"
	"github.com/lukaskoebe/sandbox-studio/internal/agentproto"
	"github.com/lukaskoebe/sandbox-studio/internal/store"
)

// Companion programs (docs/mcp.md#companion-programs) run next to a package server's
// processes in its broker VM: a daemon the server's program is a client of, a local database,
// an indexer. The install makes each, from another program of the server's package or from a
// download whose SHA-256 Studio pins, and records it in the VM; the guest runs only recorded
// programs. While the broker VM runs, Studio has it run the companions as configured
// (ensureCompanions) and watches how they stand. A companion in keep mode keeps the VM running,
// and Studio starts the VM again for it after a restart (keepCompanions). Its terminal shows the
// program's screen and takes keys, never a shell.

// ErrBrokerStopped is a companion's terminal while its broker VM doesn't run.
var ErrBrokerStopped = errors.New("the server's broker VM doesn't run: start the companion first")

// companionArch is the broker VM's architecture, which {arch} names: the host's, as the VMs
// run on it.
var companionArch = goruntime.GOARCH

// companionVar is a {name} part of a companion's download address.
var companionVar = regexp.MustCompile(`\{[^{}]*\}`)

// resolveCompanionURL fills in raw's {arch} and {os}, which may stand in its path only.
func resolveCompanionURL(raw string) (string, error) {
	if raw == "" {
		return "", nil
	}
	_, rest, _ := strings.Cut(raw, "://")
	host := rest
	if i := strings.IndexAny(rest, "/?#"); i >= 0 {
		host = rest[:i]
	}
	if strings.ContainsAny(host, "{}") {
		return "", fmt.Errorf("%s: {arch} and {os} may stand in the path, not in the host", raw)
	}
	bad := ""
	out := companionVar.ReplaceAllStringFunc(raw, func(v string) string {
		switch v {
		case "{arch}":
			return companionArch
		case "{os}":
			return "linux"
		}
		bad = v
		return v
	})
	if bad != "" {
		return "", fmt.Errorf("%s: %s isn't {arch} or {os}", raw, bad)
	}
	if strings.ContainsAny(out, "{}") {
		return "", fmt.Errorf("%s holds a brace that isn't part of {arch} or {os}", raw)
	}
	return out, agentproto.CheckCompanionURL(out)
}

// pinOf is the install's record of companion c, if the last install made it from c's current
// source.
func pinOf(m store.MCPServer, c store.MCPCompanion) *store.MCPCompanionPin {
	if m.Install == nil {
		return nil
	}
	for i, p := range m.Install.Companions {
		if p.Name == c.Name && p.Source == c.Source() {
			return &m.Install.Companions[i]
		}
	}
	return nil
}

// companionOf returns a server's companion by name.
func companionOf(m store.MCPServer, name string) (store.MCPCompanion, error) {
	i := slices.IndexFunc(m.Companions, func(c store.MCPCompanion) bool { return c.Name == name })
	if i < 0 {
		return store.MCPCompanion{}, fmt.Errorf("%s has no companion program %s: %w", m.Title, name, store.ErrNotFound)
	}
	return m.Companions[i], nil
}

// companionInstall is what the guest installs for companion c: its download with {arch} and
// {os} filled in, and the hash the install pinned for its source, if any, in place of the
// checksum file.
func companionInstall(c store.MCPCompanion, pin *store.MCPCompanionPin) (agentproto.MCPCompanionInstall, error) {
	in := agentproto.MCPCompanionInstall{Name: c.Name, Program: c.Program, Path: c.Path, SHA256: c.SHA256}
	var err error
	if in.URL, err = resolveCompanionURL(c.URL); err != nil {
		return in, fmt.Errorf("companion %s: %w", c.Name, err)
	}
	if in.ChecksumURL, err = resolveCompanionURL(c.ChecksumURL); err != nil {
		return in, fmt.Errorf("companion %s's checksum: %w", c.Name, err)
	}
	if pin != nil && pin.SHA256 != "" {
		in.SHA256, in.ChecksumURL, in.Pinned = pin.SHA256, "", true
	}
	return in, nil
}

// checkCompanions checks a package server's companions and fills in their defaults. Their
// secrets must be of the environment, as a field's.
func (s *Service) checkCompanions(ctx context.Context, m store.MCPServer, list []store.MCPCompanion) ([]store.MCPCompanion, error) {
	envID := m.EnvironmentID
	if len(list) > 0 && IsImage(m) {
		return nil, invalid("a server that runs a container image takes no companion programs: they run beside a package's program, not in a container")
	}
	if len(list) > agentproto.MaxCompanions {
		return nil, invalid("a server has at most %d companion programs", agentproto.MaxCompanions)
	}
	out := make([]store.MCPCompanion, 0, len(list))
	seen := map[string]bool{}
	for _, c := range list {
		c.Program, c.URL, c.ChecksumURL, c.Path = strings.TrimSpace(c.Program), strings.TrimSpace(c.URL), strings.TrimSpace(c.ChecksumURL), strings.TrimSpace(c.Path)
		c.SHA256 = strings.ToLower(strings.TrimSpace(c.SHA256))
		if !Slug.MatchString(c.Name) {
			return nil, invalid("companion name %q: lower-case letters, digits and dashes, at most 32", c.Name)
		}
		if seen[c.Name] {
			return nil, invalid("two companion programs are named %s", c.Name)
		}
		seen[c.Name] = true
		switch c.Mode {
		case "":
			c.Mode = store.CompanionWithServer
		case store.CompanionWithServer, store.CompanionKeep:
		default:
			return nil, invalid("companion %s: mode %q: want server or keep", c.Name, c.Mode)
		}
		if c.SHA256 != "" && c.ChecksumURL != "" {
			return nil, invalid("companion %s: give its SHA-256 or a checksum file, not both", c.Name)
		}
		in, err := companionInstall(c, nil)
		if err != nil {
			return nil, invalid("%v", err)
		}
		if err := in.Check(); err != nil {
			return nil, invalid("%v", err)
		}
		if c.Args == nil {
			c.Args = []string{}
		}
		if len(c.Args) >= agentproto.MaxMCPArgs {
			return nil, invalid("companion %s takes at most %d arguments", c.Name, agentproto.MaxMCPArgs-1)
		}
		for _, a := range c.Args {
			if len(a) > agentproto.MaxMCPArg || strings.IndexByte(a, 0) >= 0 {
				return nil, invalid("companion %s: an argument is too long or holds a NUL", c.Name)
			}
		}
		if c.Env == nil {
			c.Env = map[string]string{}
		}
		if c.Secrets == nil {
			c.Secrets = map[string]string{}
		}
		c.Kept = nil
		vars := len(c.Secrets)
		for name := range c.Values {
			if _, ok := c.Secrets[name]; !ok {
				vars++
			}
		}
		if len(c.Env)+vars > agentproto.MaxMCPEnv {
			return nil, invalid("companion %s takes at most %d environment variables", c.Name, agentproto.MaxMCPEnv)
		}
		for _, name := range slices.Sorted(maps.Keys(c.Env)) {
			if err := agentproto.CheckMCPEnv(name); err != nil {
				return nil, invalid("companion %s: %v", c.Name, err)
			}
			if v := c.Env[name]; len(v) > agentproto.MaxMCPEnvValue || strings.IndexByte(v, 0) >= 0 {
				return nil, invalid("companion %s: the value of %s is too long or holds a NUL", c.Name, name)
			}
			_, secret := c.Secrets[name]
			_, value := c.Values[name]
			if secret || value {
				return nil, invalid("companion %s: %s has a value and a secret: give one", c.Name, name)
			}
		}
		for _, name := range slices.Sorted(maps.Keys(c.Secrets)) {
			if err := agentproto.CheckMCPEnv(name); err != nil {
				return nil, invalid("companion %s: %v", c.Name, err)
			}
			if err := s.companionSecret(ctx, envID, c.Name, name, c.Secrets[name]); err != nil {
				return nil, err
			}
		}
		for _, name := range slices.Sorted(maps.Keys(c.Values)) {
			if err := agentproto.CheckMCPEnv(name); err != nil {
				return nil, invalid("companion %s: %v", c.Name, err)
			}
			if v := c.Values[name]; v == "" || len(v) > agentproto.MaxMCPEnvValue || strings.IndexByte(v, 0) >= 0 {
				return nil, invalid("companion %s: the value of %s is empty, too long or holds a NUL", c.Name, name)
			}
		}
		switch {
		case c.ReadyPort < 0 || c.ReadyPort > 65535:
			return nil, invalid("companion %s: the ready port must be between 1 and 65535", c.Name)
		case c.ReadyTimeout < 0 || c.ReadyTimeout > agentproto.MaxCompanionReadyTimeout:
			return nil, invalid("companion %s: the ready timeout is at most %d seconds", c.Name, agentproto.MaxCompanionReadyTimeout)
		case c.ReadyTimeout > 0 && c.ReadyPort == 0:
			return nil, invalid("companion %s: a ready timeout needs a ready port", c.Name)
		}
		out = append(out, c)
	}
	return out, nil
}

// companionSecret checks that secret id may give a companion's variable its value, as
// fieldSecret does a field's.
func (s *Service) companionSecret(ctx context.Context, envID, companion, name, id string) error {
	sec, err := s.Store.SecretByID(ctx, envID, id)
	if errors.Is(err, store.ErrNotFound) {
		return invalid("companion %s: %s: no such secret", companion, name)
	} else if err != nil {
		return err
	}
	if sec.SandboxID != "" || sec.BrowserOnly || sec.Kind != "" {
		return invalid("companion %s: %s: secret %s belongs to a computer, is a browser login or has a kind; pick a secret of the environment", companion, name, sec.Name)
	}
	return nil
}

// companionSecretNote marks a secret Studio keeps for a companion's variable.
func companionSecretNote(slug, companion, name string) string {
	return "Variable " + name + " of companion " + companion + " of MCP server " + slug
}

// ownCompanionSecret tells whether Studio keeps the secret for the companion's variable.
func (s *Service) ownCompanionSecret(ctx context.Context, m store.MCPServer, companion, name, id string) bool {
	sec, err := s.Store.SecretByID(ctx, m.EnvironmentID, id)
	return err == nil && sec.StudioOnly && sec.Note == companionSecretNote(m.Slug, companion, name)
}

// keepCompanionValues puts the companions' new values into studio-only secrets Studio keeps for
// them, which no computer sees: the one a variable has already, or a new one. made gets the
// IDs of new ones, for the caller to remove when the change fails.
func (s *Service) keepCompanionValues(ctx context.Context, secrets SecretStore, m store.MCPServer, list []store.MCPCompanion, made []string) ([]store.MCPCompanion, []string, error) {
	for i := range list {
		c := &list[i]
		for _, name := range slices.Sorted(maps.Keys(c.Values)) {
			v, note := c.Values[name], companionSecretNote(m.Slug, c.Name, name)
			if id := c.Secrets[name]; id != "" && s.ownCompanionSecret(ctx, m, c.Name, name, id) {
				if _, err := secrets.Update(ctx, m.EnvironmentID, id, &v, nil, note, nil); err != nil {
					return list, made, fmt.Errorf("storing companion %s's %s: %w", c.Name, name, err)
				}
				continue
			}
			sec, err := secrets.Create(ctx, store.Secret{EnvironmentID: m.EnvironmentID,
				Name: uniqueSecretName(ctx, s.Store, m.EnvironmentID, secretName(m.Slug, c.Name+"_"+name)), StudioOnly: true, Note: note}, v)
			if err != nil {
				return list, made, fmt.Errorf("storing companion %s's %s: %w", c.Name, name, err)
			}
			made = append(made, sec.ID)
			c.Secrets[name] = sec.ID
		}
		c.Values = nil
	}
	return list, made, nil
}

// ownCompanionSecrets are the secrets Studio keeps for old's companions that next's don't use.
func (s *Service) ownCompanionSecrets(ctx context.Context, old store.MCPServer, next []store.MCPCompanion) []string {
	used := map[string]bool{}
	for _, c := range next {
		for _, id := range c.Secrets {
			used[id] = true
		}
	}
	var out []string
	for _, c := range old.Companions {
		for _, name := range slices.Sorted(maps.Keys(c.Secrets)) {
			if id := c.Secrets[name]; !used[id] && s.ownCompanionSecret(ctx, old, c.Name, name, id) {
				used[id] = true
				out = append(out, id)
			}
		}
	}
	return out
}

// companionPins are the install's records of a server's companions, from what the guest made.
func companionPins(companions []store.MCPCompanion, made []agentproto.MCPCompanionInstalled) ([]store.MCPCompanionPin, error) {
	out := []store.MCPCompanionPin{}
	for _, c := range companions {
		i := slices.IndexFunc(made, func(in agentproto.MCPCompanionInstalled) bool { return in.Name == c.Name })
		if i < 0 {
			return nil, fmt.Errorf("the install didn't make companion %s", c.Name)
		}
		out = append(out, store.MCPCompanionPin{Name: c.Name, Source: c.Source(), Installed: made[i].Program, SHA256: made[i].SHA256})
	}
	return out, nil
}

// maxRedirects bounds how far downloadHosts follows a download's redirects.
const maxRedirects = 10

// downloadHosts are the hosts an install's companion downloads reach: those their addresses
// name, and those they redirect to, which Studio follows from here without fetching the files,
// as a release's download often moves to a storage host. The broker VM reaches them during the
// install only.
func (s *Service) downloadHosts(ctx context.Context, req agentproto.MCPInstall) []string {
	hosts := agentproto.CompanionHosts(req)
	if len(hosts) == 0 {
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	base := defaultTransport
	if s.HTTPClient != nil && s.HTTPClient.Transport != nil {
		base = s.HTTPClient.Transport
	}
	client := &http.Client{Transport: base, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	for _, c := range req.Companions {
		for _, u := range []string{c.URL, c.ChecksumURL} {
			if u == "" || (u == c.ChecksumURL && c.SHA256 != "") {
				continue
			}
			for range maxRedirects {
				r, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
				if err != nil {
					break
				}
				r.Header.Set("Range", "bytes=0-0")
				resp, err := client.Do(r)
				if err != nil {
					break
				}
				resp.Body.Close()
				loc := resp.Header.Get("Location")
				if resp.StatusCode < 300 || resp.StatusCode >= 400 || loc == "" {
					break
				}
				next, err := resp.Request.URL.Parse(loc)
				if err != nil || next.Scheme != "https" || next.Hostname() == "" {
					break
				}
				if h := strings.ToLower(next.Hostname()); !slices.Contains(hosts, h) {
					hosts = append(hosts, h)
				}
				u = next.String()
			}
		}
	}
	return hosts
}

// companionStarts are the companions a server's broker VM should run now: those the last
// install made from their current source, with their secrets' values. None while the server is
// off or not installed. The second value lists the secrets, for masking.
func (s *Service) companionStarts(ctx context.Context, m store.MCPServer) ([]agentproto.StartCompanion, [][]byte, error) {
	out := []agentproto.StartCompanion{}
	if m.Status == "off" || m.Install == nil || m.Install.Path == "" {
		return out, nil, nil
	}
	var secrets [][]byte
	for _, c := range m.Companions {
		pin := pinOf(m, c)
		if pin == nil || pin.Installed == "" {
			continue
		}
		env := maps.Clone(c.Env)
		if env == nil {
			env = map[string]string{}
		}
		for _, name := range slices.Sorted(maps.Keys(c.Secrets)) {
			v, err := s.Vault.Value(ctx, m.EnvironmentID, c.Secrets[name])
			if err != nil {
				return nil, nil, fmt.Errorf("the secret of companion %s's %s: %w", c.Name, name, err)
			}
			env[name] = v
			secrets = append(secrets, []byte(v))
		}
		out = append(out, agentproto.StartCompanion{Name: c.Name, Command: append([]string{pin.Installed}, c.Args...), Env: env,
			ReadyPort: c.ReadyPort, ReadyTimeout: c.ReadyTimeout})
	}
	return out, secrets, nil
}

// companionSecrets are the values of a server's companions' secrets, for masking.
func (s *Service) companionSecrets(ctx context.Context, m store.MCPServer, c store.MCPCompanion) [][]byte {
	var out [][]byte
	for _, id := range c.Secrets {
		if v, err := s.Vault.Value(ctx, m.EnvironmentID, id); err == nil && v != "" {
			out = append(out, []byte(v))
		}
	}
	return out
}

// companionWatch is what Studio knows of a broker VM's companions.
type companionWatch struct {
	brokerID string
	// key names the set of companions Studio last had the VM run.
	key    string
	states agentproto.MCPCompanionStates // in the host's clock
	alive  bool                          // the watch runs
	cancel context.CancelFunc
}

// ensureCompanions has a server's running broker VM run its companions as configured, and
// watches them. It returns how long a process of the server may wait for their ready ports.
func (s *Service) ensureCompanions(ctx context.Context, m store.MCPServer, brokerID string) (time.Duration, error) {
	starts, secrets, err := s.companionStarts(ctx, m)
	if err != nil {
		return 0, err
	}
	var wait time.Duration
	for _, c := range starts {
		if c.ReadyPort > 0 {
			wait += time.Duration(c.ReadyWait()) * time.Second
		}
	}
	b, err := json.Marshal(starts)
	if err != nil {
		return 0, err
	}
	sum := sha256.Sum256(b)
	key := hex.EncodeToString(sum[:])
	s.mu.Lock()
	w := s.brokers.companions[m.ID]
	live := w != nil && w.alive && w.brokerID == brokerID
	switch {
	case live && w.key == key:
		s.mu.Unlock()
		return wait, nil
	case !live && len(starts) == 0 && len(m.Companions) == 0:
		// Nothing runs or should: a server without companions never asks.
		s.mu.Unlock()
		return 0, nil
	}
	s.mu.Unlock()
	states, err := s.Guest.SetCompanions(ctx, brokerID, agentproto.MCPCompanions{Server: m.Slug, Companions: starts})
	if err != nil {
		return 0, maskErr(fmt.Errorf("Studio couldn't start the companion programs: %w", err), secrets)
	}
	s.mu.Lock()
	if s.brokers.companions == nil {
		s.brokers.companions = map[string]*companionWatch{}
	}
	w = s.brokers.companions[m.ID]
	if w == nil || !w.alive || w.brokerID != brokerID {
		if w != nil && w.cancel != nil {
			w.cancel()
		}
		wctx, cancel := context.WithCancel(context.Background())
		w = &companionWatch{brokerID: brokerID, alive: true, cancel: cancel}
		s.brokers.companions[m.ID] = w
		go s.watchCompanions(wctx, m, w)
	}
	w.key, w.states = key, states.InHostClock(time.Now().Unix())
	s.mu.Unlock()
	s.publish(m.EnvironmentID, m.ID)
	return wait, nil
}

// watchCompanions follows how a broker VM's companions stand until the VM stops or Studio
// stops watching, and tells open tabs of each change.
func (s *Service) watchCompanions(ctx context.Context, m store.MCPServer, w *companionWatch) {
	err := s.Guest.WatchCompanions(ctx, w.brokerID, m.Slug, func(st agentproto.MCPCompanionStates) {
		s.mu.Lock()
		current := s.brokers.companions[m.ID] == w
		if current {
			w.states = st.InHostClock(time.Now().Unix())
		}
		s.mu.Unlock()
		if current {
			s.publish(m.EnvironmentID, m.ID)
		}
	})
	s.mu.Lock()
	current := s.brokers.companions[m.ID] == w
	if current {
		w.alive, w.states = false, agentproto.MCPCompanionStates{}
	}
	s.mu.Unlock()
	if current {
		if err != nil && ctx.Err() == nil {
			s.log().Debug("watching an MCP server's companions ended", "mcp", m.Slug, "err", err)
		}
		s.publish(m.EnvironmentID, m.ID)
	}
}

// stopCompanions has a server's broker VM stop its companions, as before an install or a reset
// of its home. ensureCompanions starts them again.
func (s *Service) stopCompanions(ctx context.Context, m store.MCPServer, brokerID string) error {
	s.mu.Lock()
	w := s.brokers.companions[m.ID]
	live := w != nil && w.alive && w.brokerID == brokerID
	s.mu.Unlock()
	if !live && len(m.Companions) == 0 {
		return nil
	}
	if _, err := s.Guest.SetCompanions(ctx, brokerID, agentproto.MCPCompanions{Server: m.Slug, Companions: []agentproto.StartCompanion{}}); err != nil {
		return fmt.Errorf("Studio couldn't stop the companion programs: %w", err)
	}
	s.mu.Lock()
	if w := s.brokers.companions[m.ID]; w != nil {
		w.key = ""
	}
	s.mu.Unlock()
	return nil
}

// forgetCompanions makes the next ensureCompanions send the set again: an install stops a
// server's companions in the VM.
func (s *Service) forgetCompanions(mcpID string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if w := s.brokers.companions[mcpID]; w != nil {
		w.key = ""
	}
}

// dropCompanions stops watching a server's companions: the server or its VM is gone.
func (s *Service) dropCompanions(mcpID string) {
	s.mu.Lock()
	w := s.brokers.companions[mcpID]
	delete(s.brokers.companions, mcpID)
	delete(s.brokers.viewers, mcpID)
	s.mu.Unlock()
	if w != nil && w.cancel != nil {
		w.cancel()
	}
}

// keepsRunning tells whether a server's broker VM stays up for a companion in keep mode that
// the install made.
func keepsRunning(m store.MCPServer) bool {
	if !IsPackage(m) || m.Status == "off" || m.Install == nil || m.Install.Path == "" {
		return false
	}
	return slices.ContainsFunc(m.Companions, func(c store.MCPCompanion) bool {
		return c.Mode == store.CompanionKeep && pinOf(m, c) != nil
	})
}

// keepCompanions starts the broker VMs of servers with a companion in keep mode, and their
// companions, once a minute: after Studio started, after a VM stopped, or after the server was
// turned on.
func (s *Service) keepCompanions(ctx context.Context) error {
	if s.Brokers == nil || s.Guest == nil {
		return nil
	}
	envs, err := s.Store.Environments(ctx)
	if err != nil {
		return err
	}
	for _, env := range envs {
		list, err := s.Store.MCPServers(ctx, env.ID)
		if err != nil {
			return err
		}
		for _, m := range list {
			if !keepsRunning(m) || s.Installing(m.ID) {
				continue
			}
			if err := s.runCompanions(ctx, m); err != nil {
				s.log().Warn("keeping an MCP server's companions running", "mcp", m.Slug, "err", err)
			}
		}
	}
	return nil
}

// runCompanions starts a server's broker VM if need be, and its companions.
func (s *Service) runCompanions(ctx context.Context, m store.MCPServer) error {
	sb, err := s.broker(ctx, m)
	if err != nil {
		return fmt.Errorf("Studio couldn't start the broker VM: %w", err)
	}
	_, err = s.ensureCompanions(ctx, m, sb.ID)
	return err
}

// syncCompanions applies a change of a server's companions or status: a running broker VM
// runs them as they are now, and one a companion keeps running starts, in the background.
func (s *Service) syncCompanions(ctx context.Context, m store.MCPServer) {
	if s.Brokers == nil || s.Guest == nil || !IsPackage(m) || s.Installing(m.ID) {
		return
	}
	sb, status, err := s.Brokers.BrokerStatus(ctx, m.EnvironmentID, m.ID)
	runs := err == nil && brokerRuns(status)
	if !runs && !keepsRunning(m) {
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Minute)
		defer cancel()
		var err error
		if runs {
			s.touchBroker(m)
			_, err = s.ensureCompanions(ctx, m, sb.ID)
		} else {
			err = s.runCompanions(ctx, m)
		}
		if err != nil {
			s.log().Warn("applying an MCP server's companions", "mcp", m.Slug, "err", err)
		}
	}()
}

// CompanionStatus is how a companion stands, for the API.
type CompanionStatus struct {
	Name  string `json:"name"`
	State string `json:"state" enum:"not-installed,stopped,starting,waiting,running,exited" doc:"not-installed: the last install didn't make it from its current source, so it waits for a reinstall. stopped: the broker VM doesn't run it, as while the VM is stopped. waiting: it runs, and its ready port doesn't answer yet. exited: it exited or couldn't start, and starts again at next"`
	// Code is the exit code of the last run.
	Code     int        `json:"code,omitempty" doc:"The exit code of its last run; -1 when a signal ended it or it couldn't start"`
	Error    string     `json:"error,omitempty" doc:"Why it couldn't start, or why its ready port doesn't answer"`
	Restarts int        `json:"restarts" doc:"How often it started again since the broker VM started"`
	Started  *time.Time `json:"started,omitempty" doc:"When its program last started"`
	Next     *time.Time `json:"next,omitempty" doc:"When Studio starts it again, for exited"`
	Program  string     `json:"program,omitempty" doc:"The program in the broker VM, as the install made it"`
	SHA256   string     `json:"sha256,omitempty" doc:"The download's SHA-256 the install pinned: a reinstall from the same source must find it"`
}

// CompanionStatuses says how each of a server's companions stands.
func (s *Service) CompanionStatuses(m store.MCPServer) []CompanionStatus {
	out := []CompanionStatus{}
	s.mu.Lock()
	var states []agentproto.MCPCompanionState
	if w := s.brokers.companions[m.ID]; w != nil && w.alive {
		states = w.states.Companions
	}
	s.mu.Unlock()
	for _, c := range m.Companions {
		st := CompanionStatus{Name: c.Name, State: "stopped"}
		pin := pinOf(m, c)
		if pin == nil || m.Install == nil || m.Install.Path == "" {
			st.State = "not-installed"
			out = append(out, st)
			continue
		}
		st.Program, st.SHA256 = pin.Installed, pin.SHA256
		if i := slices.IndexFunc(states, func(g agentproto.MCPCompanionState) bool { return g.Name == c.Name }); i >= 0 {
			g := states[i]
			st.State, st.Code, st.Error, st.Restarts = g.State, g.Code, g.Error, g.Restarts
			if g.Started > 0 {
				t := time.Unix(g.Started, 0).UTC()
				st.Started = &t
			}
			if g.Next > 0 {
				t := time.Unix(g.Next, 0).UTC()
				st.Next = &t
			}
		}
		out = append(out, st)
	}
	return out
}

// companionRuns tells whether a server's companion runs, as far as Studio knows.
func (s *Service) companionRuns(mcpID, name string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	w := s.brokers.companions[mcpID]
	if w == nil || !w.alive {
		return false
	}
	return slices.ContainsFunc(w.states.Companions, func(g agentproto.MCPCompanionState) bool {
		return g.Name == name && g.State != agentproto.CompanionExited
	})
}

// RestartCompanion starts a server's companion again at once. While the broker VM is stopped it
// starts the VM, with all the server's companions.
func (s *Service) RestartCompanion(ctx context.Context, m store.MCPServer, name string) error {
	c, err := companionOf(m, name)
	if err != nil {
		return err
	}
	switch {
	case s.Brokers == nil || s.Guest == nil:
		return invalid("%v", errNoBrokers)
	case s.Installing(m.ID):
		return ErrInstalling
	case m.Status == "off":
		return invalid("%s is off: turn it on first", m.Title)
	case pinOf(m, c) == nil || m.Install == nil || m.Install.Path == "":
		return invalid("companion %s isn't installed from its current source: reinstall the server", name)
	}
	sb, status, err := s.Brokers.BrokerStatus(ctx, m.EnvironmentID, m.ID)
	if err != nil || !brokerRuns(status) {
		return s.runCompanions(ctx, m)
	}
	s.touchBroker(m)
	if _, err := s.ensureCompanions(ctx, m, sb.ID); err != nil {
		return err
	}
	return s.Guest.RestartCompanion(ctx, sb.ID, agentproto.MCPCompanionRef{Server: m.Slug, Name: name})
}

// CompanionLog returns the tail of a companion's output as plain text, its secrets masked:
// empty while the broker VM doesn't run.
func (s *Service) CompanionLog(ctx context.Context, m store.MCPServer, name string) (string, error) {
	c, err := companionOf(m, name)
	if err != nil {
		return "", err
	}
	if s.Brokers == nil || s.Guest == nil {
		return "", nil
	}
	sb, status, err := s.Brokers.BrokerStatus(ctx, m.EnvironmentID, m.ID)
	if err != nil || !brokerRuns(status) {
		return "", nil
	}
	out, err := s.Guest.CompanionLog(ctx, sb.ID, agentproto.MCPCompanionRef{Server: m.Slug, Name: name})
	if err != nil {
		if strings.Contains(err.Error(), "doesn't run") {
			return "", nil
		}
		return "", err
	}
	return string(mask([]byte(out), s.companionSecrets(ctx, m, c))), nil
}

// CompanionTerminal attaches to a companion's terminal: its program's screen, which takes keys,
// never a shell. The broker VM stays up while a terminal is open; release ends that. While the
// VM doesn't run it is ErrBrokerStopped.
func (s *Service) CompanionTerminal(ctx context.Context, m store.MCPServer, name string, cols, rows uint16) (*agentchan.PTY, func(), error) {
	if _, err := companionOf(m, name); err != nil {
		return nil, nil, err
	}
	if s.Brokers == nil || s.Guest == nil {
		return nil, nil, ErrBrokerStopped
	}
	sb, status, err := s.Brokers.BrokerStatus(ctx, m.EnvironmentID, m.ID)
	if err != nil || !brokerRuns(status) {
		return nil, nil, ErrBrokerStopped
	}
	pty, err := s.Guest.OpenCompanionTerminal(ctx, sb.ID, agentproto.MCPCompanionRef{Server: m.Slug, Name: name}, cols, rows)
	if err != nil {
		return nil, nil, err
	}
	s.mu.Lock()
	if s.brokers.viewers == nil {
		s.brokers.viewers = map[string]int{}
	}
	s.brokers.viewers[m.ID]++
	s.mu.Unlock()
	s.touchBroker(m)
	release := func() {
		s.mu.Lock()
		if s.brokers.viewers[m.ID]--; s.brokers.viewers[m.ID] <= 0 {
			delete(s.brokers.viewers, m.ID)
		}
		s.mu.Unlock()
		s.touchBroker(m)
	}
	return pty, release, nil
}

// companionCommands are the commands a server's companions run, by name, as its page shows
// them before and after the install.
func companionCommands(slug string, list []store.MCPCompanion, install *store.MCPInstall) map[string]string {
	out := map[string]string{}
	m := store.MCPServer{Slug: slug, Install: install}
	for _, c := range list {
		program := ""
		if pin := pinOf(m, c); pin != nil && pin.Installed != "" {
			program = pin.Installed
		} else {
			program = expectedCompanion(slug, install, c)
		}
		out[c.Name] = shellLine(append([]string{program}, c.Args...))
	}
	return out
}

// expectedCompanion is where an install will most likely put companion c's program.
func expectedCompanion(slug string, install *store.MCPInstall, c store.MCPCompanion) string {
	dir := agentproto.MCPDir(slug)
	switch {
	case c.Program != "" && install != nil && install.Registry == agentproto.RegistryPyPI:
		return dir + "/venv/bin/" + c.Program
	case c.Program != "":
		return dir + "/node_modules/.bin/" + c.Program
	case c.Path != "":
		return dir + "/" + agentproto.CompanionsDir + "/" + c.Name + "/" + strings.TrimPrefix(c.Path, "./")
	}
	u, err := resolveCompanionURL(c.URL)
	if err != nil {
		u = c.URL
	}
	return dir + "/" + agentproto.CompanionsDir + "/" + c.Name + "/" + agentproto.CompanionFile(u)
}
