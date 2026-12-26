package api

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/lukaskoebe/sandbox-studio/internal/imageref"
	"github.com/lukaskoebe/sandbox-studio/internal/mcp"
	"github.com/lukaskoebe/sandbox-studio/internal/runtime"
	"github.com/lukaskoebe/sandbox-studio/internal/store"
)

// noVMs starts no broker VM: an install fails after the image is resolved.
type noVMs struct{ mcp.Brokers }

func (noVMs) EnsureBroker(context.Context, string, string, string) (store.Sandbox, error) {
	return store.Sandbox{}, errors.New("no memory left")
}

func (noVMs) BrokerStatus(context.Context, string, string) (store.Sandbox, runtime.Status, error) {
	return store.Sandbox{}, "", store.ErrNotFound
}

func (noVMs) StopBroker(context.Context, string, string) error { return nil }

func (noVMs) RemoveBroker(context.Context, string, string) error { return nil }

type noGuest struct{ mcp.Guest }

// tagged answers every tag with one digest, which a test moves.
type tagged struct{ digest atomic.Value }

func (f *tagged) Resolve(_ context.Context, r imageref.Ref, _ bool) (imageref.Image, error) {
	return imageref.Image{Ref: r, Digest: f.digest.Load().(string), Size: 24 << 20, Volumes: []string{"/data"}}, nil
}

func (f *tagged) Tags(context.Context, imageref.Ref) ([]string, error) {
	return []string{"2.0.0"}, nil
}

func (f *tagged) Downloads(context.Context, imageref.Image) ([]string, error) { return nil, nil }

// A server published as a container image is set up from its server.json, its view names the
// image and its digest, the environment repository's file sets it up as well, and a newer image
// behind its tag is found and installed only as the user saw it.
func TestMCPImage(t *testing.T) {
	h, s := newTestServer(t)
	ctx := context.Background()
	first, second := "sha256:"+strings.Repeat("a", 64), "sha256:"+strings.Repeat("b", 64)
	images := &tagged{}
	images.digest.Store(first)
	s.MCP = &mcp.Service{Store: s.Store, Vault: s.Vault, Bus: s.Bus, Log: s.Log, Images: images, Brokers: noVMs{}, Guest: noGuest{}}
	t.Cleanup(s.MCP.Close)
	env := newEnvironment(t, s, "work")
	base := testOrigin + "/api/environments/" + env.ID + "/mcp"
	doc, _ := json.Marshal(`{"name":"test.example/tracker","version":"2.0.0","packages":[{"registryType":"oci","identifier":"ghcr.io/acme/mcp:2.0.0",` +
		`"transport":{"type":"stdio"},"environmentVariables":[{"name":"PROJECT"}]}]}`)

	rec := do(h, "POST", base+"/parse", `{"json":`+string(doc)+`}`)
	parsed := decode[MCPParsed](t, rec)
	if len(parsed.Packages) != 1 || parsed.Packages[0].Unusable != "" || parsed.Packages[0].Image == nil || parsed.Packages[0].Image.Digest != first {
		t.Fatalf("parse: %s", rec.Body)
	}
	rec = do(h, "POST", base, `{"json":`+string(doc)+`,"slug":"tracker","values":{"PROJECT":"core"},"assignAll":true}`)
	if rec.Code >= 300 {
		t.Fatalf("create: %d %s", rec.Code, rec.Body)
	}
	id := decode[MCPServerView](t, rec).ID
	settled := func(envID, id string) MCPServerView {
		t.Helper()
		for range 200 {
			v := decode[MCPServerView](t, do(h, "GET", testOrigin+"/api/environments/"+envID+"/mcp/"+id, ""))
			if !v.Installing && v.Status == "failed" {
				return v
			}
			time.Sleep(20 * time.Millisecond)
		}
		t.Fatal("the install didn't end")
		return MCPServerView{}
	}
	v := settled(env.ID, id)
	if v.Image == nil || v.Image.Digest != first || v.Image.Size != 24<<20 || len(v.Image.Keeps) != 1 || v.Image.Keeps[0] != "/data" || v.Install.Version != "2.0.0" {
		t.Fatalf("view: %+v, install %+v", v.Image, v.Install)
	}

	// The same tag, the same image: nothing newer.
	check := func() mcp.VersionCheck {
		t.Helper()
		rec := do(h, "POST", base+"/"+id+"/version/check", `{}`)
		if rec.Code != http.StatusOK {
			t.Fatalf("check: %d %s", rec.Code, rec.Body)
		}
		return decode[mcp.VersionCheck](t, rec)
	}
	if u := check(); u.Change != "none" || u.Version != "2.0.0" || u.Package != "ghcr.io/acme/mcp" {
		t.Fatalf("check: %+v", u)
	}
	images.digest.Store(second)
	if u := check(); u.Change != "moved" || u.CurrentImage.Digest != first || u.Image.Digest != second {
		t.Fatalf("check after the tag moved: %+v", u)
	}
	// Only the image the user saw installs.
	if rec := do(h, "POST", base+"/"+id+"/version", `{"version":"2.0.0","digest":"sha256:`+strings.Repeat("c", 64)+`"}`); rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("another digest: %d %s", rec.Code, rec.Body)
	}
	if rec := do(h, "POST", base+"/"+id+"/version", `{"version":"2.0.0","digest":"`+second+`"}`); rec.Code != http.StatusAccepted {
		t.Fatalf("update: %d %s", rec.Code, rec.Body)
	}
	// No VM starts here, so the update fails and the server's entry stays.
	if v := settled(env.ID, id); v.Image.Digest != first || !strings.HasPrefix(v.StatusNote, "The update to the newer image of ghcr.io/acme/mcp:2.0.0 failed: ") {
		t.Fatalf("after the update: %+v", v.Image)
	}

	// The environment repository's file sets the server up in another environment.
	files, err := EnvFiles{S: s}.Export(ctx, env.ID)
	if err != nil {
		t.Fatal(err)
	}
	file := files["mcp/tracker.yaml"]
	if !strings.Contains(string(file), "registryType: oci") || !strings.Contains(string(file), "target: package:0") {
		t.Fatalf("mcp/tracker.yaml:\n%s", file)
	}
	other := newEnvironment(t, s, "other")
	if err := (EnvFiles{S: s}).ApplyFile(ctx, other.ID, "mcp/tracker.yaml", nil, file); err != nil {
		t.Fatal(err)
	}
	m, err := s.Store.MCPServerBySlug(ctx, other.ID, "tracker")
	if err != nil {
		t.Fatal(err)
	}
	if v := settled(other.ID, m.ID); v.Image == nil || v.Image.Digest != second || v.FieldValues["PROJECT"] != "core" {
		t.Fatalf("from the file: %+v %v", v.Image, v.FieldValues)
	}
}
