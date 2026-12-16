package runtime

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	msb "github.com/superradcompany/microsandbox/sdk/go"
)

// Since SDK 0.8 every sandbox msb hands out, looked up, listed, created or started, is a native
// handle that it frees only on Close. A handle whose call started the VM also stops it on
// Close, unless it was detached first. The helpers here keep those rules in one place.

// lookup returns msb's handle on the VM name. The caller lets go of it with release.
func lookup(ctx context.Context, name string) (*msb.Sandbox, error) {
	sb, err := getSandbox(ctx, name)
	if err != nil {
		return nil, err
	}
	if sb == nil {
		return nil, errors.New("microsandbox returned an empty sandbox handle")
	}
	return sb, nil
}

// release lets go of sb and leaves its VM as it is. Detach comes first, so that a handle that
// started the VM doesn't stop it on Close; for a handle that only looked the VM up it does
// nothing.
func release(ctx context.Context, sb *msb.Sandbox) error {
	if sb == nil {
		return nil
	}
	ctx = context.WithoutCancel(ctx)
	if err := sb.Detach(ctx); err != nil {
		// Closing a handle that still owns its VM would stop it: keep the handle instead.
		return fmt.Errorf("let go of the sandbox handle: %w", err)
	}
	return sb.Close()
}

// statusNow asks msb for sb's state; since SDK 0.8 a handle holds none of its own.
func statusNow(ctx context.Context, sb *msb.Sandbox) (Status, error) {
	s, err := sb.Status(ctx)
	if err != nil {
		return "", err
	}
	return statusOf(s), nil
}

// connectRunning returns a handle on the VM name for calls into its guest, as Connect did before
// SDK 0.8. Such a call now starts a stopped VM, so one that isn't running is refused. The caller
// lets go of the handle with release.
func connectRunning(ctx context.Context, name string) (*msb.Sandbox, error) {
	sb, err := lookup(ctx, name)
	if err != nil {
		return nil, err
	}
	s, err := statusNow(ctx, sb)
	if err == nil && !s.IsRunning() {
		err = fmt.Errorf("sandbox %s is %s, not running", name, s)
	}
	if err != nil {
		_ = sb.Close()
		return nil, err
	}
	return sb, nil
}

// imageReference returns the OCI reference of the image msb's configuration of a VM names. SDK
// 0.8 keeps a local VM's image as {"Oci": {"reference": ...}} and a remote one's as a string.
func imageReference(image json.RawMessage) (string, error) {
	var ref *string
	if err := json.Unmarshal(image, &ref); err == nil {
		if ref == nil || *ref == "" {
			return "", errors.New("microsandbox doesn't say which image the sandbox runs")
		}
		return *ref, nil
	}
	var source map[string]json.RawMessage
	if err := json.Unmarshal(image, &source); err != nil {
		return "", fmt.Errorf("read the sandbox's image: %w", err)
	}
	for kind, value := range source {
		if !strings.EqualFold(kind, "oci") {
			continue
		}
		var oci struct {
			Reference string `json:"reference"`
		}
		if err := json.Unmarshal(value, &oci); err != nil || oci.Reference == "" {
			return "", fmt.Errorf("read the sandbox's image: %s", value)
		}
		return oci.Reference, nil
	}
	return "", fmt.Errorf("the sandbox's root filesystem is not an OCI image (%s)", image)
}

// seenVM is a VM as one lookup saw it. Since SDK 0.8 a handle must be closed, so none is kept
// between calls: do looks the VM up again and refuses a VM that replaced it under its name.
type seenVM struct {
	vmName   string
	vmID     string
	vmStatus Status
}

// see looks the VM name up, and runs each read on the handle before letting go of it.
func see(ctx context.Context, name string, reads ...func(*msb.Sandbox) error) (seenVM, error) {
	h, err := lookup(ctx, name)
	if err != nil {
		return seenVM{}, err
	}
	defer func() { _ = release(ctx, h) }()
	s, err := statusNow(ctx, h)
	if err != nil {
		return seenVM{}, err
	}
	for _, read := range reads {
		if err := read(h); err != nil {
			return seenVM{}, err
		}
	}
	return seenVM{vmName: h.Name(), vmID: h.ID(), vmStatus: s}, nil
}

// do runs f on a fresh handle on the VM v saw.
func (v seenVM) do(ctx context.Context, f func(*msb.Sandbox) error) error {
	h, err := lookup(ctx, v.vmName)
	if err != nil {
		return err
	}
	defer func() { _ = release(ctx, h) }()
	if h.ID() != v.vmID {
		return v.replaced()
	}
	return f(h)
}

func (v seenVM) replaced() error {
	return fmt.Errorf("sandbox %s was replaced by another VM under its name", v.vmName)
}

// agentShell runs the guest agent with the script's arguments. msb 0.7.16 through 0.8.3 answer
// a guest's read of any xattr outside user.* on a host mount with EACCES, and the guest
// kernel's check of a binary's security.capability passes that on to exec: no binary on a host
// mount runs, while scripts do (upstream issue #2121). msb 0.8.5 fixed it, but a VM that runs on
// through Studio's update keeps the msb that started it: drop this once no VM from before can be
// running. Where the agent can't
// run from Studio's mount, the script copies /opt/studio/bin to /run/studio-bin on the guest's
// root disk, replacing the copy of an earlier boot, and binds it over /opt/studio/bin for the
// rest of the VM's run. That keeps AgentPath working for the base image, hooks and MCP configs
// that name it. Where it can, the script only runs it. Either way it notes the kernel's boot ID
// in /run/studio-agent.boot, so the rest of the run skips the check; /run is no tmpfs, and the
// note of an earlier boot doesn't count. Only root takes the lock and binds: Studio boots
// every VM as root first.
const agentShell = `set -e
b=$(cat /proc/sys/kernel/random/boot_id)
if [ "$(cat /run/studio-agent.boot 2>/dev/null || :)" != "$b" ]; then
	if ! grep -q " /opt/studio/bin " /proc/mounts && ! ` + AgentPath + ` version >/dev/null 2>&1; then
		flock /run/studio-bin.lock sh -ec '
grep -q " /opt/studio/bin " /proc/mounts && exit
rm -rf /run/studio-bin
mkdir -m 755 /run/studio-bin
cp -p /opt/studio/bin/* /run/studio-bin/
mount --bind /run/studio-bin /opt/studio/bin'
	fi
	{ echo "$b" > /run/studio-agent.boot; } 2>/dev/null || true
fi
exec ` + AgentPath + ` "$@"`

// agentCommand returns the command that runs the guest agent with args (see agentShell).
func agentCommand(args []string) (string, []string) {
	return "/bin/sh", append([]string{"-c", agentShell, "sh"}, args...)
}

// agentExec runs the guest agent with args in the VM sb and waits for it.
func agentExec(ctx context.Context, sb *msb.Sandbox, args []string, opts ...msb.ExecOption) (*msb.ExecOutput, error) {
	path, argv := agentCommand(args)
	return sb.Exec(ctx, path, argv, opts...)
}
