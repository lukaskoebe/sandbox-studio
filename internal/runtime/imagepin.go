package runtime

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	goruntime "runtime"
	"strings"
	"sync"
	"time"

	"github.com/lukaskoebe/sandbox-studio/internal/doctor"
	"github.com/lukaskoebe/sandbox-studio/internal/templateimage"
)

// msb 0.8.1 to 0.8.3 refuse to pull an image pinned by the digest of a multi-platform index,
// the digest a registry shows for a tag and the one Studio's releases pin: they compare the
// pin with the digest of the platform's manifest the index names, and fail with "digest
// mismatch for layer sha256:…" (microsandbox#2182, fixed by #2184 but not released yet).
// Until msb ships the fix, Studio hands msb the platform's manifest: it fetches the index,
// checks it against its pin, and gives msb the pin of the entry for this computer's guests,
// which msb verifies as it pulls. Studio's own records keep the index pin. Drop this once an
// msb release has the fix.

// imagePins are the references msb was given for index pins, so that Studio asks the
// registry once per pin and finds the image under the reference msb pulled it by.
var imagePins struct {
	mu sync.Mutex
	m  map[string]string
}

// fetchManifest gets a manifest and its media type from a registry, anonymously.
var fetchManifest = (&doctor.Registry{Client: &http.Client{Timeout: 30 * time.Second}}).Manifest

// msbImage is the reference msb is given for ref. A reference without a digest, one msb
// already has (a pull from its cache isn't checked), and one Studio can't resolve stay as
// they are, so msb reports what's wrong with them.
func msbImage(ctx context.Context, ref string) string {
	repo, digest, ok := strings.Cut(ref, "@")
	if !ok || !templateimage.ValidDigest(digest) {
		return ref
	}
	imagePins.mu.Lock()
	pin, ok := imagePins.m[ref]
	imagePins.mu.Unlock()
	if ok {
		return pin
	}
	if cachedImage(ctx, ref) {
		return ref
	}
	pin, err := platformPin(ctx, repo, digest)
	if err != nil {
		return ref
	}
	imagePins.mu.Lock()
	if imagePins.m == nil {
		imagePins.m = map[string]string{}
	}
	imagePins.m[ref] = pin
	imagePins.mu.Unlock()
	return pin
}

// platformPin returns repo@digest when the digest is an image's manifest, and the pin of
// its linux/GOARCH image when it's an index.
func platformPin(ctx context.Context, repo, digest string) (string, error) {
	ref := repo + "@" + digest
	_, body, err := fetchManifest(ctx, ref)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(body)
	if "sha256:"+hex.EncodeToString(sum[:]) != digest {
		return "", fmt.Errorf("the registry's manifest for %s doesn't match its digest", ref)
	}
	var index struct {
		Manifests []struct {
			Digest   string `json:"digest"`
			Platform *struct {
				OS           string `json:"os"`
				Architecture string `json:"architecture"`
			} `json:"platform"`
		} `json:"manifests"`
	}
	if err := json.Unmarshal(body, &index); err != nil {
		return "", fmt.Errorf("read the manifest of %s: %w", ref, err)
	}
	if len(index.Manifests) == 0 {
		return ref, nil
	}
	for _, m := range index.Manifests {
		if m.Platform != nil && m.Platform.OS == "linux" && m.Platform.Architecture == goruntime.GOARCH && templateimage.ValidDigest(m.Digest) {
			return repo + "@" + m.Digest, nil
		}
	}
	return "", fmt.Errorf("%s has no linux/%s image", ref, goruntime.GOARCH)
}
