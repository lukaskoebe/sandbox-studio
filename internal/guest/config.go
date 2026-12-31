//go:build linux

package guest

import (
	"bytes"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/lukaskoebe/sandbox-studio/internal/agentproto"
)

// Files the environment's configuration is written to. Docker containers get ConfigDir too
// (see OCIRuntime).
const (
	ConfigDir   = "/etc/sandbox-studio"
	envFile     = ConfigDir + "/env"
	caFile      = ConfigDir + "/ca.crt"
	trustedCA   = "/usr/local/share/ca-certificates/sandbox-studio.crt"
	systemRoots = "/etc/ssl/certs/ca-certificates.crt" // built by update-ca-certificates
	profileHook = "/etc/profile.d/sandbox-studio-env.sh"
	// terminalShellFile names the shell an interactive SSH session starts, for the login shell
	// that agentbin installs.
	terminalShellFile = ConfigDir + "/terminal-shell"
	// systemList names the system files Studio wrote, one path a line, so that a file which
	// drops off the config is removed and a file Studio never wrote is left alone.
	systemList = ConfigDir + "/system-files"
)

// toolEnv is how mise behaves for the agent: it trusts the project's mise.toml without
// asking, and installs Python's prebuilt builds instead of compiling them.
var toolEnv = []string{"MISE_TRUSTED_CONFIG_PATHS=/workspace", "MISE_PYTHON_COMPILE=0", "DENO_TLS_CA_STORE=system"}

// codexByHand has a codex the user types run without its own sandbox, in which commands reach neither
// the network nor Studio's sockets. The config files do that for new sessions only: one resumed
// keeps the sandbox it began with, unless the command line says otherwise (0.162.1 and 0.180.0).
// What the user says about it themselves stays, and so do Studio's own commands.
const codexByHand = `
codex() {
    for _studio_arg in "$@"; do
        case "$_studio_arg" in
        -s | -s?* | --sandbox* | -a | -a?* | --ask-for-approval* | --full-auto | --yolo | --dangerously* | -p | -p?* | --profile* | *sandbox_mode* | *approval_policy*)
            command codex "$@"
            return
            ;;
        esac
    done
    command codex --dangerously-bypass-approvals-and-sandbox "$@"
}
`

// The hook exports toolEnv and the current secrets into every new login shell, which
// includes new tmux windows; shells that are already running keep what they had.
var profileScript = `# Written by the Sandbox Studio guest agent: mise's settings, and the environment's secrets as placeholders.
export ` + strings.Join(toolEnv, " ") + `
if [ -r ` + envFile + ` ]; then
    while IFS='=' read -r name value; do
        [ -n "$name" ] && export "$name=$value"
    done < ` + envFile + `
fi
` + codexByHand

var (
	envName  = regexp.MustCompile(`^[A-Z_][A-Z0-9_]*$`)
	envValue = regexp.MustCompile(`^[A-Za-z0-9._-]*$`)
)

// applyConfig writes cfg below root ("/" in a sandbox). refreshCAs rebuilds the system
// trust store; it runs only when the CA changed.
func applyConfig(root string, cfg agentproto.Config, refreshCAs func() error) error {
	var ca []byte
	if cfg.CA != "" {
		block, _ := pem.Decode([]byte(cfg.CA))
		if block == nil || block.Type != "CERTIFICATE" {
			return errors.New("the CA is not a PEM certificate")
		}
		if cert, err := x509.ParseCertificate(block.Bytes); err != nil || !cert.IsCA {
			return fmt.Errorf("the CA is not a CA certificate: %v", err)
		}
		ca = pem.EncodeToMemory(block)
	}
	// Only placeholders travel here, but the file is sourced by shells: refuse anything a
	// shell could read as more than a plain assignment.
	names := make([]string, 0, len(cfg.Env))
	for name, value := range cfg.Env {
		if !envName.MatchString(name) || !envValue.MatchString(value) {
			return fmt.Errorf("invalid environment variable %q", name)
		}
		names = append(names, name)
	}
	slices.Sort(names)
	for i, f := range cfg.System {
		if !slices.Contains(agentproto.SystemPaths, f.Path) {
			return fmt.Errorf("refusing to write %q: not a system file Studio manages", f.Path)
		}
		if slices.ContainsFunc(cfg.System[:i], func(o agentproto.SystemFile) bool { return o.Path == f.Path }) {
			return fmt.Errorf("system file %q given twice", f.Path)
		}
	}

	at := func(path string) string { return filepath.Join(root, path) }
	if err := os.MkdirAll(at(ConfigDir), 0o755); err != nil {
		return err
	}
	if err := applySystemFiles(at, cfg.System); err != nil {
		return err
	}
	if ca != nil {
		if _, err := writeIfChanged(at(caFile), ca); err != nil {
			return err
		}
		if err := os.MkdirAll(filepath.Dir(at(trustedCA)), 0o755); err != nil {
			return err
		}
		changed, err := writeIfChanged(at(trustedCA), ca)
		if err != nil {
			return err
		}
		if changed {
			if err := refreshCAs(); err != nil {
				os.Remove(at(trustedCA)) // so the next push tries again
				return fmt.Errorf("update-ca-certificates: %w", err)
			}
		}
		// Containers get the system roots from here (see OCIRuntime). Copied on every push
		// in case the ca-certificates package was upgraded in between.
		roots, err := os.ReadFile(at(systemRoots))
		if err != nil {
			return err
		}
		if _, err := writeIfChanged(at(caBundle), roots); err != nil {
			return err
		}
	}

	var env strings.Builder
	for _, name := range names {
		env.WriteString(name + "=" + cfg.Env[name] + "\n")
	}
	if _, err := writeIfChanged(at(envFile), []byte(env.String())); err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(at(profileHook)), 0o755); err != nil {
		return err
	}
	_, err := writeIfChanged(at(profileHook), []byte(profileScript))
	return err
}

// applySystemFiles writes the system files, as root with mode 0644, and removes those Studio
// wrote before that are no longer in files. The paths were checked against SystemPaths.
func applySystemFiles(at func(string) string, files []agentproto.SystemFile) error {
	var before []string
	if b, err := os.ReadFile(at(systemList)); err == nil {
		before = strings.Fields(string(b))
	}
	var list strings.Builder
	for _, f := range files {
		if f.Default && !slices.Contains(before, f.Path) {
			if _, err := os.Lstat(at(f.Path)); err == nil {
				continue
			}
		}
		if err := os.MkdirAll(filepath.Dir(at(f.Path)), 0o755); err != nil {
			return err
		}
		if _, err := writeIfChanged(at(f.Path), []byte(f.Content)); err != nil {
			return err
		}
		list.WriteString(f.Path + "\n")
	}
	for _, path := range before {
		gone := !slices.ContainsFunc(files, func(f agentproto.SystemFile) bool { return f.Path == path })
		if gone && slices.Contains(agentproto.SystemPaths, path) {
			if err := os.Remove(at(path)); err != nil && !errors.Is(err, os.ErrNotExist) {
				return err
			}
		}
	}
	if list.Len() == 0 {
		if err := os.Remove(at(systemList)); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		return nil
	}
	_, err := writeIfChanged(at(systemList), []byte(list.String()))
	return err
}

// writeIfChanged replaces path with data (mode 0644) unless it already holds it. The
// replacement is atomic, so readers never see half a file.
func writeIfChanged(path string, data []byte) (bool, error) {
	if old, err := os.ReadFile(path); err == nil && bytes.Equal(old, data) {
		return false, nil
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, data, 0o644); err != nil {
		return false, err
	}
	if err := os.Chmod(tmp, 0o644); err != nil { // WriteFile keeps an existing file's mode
		return false, err
	}
	return true, os.Rename(tmp, path)
}

func updateCACertificates() error {
	out, err := exec.Command("update-ca-certificates").CombinedOutput()
	if err != nil {
		return fmt.Errorf("%w: %s", err, bytes.TrimSpace(out))
	}
	return nil
}
