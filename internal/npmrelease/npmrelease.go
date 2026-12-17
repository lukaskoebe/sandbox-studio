// Package npmrelease looks up the newest stable release of a harness, which a sandbox's can
// update to (docs/harnesses.md): of its npm package, or of OpenCode, which isn't on npm, its
// GitHub release. Studio asks only when the user opens an update,
// and remembers the answer for a while.
package npmrelease

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/lukaskoebe/sandbox-studio/internal/agentproto"
)

// Registry is npm's public registry.
const Registry = "https://registry.npmjs.org"

// GitHub is GitHub's API.
const GitHub = "https://api.github.com"

const (
	ttl     = 10 * time.Minute
	timeout = 15 * time.Second
)

// Finder finds packages' newest stable releases.
type Finder struct {
	Client   *http.Client // a client with a 15 s timeout when nil
	Registry string       // Registry when empty
	GitHub   string       // GitHub when empty
	Now      func() time.Time

	mu    sync.Mutex
	known map[string]found
}

type found struct {
	version string
	at      time.Time
}

// Harness is the newest stable release of harness, a key of agentproto.HarnessPackages.
func (f *Finder) Harness(ctx context.Context, harness string) (string, error) {
	if harness == "opencode" {
		return f.remembered(ctx, agentproto.OpenCodeRepo, f.fetchGitHub)
	}
	pkg, ok := agentproto.HarnessPackages[harness]
	if !ok {
		return "", fmt.Errorf("no release of %q is known", harness)
	}
	return f.Stable(ctx, pkg)
}

// Stable is pkg's newest stable release: its "stable" dist-tag where it has one, as Claude
// Code does, else its "latest".
func (f *Finder) Stable(ctx context.Context, pkg string) (string, error) {
	return f.remembered(ctx, pkg, f.fetch)
}

// remembered is fetch's answer for name, kept for a while.
func (f *Finder) remembered(ctx context.Context, name string, fetch func(context.Context, string) (string, error)) (string, error) {
	now := time.Now
	if f.Now != nil {
		now = f.Now
	}
	f.mu.Lock()
	if v, ok := f.known[name]; ok && now().Sub(v.at) < ttl {
		f.mu.Unlock()
		return v.version, nil
	}
	f.mu.Unlock()

	v, err := fetch(ctx, name)
	if err != nil {
		return "", err
	}
	f.mu.Lock()
	if f.known == nil {
		f.known = map[string]found{}
	}
	f.known[name] = found{v, now()}
	f.mu.Unlock()
	return v, nil
}

func (f *Finder) client() *http.Client {
	if f.Client != nil {
		return f.Client
	}
	return &http.Client{Timeout: timeout}
}

// fetchGitHub is the version of the newest release of repo, "owner/name", that is no prerelease:
// its tag without the v.
func (f *Finder) fetchGitHub(ctx context.Context, repo string) (string, error) {
	api := f.GitHub
	if api == "" {
		api = GitHub
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, strings.TrimSuffix(api, "/")+"/repos/"+repo+"/releases/latest", nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("User-Agent", "sandbox-studio")
	res, err := f.client().Do(req)
	if err != nil {
		return "", fmt.Errorf("asking GitHub for %s's releases: %w", repo, err)
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return "", fmt.Errorf("asking GitHub for %s's releases: %s", repo, res.Status)
	}
	var release struct {
		Tag string `json:"tag_name"`
	}
	if err := json.NewDecoder(io.LimitReader(res.Body, 4<<20)).Decode(&release); err != nil {
		return "", fmt.Errorf("reading %s's newest release: %w", repo, err)
	}
	v := strings.TrimPrefix(release.Tag, "v")
	if !agentproto.HarnessVersionPattern.MatchString(v) {
		return "", fmt.Errorf("GitHub's newest release of %s is %q, not a version", repo, release.Tag)
	}
	return v, nil
}

func (f *Finder) fetch(ctx context.Context, pkg string) (string, error) {
	registry := f.Registry
	if registry == "" {
		registry = Registry
	}
	// A scoped name is one path segment, its slash escaped, as npm asks for it.
	url := strings.TrimSuffix(registry, "/") + "/-/package/" + strings.ReplaceAll(pkg, "/", "%2f") + "/dist-tags"
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", "sandbox-studio")
	res, err := f.client().Do(req)
	if err != nil {
		return "", fmt.Errorf("asking npm for %s's releases: %w", pkg, err)
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return "", fmt.Errorf("asking npm for %s's releases: %s", pkg, res.Status)
	}
	var tags map[string]string
	if err := json.NewDecoder(io.LimitReader(res.Body, 64<<10)).Decode(&tags); err != nil {
		return "", fmt.Errorf("reading %s's releases: %w", pkg, err)
	}
	for _, tag := range []string{"stable", "latest"} {
		if v := tags[tag]; v != "" {
			if !agentproto.HarnessVersionPattern.MatchString(v) {
				return "", fmt.Errorf("npm's %s release of %s is %q, not a version", tag, pkg, v)
			}
			return v, nil
		}
	}
	return "", errors.New("npm names no stable release of " + pkg)
}
