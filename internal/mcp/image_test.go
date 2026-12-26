package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/lukaskoebe/sandbox-studio/internal/agentproto"
	"github.com/lukaskoebe/sandbox-studio/internal/imageref"
	"github.com/lukaskoebe/sandbox-studio/internal/store"
)

const (
	digestOld = "sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	digestNew = "sha256:bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
)

// fakeImages resolves every reference to digest, or a reference's own.
type fakeImages struct {
	mu     sync.Mutex
	digest string
	size   int64
	err    error
	asked  []string
	tags   []string
	tagErr error
}

func (f *fakeImages) Resolve(_ context.Context, r imageref.Ref, _ bool) (imageref.Image, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.asked = append(f.asked, r.String())
	if f.err != nil {
		return imageref.Image{}, f.err
	}
	d := f.digest
	if r.Digest != "" {
		d = r.Digest
	}
	return imageref.Image{Ref: r, Digest: d, Size: f.size, Created: time.Date(2026, 5, 1, 0, 0, 0, 0, time.UTC), Volumes: []string{"/cache"}}, nil
}

func (f *fakeImages) Tags(context.Context, imageref.Ref) ([]string, error) { return f.tags, f.tagErr }

func (f *fakeImages) Downloads(_ context.Context, img imageref.Image) ([]string, error) {
	return append(img.Ref.Hosts(), "blobs.example.net"), nil
}

func (f *fakeImages) set(digest string, err error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.digest, f.err = digest, err
}

func ociPackage(extra string) string {
	if extra != "" {
		extra = "," + extra
	}
	return `{"registryType":"oci","identifier":"ghcr.io/acme/mcp:2.0.0","transport":{"type":"stdio"}` + extra + `}`
}

func TestImageRefs(t *testing.T) {
	for _, c := range []struct{ id, base, version, want string }{
		{"ghcr.io/acme/mcp:2.0.0", "", "", "ghcr.io/acme/mcp:2.0.0"},
		{"ghcr.io/acme/mcp:2.0.0", "", "9.9.9", "ghcr.io/acme/mcp:2.0.0"},
		{"ghcr.io/acme/mcp", "", "2.0.0", "ghcr.io/acme/mcp:2.0.0"},
		{"ghcr.io/acme/mcp", "", "", "ghcr.io/acme/mcp:latest"},
		{"ghcr.io/acme/mcp", "", digestOld, "ghcr.io/acme/mcp@" + digestOld},
		{"ghcr.io/acme/mcp@" + digestOld, "", "2.0.0", "ghcr.io/acme/mcp@" + digestOld},
		{"acme/mcp", "https://ghcr.io", "2.0.0", "ghcr.io/acme/mcp:2.0.0"},
		{"acme/mcp", "https://docker.io/", "2.0.0", "docker.io/acme/mcp:2.0.0"},
		{"acme/mcp", "https://index.docker.io", "", "docker.io/acme/mcp:latest"},
		{"ghcr.io/acme/mcp:1", "https://ghcr.io", "", "ghcr.io/acme/mcp:1"},
	} {
		r, err := Package{RegistryType: "oci", Identifier: c.id, RegistryBaseURL: c.base, Version: c.version}.imageRef()
		if err != nil || r.String() != c.want {
			t.Errorf("%+v: %s, %v", c, r, err)
		}
	}
	for _, p := range []Package{
		{Identifier: "ghcr.io/acme/mcp", RegistryBaseURL: "https://quay.io"},
		{Identifier: "acme/mcp", RegistryBaseURL: "http://ghcr.io"},
		{Identifier: "acme/mcp", RegistryBaseURL: "https://10.0.0.1"},
		{Identifier: "acme/mcp", RegistryBaseURL: "https://ghcr.io/v2"},
		{Identifier: "acme/mcp", Version: "^1.0"},
	} {
		if r, err := p.imageRef(); err == nil {
			t.Errorf("%+v: %s, want an error", p, r)
		}
	}
}

// The docker options of runtimeArguments, as the registry's entries write them.
func TestContainerOptions(t *testing.T) {
	p, err := ParseCustom([]byte(`{"name":"test.example/tracker","packages":[` + ociPackage(`"runtimeArguments":[
		{"type":"named","name":"-i"},{"type":"positional","value":"--rm"},{"type":"named","name":"--name","value":"tracker"},
		{"type":"named","name":"-e","value":"TRACKER_URL={url}","variables":{"url":{"isRequired":true,"default":"https://x.example"}}},
		{"type":"named","name":"--env","value":"TRACKER_TOKEN"},
		{"type":"positional","value":"-e"},{"type":"positional","value":"LOG=info"},
		{"type":"named","name":"-v","value":"tracker-data:/data:rw"},
		{"type":"named","name":"--mount","value":"type=volume,src={volume},dst=/state","variables":{"volume":{"default":"x"}}},
		{"type":"positional","value":"--read-only"},{"type":"positional","value":"--cap-drop=ALL"},
		{"type":"positional","value":"--security-opt=no-new-privileges:true"},{"type":"positional","value":"--pids-limit=64"},
		{"type":"named","name":"--tmpfs","value":"/tmp"},{"type":"named","name":"--network","value":"none"},{"type":"named","name":"-u","value":"1000"}],
	 "packageArguments":[{"type":"positional","value":"serve"}],
	 "environmentVariables":[{"name":"TRACKER_REGION","default":"eu"}]`) + `]}`))
	if err != nil {
		t.Fatal(err)
	}
	pkg := p.Server.Packages[0]
	var fields []string
	for _, f := range pkg.Fields() {
		fields = append(fields, fmt.Sprintf("%s secret=%t in=%s", f.Name, f.Secret, f.In))
	}
	if !slices.Equal(fields, []string{"TRACKER_REGION secret=false in=env", "url secret=false in=env", "TRACKER_TOKEN secret=true in=env"}) {
		t.Errorf("fields %q", fields)
	}
	c := CommandOf("tracker", pkg, store.MCPInstall{Registry: "oci", Package: "ghcr.io/acme/mcp", Version: "2.0.0", Integrity: digestOld, Volumes: []string{"/cache", "/data", "/proc"}},
		map[string]string{"TRACKER_TOKEN": "****", "url": "https://t.example"}, nil)
	want := "docker run --interactive --rm --pull=never --label=studio.mcp=tracker --log-driver=none --read-only --network=none --security-opt=no-new-privileges " +
		"--cap-drop=ALL --pids-limit=64 --user=1000 --tmpfs=/tmp --mount=type=volume,src=" + agentproto.MCPVolume("tracker", "/data") + ",dst=/data " +
		"--mount=type=volume,src=" + agentproto.MCPVolume("tracker", "/state") + ",dst=/state --mount=type=volume,src=" + agentproto.MCPVolume("tracker", "/cache") + ",dst=/cache " +
		"--mount=type=bind,src=/workspace/files,dst=/workspace/files,readonly --env=LOG --env=TRACKER_TOKEN --env=TRACKER_URL ghcr.io/acme/mcp@" + digestOld + " serve"
	if c.Run != want {
		t.Errorf("run\n%s\nwant\n%s", c.Run, want)
	}
	if c.Env["TRACKER_URL"] != "https://t.example" || c.Env["LOG"] != "info" || c.Env["TRACKER_TOKEN"] != "****" {
		t.Errorf("env %v", c.Env)
	}
	if !slices.Equal(c.Install, []string{"docker pull ghcr.io/acme/mcp@" + digestOld}) || !slices.Contains(c.Hosts, "pkg-containers.githubusercontent.com") {
		t.Errorf("install %q hosts %v", c.Install, c.Hosts)
	}
	// Before the registry answered, the tag stands for the digest.
	c = CommandOf("tracker", pkg, store.MCPInstall{Registry: "oci", Package: "ghcr.io/acme/mcp", Version: "2.0.0"}, nil, nil)
	if !slices.Equal(c.Install, []string{"docker pull ghcr.io/acme/mcp:2.0.0"}) || !strings.HasSuffix(c.Run, " ghcr.io/acme/mcp:2.0.0 serve") {
		t.Errorf("unresolved: %+v", c)
	}
}

func TestContainerRefusals(t *testing.T) {
	arg := func(name, value string) string {
		b, _ := json.Marshal(map[string]string{"type": "named", "name": name, "value": value})
		return string(b)
	}
	for _, c := range []struct{ args, want string }{
		{arg("--privileged", ""), "the whole VM"},
		{arg("--network", "host"), "a network of its own"},
		{arg("--net", "host"), "a network of its own"},
		{arg("--network", "container:x"), "no such Docker network"},
		{arg("-v", "/home/me:/data"), "folder or file of your computer"},
		{arg("-v", "~/.x:/app/.x"), "folder or file of your computer"},
		{arg("-v", "{dir}:/data"), "folder or file of your computer"},
		{arg("-v", "/var/run/docker.sock:/var/run/docker.sock"), "hands the container the VM's Docker"},
		{arg("--mount", "type=bind,src=/x,dst=/y"), "folder or file of your computer"},
		{arg("--mount", "type=bind,src=/var/run/docker.sock,dst=/y"), "the VM's Docker"},
		{arg("--mount", "type=volume,src=x,dst=/dev/shm"), "the system's or Studio's"},
		{arg("--device", "/dev/kvm"), "a device"},
		{arg("--pid", "host"), "processes"},
		{arg("--ipc", "host"), "memory"},
		{arg("--cap-add", "SYS_ADMIN"), "more rights"},
		{arg("--security-opt", "seccomp=unconfined"), "loosens"},
		{arg("-p", "8080:8080"), "nothing reaches a port"},
		{arg("--env-file", "x"), "reads a file"},
		{arg("-d", ""), "detached"},
		{arg("--platform", "linux/s390x"), "VMs run linux/"},
		{arg("--bogus", "x"), "isn't one Studio knows"},
		{arg("--shm-size", "1g"), "Studio doesn't take it"},
		{arg("-e", "DOCKER_HOST=tcp://x"), "DOCKER_"},
		{arg("-e", "PATH=/x"), "set by Sandbox Studio"},
		{arg("-e", "A={b}"), "isn't one of its variables"},
		{arg("-u", "{uid}"), "for -e only"},
		{`{"type":"positional","value":"-it"},{"type":"positional","value":"-dit"}`, "detached"},
		{`{"type":"positional","value":"serve"}`, "isn't an option of docker run"},
		{`{"type":"named","name":"-u","value":"x","isSecret":true}`, "it is secret"},
		{`{"type":"named","name":"-e"}`, "has no value"},
	} {
		raw := `{"name":"x/y","packages":[` + ociPackage(`"runtimeArguments":[`+c.args+`]`) + `]}`
		if _, err := ParseCustom([]byte(raw)); !errors.Is(err, ErrInvalid) || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: %v, want %q", c.args, err, c.want)
		}
	}
	for want, extra := range map[string]string{
		"speak stdio":                 `"transport":{"type":"streamable-http"}`,
		"environment only":            `"packageArguments":[{"type":"named","name":"--token","isSecret":true}]`,
		"variables starting with DOC": `"environmentVariables":[{"name":"DOCKER_CONFIG"}]`,
	} {
		if _, err := ParseCustom([]byte(`{"name":"x/y","packages":[` + ociPackage(extra) + `]}`)); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: %v", extra, err)
		}
	}
}

// A Claude-style entry with docker run: its -e options are variables, with the entry's env as
// their values.
func TestDockerEntry(t *testing.T) {
	p, err := ParseCustom([]byte(`{"mcpServers":{"tracker":{"command":"docker","args":["run","-i","--rm","-e","TRACKER_TOKEN","-e","TRACKER_URL=https://t.example",
		"--env=OTHER_KEY","-eMODE=fast","-v","data:/data","ghcr.io/acme/mcp:2.0.0","serve","--log=${LEVEL}"],"env":{"TRACKER_TOKEN":"tok-literal"}}}}`))
	if err != nil {
		t.Fatal(err)
	}
	pkg := p.Server.Packages[0]
	if p.Slug != "tracker" || pkg.RegistryType != "oci" || pkg.Identifier != "ghcr.io/acme/mcp:2.0.0" || p.Values["TRACKER_TOKEN"] != "tok-literal" {
		t.Fatalf("%+v %+v", p.Values, pkg)
	}
	args, env := pkg.run(map[string]string{"TRACKER_TOKEN": "tok-literal", "OTHER_KEY": "k", "LEVEL": "debug"})
	if !slices.Equal(args, []string{"serve", "--log=debug"}) || env["TRACKER_TOKEN"] != "tok-literal" || env["TRACKER_URL"] != "https://t.example" || env["MODE"] != "fast" || env["OTHER_KEY"] != "k" {
		t.Errorf("args %q env %v", args, env)
	}
	if c, err := pkg.container(); err != nil || !slices.Equal(c.run.Volumes, []string{"/data"}) {
		t.Errorf("container %+v %v", c, err)
	}
	// Without a name it is the image's.
	if p, err := ParseCustom([]byte(`{"command":"podman","args":["container","run","--rm","-i","acme/notes-mcp"]}`)); err != nil || p.Slug != "notes-mcp" {
		t.Errorf("unnamed: %+v %v", p, err)
	}
	for raw, want := range map[string]string{
		`{"command":"docker","args":["run","-i","--rm"]}`:                                  "no image",
		`{"command":"docker","args":["run","-i","--privileged","acme/x"]}`:                 "the whole VM",
		`{"command":"docker","args":["run","-i","-v","/home/me:/x","acme/x"]}`:             "of your computer",
		`{"command":"docker","args":["run","-i","localhost:5000/x"]}`:                      "port 443 only",
		`{"command":"docker","args":["run","-i","acme/x"],"env":{"DOCKER_HOST":"tcp://"}}`: "DOCKER_",
	} {
		if _, err := ParseCustom([]byte(raw)); !errors.Is(err, ErrInvalid) || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: %v, want %q", raw, err, want)
		}
	}
}

// A variable only the docker options name can be switched between a value and a secret too.
func TestSwitchRuntimeEnv(t *testing.T) {
	raw := json.RawMessage(`{"name":"x/y","packages":[` + ociPackage(`"runtimeArguments":[{"type":"named","name":"-e","value":"API_KEY_FILE_MODE"},
		{"type":"named","name":"-e","value":"URL={url}","variables":{"url":{}}}]`) + `]}`)
	out, err := switchSecret(raw, "package:0", map[string]bool{"url": true})
	if err != nil {
		t.Fatal(err)
	}
	var sj ServerJSON
	if err := json.Unmarshal(out, &sj); err != nil {
		t.Fatal(err)
	}
	if f, ok := findField(sj.Packages[0].Fields(), "url"); !ok || !f.Secret || len(sj.Packages[0].EnvironmentVariables) != 1 {
		t.Errorf("switched %s", out)
	}
}

// The form resolves images, says why one can't be used, and prefers an npm or PyPI package.
func TestFormImages(t *testing.T) {
	im := &fakeImages{digest: digestOld, size: 12 << 20}
	s := &Service{Images: im}
	parse := func(raw string) MCPParsed {
		t.Helper()
		p, _, err := s.ReadSource(context.Background(), SetupSource{JSON: raw})
		if err != nil {
			t.Fatal(err)
		}
		return FormView(p)
	}
	raw := `{"name":"x/y","packages":[` + ociPackage(`"runtimeArguments":[{"type":"named","name":"-v","value":"d:/data"}]`) + `,
		{"registryType":"npm","identifier":"@acme/mcp","version":"2.0.0"}]}`
	v := parse(raw).Packages[0]
	if v.Package != "ghcr.io/acme/mcp" || v.Version != "2.0.0" || v.Image == nil || v.Image.Digest != digestOld || v.Image.Size != 12<<20 ||
		!slices.Equal(v.Image.Keeps, []string{"/data", "/cache"}) || !strings.Contains(v.Command.Run, "@"+digestOld) {
		t.Errorf("view %+v", v)
	}
	p, _ := ParseCustom([]byte(raw))
	if p.defaultPackage() != 1 {
		t.Errorf("default package %d, want npm's", p.defaultPackage())
	}
	p.Unusable[1] = "gone"
	if p.defaultPackage() != 0 {
		t.Errorf("default package %d, want the image", p.defaultPackage())
	}
	im.set("", errors.New("ghcr.io/acme/mcp:2.0.0 has no build for linux/amd64"))
	if v := parse(raw).Packages[0]; !strings.Contains(v.Unusable, "no build for") || v.Image != nil {
		t.Errorf("no build: %+v", v)
	}
	im.set("", fmt.Errorf("%w can't be reached", imageref.ErrRegistry))
	if v := parse(raw).Packages[0]; v.Unusable != "" || v.Image != nil || v.Command == nil {
		t.Errorf("a registry that fails: %+v", v)
	}
	im.set(digestOld, nil)
	im.size = agentproto.MaxMCPImage + 1
	if v := parse(raw).Packages[0]; !strings.Contains(v.Unusable, "too big for a server's VM") {
		t.Errorf("too big: %+v", v)
	}
}

// An image server end to end: the digest is pinned, the registry's hosts are open during the
// pull only, the process gets its secret by name, a newer image is installed only as the user
// saw it, and one that can't be pulled leaves the old one running.
func TestImageServer(t *testing.T) {
	f := newFixture(t, newFakeUpstream(t, "new"))
	_, guest := f.brokered()
	im := &fakeImages{digest: digestOld, size: 12 << 20}
	f.svc.Images = im
	p, _, err := f.svc.ReadSource(f.ctx, SetupSource{JSON: `{"mcpServers":{"tracker":{"command":"docker",
		"args":["run","-i","--rm","-e","TRACKER_TOKEN","-v","data:/data","ghcr.io/acme/mcp:2.0.0","--readonly"],"env":{"TRACKER_TOKEN":"tok-value-1234"}}}}`})
	if err != nil {
		t.Fatal(err)
	}
	guest.set(func(g *fakeGuest) { g.block = make(chan struct{}) })
	if _, err := f.svc.Create(f.ctx, f.vault, Setup{EnvironmentID: f.sb.EnvironmentID, Parsed: p,
		Companions: []store.MCPCompanion{{Name: "x", Program: "y"}}}); !errors.Is(err, ErrInvalid) || !strings.Contains(err.Error(), "no companion programs") {
		t.Errorf("with a companion: %v", err)
	}
	if _, err := f.svc.Create(f.ctx, f.vault, Setup{EnvironmentID: f.sb.EnvironmentID, Parsed: p, Values: map[string]string{"env:DOCKER_HOST": "x"},
		Extras: []store.MCPExtra{{Kind: "env", Name: "DOCKER_HOST"}}}); !errors.Is(err, ErrInvalid) || !strings.Contains(err.Error(), "DOCKER_") {
		t.Errorf("with DOCKER_HOST: %v", err)
	}
	m, err := f.svc.Create(f.ctx, f.vault, Setup{EnvironmentID: f.sb.EnvironmentID, Parsed: p, AssignAll: true})
	if err != nil {
		t.Fatal(err)
	}
	waitFor(t, func() bool { guest.mu.Lock(); defer guest.mu.Unlock(); return len(guest.installs) == 1 })
	sb, _ := f.st.BrokerSandbox(f.ctx, f.sb.EnvironmentID, m.ID)
	if _, hosts := f.svc.BrokerInfo(f.ctx, sb); !slices.Equal(hosts, []string{"ghcr.io", "pkg-containers.githubusercontent.com", "blobs.example.net"}) {
		t.Errorf("during the pull: %v", hosts)
	}
	guest.set(func(g *fakeGuest) { close(g.block); g.block = nil })
	m = f.waitInstall(m.ID)
	in := m.Install
	if m.Status != "ready" || in.Package != "ghcr.io/acme/mcp" || in.Version != "2.0.0" || in.Integrity != digestOld || in.Size != 12<<20 || in.Path != "ghcr.io/acme/mcp@"+digestOld {
		t.Fatalf("installed %+v %+v", m, in)
	}
	if _, hosts := f.svc.BrokerInfo(f.ctx, sb); hosts != nil {
		t.Errorf("after the install the broker still reaches %v", hosts)
	}
	if got := guest.installs[0]; got.Version != digestOld || got.Size != 12<<20 {
		t.Errorf("the guest was asked for %+v", got)
	}
	start := guest.startList()[0]
	if start.Image == nil || !slices.Equal(start.Image.Volumes, []string{"/data", "/cache"}) || !slices.Equal(start.Command, []string{in.Path, "--readonly"}) || start.Env["TRACKER_TOKEN"] != "tok-value-1234" {
		t.Errorf("start %+v", start)
	}
	if c, ok := ServerCommand(m); !ok || strings.Contains(c.Run, "tok-value") || !strings.Contains(c.Run, "--env=TRACKER_TOKEN") {
		t.Errorf("shown command %+v", c)
	}

	// The tag hasn't moved, and there is no later one.
	im.tags = []string{"1.9.0", "2.0.0", "2.0", "latest", "3.0.0-rc1"}
	u, err := f.svc.CheckVersion(f.ctx, m, "")
	if err != nil || u.Change != UpdateNone || u.Version != "2.0.0" || u.Note != "" {
		t.Errorf("no newer image: %+v %v", u, err)
	}
	if err := f.svc.UpdateVersion(f.ctx, m, "2.0.0", digestOld); !errors.Is(err, ErrInvalid) || !strings.Contains(err.Error(), "already") {
		t.Errorf("the same image: %v", err)
	}
	// It has; an update can't be pulled, and the server keeps what it has.
	im.set(digestNew, nil)
	if u, err = f.svc.CheckVersion(f.ctx, m, ""); err != nil || u.Change != UpdateMoved || u.CurrentImage.Digest != digestOld || u.Image.Digest != digestNew {
		t.Errorf("a newer image: %+v %v", u, err)
	}
	if err := f.svc.UpdateVersion(f.ctx, m, "2.0.0", digestOld); !errors.Is(err, ErrInvalid) || !strings.Contains(err.Error(), "moved again") {
		t.Errorf("another digest than the tag's: %v", err)
	}
	guest.set(func(g *fakeGuest) { g.failure, g.kept = "docker couldn't pull the image: exit status 1", true })
	if err := f.svc.UpdateVersion(f.ctx, m, "2.0.0", digestNew); err != nil {
		t.Fatal(err)
	}
	m = f.waitInstall(m.ID)
	if m.Status != "failed" || !strings.Contains(m.StatusNote, "the server still runs ghcr.io/acme/mcp:2.0.0: docker couldn't pull") || m.Install.Integrity != digestOld || m.Install.Path != in.Path {
		t.Errorf("a failed update: %s %q %+v", m.Status, m.StatusNote, m.Install)
	}
	if got := text(call(t, f.connect("tracker", ""), "whoami", nil)); !strings.Contains(got, "args=--readonly") {
		t.Errorf("a call after a failed update: %s", got)
	}
	// The next one, to a later tag, works; the tool whose definition changed goes to the review.
	im.tags = append(im.tags, "2.10.0", "2.9.0")
	if u, err = f.svc.CheckVersion(f.ctx, m, ""); err != nil || u.Change != UpdateNewer || u.Version != "2.10.0" {
		t.Errorf("a later tag: %+v %v", u, err)
	}
	guest.set(func(g *fakeGuest) { g.failure, g.kept, g.describe = "", false, "Tells more." })
	if err := f.svc.UpdateVersion(f.ctx, m, "2.10.0", digestNew); err != nil {
		t.Fatal(err)
	}
	m = f.waitInstall(m.ID)
	if m.Status != "ready" || m.Install.Version != "2.10.0" || m.Install.Integrity != digestNew || m.Install.Path != "ghcr.io/acme/mcp@"+digestNew ||
		!strings.Contains(string(m.ServerJSON), "ghcr.io/acme/mcp:2.10.0") || m.Secrets["TRACKER_TOKEN"] == "" {
		t.Errorf("updated %s %q %+v %s", m.Status, m.StatusNote, m.Install, m.ServerJSON)
	}
	tools, _ := f.st.MCPTools(f.ctx, m.ID)
	if i := slices.IndexFunc(tools, func(x store.MCPTool) bool { return x.Name == "whoami" }); i < 0 || tools[i].State != "changed" {
		t.Errorf("tools after the update %+v", tools)
	}
	// A registry that lists no tags still says what the server's own means.
	im.tagErr = errors.New("denied")
	if u, err = f.svc.CheckVersion(f.ctx, m, ""); err != nil || u.Change != UpdateNone || u.Note == "" {
		t.Errorf("without a list of tags: %+v %v", u, err)
	}
	// An update that lost the old image too, whose reinstall fails as well, leaves nothing running.
	im.set(digestOld, nil)
	guest.set(func(g *fakeGuest) { g.failure = "the image is too big for the VM's Docker disk" })
	if u, err = f.svc.CheckVersion(f.ctx, m, "2.0.0"); err != nil || u.Change != UpdateOlder {
		t.Errorf("an older tag: %+v %v", u, err)
	}
	if err := f.svc.UpdateVersion(f.ctx, m, "2.0.0", digestOld); err != nil {
		t.Fatal(err)
	}
	if m = f.waitInstall(m.ID); m.Install.Path != "" || m.Install.Version != "2.10.0" || !strings.Contains(m.StatusNote, "Installing ghcr.io/acme/mcp:2.10.0 again failed too") {
		t.Errorf("a lost image: %q %+v", m.StatusNote, m.Install)
	}
	m.Install.Integrity = "" // as before a first pull
	if err := f.st.SetMCPInstall(f.ctx, m.EnvironmentID, m.ID, m.Install, ""); err != nil {
		t.Fatal(err)
	}
	// A registry that fails stops a first pull, with its reason.
	im.set("", fmt.Errorf("%w can't be reached: timeout", imageref.ErrRegistry))
	if err := f.svc.Reinstall(f.ctx, m); err != nil {
		t.Fatal(err)
	}
	if m = f.waitInstall(m.ID); !strings.Contains(m.StatusNote, "the image's registry can't be reached") {
		t.Errorf("a registry that fails: %q", m.StatusNote)
	}
}
