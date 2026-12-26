package imageref

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"
)

// Limits of a registry's answers.
const (
	maxManifest  = 4 << 20
	maxConfig    = 8 << 20
	maxToken     = 1 << 20
	maxLayers    = 512
	maxRedirects = 5
	// MaxHosts bounds the hosts Downloads finds beside the known ones.
	MaxHosts = 16
	// probeLayers is how many layers Downloads follows, the biggest first.
	probeLayers = 8
	cacheFor    = 5 * time.Minute
	cacheMost   = 64
)

// ErrRegistry marks a registry that can't be reached or fails: trying again may work. Any other
// error of Resolve is about the image.
var ErrRegistry = errors.New("the image's registry")

// Client resolves images for one architecture.
type Client struct {
	// Transport reaches the registries. It decides which addresses may be dialed, so it is
	// required: a registry names hosts of its choosing.
	Transport http.RoundTripper
	// Arch is the architecture images are resolved for, as Go and Docker name it: amd64 or arm64.
	Arch string
	// UserAgent is sent with each request.
	UserAgent string
	// Now stands in for time.Now in tests.
	Now func() time.Time

	mu    sync.Mutex
	cache map[string]cached
}

type cached struct {
	at    time.Time
	image Image
}

// Image is what a reference means for one architecture.
type Image struct {
	Ref Ref // as it was asked for
	// Digest is the manifest of the image for the architecture: At(Digest) is always this image.
	Digest string
	// Size is what a pull downloads: the compressed layers, in bytes.
	Size    int64
	Created time.Time // zero when the image doesn't say
	// Volumes are the paths the image declares it keeps data at.
	Volumes []string

	layers []descriptor
}

type descriptor struct {
	MediaType string `json:"mediaType"`
	Digest    string `json:"digest"`
	Size      int64  `json:"size"`
	Platform  *struct {
		OS           string `json:"os"`
		Architecture string `json:"architecture"`
		Variant      string `json:"variant"`
	} `json:"platform"`
}

type manifest struct {
	SchemaVersion int          `json:"schemaVersion"`
	MediaType     string       `json:"mediaType"`
	Manifests     []descriptor `json:"manifests"`
	Config        descriptor   `json:"config"`
	Layers        []descriptor `json:"layers"`
}

var manifestTypes = strings.Join([]string{
	"application/vnd.oci.image.index.v1+json",
	"application/vnd.oci.image.manifest.v1+json",
	"application/vnd.docker.distribution.manifest.list.v2+json",
	"application/vnd.docker.distribution.manifest.v2+json",
}, ", ")

// Resolve finds the image r means now for the client's architecture. An answer is kept for a few
// minutes, so a form and the setup after it ask once; with fresh, the registry is asked again.
func (c *Client) Resolve(ctx context.Context, r Ref, fresh bool) (Image, error) {
	key := r.String()
	now := c.now()
	if !fresh {
		c.mu.Lock()
		hit, ok := c.cache[key]
		c.mu.Unlock()
		if ok && now.Sub(hit.at) < cacheFor {
			return hit.image, nil
		}
	}
	img, err := c.resolve(ctx, r)
	if err != nil {
		return Image{}, err
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.cache == nil {
		c.cache = map[string]cached{}
	}
	maps.DeleteFunc(c.cache, func(_ string, v cached) bool { return now.Sub(v.at) >= cacheFor })
	for k := range c.cache {
		if len(c.cache) < cacheMost {
			break
		}
		delete(c.cache, k)
	}
	c.cache[key] = cached{now, img}
	return img, nil
}

func (c *Client) now() time.Time {
	if c.Now != nil {
		return c.Now()
	}
	return time.Now()
}

func (c *Client) resolve(ctx context.Context, r Ref) (Image, error) {
	s := &session{c: c, ref: r}
	body, dig, err := s.manifest(ctx, cmp.Or(r.Digest, r.Tag))
	if err != nil {
		return Image{}, err
	}
	var m manifest
	if err := json.Unmarshal(body, &m); err != nil {
		return Image{}, fmt.Errorf("%s: its manifest doesn't parse", r)
	}
	if len(m.Manifests) > 0 {
		d, err := c.pick(r, m.Manifests)
		if err != nil {
			return Image{}, err
		}
		if body, dig, err = s.manifest(ctx, d.Digest); err != nil {
			return Image{}, err
		}
		m = manifest{}
		if err := json.Unmarshal(body, &m); err != nil || len(m.Manifests) > 0 {
			return Image{}, fmt.Errorf("%s: its manifest for linux/%s isn't an image's", r, c.Arch)
		}
	}
	if m.SchemaVersion != 2 || !digest.MatchString(m.Config.Digest) {
		return Image{}, fmt.Errorf("%s isn't a container image, or one in a format Studio doesn't read", r)
	}
	img := Image{Ref: r, Digest: dig, layers: m.Layers}
	if len(m.Layers) == 0 || len(m.Layers) > maxLayers {
		return Image{}, fmt.Errorf("%s has %d layers: Studio takes 1 to %d", r, len(m.Layers), maxLayers)
	}
	for _, l := range m.Layers {
		if !digest.MatchString(l.Digest) || l.Size < 0 || l.Size > 1<<40 {
			return Image{}, fmt.Errorf("%s: its manifest has a layer Studio can't read", r)
		}
		if strings.Contains(l.MediaType, "foreign") || strings.Contains(l.MediaType, "nondistributable") || !strings.Contains(l.MediaType, "tar") {
			return Image{}, fmt.Errorf("%s isn't an image Docker runs: it has a layer of type %q", r, l.MediaType)
		}
		img.Size += l.Size
	}
	raw, err := s.blob(ctx, m.Config.Digest, maxConfig)
	if err != nil {
		return Image{}, err
	}
	var config struct {
		OS           string    `json:"os"`
		Architecture string    `json:"architecture"`
		Created      time.Time `json:"created"`
		Config       struct {
			Volumes map[string]json.RawMessage `json:"Volumes"`
		} `json:"config"`
	}
	if err := json.Unmarshal(raw, &config); err != nil {
		return Image{}, fmt.Errorf("%s: its configuration doesn't parse", r)
	}
	if config.OS != "linux" || config.Architecture != c.Arch {
		return Image{}, c.otherArch(r, []string{config.OS + "/" + config.Architecture})
	}
	img.Created = config.Created.UTC()
	img.Volumes = slices.Sorted(maps.Keys(config.Config.Volumes))
	return img, nil
}

// pick is the manifest of an index for the client's architecture, the plain variant of it.
func (c *Client) pick(r Ref, list []descriptor) (descriptor, error) {
	var has []string
	for _, d := range list {
		p := d.Platform
		// Build attestations are in the index as images of an unknown platform.
		if p == nil || p.OS == "unknown" || p.OS == "" {
			continue
		}
		plain := p.Variant == "" || p.Variant == map[string]string{"amd64": "v1", "arm64": "v8"}[c.Arch]
		if p.OS == "linux" && p.Architecture == c.Arch && plain && digest.MatchString(d.Digest) {
			return d, nil
		}
		name := p.OS + "/" + p.Architecture
		if p.Variant != "" {
			name += "/" + p.Variant
		}
		has = append(has, name)
	}
	return descriptor{}, c.otherArch(r, has)
}

func (c *Client) otherArch(r Ref, has []string) error {
	slices.Sort(has)
	has = slices.Compact(has)
	if len(has) > 8 {
		has = append(has[:8], "others")
	}
	built := "none Studio can tell"
	if len(has) > 0 {
		built = plainText(strings.Join(has, ", "))
	}
	return fmt.Errorf("%s has no build for linux/%s, which this computer's VMs run: it has %s", r, c.Arch, built)
}

// Downloads are the hosts a pull of img reaches: the known ones of its registry, and those its
// token and layers are really sent from, which it finds by asking for the first byte of the
// biggest layers. A layer may come from another host at the next request.
func (c *Client) Downloads(ctx context.Context, img Image) ([]string, error) {
	s := &session{c: c, ref: img.Ref}
	layers := slices.Clone(img.layers)
	slices.SortStableFunc(layers, func(a, b descriptor) int { return cmp.Compare(b.Size, a.Size) })
	for _, l := range layers[:min(len(layers), probeLayers)] {
		resp, err := s.get(ctx, "blobs/"+l.Digest, "bytes=0-0")
		if err != nil {
			return nil, err
		}
		resp.Body.Close()
	}
	out := img.Ref.Hosts()
	for _, h := range s.hosts {
		if !slices.Contains(out, h) && len(out) < len(img.Ref.Hosts())+MaxHosts {
			out = append(out, h)
		}
	}
	return out, nil
}

// session is a few requests to one repository, with the anonymous token they share and the
// hosts they reached.
type session struct {
	c     *Client
	ref   Ref
	token string
	asked bool // for a token
	hosts []string
}

// manifest reads the manifest of a tag or digest, and its digest: what it hashes to, whatever
// the registry says.
func (s *session) manifest(ctx context.Context, reference string) ([]byte, string, error) {
	resp, err := s.get(ctx, "manifests/"+reference, "")
	if err != nil {
		return nil, "", err
	}
	defer resp.Body.Close()
	body, err := s.read(resp.Body, maxManifest, "manifest")
	if err != nil {
		return nil, "", err
	}
	sum := sha256.Sum256(body)
	got := "sha256:" + hex.EncodeToString(sum[:])
	if digest.MatchString(reference) && got != reference {
		return nil, "", fmt.Errorf("%s: the registry answered with another image than the digest asked for", s.ref)
	}
	return body, got, nil
}

// maxTagPages and maxTags bound a list of tags: a registry may send as few as it likes a page.
const (
	maxTagPages = 20
	maxTags     = 20_000
)

// Tags are the tags of r's repository, in the registry's order, up to a bound.
func (c *Client) Tags(ctx context.Context, r Ref) ([]string, error) {
	s := &session{c: c, ref: r}
	var out []string
	query := "?n=1000"
	for range maxTagPages {
		resp, err := s.get(ctx, "tags/list"+query, "")
		if err != nil {
			return nil, err
		}
		body, err := s.read(resp.Body, maxManifest, "list of tags")
		resp.Body.Close()
		if err != nil {
			return nil, err
		}
		var list struct {
			Tags []string `json:"tags"`
		}
		if err := json.Unmarshal(body, &list); err != nil {
			return nil, fmt.Errorf("%s: its list of tags doesn't parse", r.Name())
		}
		for _, t := range list.Tags {
			if ValidTag(t) && len(out) < maxTags {
				out = append(out, t)
			}
		}
		// The next page is after the last tag: of its address only the query is taken.
		next := nextQuery(resp.Header.Get("Link"))
		if next == "" || next == query || len(out) >= maxTags {
			break
		}
		query = next
	}
	return out, nil
}

// nextQuery is the query of a Link header's rel="next", empty without one.
func nextQuery(link string) string {
	for part := range strings.SplitSeq(link, ",") {
		at, rel, ok := strings.Cut(part, ">")
		if !ok || !strings.Contains(strings.ReplaceAll(rel, `"`, ""), "rel=next") {
			continue
		}
		u, err := url.Parse(strings.TrimPrefix(strings.TrimSpace(at), "<"))
		if err != nil || u.RawQuery == "" {
			return ""
		}
		return "?" + u.Query().Encode()
	}
	return ""
}

func (s *session) blob(ctx context.Context, dig string, limit int64) ([]byte, error) {
	resp, err := s.get(ctx, "blobs/"+dig, "")
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	body, err := s.read(resp.Body, limit, "configuration")
	if err != nil {
		return nil, err
	}
	sum := sha256.Sum256(body)
	if "sha256:"+hex.EncodeToString(sum[:]) != dig {
		return nil, fmt.Errorf("%s: the registry answered with another configuration than its digest names", s.ref)
	}
	return body, nil
}

func (s *session) read(r io.Reader, limit int64, what string) ([]byte, error) {
	body, err := io.ReadAll(io.LimitReader(r, limit+1))
	if err != nil {
		return nil, s.unreachable(s.ref.api(), err)
	}
	if int64(len(body)) > limit {
		return nil, fmt.Errorf("%s: its %s is larger than %d MiB", s.ref, what, limit>>20)
	}
	return body, nil
}

func (s *session) unreachable(host string, err error) error {
	return fmt.Errorf("%w can't be reached: %s: %w", ErrRegistry, host, err)
}

// get asks for a path of the repository, with an anonymous token when the registry wants one,
// and answers a response of status 2xx.
func (s *session) get(ctx context.Context, path, byteRange string) (*http.Response, error) {
	u := "https://" + s.ref.api() + "/v2/" + s.ref.Repository + "/" + path
	for {
		resp, err := s.follow(ctx, u, byteRange)
		if err != nil {
			return nil, err
		}
		if resp.StatusCode/100 == 2 {
			return resp, nil
		}
		resp.Body.Close()
		if resp.StatusCode == http.StatusUnauthorized && !s.asked {
			s.asked = true
			if err := s.authorize(ctx, resp.Header.Get("WWW-Authenticate")); err != nil {
				return nil, err
			}
			continue
		}
		return nil, s.refused(resp)
	}
}

// refused says why a registry didn't answer with what was asked.
func (s *session) refused(resp *http.Response) error {
	switch resp.StatusCode {
	case http.StatusUnauthorized, http.StatusForbidden:
		return s.private()
	case http.StatusNotFound:
		return fmt.Errorf("%s has no image %s", s.ref.Registry, strings.TrimPrefix(s.ref.String(), s.ref.Registry+"/"))
	case http.StatusTooManyRequests:
		return fmt.Errorf("%w %s takes no more anonymous downloads from this address for now: try again later", ErrRegistry, s.ref.Registry)
	}
	return fmt.Errorf("%w %s answered %d", ErrRegistry, s.ref.Registry, resp.StatusCode)
}

func (s *session) private() error {
	return fmt.Errorf("%s is private or doesn't exist: Studio pulls public images only, without a login", s.ref.Name())
}

// follow requests u and follows its redirects, each to an https address on a public name. The
// token goes to the registry alone.
func (s *session) follow(ctx context.Context, u, byteRange string) (*http.Response, error) {
	for range maxRedirects + 1 {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", s.ref, err)
		}
		if err := checkURL(req.URL); err != nil {
			return nil, fmt.Errorf("%s: its registry leads to %w", s.ref, err)
		}
		host := strings.ToLower(req.URL.Hostname())
		req.Header.Set("Accept", manifestTypes+", */*")
		if s.c.UserAgent != "" {
			req.Header.Set("User-Agent", s.c.UserAgent)
		}
		if byteRange != "" {
			req.Header.Set("Range", byteRange)
		}
		if s.token != "" && host == s.ref.api() {
			req.Header.Set("Authorization", "Bearer "+s.token)
		}
		resp, err := s.c.Transport.RoundTrip(req)
		if err != nil {
			return nil, s.unreachable(host, err)
		}
		if !slices.Contains(s.hosts, host) {
			s.hosts = append(s.hosts, host)
		}
		loc := resp.Header.Get("Location")
		if resp.StatusCode < 300 || resp.StatusCode > 399 || loc == "" {
			return resp, nil
		}
		resp.Body.Close()
		next, err := req.URL.Parse(loc)
		if err != nil {
			return nil, fmt.Errorf("%s: its registry leads to an address Studio can't read", s.ref)
		}
		u = next.String()
	}
	return nil, fmt.Errorf("%s: its registry redirects too often", s.ref)
}

// checkURL accepts an address a registry may lead to.
func checkURL(u *url.URL) error {
	host := strings.ToLower(u.Hostname())
	switch {
	case u.Scheme != "https":
		return fmt.Errorf("a %s address: want https", plainText(u.Scheme))
	case u.User != nil:
		return errors.New("an address with a user name")
	case u.Port() != "" && u.Port() != "443":
		return fmt.Errorf("port %s of %s: want 443", u.Port(), plainText(host))
	}
	if err := checkHost(host); err != nil {
		return fmt.Errorf("%s: %w", plainText(host), err)
	}
	return nil
}

// authorize gets an anonymous pull token from the realm a Bearer challenge names.
func (s *session) authorize(ctx context.Context, challenge string) error {
	scheme, params, _ := strings.Cut(challenge, " ")
	if !strings.EqualFold(scheme, "Bearer") {
		return s.private()
	}
	p := parseChallenge(params)
	realm, err := url.Parse(p["realm"])
	if err != nil || p["realm"] == "" {
		return fmt.Errorf("%w %s asks for a token and doesn't say where", ErrRegistry, s.ref.Registry)
	}
	q := realm.Query()
	if p["service"] != "" {
		q.Set("service", p["service"])
	}
	// The scope is Studio's own: pulling this repository, whatever the challenge asks.
	q.Set("scope", "repository:"+s.ref.Repository+":pull")
	realm.RawQuery = q.Encode()
	resp, err := s.follow(ctx, realm.String(), "")
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return s.refused(resp)
	}
	raw, err := s.read(resp.Body, maxToken, "registry's token")
	if err != nil {
		return err
	}
	var body struct {
		Token       string `json:"token"`
		AccessToken string `json:"access_token"`
	}
	if err := json.Unmarshal(raw, &body); err != nil {
		return fmt.Errorf("%w %s answered a token Studio can't read", ErrRegistry, s.ref.Registry)
	}
	s.token = cmp.Or(body.Token, body.AccessToken)
	if len(s.token) > 64<<10 || strings.ContainsFunc(s.token, func(r rune) bool { return r <= ' ' || r > '~' }) {
		s.token = ""
		return fmt.Errorf("%w %s answered a token Studio can't read", ErrRegistry, s.ref.Registry)
	}
	return nil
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
		if quoted, ok := strings.CutPrefix(rest, `"`); ok {
			if value, s, ok = strings.Cut(quoted, `"`); !ok {
				break
			}
		} else {
			value, s, _ = strings.Cut(rest, ",")
		}
		out[strings.ToLower(strings.TrimSpace(key))] = value
	}
	return out
}

// plainText is a registry's words for a message: printable ASCII, at most 200 characters.
func plainText(s string) string {
	s = strings.Map(func(r rune) rune {
		if r < ' ' || r > '~' {
			return '?'
		}
		return r
	}, s)
	if len(s) > 200 {
		s = s[:200] + "…"
	}
	return s
}
