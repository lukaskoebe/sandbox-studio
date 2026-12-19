package agentproto

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"maps"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// An MCP server published as a container image runs in its broker VM's Docker
// (docs/mcp.md#container-images): the install pulls the image by digest, and each computer's
// process is one `docker run` of it, without the registry. Package is the image's full name,
// Version its manifest's digest, and Program and Integrity of the install are the image at that
// digest and the digest.

// RegistryOCI is an MCPInstall whose package is a container image.
const RegistryOCI = "oci"

// Limits of an image server.
const (
	// MaxMCPImage is how much an image may download, its compressed layers.
	MaxMCPImage = 2 << 30
	// MaxMCPVolumes is how many of a container's folders outlive it.
	MaxMCPVolumes = 8
	maxImageList  = 48
)

// MCPImageLabel is on every container Studio runs an MCP server in; its value is the server's
// slug.
const MCPImageLabel = "studio.mcp"

// MCPImage is how the container of an image server runs, beside its command and environment.
// Nothing in it reaches out of the container further than Docker's defaults.
type MCPImage struct {
	// Volumes are paths in the container kept in Docker volumes of the server, which all its
	// processes share. Everything else a container writes goes with it.
	Volumes    []string `json:"volumes,omitempty"`
	Tmpfs      []string `json:"tmpfs,omitempty"` // path[:options], as docker's --tmpfs
	Entrypoint string   `json:"entrypoint,omitempty"`
	Workdir    string   `json:"workdir,omitempty"`
	User       string   `json:"user,omitempty"`
	// What narrows the container, from the server.json's runtimeArguments.
	Init            bool     `json:"init,omitempty"`
	ReadOnly        bool     `json:"readOnly,omitempty"`
	NoNetwork       bool     `json:"noNetwork,omitempty"`
	NoNewPrivileges bool     `json:"noNewPrivileges,omitempty"`
	CapDrop         []string `json:"capDrop,omitempty"`
	PidsLimit       int      `json:"pidsLimit,omitempty"`
}

var (
	imageName   = regexp.MustCompile(`^(?:[a-z0-9](?:[a-z0-9-]*[a-z0-9])?\.)+[a-z][a-z0-9-]*[a-z0-9](?:/[a-z0-9]+(?:[._-]+[a-z0-9]+)*)+$`)
	imageDigest = regexp.MustCompile(`^sha256:[0-9a-f]{64}$`)
	imagePath   = regexp.MustCompile(`^(?:/[A-Za-z0-9._@+-]+)+$`)
	imageTmpfs  = regexp.MustCompile(`^[a-z0-9=,]+$`)
	imageUser   = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9_.-]{0,63}(:[A-Za-z0-9_][A-Za-z0-9_.-]{0,63})?$`)
	imageCap    = regexp.MustCompile(`^[A-Z_]{2,32}$`)
)

// CheckMCPImagePath reports why p can't be a container's folder Studio mounts, or nil.
func CheckMCPImagePath(p string) error {
	if len(p) > 255 || !imagePath.MatchString(p) || path.Clean(p) != p {
		return fmt.Errorf("%q isn't a plain absolute path in the container", p)
	}
	for _, own := range []string{"/proc", "/sys", "/dev", MCPFilesDir} {
		if p == own || strings.HasPrefix(p, own+"/") || strings.HasPrefix(own, p+"/") && own == MCPFilesDir {
			return fmt.Errorf("%s in the container is the system's or Studio's", p)
		}
	}
	return nil
}

// Check validates how a container runs. The guest checks it again before it runs anything.
func (o MCPImage) Check() error {
	switch {
	case len(o.Volumes) > MaxMCPVolumes || len(o.Tmpfs) > MaxMCPVolumes:
		return fmt.Errorf("at most %d folders of a container can be mounted", MaxMCPVolumes)
	case len(o.CapDrop) > maxImageList:
		return errors.New("too many capabilities")
	case len(o.Entrypoint) > 1024 || strings.ContainsAny(o.Entrypoint, "\x00\r\n"):
		return errors.New("invalid entrypoint")
	case o.User != "" && !imageUser.MatchString(o.User):
		return fmt.Errorf("invalid user %q", o.User)
	case o.Workdir != "" && o.Workdir != "/" && (!imagePath.MatchString(o.Workdir) || path.Clean(o.Workdir) != o.Workdir):
		return fmt.Errorf("invalid working directory %q", o.Workdir)
	case o.PidsLimit < 0:
		return errors.New("invalid process limit")
	}
	seen := map[string]bool{}
	mounted := func(p string) error {
		if seen[p] {
			return fmt.Errorf("%s is mounted twice", p)
		}
		seen[p] = true
		return CheckMCPImagePath(p)
	}
	for _, v := range o.Volumes {
		if err := mounted(v); err != nil {
			return err
		}
	}
	for _, t := range o.Tmpfs {
		p, opts, ok := strings.Cut(t, ":")
		if ok && !imageTmpfs.MatchString(opts) {
			return fmt.Errorf("invalid options of tmpfs %s", p)
		}
		if err := mounted(p); err != nil {
			return err
		}
	}
	for _, c := range o.CapDrop {
		if !imageCap.MatchString(c) {
			return fmt.Errorf("invalid capability %q", c)
		}
	}
	return nil
}

// CheckMCPImageEnv reports why name can't be a variable of an image server, or nil: beyond
// those CheckMCPEnv refuses, the docker command that carries the value reads DOCKER_*.
func CheckMCPImageEnv(name string) error {
	if strings.HasPrefix(strings.ToUpper(name), "DOCKER_") {
		return errors.New("variables starting with DOCKER_ are the docker command's")
	}
	return CheckMCPEnv(name)
}

// MCPImageProgram is the Program of an installed image: its name at its digest.
func MCPImageProgram(name, digest string) string { return name + "@" + digest }

// MCPVolume is the Docker volume that keeps path p of server's containers.
func MCPVolume(server, p string) string {
	sum := sha256.Sum256([]byte(p))
	return MCPVolumePrefix(server) + hex.EncodeToString(sum[:6])
}

// MCPVolumePrefix starts the names of server's Docker volumes.
func MCPVolumePrefix(server string) string { return "studio-" + server + "-" }

// MCPImageCommand is the command that runs s, an image server's process, in a container called
// name; without a name it is as Studio shows it. Docker gets the values of s.Env in its own
// environment: the command line only names them. s must pass Check.
func MCPImageCommand(s StartMCP, name string) []string {
	var o MCPImage
	if s.Image != nil {
		o = *s.Image
	}
	args := []string{"docker", "run", "--interactive", "--rm", "--pull=never"}
	if name != "" {
		args = append(args, "--name="+name)
	}
	// Docker would otherwise keep all a server answers in a log on the VM's disk.
	args = append(args, "--label="+MCPImageLabel+"="+s.Server, "--log-driver=none")
	if o.Init {
		args = append(args, "--init")
	}
	if o.ReadOnly {
		args = append(args, "--read-only")
	}
	if o.NoNetwork {
		args = append(args, "--network=none")
	}
	if o.NoNewPrivileges {
		args = append(args, "--security-opt=no-new-privileges")
	}
	for _, c := range o.CapDrop {
		args = append(args, "--cap-drop="+c)
	}
	if o.PidsLimit > 0 {
		args = append(args, "--pids-limit="+strconv.Itoa(o.PidsLimit))
	}
	if o.User != "" {
		args = append(args, "--user="+o.User)
	}
	if o.Workdir != "" {
		args = append(args, "--workdir="+o.Workdir)
	}
	if o.Entrypoint != "" {
		args = append(args, "--entrypoint="+o.Entrypoint)
	}
	for _, t := range o.Tmpfs {
		args = append(args, "--tmpfs="+t)
	}
	for _, v := range o.Volumes {
		args = append(args, "--mount=type=volume,src="+MCPVolume(s.Server, v)+",dst="+v)
	}
	// Files agents hand the server's tools (mcpfile.go), at the path the calls name.
	args = append(args, "--mount=type=bind,src="+MCPFilesDir+",dst="+MCPFilesDir+",readonly")
	for _, n := range slices.Sorted(maps.Keys(s.Env)) {
		args = append(args, "--env="+n)
	}
	return append(args, s.Command...)
}
