// Package imageref reads container image references and resolves them at their registry: a tag
// to the digest it means now for one architecture, with the image's size and configuration.
// Studio records both and runs the digest, never the tag (docs/mcp.md#container-images).
//
// Everything a registry answers is untrusted: each answer has a size limit, each manifest and
// configuration must have the digest it was asked by, and redirects and token addresses are
// https on public names only. The caller's transport decides which addresses are dialed.
package imageref

import (
	"errors"
	"fmt"
	"net/netip"
	"regexp"
	"strings"
)

// DockerHub is the registry of a reference that names none.
const DockerHub = "docker.io"

// Ref is a parsed image reference. Tag and Digest may both be set, and one of them is.
type Ref struct {
	Registry   string // a host name, such as ghcr.io
	Repository string // such as acme/tools
	Tag        string
	Digest     string // sha256:<64 hex>
}

var (
	repository = regexp.MustCompile(`^[a-z0-9]+(?:(?:\.|_|__|-+)[a-z0-9]+)*(?:/[a-z0-9]+(?:(?:\.|_|__|-+)[a-z0-9]+)*)*$`)
	tag        = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9_.-]{0,127}$`)
	digest     = regexp.MustCompile(`^sha256:[0-9a-f]{64}$`)
	hostName   = regexp.MustCompile(`^(?:[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?\.)+[a-z][a-z0-9-]{0,61}[a-z0-9]$`)
)

// ValidDigest reports whether s is a digest Studio takes: SHA-256, in lower-case hex.
func ValidDigest(s string) bool { return digest.MatchString(s) }

// ValidTag reports whether s can be a tag.
func ValidTag(s string) bool { return tag.MatchString(s) }

// Parse reads a reference as docker does: [registry/]repository[:tag][@sha256:digest]. Without a
// registry it is Docker Hub's, where a name of one word is in library/, and without a tag and a
// digest it is :latest. A registry must be a public host name on port 443.
func Parse(s string) (Ref, error) {
	var r Ref
	switch {
	case s == "":
		return r, errors.New("the image has no name")
	case len(s) > 512:
		return r, errors.New("the image's name is too long")
	case strings.Contains(s, "://"):
		return r, fmt.Errorf("%q is an address: give the image's name, such as ghcr.io/owner/image:1.0", s)
	}
	name, dig, ok := strings.Cut(s, "@")
	if ok {
		if !digest.MatchString(dig) {
			return r, fmt.Errorf("%q isn't a digest: want sha256: and 64 hex digits", dig)
		}
		r.Digest = dig
	}
	if i := strings.LastIndex(name, ":"); i > strings.LastIndex(name, "/") {
		if r.Tag = name[i+1:]; !tag.MatchString(r.Tag) {
			return r, fmt.Errorf("%q isn't a tag", r.Tag)
		}
		name = name[:i]
	}
	r.Registry, r.Repository = DockerHub, name
	// As docker tells a registry from a Docker Hub owner: it has a dot or a port, or is localhost.
	if first, rest, ok := strings.Cut(name, "/"); ok && (strings.ContainsAny(first, ".:") || first == "localhost") {
		host, err := registryHost(first)
		if err != nil {
			return r, err
		}
		r.Registry, r.Repository = host, rest
	}
	if r.Registry == DockerHub && !strings.Contains(r.Repository, "/") {
		r.Repository = "library/" + r.Repository
	}
	if !repository.MatchString(r.Repository) || len(r.Registry)+len(r.Repository) > 254 {
		return r, fmt.Errorf("%q isn't an image's name: want lower-case letters and digits, such as ghcr.io/owner/image:1.0", s)
	}
	if r.Tag == "" && r.Digest == "" {
		r.Tag = "latest"
	}
	return r, nil
}

// registryHost is a registry's host, Docker Hub under its one name.
func registryHost(s string) (string, error) {
	host := strings.TrimSuffix(strings.ToLower(s), ":443")
	if strings.Contains(host, ":") {
		return "", fmt.Errorf("registry %s: Studio reaches registries on port 443 only", s)
	}
	if err := checkHost(host); err != nil {
		return "", fmt.Errorf("registry %s: %w", s, err)
	}
	switch host {
	case "index.docker.io", "registry-1.docker.io", "registry.hub.docker.com", "hub.docker.com":
		return DockerHub, nil
	}
	return host, nil
}

// checkHost accepts a public DNS name: never an address, a single label or a name that only
// means something on this machine, its network or to Studio.
func checkHost(host string) error {
	if _, err := netip.ParseAddr(strings.Trim(host, "[]")); err == nil {
		return errors.New("want a public host name, not an address")
	}
	if len(host) > 253 || !hostName.MatchString(host) {
		return errors.New("want a public host name")
	}
	for _, suffix := range []string{".internal", ".local", ".localhost", ".localdomain", ".lan", ".home.arpa"} {
		if strings.HasSuffix(host, suffix) {
			return errors.New("want a public host name, not one of a local network")
		}
	}
	return nil
}

// Name is the image's full name, without tag and digest: ghcr.io/acme/tools.
func (r Ref) Name() string { return r.Registry + "/" + r.Repository }

// String is the whole reference.
func (r Ref) String() string {
	s := r.Name()
	if r.Tag != "" {
		s += ":" + r.Tag
	}
	if r.Digest != "" {
		s += "@" + r.Digest
	}
	return s
}

// At is the reference of exactly the image with digest d.
func (r Ref) At(d string) Ref { return Ref{Registry: r.Registry, Repository: r.Repository, Digest: d} }

// api is the host that serves the registry's API.
func (r Ref) api() string {
	if r.Registry == DockerHub {
		return "registry-1.docker.io"
	}
	return r.Registry
}

// Hosts are the hosts a pull of the image is known to reach: the registry, and for the usual
// ones where they send anonymous clients for a token and for the layers. Downloads finds the
// rest.
func (r Ref) Hosts() []string {
	out := []string{r.api()}
	switch r.Registry {
	case DockerHub:
		out = append(out, "auth.docker.io", "production.cloudflare.docker.com")
	case "ghcr.io":
		out = append(out, "pkg-containers.githubusercontent.com")
	case "quay.io":
		out = append(out, "cdn.quay.io", "cdn01.quay.io", "cdn02.quay.io", "cdn03.quay.io", "cdn04.quay.io", "cdn05.quay.io", "cdn06.quay.io")
	}
	return out
}
