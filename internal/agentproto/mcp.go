package agentproto

import (
	"errors"
	"fmt"
	"path"
	"regexp"
	"slices"
	"strings"
)

// The streams of an MCP broker VM (docs/mcp.md#local-servers). Only Studio opens them, and
// only to a broker: computers never reach one.
const (
	// KindMCPInstall (host → guest): the host writes an MCPInstall line; the guest installs the
	// package below MCPPrefix and replies with one MCPInstalled line. A failed install is a
	// reply too, with Failure set, so that its log comes back.
	KindMCPInstall = "mcp-install"
	// KindMCP (host → guest): the host writes a StartMCP line; the guest starts the installed
	// server for one computer and replies with {} or an Error (CodeFull when MaxMCPProcesses
	// run). After {} the stream carries the process's stdin and stdout, newline JSON-RPC, as
	// KindACP does. The guest stops the process group when the stream closes, and closes the
	// stream when the process exits.
	KindMCP = "mcp"
	// KindMCPLog (host → guest): the host writes an MCPLogRequest line; the guest replies with
	// one MCPLog line.
	KindMCPLog = "mcp-log"
	// KindMCPForget (host → guest): the host writes an MCPForget line; the guest removes the
	// server's sign-in from the agent user's home and replies with {} or an Error. No process
	// of the server may run.
	KindMCPForget = "mcp-forget"
)

// MCPOpenURLMethod is the call `studio-agent open-url` makes in a broker VM, where it stands in
// for xdg-open and $BROWSER: a server's process wants a page opened, mostly to sign in. Studio
// asks the user on a card (docs/mcp.md#signing-in-to-a-local-server); the call returns at once.
// The guest agent names the calling process (Call.MCP); Studio refuses the call from anything
// else in the VM.
const MCPOpenURLMethod = "mcp_open_url"

// MCPOpenURL is the params of an MCPOpenURLMethod call.
type MCPOpenURL struct {
	URL string `json:"url"`
}

// OpenURLOSC is the number of the terminal sequence ("ESC ] 7470 ; open ; <address> BEL") with
// which a program in a computer's terminal asks the user to open a page
// (docs/sandboxes.md#opening-pages-from-a-terminal). Studio's web terminal shows the address and
// opens it only on the user's click (web/src/components/terminal.tsx).
const OpenURLOSC = 7470

// MaxOpenURL bounds the address an MCPOpenURL may hold.
const MaxOpenURL = 8192

// MCPOpenBin is the directory of the commands that stand in for a browser in a server's
// process: links to the guest agent named as MCPOpenCommands, first on the process's PATH.
// $BROWSER names its xdg-open.
const MCPOpenBin = "/run/studio-agent/mcp-bin"

// MCPOpenCommands are the names the guest agent answers to as open-url.
var MCPOpenCommands = []string{"xdg-open", "x-www-browser", "www-browser", "sensible-browser", "gnome-open"}

// MCPForget asks the guest to remove a server's sign-in: the files its program keeps it in,
// relative to the agent user's home, or with Reset the whole home, seeded again as the image
// left it.
type MCPForget struct {
	Server string   `json:"server"`
	Files  []string `json:"files,omitempty"`
	Reset  bool     `json:"reset,omitempty"`
}

// MaxForgetFiles bounds the files an MCPForget names.
const MaxForgetFiles = 32

// Check refuses a request whose server isn't a slug or whose files leave the home.
func (f MCPForget) Check() error {
	if !mcpSlug.MatchString(f.Server) {
		return errors.New("bad server slug")
	}
	if len(f.Files) > MaxForgetFiles {
		return errors.New("too many files")
	}
	for _, name := range f.Files {
		if _, err := SignInFile(name); err != nil {
			return err
		}
	}
	if !f.Reset && len(f.Files) == 0 {
		return errors.New("nothing to forget")
	}
	return nil
}

// SignInFile is a sign-in file's path below the home: a leading "~/" or "/" is dropped, and a
// path that is empty, the home itself, not clean or leaves the home is refused.
func SignInFile(name string) (string, error) {
	rel := strings.TrimPrefix(strings.TrimPrefix(name, "~"), "/")
	clean := path.Clean(rel)
	if rel == "" || clean != rel || clean == "." || clean == ".." || strings.HasPrefix(clean, "../") || strings.ContainsRune(name, 0) {
		return "", fmt.Errorf("sign-in file %q must be a path below the home, such as ~/.config/tool/token.json", name)
	}
	return clean, nil
}

// MCPPrefix holds one directory per installed server, named by its slug. The install runs as
// the agent user; the directory is then owned by root, so a server's processes can't change
// it.
const MCPPrefix = "/opt/mcp"

// MCPInstallFile, in a server's directory, records what the install made: the program a
// StartMCP may run (MCPRecord).
const MCPInstallFile = ".studio-install.json"

// UVVersion is the uv that installs PyPI packages. The base image has no uv: mise fetches this
// release and checks its checksum, during the install only.
const UVVersion = "0.13.13"

// ImagePython is the base image's CPython, Debian's python3. A PyPI package's venv uses it when
// the package's requires-python allows it.
const ImagePython = "3.13.5"

// UVPythons are the CPython releases uv UVVersion downloads for a package that needs another
// Python than ImagePython: the newest stable one of each minor, newest first. They come from
// python-build-standalone's releases on GitHub (PythonMirror), checked against the sha256 uv
// holds for each. A new UVVersion brings new ones.
var UVPythons = []string{"3.15.2", "3.14.10", "3.13.18", "3.12.16", "3.11.18", "3.10.22", "3.9.25", "3.8.20"}

// PythonMirror is where uv downloads a UVPythons release from: python-build-standalone's
// releases on GitHub, whose hosts an install reaches already (MCPInstallHosts), rather than the
// mirror uv tries first.
const PythonMirror = "https://github.com/astral-sh/python-build-standalone/releases/download"

// Limits of an MCP broker.
const (
	// MaxMCPProcesses is how many server processes a broker runs at once, one per computer.
	MaxMCPProcesses = 8
	// MaxMCPInstallLog caps an install's output, its tail kept.
	MaxMCPInstallLog = 64 << 10
	// MaxMCPLogTail is how much of each process's stderr log an MCPLog holds, its tail.
	MaxMCPLogTail = 16 << 10
	// MCPInstallTimeout ends an install that takes longer, in seconds.
	MCPInstallTimeout = 10 * 60
	MaxMCPArgs        = 64
	MaxMCPArg         = 16 << 10
	MaxMCPEnv         = 32
	MaxMCPEnvValue    = 16 << 10
)

// MCPStudio is the computer Studio's own process of a server runs for: the one that lists
// its tools.
const MCPStudio = "studio"

// Registries an MCP server's package may come from.
const (
	RegistryNPM  = "npm"
	RegistryPyPI = "pypi"
)

// MCPInstall is the body of a KindMCPInstall stream: one package at an exact version, or a
// container image at its digest (mcpimage.go). A guest that knows no images refuses it by its
// Registry.
type MCPInstall struct {
	Server   string `json:"server"` // the server's slug, its directory below MCPPrefix
	Registry string `json:"registry"`
	Package  string `json:"package"`
	Version  string `json:"version"`
	// Bin names the program to run. Empty picks it: the package's only bin, or the one named
	// like the package (npm), or the console script named like the package (PyPI).
	Bin string `json:"bin,omitempty"`
	// Python is the CPython of UVPythons a PyPI package's venv runs, which uv downloads into the
	// server's directory; empty is ImagePython. Studio picks it from the release's
	// requires-python.
	Python string `json:"python,omitempty"`
	// Size is what pulling an image downloads, as its manifest says.
	Size int64 `json:"size,omitempty"`
	// Companions are installed with the package (companion.go).
	Companions []MCPCompanionInstall `json:"companions,omitempty"`
}

// MCPInstalled is the reply of a KindMCPInstall stream.
type MCPInstalled struct {
	// Program is the absolute path a StartMCP runs, below the server's directory.
	Program string `json:"program,omitempty"`
	// Integrity pins what was installed: the lockfile's integrity of the package (npm), or the
	// sha256 hashes of the release's files, space-separated and sorted (PyPI).
	Integrity string `json:"integrity,omitempty"`
	Log       string `json:"log"`
	Failure   string `json:"failure,omitempty"`
	// Kept is set with Failure when what the server had installed before is still there, as when
	// a newer image can't be pulled.
	Kept bool `json:"kept,omitempty"`
	// Companions are the companions the install made, in the request's order.
	Companions []MCPCompanionInstalled `json:"companions,omitempty"`
}

// MCPRecord is the MCPInstallFile of a server.
type MCPRecord struct {
	Registry  string `json:"registry"`
	Package   string `json:"package"`
	Version   string `json:"version"`
	Program   string `json:"program"`
	Integrity string `json:"integrity"`
	// ImageID is Docker's ID of an image, checked before each run.
	ImageID string `json:"imageId,omitempty"`
	// Companions are the companions a KindMCPCompanions stream may start.
	Companions []MCPCompanionInstalled `json:"companions,omitempty"`
}

// StartMCP is the body of a KindMCP stream.
type StartMCP struct {
	Server string `json:"server"` // the server's slug
	// Computer is the sandbox ID of the computer the process serves, or MCPStudio. The process
	// runs in a directory of its own, ~/mcp/<server>/<computer>.
	Computer string `json:"computer"`
	// Command[0] is the Program of the server's install, and the rest its arguments.
	Command []string `json:"command"`
	// Env is added to the process's environment. Values may be secrets: they travel in the
	// process's environment, never on a command line.
	Env map[string]string `json:"env,omitempty"`
	// Image is how the container of an image server runs: set for those, and only for those.
	Image *MCPImage `json:"image,omitempty"`
}

// MCPLogRequest is the body of a KindMCPLog stream.
type MCPLogRequest struct {
	Server string `json:"server"`
}

// MCPLog is the reply of a KindMCPLog stream: the tail of the stderr of each process of the
// server since it last started, by computer.
type MCPLog struct {
	Processes map[string]string `json:"processes"`
}

// MCPStep is one command of an install, run as the agent user in the server's directory.
type MCPStep struct {
	Args  []string `json:"args"`
	Stdin string   `json:"stdin,omitempty"`
}

var (
	mcpSlug       = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,31}$`)
	npmPackage    = regexp.MustCompile(`^(@[a-z0-9][a-z0-9._-]*/)?[a-z0-9][a-z0-9._-]*$`)
	npmVersion    = regexp.MustCompile(`^[0-9]+\.[0-9]+\.[0-9]+(-[0-9A-Za-z.-]+)?(\+[0-9A-Za-z.-]+)?$`)
	pypiPackage   = regexp.MustCompile(`^[A-Za-z0-9]([A-Za-z0-9._-]*[A-Za-z0-9])?$`)
	pypiVersion   = regexp.MustCompile(`^[0-9]+(\.[0-9]+)*((a|b|rc)[0-9]+)?(\.post[0-9]+)?(\.dev[0-9]+)?$`)
	mcpBin        = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,127}$`)
	mcpEnvName    = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]{0,127}$`)
	mcpComputerID = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)
)

// ExactVersion reports whether version pins one release of registry: a full semver for npm, a
// release without ranges or wildcards for PyPI, the digest of an image's manifest for OCI.
func ExactVersion(registry, version string) bool {
	switch registry {
	case RegistryNPM:
		return npmVersion.MatchString(version)
	case RegistryPyPI:
		return pypiVersion.MatchString(strings.ToLower(version))
	case RegistryOCI:
		return imageDigest.MatchString(version)
	}
	return false
}

// ValidPackage reports whether name can be a package of registry.
func ValidPackage(registry, name string) bool {
	switch registry {
	case RegistryNPM:
		return len(name) <= 214 && npmPackage.MatchString(name)
	case RegistryPyPI:
		return len(name) <= 128 && pypiPackage.MatchString(name)
	case RegistryOCI:
		return len(name) <= 255 && imageName.MatchString(name)
	}
	return false
}

// Check validates an install request. The guest checks it again before it runs anything.
func (in MCPInstall) Check() error {
	switch {
	case !mcpSlug.MatchString(in.Server):
		return errors.New("invalid server name")
	case in.Registry != RegistryNPM && in.Registry != RegistryPyPI && in.Registry != RegistryOCI:
		return fmt.Errorf("registry %q isn't supported: use npm, pypi or oci", in.Registry)
	case !ValidPackage(in.Registry, in.Package):
		return fmt.Errorf("invalid %s package name %q", in.Registry, in.Package)
	case !ExactVersion(in.Registry, in.Version):
		return fmt.Errorf("version %q of %s isn't one exact release", in.Version, in.Package)
	case in.Bin != "" && !mcpBin.MatchString(in.Bin):
		return fmt.Errorf("invalid program name %q", in.Bin)
	case in.Python != "" && (in.Registry != RegistryPyPI || !slices.Contains(UVPythons, in.Python)):
		return fmt.Errorf("Python %q isn't one uv %s installs", in.Python, UVVersion)
	case in.Registry == RegistryOCI && in.Bin != "":
		return errors.New("an image has no program to pick: it runs its own")
	case in.Registry == RegistryOCI && len(in.Companions) > 0:
		return errors.New("a server that runs a container image takes no companion programs")
	case in.Size < 0 || in.Size > MaxMCPImage:
		return fmt.Errorf("the image is larger than %d GiB to download", MaxMCPImage>>30)
	}
	return checkCompanions(in.Companions)
}

// MCPDir is the directory of server below MCPPrefix.
func MCPDir(server string) string { return path.Join(MCPPrefix, server) }

// MCPInstallSteps are the commands an install of in runs, in order, as the agent user in the
// server's directory with MCPInstallEnv added: the package's, then its companions' downloads.
// The API shows them before the install. in must pass Check.
func MCPInstallSteps(in MCPInstall) []MCPStep {
	return append(packageSteps(in), companionSteps(in)...)
}

// packageSteps are the steps that install in's package. For PyPI, mise fetches uv first, so that
// each `mise exec` after finds it installed and looks up no versions; uv then downloads the
// package's Python when the image's doesn't do.
func packageSteps(in MCPInstall) []MCPStep {
	if in.Registry == RegistryOCI {
		return []MCPStep{{Args: []string{"docker", "pull", MCPImageProgram(in.Package, in.Version)}}}
	}
	dir := MCPDir(in.Server)
	if in.Registry == RegistryNPM {
		return []MCPStep{{Args: []string{"npm", "install", "--prefix", dir, "--omit=dev", "--save-exact", "--no-fund", "--no-audit",
			"--no-update-notifier", "--cache", path.Join(dir, ".cache"), in.Package + "@" + in.Version}}}
	}
	uv := []string{"mise", "exec", "uv@" + UVVersion, "--", "uv"}
	python := path.Join(dir, "venv", "bin", "python")
	steps := []MCPStep{{Args: []string{"mise", "install", "uv@" + UVVersion}}}
	interpreter := "/usr/bin/python3"
	if in.Python != "" {
		steps = append(steps, MCPStep{Args: append(slices.Clone(uv), "python", "install", "--no-bin", in.Python)})
		interpreter = in.Python
	}
	return append(steps,
		MCPStep{Args: append(slices.Clone(uv), "venv", "--python", interpreter, path.Join(dir, "venv"))},
		MCPStep{Args: append(slices.Clone(uv), "pip", "compile", "--generate-hashes", "--no-header", "--python", python,
			"-o", path.Join(dir, "requirements.txt"), "-"), Stdin: in.Package + "==" + in.Version + "\n"},
		MCPStep{Args: append(slices.Clone(uv), "pip", "install", "--require-hashes", "--python", python,
			"-r", path.Join(dir, "requirements.txt"))},
	)
}

// MCPInstallEnv is added to the environment of an install's steps. uv keeps its cache in the
// server's directory, which the guest removes afterwards, and downloads a Python only in the
// step that asks for one: into the server's directory, from PythonMirror.
func MCPInstallEnv(in MCPInstall) []string {
	if in.Registry != RegistryPyPI {
		return nil
	}
	dir := MCPDir(in.Server)
	return []string{"UV_NO_CONFIG=1", "UV_CACHE_DIR=" + path.Join(dir, ".cache"), "UV_PYTHON_DOWNLOADS=manual",
		"UV_PYTHON_INSTALL_DIR=" + path.Join(dir, "python"), "UV_PYTHON_CACHE_DIR=" + path.Join(dir, ".cache", "python"),
		"UV_PYTHON_INSTALL_MIRROR=" + PythonMirror}
}

// MCPInstallHosts are the hosts an install of registry downloads from. Its broker VM reaches
// them without asking while the install runs, and only then. An image's are its registry's,
// which Studio looks up.
func MCPInstallHosts(registry string) []string {
	switch registry {
	case RegistryNPM:
		return []string{"registry.npmjs.org"}
	case RegistryPyPI:
		return []string{"pypi.org", "files.pythonhosted.org",
			// mise fetching uv: its version list, the release on GitHub, and the roots it checks
			// GitHub's attestations against.
			"mise-versions.jdx.dev", "github.com", "api.github.com", "objects.githubusercontent.com",
			"release-assets.githubusercontent.com", "tuf-repo-cdn.sigstore.dev", "tuf-repo.github.com"}
	}
	return nil
}

// reservedMCPEnv are variables a server's process must not get from its fields: the shell's,
// the loaders', the runtimes' code paths, and the CA bundle the gateway's certificates need.
var reservedMCPEnv = []string{
	"PATH", "HOME", "USER", "LOGNAME", "SHELL", "TERM", "LANG", "PWD", "TMPDIR", "HOSTNAME", "IFS", "ENV", "BASH_ENV",
	"NODE_OPTIONS", "NODE_PATH", "PYTHONPATH", "PYTHONHOME", "PYTHONSTARTUP",
	"SSL_CERT_FILE", "SSL_CERT_DIR", "NODE_EXTRA_CA_CERTS", "REQUESTS_CA_BUNDLE", "CURL_CA_BUNDLE", "GIT_SSL_CAINFO", "AWS_CA_BUNDLE", "DENO_TLS_CA_STORE",
	"ALL_PROXY", "HTTP_PROXY", "HTTPS_PROXY", "NO_PROXY", "all_proxy", "http_proxy", "https_proxy", "no_proxy",
	"BROWSER", // open-url stands in for the browser (MCPOpenBin)
}

// CheckMCPEnv reports why name can't be a variable of a server's process, or nil.
func CheckMCPEnv(name string) error {
	if !mcpEnvName.MatchString(name) {
		return fmt.Errorf("%q isn't a valid environment variable name", name)
	}
	if slices.Contains(reservedMCPEnv, name) {
		return fmt.Errorf("%s is set by Sandbox Studio and can't come from a field", name)
	}
	for _, p := range []string{"LD_", "DYLD_", "STUDIO_", "MISE_", "UV_", "NPM_CONFIG_", "npm_config_"} {
		if strings.HasPrefix(name, p) {
			return fmt.Errorf("variables starting with %s are reserved", p)
		}
	}
	return nil
}

// Check validates a start request apart from the program, which only the guest's install
// record can tell.
func (s StartMCP) Check() error {
	switch {
	case !mcpSlug.MatchString(s.Server):
		return errors.New("invalid server name")
	case !mcpComputerID.MatchString(s.Computer):
		return errors.New("invalid computer")
	case len(s.Command) == 0:
		return errors.New("no command")
	case len(s.Command) > MaxMCPArgs:
		return errors.New("too many arguments")
	case len(s.Env) > MaxMCPEnv:
		return errors.New("too many environment variables")
	}
	for _, a := range s.Command {
		if len(a) > MaxMCPArg || strings.IndexByte(a, 0) >= 0 {
			return errors.New("invalid argument")
		}
	}
	check := CheckMCPEnv
	if s.Image != nil {
		if err := s.Image.Check(); err != nil {
			return err
		}
		check = CheckMCPImageEnv
	}
	for name, value := range s.Env {
		if err := check(name); err != nil {
			return err
		}
		if len(value) > MaxMCPEnvValue || strings.IndexByte(value, 0) >= 0 {
			return fmt.Errorf("invalid value of %s", name)
		}
	}
	return nil
}
