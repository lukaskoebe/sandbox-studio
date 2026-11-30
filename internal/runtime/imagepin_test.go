package runtime

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net/http"
	"net/http/httptest"
	goruntime "runtime"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/lukaskoebe/sandbox-studio/internal/doctor"
)

func digestOf(b []byte) string {
	sum := sha256.Sum256(b)
	return "sha256:" + hex.EncodeToString(sum[:])
}

// pinRegistry serves manifests by digest at /v2/team/base/manifests/, counting requests.
func pinRegistry(t *testing.T, manifests map[string][]byte) (host string, requests *atomic.Int32) {
	t.Helper()
	requests = new(atomic.Int32)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		body, ok := manifests[strings.TrimPrefix(r.URL.Path, "/v2/team/base/manifests/")]
		if !ok {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/vnd.oci.image.index.v1+json")
		_, _ = w.Write(body)
	}))
	t.Cleanup(srv.Close)
	fetch, cached := fetchManifest, cachedImage
	fetchManifest = (&doctor.Registry{Client: srv.Client(), Scheme: "http"}).Manifest
	cachedImage = func(context.Context, string) bool { return false }
	imagePins.mu.Lock()
	imagePins.m = nil
	imagePins.mu.Unlock()
	t.Cleanup(func() {
		fetchManifest, cachedImage = fetch, cached
		imagePins.mu.Lock()
		imagePins.m = nil
		imagePins.mu.Unlock()
	})
	return strings.TrimPrefix(srv.URL, "http://"), requests
}

func TestMSBImageGivesThePlatformsManifestForAnIndex(t *testing.T) {
	ours := digestOf([]byte("ours"))
	other := "amd64"
	if goruntime.GOARCH == "amd64" {
		other = "arm64"
	}
	index := []byte(fmt.Sprintf(`{"schemaVersion":2,"mediaType":"application/vnd.oci.image.index.v1+json","manifests":[
		{"mediaType":"application/vnd.oci.image.manifest.v1+json","digest":%q,"platform":{"architecture":%q,"os":"linux"}},
		{"mediaType":"application/vnd.oci.image.manifest.v1+json","digest":%q,"platform":{"architecture":%q,"os":"linux"}},
		{"mediaType":"application/vnd.oci.image.manifest.v1+json","digest":%q,"platform":{"architecture":"unknown","os":"unknown"}}]}`,
		digestOf([]byte("other")), other, ours, goruntime.GOARCH, digestOf([]byte("attestation"))))
	pin := digestOf(index)
	host, requests := pinRegistry(t, map[string][]byte{pin: index})

	ref := host + "/team/base@" + pin
	if got, want := msbImage(context.Background(), ref), host+"/team/base@"+ours; got != want {
		t.Fatalf("msbImage = %s, want %s", got, want)
	}
	if got := msbImage(context.Background(), ref); got != host+"/team/base@"+ours || requests.Load() != 1 {
		t.Fatalf("second msbImage = %s after %d requests, want the same pin from one", got, requests.Load())
	}
}

func TestMSBImageKeepsWhatItNeedNotOrCannotResolve(t *testing.T) {
	manifest := []byte(`{"schemaVersion":2,"mediaType":"application/vnd.oci.image.manifest.v1+json","layers":[]}`)
	foreign := []byte(`{"schemaVersion":2,"manifests":[{"digest":"` + digestOf([]byte("x")) + `","platform":{"architecture":"s390x","os":"linux"}}]}`)
	forged := digestOf([]byte("what was pinned"))
	host, _ := pinRegistry(t, map[string][]byte{
		digestOf(manifest): manifest,
		digestOf(foreign):  foreign,
		forged:             []byte(`{"manifests":[{"digest":"` + digestOf([]byte("y")) + `","platform":{"architecture":"` + goruntime.GOARCH + `","os":"linux"}}]}`),
	})
	for name, ref := range map[string]string{
		"a manifest":             host + "/team/base@" + digestOf(manifest),
		"no image for this arch": host + "/team/base@" + digestOf(foreign),
		"bytes that don't match": host + "/team/base@" + forged,
		"not in the registry":    host + "/team/base@" + digestOf([]byte("gone")),
		"a tag":                  host + "/team/base:latest",
		"Studio's own build":     developmentBaseReference,
	} {
		if got := msbImage(context.Background(), ref); got != ref {
			t.Errorf("%s: msbImage(%s) = %s, want it unchanged", name, ref, got)
		}
	}
}

func TestMSBImageKeepsAnImageMSBHas(t *testing.T) {
	index := []byte(`{"manifests":[{"digest":"` + digestOf([]byte("z")) + `","platform":{"architecture":"` + goruntime.GOARCH + `","os":"linux"}}]}`)
	host, requests := pinRegistry(t, map[string][]byte{digestOf(index): index})
	ref := host + "/team/base@" + digestOf(index)
	cachedImage = func(_ context.Context, r string) bool { return r == ref }
	if got := msbImage(context.Background(), ref); got != ref || requests.Load() != 0 {
		t.Fatalf("msbImage = %s after %d requests, want %s from msb's cache", got, requests.Load(), ref)
	}
}
