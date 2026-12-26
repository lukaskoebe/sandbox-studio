package mcp

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"net/url"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/lukaskoebe/sandbox-studio/internal/agentproto"
	"github.com/lukaskoebe/sandbox-studio/internal/imageref"
	"github.com/lukaskoebe/sandbox-studio/internal/store"
	"github.com/lukaskoebe/sandbox-studio/internal/version"
)

// A server published as a container image (docs/mcp.md#container-images) runs in the Docker of
// its broker VM. Studio resolves the image's tag to a digest at its registry, records both, and
// installs and runs the digest; a tag that moves changes nothing until the user updates the
// server (update.go). Of a server.json's runtimeArguments Studio honours what names the
// container's variables and data folders and what narrows it, and refuses what widens it.

// Images resolves container images at their registries (imageref.Client).
type Images interface {
	Resolve(ctx context.Context, r imageref.Ref, fresh bool) (imageref.Image, error)
	Downloads(ctx context.Context, img imageref.Image) ([]string, error)
	Tags(ctx context.Context, r imageref.Ref) ([]string, error)
}

// NewImages resolves images for this computer's VMs, at registries on public addresses only.
func NewImages() *imageref.Client {
	return &imageref.Client{Transport: defaultTransport, Arch: companionArch, UserAgent: "sandbox-studio/" + version.Version}
}

// errNoImages is a Studio that looks no images up, as in some tests.
var errNoImages = errors.New("this Studio doesn't look container images up")

// resolveFor bounds the lookup of an image and its download hosts.
const resolveFor = 60 * time.Second

// IsImage tells whether a server runs a container image.
func IsImage(m store.MCPServer) bool {
	return m.Install != nil && m.Install.Registry == agentproto.RegistryOCI
}

// imageRef is the image of an OCI package. The current server.json has the tag or digest in the
// identifier; older ones have the registry in registryBaseUrl and the tag in version. The
// identifier's own wins.
func (p Package) imageRef() (imageref.Ref, error) {
	id := p.Identifier
	base := ""
	if p.RegistryBaseURL != "" {
		u, err := url.Parse(p.RegistryBaseURL)
		if err != nil || u.Scheme != "https" || u.Host == "" || strings.Trim(u.Path, "/") != "" || u.User != nil || u.RawQuery != "" {
			return imageref.Ref{}, fmt.Errorf("registry %s: want https:// and a host", p.RegistryBaseURL)
		}
		base = u.Host
	}
	r, err := imageref.Parse(id)
	if err != nil {
		return r, err
	}
	if base != "" {
		b, err := imageref.Parse(base + "/x")
		if err != nil {
			return r, err
		}
		if b.Registry != r.Registry {
			// An identifier without a registry is the base's; one that names another disagrees.
			if first, _, ok := strings.Cut(id, "/"); ok && strings.ContainsAny(first, ".:") {
				return r, fmt.Errorf("image %s: registryBaseUrl names another registry, %s", id, b.Registry)
			}
			if r, err = imageref.Parse(base + "/" + id); err != nil {
				return r, err
			}
		}
	}
	name, _, hasDigest := strings.Cut(id, "@")
	if hasDigest || strings.Contains(name[strings.LastIndex(name, "/")+1:], ":") || p.Version == "" {
		return r, nil
	}
	switch {
	case imageref.ValidDigest(p.Version):
		r.Tag, r.Digest = "", p.Version
	case imageref.ValidTag(p.Version):
		r.Tag = p.Version
	default:
		return r, fmt.Errorf("version %q of %s isn't a tag", p.Version, id)
	}
	return r, nil
}

// container is what a package's runtimeArguments ask of its container.
type container struct {
	run agentproto.MCPImage
	env []EnvVar
}

// Docker options with a value, and those without. An option in neither isn't docker's, or one
// Studio doesn't know.
var (
	dockerValues = strings.Fields("-e --env --env-file -v --volume --mount -p --publish -u --user -w --workdir --entrypoint --network --net " +
		"--name --pull --platform -m --memory --memory-swap --memory-reservation --cpus --cpu-shares --shm-size --cap-add --cap-drop --security-opt " +
		"--device --gpus --pid --ipc --uts --userns --cgroupns --pids-limit --tmpfs --add-host --dns --dns-search -h --hostname -l --label --log-driver " +
		"--log-opt --restart --ulimit --sysctl --runtime --stop-timeout --stop-signal --group-add --volumes-from --link --expose --network-alias")
	dockerSwitches = strings.Fields("-i --interactive -t --tty --rm --init --read-only --privileged -d --detach -P --publish-all -q --quiet --sig-proxy --no-healthcheck")
)

// dockerIgnored are options Studio sets itself, or that mean nothing in a VM of the server's
// own: the command it shows has what it runs.
var dockerIgnored = strings.Fields("-i --interactive -t --tty --rm -q --quiet --sig-proxy --no-healthcheck --name --pull -m --memory --memory-swap " +
	"--memory-reservation --cpus --cpu-shares -h --hostname -l --label --log-driver --log-opt --restart --stop-timeout --stop-signal")

// dockerRefused says why Studio refuses an option that would widen the container's reach, or
// that can't work.
var dockerRefused = map[string]string{
	"--privileged":   "it gives the container the whole VM",
	"--cap-add":      "it gives the container more rights than Docker's own defaults",
	"--device":       "it hands the container a device, and the server's VM has none of yours",
	"--gpus":         "the server's VM has no GPU",
	"--pid":          "it shows the container the VM's processes",
	"--ipc":          "it shares the VM's memory with the container",
	"--uts":          "it shares the VM's host name with the container",
	"--userns":       "it turns the container's own users off",
	"--cgroupns":     "it shares the VM's control groups with the container",
	"--volumes-from": "it mounts another container's folders",
	"--link":         "it reaches another container",
	"--sysctl":       "it changes the kernel's settings",
	"--runtime":      "it replaces the runtime that gives the container Studio's certificate authority",
	"-p":             "nothing reaches a port in the server's VM, and Studio speaks to the server over its stdin and stdout",
	"-d":             "Studio speaks to the server over its stdin and stdout, so it can't run detached",
	"--add-host":     "names in the container resolve through Studio, as its network rules need",
	"--dns":          "names in the container resolve through Studio, as its network rules need",
	"--env-file":     "it reads a file of your computer: give its variables as fields",
}

// dockerAlias are options with two names.
var dockerAlias = map[string]string{"--env": "-e", "--volume": "-v", "--publish": "-p", "--publish-all": "-p", "-P": "-p", "--user": "-u", "--workdir": "-w",
	"--net": "--network", "--detach": "-d", "--dns-search": "--dns"}

// dockerOption is one option of a docker run command line.
type dockerOption struct {
	name, value string
	input       Input // what the server.json says of the value
	variables   map[string]Input
}

func (o dockerOption) String() string { return strings.TrimSpace(o.name + " " + o.value) }

// readDockerOption reads the option that starts args, written as docker takes them: --name
// value, --name=value, -n value, -nvalue or -it. It answers how many of args it took.
func readDockerOption(args []string) ([]dockerOption, int, error) {
	a := args[0]
	name, value, inline := strings.Cut(a, "=")
	if slices.Contains(dockerSwitches, name) {
		if inline && value != "true" && value != "false" {
			return nil, 0, fmt.Errorf("docker option %s: want true or false", a)
		}
		if value == "false" {
			return nil, 1, nil
		}
		return []dockerOption{{name: name}}, 1, nil
	}
	if slices.Contains(dockerValues, name) {
		if inline {
			return []dockerOption{{name: name, value: value}}, 1, nil
		}
		if len(args) < 2 {
			return nil, 0, fmt.Errorf("docker option %s has no value", a)
		}
		return []dockerOption{{name: name, value: args[1]}}, 2, nil
	}
	if strings.HasPrefix(a, "-") && !strings.HasPrefix(a, "--") && len(a) > 2 {
		if short := a[:2]; slices.Contains(dockerValues, short) {
			return []dockerOption{{name: short, value: strings.TrimPrefix(a[2:], "=")}}, 1, nil
		}
		var out []dockerOption
		for _, c := range a[1:] {
			short := "-" + string(c)
			if !slices.Contains(dockerSwitches, short) {
				return nil, 0, fmt.Errorf("docker option %s isn't one Studio knows", a)
			}
			out = append(out, dockerOption{name: short})
		}
		return out, 1, nil
	}
	return nil, 0, fmt.Errorf("docker option %s isn't one Studio knows", a)
}

// dockerOptions reads a package's runtimeArguments as docker run's options: each a named
// argument, or positional ones as they would be typed.
func (p Package) dockerOptions() ([]dockerOption, error) {
	var out []dockerOption
	args := p.RuntimeArguments
	for i := 0; i < len(args); i++ {
		a := args[i]
		text := a.Value
		if a.Type == "named" {
			text = a.Name
			if a.Value != "" {
				text += "=" + a.Value
			}
		}
		if text == "run" && i == 0 || text != "" && text == p.Identifier {
			continue // the command and the image, which some write out too
		}
		if !strings.HasPrefix(text, "-") {
			return nil, fmt.Errorf("runtime argument %q isn't an option of docker run", argText(a))
		}
		words := []string{text}
		// An option whose value is the next, positional argument.
		if i+1 < len(args) && args[i+1].Type == "positional" && args[i+1].Value != "" {
			words = append(words, args[i+1].Value)
		}
		opts, n, err := readDockerOption(words)
		if err != nil {
			return nil, err
		}
		for j := range opts {
			opts[j].input, opts[j].variables = a.Input, a.Variables
			if n == 2 {
				opts[j].input, opts[j].variables = args[i+1].Input, args[i+1].Variables
			}
		}
		i += n - 1
		out = append(out, opts...)
	}
	return out, nil
}

var volumeName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.-]*$`)

// errBind refuses a folder of the user's computer.
func errBind(source string) error {
	if strings.Contains(source, "docker.sock") {
		return errors.New("it hands the container the VM's Docker, and with it the VM")
	}
	return errors.New("it mounts a folder or file of your computer, and the server's VM has none of them. " +
		"Without it the server may still work: paste it as Custom JSON and leave the option out")
}

// container reads a package's runtimeArguments. An option that would widen the container's
// reach is an error that says why.
func (p Package) container() (container, error) {
	var c container
	opts, err := p.dockerOptions()
	if err != nil {
		return c, err
	}
	for _, o := range opts {
		if err := c.add(o); err != nil {
			return c, fmt.Errorf("docker option %s: %w", o, err)
		}
	}
	if err := c.run.Check(); err != nil {
		return c, err
	}
	return c, nil
}

func (c *container) add(o dockerOption) error {
	name := o.name
	if a := dockerAlias[name]; a != "" {
		name = a
	}
	if slices.Contains(dockerIgnored, name) {
		return nil
	}
	if why := dockerRefused[name]; why != "" {
		return errors.New(why)
	}
	if name == "-e" {
		return c.addEnv(o)
	}
	if o.input.IsSecret || slices.ContainsFunc(slices.Collect(maps.Values(o.variables)), func(in Input) bool { return in.IsSecret }) {
		return errors.New("it is secret: Studio passes secrets to a server in its environment only")
	}
	r := &c.run
	switch name {
	case "-v":
		return c.addVolume(o.value)
	case "--mount":
		return c.addMount(o.value)
	}
	if variable.MatchString(o.value) {
		return errors.New("it asks you for a value, which Studio takes for -e only")
	}
	switch name {
	case "--init":
		r.Init = true
	case "--read-only":
		r.ReadOnly = true
	case "--tmpfs":
		r.Tmpfs = append(r.Tmpfs, o.value)
	case "-u":
		r.User = o.value
	case "-w":
		r.Workdir = o.value
	case "--entrypoint":
		if o.value == "" {
			return errors.New("it names no program")
		}
		r.Entrypoint = o.value
	case "--cap-drop":
		r.CapDrop = append(r.CapDrop, strings.ToUpper(o.value))
	case "--pids-limit":
		n, err := strconv.Atoi(o.value)
		if err != nil || n < 1 {
			return errors.New("want a number of processes")
		}
		r.PidsLimit = n
	case "--security-opt":
		if o.value != "no-new-privileges" && o.value != "no-new-privileges:true" && o.value != "no-new-privileges=true" {
			return errors.New("it loosens the container's limits; only no-new-privileges tightens them")
		}
		r.NoNewPrivileges = true
	case "--network":
		switch o.value {
		case "none":
			r.NoNetwork = true
		case "bridge", "default":
		case "host":
			return errors.New("the container keeps a network of its own, apart from the VM's")
		default:
			return errors.New("the server's VM has no such Docker network")
		}
	case "--platform":
		if want := "linux/" + companionArch; o.value != want && !strings.HasPrefix(o.value, want+"/") {
			return fmt.Errorf("this computer's VMs run %s", want)
		}
	default:
		return errors.New("Studio doesn't take it")
	}
	return nil
}

// addEnv makes -e NAME, -e NAME=value or -e NAME={field} a variable as environmentVariables has
// them. One whose name looks like a secret's is one, whatever the server.json says.
func (c *container) addEnv(o dockerOption) error {
	name, value, given := strings.Cut(o.value, "=")
	if err := agentproto.CheckMCPImageEnv(name); err != nil {
		return err
	}
	secret := o.input.IsSecret || secretByName(name)
	e := EnvVar{Name: name, Input: o.input}
	e.Value, e.IsSecret = value, secret
	if !given || value == "" {
		e.Value = ""
	} else if variable.MatchString(value) {
		e.Variables = map[string]Input{}
		for k, in := range o.variables {
			in.IsSecret = in.IsSecret || secret || secretByName(k)
			e.Variables[k] = in
		}
	}
	if !slices.ContainsFunc(c.env, func(x EnvVar) bool { return x.Name == name }) {
		c.env = append(c.env, e)
	}
	return nil
}

// addVolume reads -v [source:]path[:options]. A named volume and one without a name are folders
// Studio keeps for the server; a source that is a path is the user's computer.
func (c *container) addVolume(v string) error {
	source, dst, ok := strings.Cut(v, ":")
	if !ok {
		source, dst = "", v
	}
	dst, _, _ = strings.Cut(dst, ":") // ro, rw, z…: the folder is the server's own
	if ok && !volumeName.MatchString(source) {
		return errBind(source)
	}
	return c.keep(dst)
}

// addMount reads --mount type=…,src=…,dst=….
func (c *container) addMount(v string) error {
	kind, source, dst := "volume", "", ""
	for part := range strings.SplitSeq(v, ",") {
		k, val, _ := strings.Cut(part, "=")
		switch strings.ToLower(k) {
		case "type":
			kind = val
		case "src", "source":
			source = val
		case "dst", "destination", "target":
			dst = val
		}
	}
	switch kind {
	case "volume":
		return c.keep(dst)
	case "tmpfs":
		c.run.Tmpfs = append(c.run.Tmpfs, dst)
		return nil
	case "bind":
		return errBind(source)
	}
	return fmt.Errorf("Studio doesn't take mounts of type %q", kind)
}

func (c *container) keep(dst string) error {
	if variable.MatchString(dst) {
		return errors.New("its path in the container must be written out")
	}
	if slices.Contains(c.run.Volumes, dst) {
		return nil
	}
	if err := agentproto.CheckMCPImagePath(dst); err != nil {
		return err
	}
	c.run.Volumes = append(c.run.Volumes, dst)
	return nil
}

// withVolumes adds the folders the image itself declares it keeps data in, those Studio can
// mount.
func (c container) withVolumes(declared []string) agentproto.MCPImage {
	run := c.run
	run.Volumes = slices.Clone(run.Volumes)
	for _, v := range declared {
		v = path.Clean(v)
		onTmpfs := func(t string) bool { p, _, _ := strings.Cut(t, ":"); return p == v }
		if len(run.Volumes) < agentproto.MaxMCPVolumes && agentproto.CheckMCPImagePath(v) == nil && !slices.Contains(run.Volumes, v) &&
			!slices.ContainsFunc(run.Tmpfs, onTmpfs) {
			run.Volumes = append(run.Volumes, v)
		}
	}
	return run
}

// checkImagePackage accepts an OCI package Studio can run, as far as the server.json tells.
func checkImagePackage(p Package) error {
	if _, err := p.imageRef(); err != nil {
		return err
	}
	c, err := p.container()
	if err != nil {
		return err
	}
	for _, e := range p.EnvironmentVariables {
		if err := agentproto.CheckMCPImageEnv(e.Name); err != nil {
			return fmt.Errorf("environment variable %s: %v", e.Name, err)
		}
	}
	for _, e := range c.env {
		if err := checkVariables(e.Value, e.Variables); err != nil {
			return fmt.Errorf("docker option -e %s: %v", e.Name, err)
		}
	}
	return nil
}

// env are the variables of a package's process: its environmentVariables, and those only an
// image's runtimeArguments name.
func (p Package) env() []EnvVar {
	if p.RegistryType != agentproto.RegistryOCI {
		return p.EnvironmentVariables
	}
	c, err := p.container()
	if err != nil {
		return p.EnvironmentVariables
	}
	out := slices.Clone(p.EnvironmentVariables)
	for _, e := range c.env {
		if !slices.ContainsFunc(p.EnvironmentVariables, func(x EnvVar) bool { return x.Name == e.Name }) {
			out = append(out, e)
		}
	}
	return out
}

// named is a package's name and version as Studio shows and records them: an image's full name
// and its tag.
func (p Package) named() (name, version string) {
	if p.RegistryType == agentproto.RegistryOCI {
		if r, err := p.imageRef(); err == nil {
			return r.Name(), r.Tag
		}
	}
	return p.Identifier, p.Version
}

// MCPImageInfo is a container image as its registry describes it.
type MCPImageInfo struct {
	Digest  string    `json:"digest" doc:"The image Studio pins and runs: the digest of its manifest for this computer's architecture"`
	Size    int64     `json:"size" doc:"What pulling it downloads, in bytes"`
	Created time.Time `json:"created,omitzero" doc:"When it was built, as it says"`
	Keeps   []string  `json:"keeps,omitempty" doc:"The folders of the container that outlive it: those the server.json or the image names. Everything else a process writes goes when it ends"`
}

// ImageOf is the image server m runs, nil for one that runs none.
func ImageOf(m store.MCPServer) *MCPImageInfo {
	if !IsImage(m) {
		return nil
	}
	in := m.Install
	v := &MCPImageInfo{Digest: in.Integrity, Size: in.Size, Created: in.Created}
	if p, err := PackageOf(m); err == nil {
		if run, err := startImage(p, *in); err == nil {
			v.Keeps = run.Volumes
		}
	}
	return v
}

// checkImages resolves each usable OCI package of p: its digest, its size, and whether it has a
// build this computer's VMs run. An image that can't be used becomes unusable, saying why; a
// registry that fails leaves it as it is, and the install looks again.
func (s *Service) checkImages(ctx context.Context, p *Parsed) {
	p.Images = make([]*imageref.Image, len(p.Server.Packages))
	if s.Images == nil {
		return
	}
	for i, pkg := range p.Server.Packages {
		if p.Unusable[i] != "" || pkg.RegistryType != agentproto.RegistryOCI {
			continue
		}
		r, err := pkg.imageRef()
		if err != nil {
			p.Unusable[i] = err.Error()
			continue
		}
		img, err := s.image(ctx, r, false)
		switch {
		case errors.Is(err, imageref.ErrRegistry):
			s.log().Debug("looking up a container image", "image", r, "err", err)
		case err != nil:
			p.Unusable[i] = err.Error()
		default:
			p.Images[i] = &img
		}
	}
}

// image resolves r, and refuses an image too big for a server's VM.
func (s *Service) image(ctx context.Context, r imageref.Ref, fresh bool) (imageref.Image, error) {
	if s.Images == nil {
		return imageref.Image{}, errNoImages
	}
	img, err := s.Images.Resolve(ctx, r, fresh)
	if err == nil && img.Size > agentproto.MaxMCPImage {
		return img, fmt.Errorf("%s is too big for a server's VM: it is %s to download, and Studio takes up to %s", r, gib(img.Size), gib(agentproto.MaxMCPImage))
	}
	return img, err
}

func gib(n int64) string { return fmt.Sprintf("%.1f GiB", float64(n)/(1<<30)) }

// pin puts an image in an install: what the install pulls, and what its page shows.
func pin(in *store.MCPInstall, img imageref.Image) {
	in.Integrity, in.Size, in.Created, in.Volumes = img.Digest, img.Size, img.Created, img.Volumes
}

// prepareImage pins the image of an install that has none yet, and allows the install's broker
// the hosts the image downloads from. A registry that fails doesn't stop a reinstall, whose VM
// may have the image.
func (s *Service) prepareImage(ctx context.Context, m store.MCPServer, in *store.MCPInstall) error {
	ctx, cancel := context.WithTimeout(ctx, resolveFor)
	defer cancel()
	p, err := PackageOf(m)
	if err != nil {
		return err
	}
	r, err := p.imageRef()
	if err != nil {
		return err
	}
	if in.Integrity != "" {
		r = r.At(in.Integrity)
	}
	hosts := r.Hosts()
	img, err := s.image(ctx, r, in.Integrity == "")
	if err == nil {
		if in.Integrity == "" {
			pin(in, img)
		}
		if found, derr := s.Images.Downloads(ctx, img); derr == nil {
			hosts = found
		} else {
			s.log().Warn("looking up where a container image downloads from", "mcp", m.Slug, "err", derr)
		}
	} else if in.Integrity == "" || in.Path == "" {
		return err
	} else {
		s.log().Warn("looking up an MCP server's image; its VM may have it", "mcp", m.Slug, "err", err)
	}
	s.setInstallHosts(m.ID, hosts)
	return nil
}

// startImage is how the container of an image server runs, nil for another server.
func startImage(p Package, in store.MCPInstall) (*agentproto.MCPImage, error) {
	if in.Registry != agentproto.RegistryOCI {
		return nil, nil
	}
	c, err := p.container()
	if err != nil {
		return nil, err
	}
	run := c.withVolumes(in.Volumes)
	return &run, nil
}

// parseDocker reads `docker run [options] image args...`. Its -e options become variables:
// those with a value keep it, and the others take the entry's env or a field.
func parseDocker(args []string, env map[string]string) (p Package, rest []string, vars map[string]string, err error) {
	args, vars, err = splitDockerEnv(args, env)
	if err != nil {
		return p, nil, nil, err
	}
	for args = args[1:]; strings.HasPrefix(args[0], "-"); {
		opts, n, err := readDockerOption(args)
		if err != nil {
			return p, nil, nil, err
		}
		args = args[n:]
		for _, o := range opts {
			p.RuntimeArguments = append(p.RuntimeArguments, Argument{Type: "named", Name: o.name, Input: Input{Value: o.value}})
		}
	}
	p.RegistryType, p.Identifier = agentproto.RegistryOCI, args[0]
	return p, args[1:], vars, nil
}

// splitDockerEnv moves the -e options of a docker run command line into env, whose own values
// win, and answers the rest, which starts with run and has an image.
func splitDockerEnv(args []string, env map[string]string) ([]string, map[string]string, error) {
	if len(args) > 0 && args[0] == "container" {
		args = args[1:]
	}
	if len(args) == 0 || args[0] != "run" {
		return nil, nil, errors.New("want docker run and an image, such as docker run -i --rm ghcr.io/owner/image:1.0")
	}
	vars := maps.Clone(env)
	if vars == nil {
		vars = map[string]string{}
	}
	out := []string{"run"}
	for args = args[1:]; len(args) > 0 && strings.HasPrefix(args[0], "-"); {
		opts, n, err := readDockerOption(args)
		if err != nil {
			return nil, nil, err
		}
		if len(opts) == 1 && (opts[0].name == "-e" || opts[0].name == "--env") {
			name, value, _ := strings.Cut(opts[0].value, "=")
			if _, ok := vars[name]; !ok {
				vars[name] = value
			}
		} else {
			out = append(out, args[:n]...)
		}
		args = args[n:]
	}
	if len(args) == 0 {
		return nil, nil, errors.New("docker run has no image")
	}
	return append(out, args...), vars, nil
}
