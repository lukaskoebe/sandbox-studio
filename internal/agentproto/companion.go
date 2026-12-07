package agentproto

import (
	"errors"
	"fmt"
	"net/url"
	"path"
	"regexp"
	"strings"
)

// Companion programs (docs/mcp.md#companion-programs) run next to a package server's MCP
// program in its broker VM: a daemon the MCP program is a client of, a local database, an
// indexer. Each is another program of the server's own package or a download pinned by its
// SHA-256. The install records them (MCPRecord.Companions), and the guest runs only recorded
// programs, each as the agent user on a terminal of its own, which Studio shows the user but
// never with a shell.
const (
	// KindMCPCompanions (host → guest): the host writes an MCPCompanions line, the companions
	// that should run now. The guest starts those that don't run, starts again those whose
	// command changed, stops those not named, and replies with MCPCompanionStates or an Error.
	KindMCPCompanions = "mcp-companions"
	// KindMCPCompanionWatch (host → guest): the host writes an MCPCompanionRef line without a
	// name; the guest writes an MCPCompanionStates line at once and another on each change,
	// until either side closes the stream.
	KindMCPCompanionWatch = "mcp-companion-watch"
	// KindMCPCompanionRestart (host → guest): the host writes an MCPCompanionRef line; the
	// guest stops the companion if it runs, starts it again at once, and replies with {} or an
	// Error.
	KindMCPCompanionRestart = "mcp-companion-restart"
	// KindMCPCompanionLog (host → guest): the host writes an MCPCompanionRef line; the guest
	// replies with one MCPCompanionLog line.
	KindMCPCompanionLog = "mcp-companion-log"
	// KindMCPCompanionTerm (host → guest): Header.Cols and Rows size the terminal; the host
	// writes an MCPCompanionRef line, then the stream is framed as KindPTY's. The guest replays
	// the companion's recent output, then carries its terminal: output to the host, and the
	// host's keys to the program while it runs. When the program exits the guest says so on
	// the terminal and starts it again; FrameExit ends the stream once the guest no longer
	// runs the companion, or with the reason it can't be shown.
	KindMCPCompanionTerm = "mcp-companion-term"
)

// Limits of companions.
const (
	// MaxCompanions is how many companions a server has.
	MaxCompanions = 4
	// MaxCompanionLog is how much of a companion's output an MCPCompanionLog holds, its tail.
	MaxCompanionLog = 32 << 10
	// MaxCompanionReadyTimeout bounds how long a server's processes wait for a companion's
	// ready port, in seconds.
	MaxCompanionReadyTimeout = 600
	// DefaultCompanionReadyTimeout is the wait when none is given, in seconds.
	DefaultCompanionReadyTimeout = 60
	// MaxCompanionDownload caps a companion's download, in bytes.
	MaxCompanionDownload = 512 << 20
	// MaxCompanionURL bounds a download's address.
	MaxCompanionURL = 2048
)

// CompanionsDir, in a server's directory, holds the downloaded companions, one directory
// each. CompanionDownloads holds the downloads during the install only.
const (
	CompanionsDir      = "companions"
	CompanionDownloads = ".download"
)

// CompanionChecksumFile is the name a companion's checksum file is downloaded as.
const CompanionChecksumFile = "checksum"

// MCPCompanionInstall is one companion of an MCPInstall: a Program of the server's package, or
// a download from URL.
type MCPCompanionInstall struct {
	Name string `json:"name"`
	// Program is another program of the package: a bin of the npm package, or a script in the
	// PyPI venv.
	Program string `json:"program,omitempty"`
	// URL is the download, https, with {arch} and {os} filled in. A URL ending in .tar.gz,
	// .tgz or .zip is an archive, and Path names the program in it.
	URL  string `json:"url,omitempty"`
	Path string `json:"path,omitempty"`
	// SHA256 is the hash the download must have, hex. Empty takes the one ChecksumURL lists
	// for the download's file name, or with neither any download, whose hash Studio pins.
	SHA256      string `json:"sha256,omitempty"`
	ChecksumURL string `json:"checksumUrl,omitempty"`
	// Pinned says SHA256 is the pin of an earlier install, which the log names as such.
	Pinned bool `json:"pinned,omitempty"`
}

// MCPCompanionInstalled is a companion as the install left it.
type MCPCompanionInstalled struct {
	Name string `json:"name"`
	// Program is the absolute path a StartCompanion runs, below the server's directory.
	Program string `json:"program"`
	// SHA256 is the download's hash, hex; empty for a program of the package.
	SHA256 string `json:"sha256,omitempty"`
}

// StartCompanion is one companion that should run.
type StartCompanion struct {
	Name string `json:"name"`
	// Command[0] is the Program the install recorded for the companion, the rest its
	// arguments.
	Command []string `json:"command"`
	// Env is added to the companion's environment, under the rules of StartMCP.Env.
	Env map[string]string `json:"env,omitempty"`
	// ReadyPort, if set, is a port on 127.0.0.1 the companion listens on once it is ready: a
	// server's process starts only after it answers, or fails after ReadyTimeout seconds.
	ReadyPort    int `json:"readyPort,omitempty"`
	ReadyTimeout int `json:"readyTimeout,omitempty"`
}

// MCPCompanions is the body of a KindMCPCompanions stream.
type MCPCompanions struct {
	Server     string           `json:"server"`
	Companions []StartCompanion `json:"companions"`
}

// MCPCompanionRef names a server's companion, or with no name the server.
type MCPCompanionRef struct {
	Server string `json:"server"`
	Name   string `json:"name,omitempty"`
}

// Companion states.
const (
	CompanionStarting = "starting" // its program is about to start
	CompanionWaiting  = "waiting"  // it runs, and its ready port doesn't answer yet
	CompanionRunning  = "running"
	CompanionExited   = "exited" // it exited, or couldn't start, and starts again at Next
)

// MCPCompanionState is how a companion stands in the guest.
type MCPCompanionState struct {
	Name  string `json:"name"`
	State string `json:"state"`
	// Code is the exit code of the last run; -1 when a signal ended it or it didn't start.
	Code int `json:"code,omitempty"`
	// Error says why it couldn't start, or why its ready port didn't answer.
	Error string `json:"error,omitempty"`
	// Restarts counts its starts after the first.
	Restarts int `json:"restarts"`
	// Started is when its program last started, Unix seconds; Next when it starts again.
	Started int64 `json:"started,omitempty"`
	Next    int64 `json:"next,omitempty"`
}

// MCPCompanionStates is every companion the guest runs, by name.
type MCPCompanionStates struct {
	Companions []MCPCompanionState `json:"companions"`
	// Clock is the guest's time as it wrote the states, Unix seconds, for InHostClock.
	Clock int64 `json:"clock,omitempty"`
}

// InHostClock moves the states' times from the guest's clock into the host's, which reads now:
// a guest's clock can be off, after the host slept for one.
func (s MCPCompanionStates) InHostClock(now int64) MCPCompanionStates {
	out := MCPCompanionStates{Companions: make([]MCPCompanionState, len(s.Companions))}
	d := int64(0)
	if s.Clock != 0 {
		d = now - s.Clock
	}
	for i, c := range s.Companions {
		if c.Started > 0 {
			c.Started += d
		}
		if c.Next > 0 {
			c.Next += d
		}
		out.Companions[i] = c
	}
	return out
}

// MCPCompanionLog is the reply of a KindMCPCompanionLog stream: the tail of the companion's
// output since the VM started, as plain text.
type MCPCompanionLog struct {
	Output string `json:"output"`
}

var sha256Hex = regexp.MustCompile(`^[0-9a-f]{64}$`)

// ValidMCPServer reports whether s can name an MCP server.
func ValidMCPServer(s string) bool { return mcpSlug.MatchString(s) }

// ValidSHA256 reports whether s is a SHA-256 in lower-case hex.
func ValidSHA256(s string) bool { return sha256Hex.MatchString(s) }

// CompanionArchive tells what a download is from its address: "tar.gz", "zip", or "" for a
// plain program.
func CompanionArchive(raw string) string {
	u, err := url.Parse(raw)
	if err != nil {
		return ""
	}
	p := strings.ToLower(u.Path)
	switch {
	case strings.HasSuffix(p, ".tar.gz"), strings.HasSuffix(p, ".tgz"):
		return "tar.gz"
	case strings.HasSuffix(p, ".zip"):
		return "zip"
	}
	return ""
}

// CompanionFile is the name a download is saved as: the last part of its path when that is a
// plain file name, else "download".
func CompanionFile(raw string) string {
	u, err := url.Parse(raw)
	if err != nil {
		return "download"
	}
	name := path.Base(u.Path)
	if !mcpBin.MatchString(name) || name == CompanionChecksumFile {
		return "download"
	}
	return name
}

// CheckCompanionURL reports why raw can't be a companion's download address: it must be https
// with a host, no user or password, and no blanks or control characters.
func CheckCompanionURL(raw string) error {
	if len(raw) > MaxCompanionURL {
		return fmt.Errorf("the address is longer than %d characters", MaxCompanionURL)
	}
	for _, r := range raw {
		if r <= ' ' || r == 0x7f {
			return errors.New("the address holds a blank or a control character")
		}
	}
	u, err := url.Parse(raw)
	switch {
	case err != nil:
		return fmt.Errorf("the address doesn't parse: %v", err)
	case u.Scheme != "https":
		return fmt.Errorf("%s must be an https address", raw)
	case u.Hostname() == "":
		return fmt.Errorf("%s has no host", raw)
	case u.User != nil:
		return errors.New("the address can't hold a user or password: put a secret in the environment instead")
	case u.Port() != "" && u.Port() != "443":
		return fmt.Errorf("%s must use port 443", raw)
	}
	return nil
}

// CleanArchivePath is p as a clean path inside an archive, or an error when it is empty,
// absolute, or leaves the archive.
func CleanArchivePath(p string) (string, error) {
	clean := path.Clean(strings.TrimPrefix(p, "./"))
	if p == "" || len(p) > 512 || strings.HasPrefix(p, "/") || clean == "." || clean == ".." || strings.HasPrefix(clean, "../") ||
		strings.ContainsAny(p, "\\\x00") {
		return "", fmt.Errorf("%q must be a path inside the archive, such as bin/tool", p)
	}
	return clean, nil
}

// Check validates a companion of an install.
func (c MCPCompanionInstall) Check() error {
	if !mcpSlug.MatchString(c.Name) {
		return fmt.Errorf("invalid companion name %q: lower case, digits and dashes", c.Name)
	}
	switch {
	case (c.Program == "") == (c.URL == ""):
		return fmt.Errorf("companion %s needs a program of the package or a download, one of them", c.Name)
	case c.Program != "":
		if !mcpBin.MatchString(c.Program) {
			return fmt.Errorf("companion %s: invalid program name %q", c.Name, c.Program)
		}
		if c.Path != "" || c.SHA256 != "" || c.ChecksumURL != "" {
			return fmt.Errorf("companion %s: a program of the package is pinned with the package, so it takes no hash or path", c.Name)
		}
		return nil
	}
	if err := CheckCompanionURL(c.URL); err != nil {
		return fmt.Errorf("companion %s: %w", c.Name, err)
	}
	if c.ChecksumURL != "" {
		if err := CheckCompanionURL(c.ChecksumURL); err != nil {
			return fmt.Errorf("companion %s's checksum: %w", c.Name, err)
		}
	}
	if c.SHA256 != "" && !ValidSHA256(c.SHA256) {
		return fmt.Errorf("companion %s: the SHA-256 must be 64 hex digits", c.Name)
	}
	archive := CompanionArchive(c.URL)
	switch {
	case archive == "" && c.Path != "":
		return fmt.Errorf("companion %s: a path is for a .tar.gz or .zip download", c.Name)
	case archive != "" && c.Path == "":
		return fmt.Errorf("companion %s: name the program inside the %s", c.Name, archive)
	case archive != "":
		if _, err := CleanArchivePath(c.Path); err != nil {
			return fmt.Errorf("companion %s: %w", c.Name, err)
		}
	}
	return nil
}

// checkCompanions validates the companions of an install.
func checkCompanions(list []MCPCompanionInstall) error {
	if len(list) > MaxCompanions {
		return fmt.Errorf("a server has at most %d companions", MaxCompanions)
	}
	seen := map[string]bool{}
	for _, c := range list {
		if err := c.Check(); err != nil {
			return err
		}
		if seen[c.Name] {
			return fmt.Errorf("two companions are named %s", c.Name)
		}
		seen[c.Name] = true
	}
	return nil
}

// Check validates a companion to start apart from its program, which only the guest's install
// record can tell.
func (s StartCompanion) Check() error {
	switch {
	case !mcpSlug.MatchString(s.Name):
		return errors.New("invalid companion name")
	case len(s.Command) == 0:
		return errors.New("no command")
	case len(s.Command) > MaxMCPArgs:
		return errors.New("too many arguments")
	case len(s.Env) > MaxMCPEnv:
		return errors.New("too many environment variables")
	case s.ReadyPort < 0 || s.ReadyPort > 65535:
		return errors.New("invalid ready port")
	case s.ReadyTimeout < 0 || s.ReadyTimeout > MaxCompanionReadyTimeout:
		return fmt.Errorf("the ready timeout is at most %d seconds", MaxCompanionReadyTimeout)
	}
	for _, a := range s.Command {
		if len(a) > MaxMCPArg || strings.IndexByte(a, 0) >= 0 {
			return errors.New("invalid argument")
		}
	}
	for name, value := range s.Env {
		if err := CheckMCPEnv(name); err != nil {
			return err
		}
		if len(value) > MaxMCPEnvValue || strings.IndexByte(value, 0) >= 0 {
			return fmt.Errorf("invalid value of %s", name)
		}
	}
	return nil
}

// ReadyWait is how long a server's processes wait for the companion's ready port.
func (s StartCompanion) ReadyWait() int {
	if s.ReadyTimeout > 0 {
		return s.ReadyTimeout
	}
	return DefaultCompanionReadyTimeout
}

// Check validates the companions to run.
func (c MCPCompanions) Check() error {
	if !mcpSlug.MatchString(c.Server) {
		return errors.New("invalid server name")
	}
	if len(c.Companions) > MaxCompanions {
		return fmt.Errorf("a server has at most %d companions", MaxCompanions)
	}
	seen := map[string]bool{}
	for _, s := range c.Companions {
		if err := s.Check(); err != nil {
			return fmt.Errorf("companion %s: %w", s.Name, err)
		}
		if seen[s.Name] {
			return fmt.Errorf("two companions are named %s", s.Name)
		}
		seen[s.Name] = true
	}
	return nil
}

// Check validates a reference to a server or one of its companions.
func (r MCPCompanionRef) Check(named bool) error {
	if !mcpSlug.MatchString(r.Server) {
		return errors.New("invalid server name")
	}
	if named && !mcpSlug.MatchString(r.Name) {
		return errors.New("invalid companion name")
	}
	return nil
}

// companionSteps are the downloads of in's companions, as the agent user: each into its own
// directory below CompanionDownloads, with its checksum file if it has one.
func companionSteps(in MCPInstall) []MCPStep {
	var out []MCPStep
	dir := MCPDir(in.Server)
	curl := func(file, u string) MCPStep {
		return MCPStep{Args: []string{"curl", "--fail", "--silent", "--show-error", "--location", "--proto", "=https", "--proto-redir", "=https",
			"--max-filesize", fmt.Sprint(MaxCompanionDownload), "--retry", "2", "--create-dirs", "--output", file, u}}
	}
	for _, c := range in.Companions {
		if c.URL == "" {
			continue
		}
		at := path.Join(dir, CompanionDownloads, c.Name)
		out = append(out, curl(path.Join(at, CompanionFile(c.URL)), c.URL))
		if c.ChecksumURL != "" && c.SHA256 == "" {
			out = append(out, curl(path.Join(at, CompanionChecksumFile), c.ChecksumURL))
		}
	}
	return out
}

// CompanionCaller is how a call's MCP names a companion's program in place of a computer: the
// call comes from "<server>/companion:<name>". A sandbox ID has no colon.
func CompanionCaller(name string) string { return "companion:" + name }

// CallerCompanion is the companion a caller's computer part names, if it names one.
func CallerCompanion(computer string) (string, bool) {
	name, ok := strings.CutPrefix(computer, "companion:")
	return name, ok && mcpSlug.MatchString(name)
}

// CompanionHosts are the hosts in's companions download from, as their addresses name them.
// The downloads' redirects may lead to others, which Studio adds when it installs.
func CompanionHosts(in MCPInstall) []string {
	var out []string
	add := func(raw string) {
		if u, err := url.Parse(raw); err == nil && u.Hostname() != "" {
			h := strings.ToLower(u.Hostname())
			for _, have := range out {
				if have == h {
					return
				}
			}
			out = append(out, h)
		}
	}
	for _, c := range in.Companions {
		if c.URL != "" {
			add(c.URL)
			if c.ChecksumURL != "" && c.SHA256 == "" {
				add(c.ChecksumURL)
			}
		}
	}
	return out
}
