package mcp

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"strings"
	"time"

	"github.com/lukaskoebe/sandbox-studio/internal/agentproto"
	"github.com/lukaskoebe/sandbox-studio/internal/harness"
	"github.com/lukaskoebe/sandbox-studio/internal/store"
)

// SystemFiles are the harnesses' system-wide MCP config for a computer: entries for the
// servers assigned to it, and the locks that keep others out (harness.MCPSystemFiles). The
// sandbox manager sends them with the computer's config whenever the guest connects and
// whenever a server changes. A computer without servers gets Codex's defaults alone. Build, browser
// and system VMs get none.
func (s *Service) SystemFiles(ctx context.Context, sb store.Sandbox) ([]agentproto.SystemFile, error) {
	servers, err := s.assignedServers(ctx, sb)
	if err != nil {
		return nil, err
	}
	if len(servers) == 0 && sb.BuildJobID == "" && sb.Kind == "" {
		return []agentproto.SystemFile{harness.CodexDefaults()}, nil
	}
	return harness.MCPSystemFiles(servers)
}

func (s *Service) assignedServers(ctx context.Context, sb store.Sandbox) ([]harness.MCPServer, error) {
	if sb.BuildJobID != "" || sb.Kind != "" {
		return nil, nil
	}
	list, err := s.Store.MCPServersFor(ctx, sb)
	if err != nil {
		return nil, err
	}
	out := make([]harness.MCPServer, len(list))
	for i, m := range list {
		out[i] = harness.MCPServer{Name: m.Slug, URL: URL(m.Slug)}
	}
	return out, nil
}

// SetHash names the set of servers a computer has: harnesses read their MCP config when they
// start, so one started with another set needs a restart to get the change.
func (s *Service) SetHash(ctx context.Context, sb store.Sandbox) (string, []string, error) {
	servers, err := s.assignedServers(ctx, sb)
	if err != nil {
		return "", nil, err
	}
	names := make([]string, len(servers))
	h := sha256.New()
	for i, m := range servers {
		names[i] = m.Name
		h.Write([]byte(m.Name + " " + m.URL + "\n"))
	}
	return hex.EncodeToString(h.Sum(nil))[:16], names, nil
}

// startedSet is the set of servers a harness session or chat agent started with.
type startedSet struct {
	sandboxID string
	hash      string
}

// Started records the set of servers a harness session or chat agent of sb starts with; key
// names it, "chat:<id>" or "session:<name>".
func (s *Service) Started(ctx context.Context, sb store.Sandbox, key string) {
	hash, _, err := s.SetHash(ctx, sb)
	if err != nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.started == nil {
		s.started = map[string]startedSet{}
	}
	s.started[sb.ID+"/"+key] = startedSet{sandboxID: sb.ID, hash: hash}
}

// Ended forgets a harness session or chat agent of a sandbox that stopped.
func (s *Service) Ended(sandboxID, key string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.started, sandboxID+"/"+key)
}

// ChatAgent records a chat's agent starting or stopping (chat.Service.OnAgent).
func (s *Service) ChatAgent(envID, sandboxID, chatID string, running bool) {
	key := "chat:" + chatID
	if !running {
		s.Ended(sandboxID, key)
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	sb, err := s.Store.Sandbox(ctx, envID, sandboxID)
	if err != nil {
		return
	}
	s.Started(ctx, sb, key)
}

// SessionStarted records a harness session of a sandbox starting (chat.Service.OnTerminal).
func (s *Service) SessionStarted(envID, sandboxID, name string) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if sb, err := s.Store.Sandbox(ctx, envID, sandboxID); err == nil {
		s.Started(ctx, sb, "session:"+name)
	}
}

// Stale lists the keys of sb's harness sessions and chat agents that started with another set
// of servers than the computer has now: they need Restart to apply. Keys Studio has no record
// of, as those started before Studio did, aren't listed.
func (s *Service) Stale(ctx context.Context, sb store.Sandbox) (hash string, servers []string, stale []string, err error) {
	hash, servers, err = s.SetHash(ctx, sb)
	if err != nil {
		return "", nil, nil, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for k, v := range s.started {
		if v.sandboxID == sb.ID && v.hash != hash {
			stale = append(stale, strings.TrimPrefix(k, sb.ID+"/"))
		}
	}
	return hash, servers, stale, nil
}
