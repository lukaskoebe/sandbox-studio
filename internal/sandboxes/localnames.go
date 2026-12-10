package sandboxes

import (
	"context"
	"strings"
	"sync"
	"time"

	"github.com/lukaskoebe/sandbox-studio/internal/runtime"
	"github.com/lukaskoebe/sandbox-studio/internal/store"
)

// localNameRefuser is the part of the runtime that knows whether a VM looks up names under
// .local at all (runtime.Runtime.RefusesLocalNames).
type localNameRefuser interface {
	RefusesLocalNames(ctx context.Context, name string) (bool, error)
}

var _ localNameRefuser = (*runtime.Runtime)(nil)

// localNamesTTL is how long a view trusts what it read of an environment's local network list.
const localNamesTTL = 10 * time.Second

// localNames caches, for views, which environments list a name under .local and which VMs
// can't look one up.
type localNames struct {
	mu   sync.Mutex
	envs map[string]listsLocal
	vms  map[string]bool // VM name → refuses; a VM never changes, and a new generation has a new name
}

type listsLocal struct {
	at    time.Time
	lists bool
}

// localNamesRefused reports whether sb's environment lists a name under .local on its local
// network list that sb's VM can't look up: one made before Create turned microsandbox's rebind
// protection off, or forked or restored from such a one. The runtime is only asked for a
// sandbox of an environment with such a name, once per VM. What can't be read counts as no.
func (m *Manager) localNamesRefused(sb store.Sandbox) bool {
	refuser, ok := m.Runtime.(localNameRefuser)
	if !ok || m.Store == nil {
		return false
	}
	c := &m.localNames
	c.mu.Lock()
	defer c.mu.Unlock()
	env, ok := c.envs[sb.EnvironmentID]
	if !ok || time.Since(env.at) >= localNamesTTL {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		hosts, err := m.Store.PrivateHosts(ctx, sb.EnvironmentID)
		cancel()
		env = listsLocal{at: time.Now()}
		for _, h := range hosts {
			env.lists = env.lists || localName(h.Host)
		}
		if err != nil {
			m.Log.Warn("read the local network list", "environment", sb.EnvironmentID, "err", err)
		}
		if c.envs == nil {
			c.envs = map[string]listsLocal{}
		}
		c.envs[sb.EnvironmentID] = env
	}
	if !env.lists {
		return false
	}
	vm := VMName(sb)
	if refuses, ok := c.vms[vm]; ok {
		return refuses
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	refuses, err := refuser.RefusesLocalNames(ctx, vm)
	if err != nil {
		// A VM that isn't there yet, or is gone: ask again at the next view.
		return false
	}
	if c.vms == nil {
		c.vms = map[string]bool{}
	}
	c.vms[vm] = refuses
	return refuses
}

// localName reports whether host, an entry of a local network list, is a name under .local.
func localName(host string) bool {
	host = strings.TrimSuffix(strings.ToLower(strings.TrimSpace(host)), ".")
	return host == "local" || strings.HasSuffix(host, ".local")
}
