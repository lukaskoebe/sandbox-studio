package doctor

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

// Registry checks anonymously that an OCI registry serves an image manifest.
type Registry struct {
	Client *http.Client
	Scheme string // "https" when empty; tests use "http"
}

var manifestTypes = strings.Join([]string{
	"application/vnd.oci.image.index.v1+json",
	"application/vnd.oci.image.manifest.v1+json",
	"application/vnd.docker.distribution.manifest.list.v2+json",
	"application/vnd.docker.distribution.manifest.v2+json",
}, ", ")

// Pullable fetches the manifest's headers for ref, such as
// ghcr.io/owner/image@sha256:… or ghcr.io/owner/image:tag, getting an anonymous pull
// token first when the registry asks for one.
func (r *Registry) Pullable(ctx context.Context, ref string) error {
	resp, err := r.manifest(ctx, http.MethodHead, ref)
	if err != nil {
		return err
	}
	resp.Body.Close()
	return manifestStatus(resp)
}

// maxManifest bounds the manifest Manifest reads: an index of every platform is a few KiB.
const maxManifest = 4 << 20

// Manifest fetches the manifest or index ref names, anonymously like Pullable, and returns
// its media type and bytes.
func (r *Registry) Manifest(ctx context.Context, ref string) (string, []byte, error) {
	resp, err := r.manifest(ctx, http.MethodGet, ref)
	if err != nil {
		return "", nil, err
	}
	defer resp.Body.Close()
	if err := manifestStatus(resp); err != nil {
		return "", nil, err
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxManifest+1))
	if err != nil {
		return "", nil, err
	}
	if len(body) > maxManifest {
		return "", nil, errors.New("the registry sent a manifest of more than 4 MiB")
	}
	mediaType, _, _ := strings.Cut(resp.Header.Get("Content-Type"), ";")
	return strings.TrimSpace(mediaType), body, nil
}

// manifest requests ref's manifest with method, with an anonymous token when the registry
// asks for one. The caller closes the body.
func (r *Registry) manifest(ctx context.Context, method, ref string) (*http.Response, error) {
	host, repo, reference, err := splitRef(ref)
	if err != nil {
		return nil, err
	}
	scheme := r.Scheme
	if scheme == "" {
		scheme = "https"
	}
	manifest := fmt.Sprintf("%s://%s/v2/%s/manifests/%s", scheme, host, repo, reference)
	resp, err := r.request(ctx, method, manifest, "")
	if err != nil || resp.StatusCode != http.StatusUnauthorized {
		return resp, err
	}
	resp.Body.Close()
	token, err := r.token(ctx, resp.Header.Get("WWW-Authenticate"), repo)
	if err != nil {
		return nil, err
	}
	return r.request(ctx, method, manifest, token)
}

func manifestStatus(resp *http.Response) error {
	switch {
	case resp.StatusCode/100 == 2:
		return nil
	case resp.StatusCode == http.StatusNotFound:
		return errors.New("the registry has no such image")
	case resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden:
		return errors.New("the image is not public")
	}
	return fmt.Errorf("the registry answered %s", resp.Status)
}

func (r *Registry) request(ctx context.Context, method, u, token string) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, method, u, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", manifestTypes)
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	return r.Client.Do(req)
}

// token gets an anonymous pull token from the realm named in a Bearer challenge.
func (r *Registry) token(ctx context.Context, challenge, repo string) (string, error) {
	scheme, params, _ := strings.Cut(challenge, " ")
	if !strings.EqualFold(scheme, "Bearer") {
		return "", errors.New("the registry wants credentials")
	}
	p := parseChallenge(params)
	realm, err := url.Parse(p["realm"])
	if err != nil || p["realm"] == "" {
		return "", errors.New("the registry sent no token realm")
	}
	q := realm.Query()
	if p["service"] != "" {
		q.Set("service", p["service"])
	}
	scope := p["scope"]
	if scope == "" {
		scope = "repository:" + repo + ":pull"
	}
	q.Set("scope", scope)
	realm.RawQuery = q.Encode()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, realm.String(), nil)
	if err != nil {
		return "", err
	}
	resp, err := r.Client.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("the registry refused an anonymous token: %s", resp.Status)
	}
	var body struct {
		Token       string `json:"token"`
		AccessToken string `json:"access_token"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&body); err != nil {
		return "", err
	}
	if body.Token != "" {
		return body.Token, nil
	}
	return body.AccessToken, nil
}

// parseChallenge reads key="value" pairs separated by commas.
func parseChallenge(s string) map[string]string {
	out := map[string]string{}
	for s != "" {
		s = strings.TrimLeft(s, " ,")
		key, rest, ok := strings.Cut(s, "=")
		if !ok {
			break
		}
		var value string
		if strings.HasPrefix(rest, `"`) {
			end := strings.Index(rest[1:], `"`)
			if end < 0 {
				break
			}
			value, s = rest[1:1+end], rest[2+end:]
		} else {
			value, s, _ = strings.Cut(rest, ",")
		}
		out[strings.ToLower(strings.TrimSpace(key))] = value
	}
	return out
}

// splitRef splits host/repo[:tag][@digest] into its parts; a digest wins over a tag.
func splitRef(ref string) (host, repo, reference string, err error) {
	host, rest, ok := strings.Cut(ref, "/")
	if !ok || rest == "" {
		return "", "", "", fmt.Errorf("%q names no registry", ref)
	}
	name, digest, hasDigest := strings.Cut(rest, "@")
	tag := "latest"
	if i := strings.LastIndex(name, ":"); i > strings.LastIndex(name, "/") {
		name, tag = name[:i], name[i+1:]
	}
	if hasDigest {
		return host, name, digest, nil
	}
	return host, name, tag, nil
}

// dockerConfig is the path of Docker's client config: $DOCKER_CONFIG/config.json, or
// ~/.docker/config.json.
func dockerConfig() string {
	if dir := os.Getenv("DOCKER_CONFIG"); dir != "" {
		return filepath.Join(dir, "config.json")
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	return filepath.Join(home, ".docker", "config.json")
}

// DockerLogins returns the registry hosts that Docker's config at path has a login for: the
// keys of "auths" and "credHelpers". The credentials themselves are skipped unread. No file
// means no logins.
func DockerLogins(path string) ([]string, error) {
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) || path == "" {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var config struct {
		Auths       map[string]json.RawMessage `json:"auths"`
		CredHelpers map[string]json.RawMessage `json:"credHelpers"`
	}
	if err := json.Unmarshal(data, &config); err != nil {
		return nil, fmt.Errorf("docker config: %w", err)
	}
	var hosts []string
	for _, keys := range []map[string]json.RawMessage{config.Auths, config.CredHelpers} {
		for key := range keys {
			// Old configs key auths by URL, such as https://index.docker.io/v1/.
			key = strings.TrimPrefix(strings.TrimPrefix(key, "https://"), "http://")
			host, _, _ := strings.Cut(key, "/")
			if host != "" && !slices.Contains(hosts, host) {
				hosts = append(hosts, host)
			}
		}
	}
	slices.Sort(hosts)
	return hosts, nil
}
