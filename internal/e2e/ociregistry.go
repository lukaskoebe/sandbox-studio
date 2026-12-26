//go:build e2e

package e2e

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
)

// The fake upstream's container registry, at https://ghcr.io/v2/ (docs/mcp.md#container-images).
// It wants an anonymous token, and sends its blobs from another host, as the real one does. It
// has every repository below acme/, at every tag, for amd64 and arm64. One whose name ends in
// -private is refused, in -s390x has no build Studio's VMs run, and in -huge is too big. PUT
// /api/e2e/mcp/image {repository, build} moves a repository's tags to another build: 1 is the
// first. With a tag, the repository lists that one too, beside 2.0.0. A test names a repository of
// its own, so that others don't see its tags move.
const (
	imageHost     = "ghcr.io"
	imageBlobHost = "pkg-containers.githubusercontent.com"
	imageToken    = "e2e-anonymous"
)

var images = struct {
	mu     sync.Mutex
	builds map[string]int      // by repository, what its tags mean; 0 is 1
	blobs  map[string]string   // by digest, every manifest and configuration answered
	build  map[string]int      // by a manifest's digest, its build
	tags   map[string][]string // by repository, the tags it lists beside 2.0.0
}{tags: map[string][]string{}, builds: map[string]int{}, blobs: map[string]string{}, build: map[string]int{}}

// put keeps v as a blob and returns its descriptor.
func putBlob(v any, mediaType string) map[string]any {
	b, err := json.Marshal(v)
	if err != nil {
		panic(err)
	}
	sum := sha256.Sum256(b)
	d := "sha256:" + hex.EncodeToString(sum[:])
	images.blobs[d] = string(b)
	return map[string]any{"mediaType": mediaType, "digest": d, "size": len(b)}
}

// imageIndex is the index a repository's tags mean now. The caller holds images.mu.
func imageIndex(repo string) string {
	build := max(images.builds[repo], 1)
	archs := []string{"amd64", "arm64"}
	if strings.HasSuffix(repo, "-s390x") {
		archs = []string{"s390x"}
	}
	size := (23 + build) << 20
	if strings.HasSuffix(repo, "-huge") {
		size = 3 << 30
	}
	var list []any
	for _, arch := range archs {
		config := putBlob(map[string]any{"os": "linux", "architecture": arch, "created": fmt.Sprintf("2026-11-%02dT10:00:00Z", build),
			"config": map[string]any{"Volumes": map[string]any{"/data": map[string]any{}}, "Labels": map[string]any{"repo": repo}}}, "application/vnd.oci.image.config.v1+json")
		layer := sha256.Sum256(fmt.Appendf(nil, "%s %s %d", repo, arch, build))
		m := putBlob(map[string]any{"schemaVersion": 2, "config": config, "layers": []any{map[string]any{
			"mediaType": "application/vnd.oci.image.layer.v1.tar+gzip", "digest": "sha256:" + hex.EncodeToString(layer[:]), "size": size}}},
			"application/vnd.oci.image.manifest.v1+json")
		images.build[m["digest"].(string)] = build
		m["platform"] = map[string]any{"os": "linux", "architecture": arch}
		list = append(list, m)
	}
	return images.blobs[putBlob(map[string]any{"schemaVersion": 2, "manifests": list}, "")["digest"].(string)]
}

// imageBuild is the build an image's manifest is of, 0 for one the registry never answered.
func imageBuild(digest string) int {
	images.mu.Lock()
	defer images.mu.Unlock()
	return images.build[digest]
}

func (u *Upstream) serveImages(w http.ResponseWriter, r *http.Request) bool {
	switch hostOnly(r.Host) {
	case imageBlobHost:
		_, _ = io.WriteString(w, "x") // a layer's first byte
		return true
	case imageHost:
	default:
		return false
	}
	if r.URL.Path == "/token" {
		writeJSON(w, http.StatusOK, map[string]string{"token": imageToken})
		return true
	}
	path, ok := strings.CutPrefix(r.URL.Path, "/v2/")
	if !ok {
		return false
	}
	if r.Header.Get("Authorization") != "Bearer "+imageToken {
		w.Header().Set("WWW-Authenticate", `Bearer realm="https://`+imageHost+`/token",service="`+imageHost+`"`)
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return true
	}
	images.mu.Lock()
	defer images.mu.Unlock()
	if repo, ref, ok := strings.Cut(path, "/manifests/"); ok {
		body := images.blobs[ref]
		if !strings.HasPrefix(ref, "sha256:") && strings.HasPrefix(repo, "acme/") {
			body = imageIndex(repo)
		}
		switch {
		case strings.HasSuffix(repo, "-private"):
			http.Error(w, "denied", http.StatusForbidden)
		case body == "":
			http.NotFound(w, r)
		default:
			_, _ = io.WriteString(w, body)
		}
		return true
	}
	if repo, ok := strings.CutSuffix(path, "/tags/list"); ok {
		writeJSON(w, http.StatusOK, map[string]any{"name": repo, "tags": append([]string{"2.0.0", "latest"}, images.tags[repo]...)})
		return true
	}
	if _, digest, ok := strings.Cut(path, "/blobs/"); ok {
		if body := images.blobs[digest]; body != "" {
			_, _ = io.WriteString(w, body)
		} else {
			http.Redirect(w, r, "https://"+imageBlobHost+"/"+digest, http.StatusTemporaryRedirect)
		}
		return true
	}
	http.NotFound(w, r)
	return true
}

func serveMoveImage(w http.ResponseWriter, req *http.Request) {
	var body struct {
		Repository string `json:"repository"`
		Build      int    `json:"build"`
		Tag        string `json:"tag"`
	}
	if err := json.NewDecoder(io.LimitReader(req.Body, 4096)).Decode(&body); err != nil || !strings.HasPrefix(body.Repository, "acme/") || body.Build < 1 || body.Build > 28 {
		http.Error(w, "want {repository: acme/…, build: 1 to 28}", http.StatusBadRequest)
		return
	}
	images.mu.Lock()
	images.builds[body.Repository] = body.Build
	if body.Tag != "" {
		images.tags[body.Repository] = append(images.tags[body.Repository], body.Tag)
	}
	images.mu.Unlock()
	writeJSON(w, http.StatusOK, struct{}{})
}
