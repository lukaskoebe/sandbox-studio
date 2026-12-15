package runtime

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	msb "github.com/superradcompany/microsandbox/sdk/go"
)

var ErrCheckpointRestoreUnavailable = errors.New("checkpoint restore is unavailable with this microsandbox version because it can't keep the sandbox's network routed through Studio")

// ErrLiveCheckpointUnsupported means a running sandbox was created with systemd as its init,
// whose processes microsandbox can't freeze for a consistent snapshot.
var ErrLiveCheckpointUnsupported = errors.New("this sandbox was created with systemd as its init, so it must be stopped before a checkpoint")

// ErrRestartToUpgrade means the sandbox's VM still runs as the msb before an upgrade made it,
// which keeps it from checkpoints and forks until it restarts on the new one.
var ErrRestartToUpgrade = errors.New("this sandbox still runs as microsandbox did before Studio upgraded it: restart the sandbox, and then checkpoints and forks work again")

// upgradeError returns err as ErrRestartToUpgrade if msb refused a VM that still runs as an
// older msb started it, else err.
func upgradeError(err error) error {
	if err != nil && strings.Contains(err.Error(), "not running with protected sandbox state") {
		return fmt.Errorf("%w (%v)", ErrRestartToUpgrade, err)
	}
	return err
}

// CheckpointRestoreSupported reports whether a restored sandbox can keep its egress. SDK
// v0.8.3 restores a disk snapshot with msb's default network: restore accepts policy rules,
// vsock routes and (since v0.8) the gateway proxy but not the resolver, and inheriting
// resources covers mounts only. Upstream closed #1736 on 2026-12-02, but the fix needs a newer
// microsandbox than 0.8.3: keep restore disabled until Studio moves to one.
// https://github.com/superradcompany/microsandbox/issues/1736.
func (*Runtime) CheckpointRestoreSupported() bool { return false }

// CreateCheckpoint captures the disk state of a sandbox into the snapshot group of its VM (see
// vmCheckpointGroup). A running sandbox is frozen while its filesystems are flushed, which
// needs agentd as PID 1; sandboxes created with systemd must be stopped first.
// Force is deliberately false so a retry cannot replace an existing artifact.
func (r *Runtime) CreateCheckpoint(ctx context.Context, vmName, sandboxID, checkpointID string) error {
	h, err := lookup(ctx, vmName)
	if err != nil {
		return fmt.Errorf("look up sandbox for checkpoint: %w", err)
	}
	s, err := statusNow(ctx, h)
	if err == nil && s == StatusRunning {
		var cfg *msb.SandboxConfigInspection
		if cfg, err = h.Config(ctx); err == nil && len(cfg.Spec.Init) > 0 && string(cfg.Spec.Init) != "null" {
			err = ErrLiveCheckpointUnsupported
		}
	}
	if releaseErr := release(ctx, h); err == nil {
		err = releaseErr
	}
	if errors.Is(err, ErrLiveCheckpointUnsupported) {
		return err
	}
	if err != nil {
		return fmt.Errorf("read sandbox configuration: %w", err)
	}
	for attempt := 0; ; attempt++ {
		_, err = createSnapshot(ctx, msb.SnapshotCreateOptions{
			FromSandbox: vmName,
			Group:       vmCheckpointGroup(sandboxID, vmName, attempt),
			Name:        checkpointID,
			Full:        false,
			Force:       false,
		})
		if err == nil || !groupBoundElsewhere(err) || attempt == maxGroupAttempts-1 {
			break
		}
	}
	if err != nil {
		return upgradeError(fmt.Errorf("create checkpoint: %w", err))
	}
	return nil
}

// Since msb 0.8 a snapshot group captures from one VM only: the first one it captured from,
// as msb's catalog knows it. So each VM generation of a sandbox has a group of its own,
// sbx-<sandbox>.<VM>, where msb 0.7 kept one group, sbx-<sandbox>, for all of them; msb 0.8
// still lists and removes the checkpoints in that one, but adds none to it.
//
// A VM's group can be bound to another VM of its name, after msb's catalog was rebuilt or the
// VM was made again (a rebase's target after a failed one): it then gets the next free one of
// sbx-<sandbox>.<VM>.2 to sbx-<sandbox>.<VM>.<maxGroupAttempts>.
const maxGroupAttempts = 8

func vmCheckpointGroup(sandboxID, vmName string, attempt int) string {
	group := checkpointGroup(sandboxID) + "." + vmName
	if attempt > 0 {
		group += "." + strconv.Itoa(attempt+1)
	}
	return group
}

// groupBoundElsewhere reports whether msb refused a capture into a group because the group
// belongs to another VM or catalog, or predates msb 0.8; msb's message then asks for a new
// group.
func groupBoundElsewhere(err error) bool {
	return msb.IsKind(err, msb.ErrInvalidConfig) && strings.Contains(err.Error(), "create a new group")
}

// checkpointSandbox returns the Studio sandbox whose checkpoints group holds, if any.
func checkpointSandbox(group string) (string, bool) {
	id, ok := strings.CutPrefix(group, "sbx-")
	if !ok || id == "" {
		return "", false
	}
	id, _, _ = strings.Cut(id, ".")
	return id, true
}

// findCheckpoint returns the checkpoint checkpointID of the sandbox in indexed, or nil. A
// checkpoint's name is its Studio ID, which is unique.
func findCheckpoint(indexed []*msb.Checkpoint, sandboxID, checkpointID string) *msb.Checkpoint {
	for _, cp := range indexed {
		if cp == nil || cp.Group() == nil || cp.Name() == nil || *cp.Name() != checkpointID {
			continue
		}
		if id, ok := checkpointSandbox(*cp.Group()); ok && id == sandboxID {
			return cp
		}
	}
	return nil
}

// RemoveCheckpoint removes one exact checkpoint, older or newer than the others. If the
// target is the group head and has a surviving member, it first moves the head to the
// target's parent (or another member in the same Studio-owned group). A singleton head is
// removed directly; the SDK clears that group head.
func (r *Runtime) RemoveCheckpoint(ctx context.Context, sandboxID, checkpointID string) error {
	indexed, err := listSnapshots(ctx)
	if err != nil {
		return fmt.Errorf("list indexed checkpoints for removal: %w", err)
	}
	handle := findCheckpoint(indexed, sandboxID, checkpointID)
	if handle == nil {
		return nil
	}
	group := *handle.Group()
	records, err := checkpointRecords(ctx, indexed, group)
	if err != nil {
		return fmt.Errorf("inspect indexed checkpoints for removal: %w", err)
	}
	parentID, err := checkpointRemovalParent(records, group, handle.ID())
	if err != nil {
		return err
	}

	currentHead, err := snapshotGroupHead(ctx, group)
	if err != nil {
		return fmt.Errorf("read checkpoint group head: %w", err)
	}
	if currentHead == nil {
		return errors.New("read checkpoint group head: the group has no head")
	}

	nextHead := checkpointRemovalHead(records, group, handle.ID(), parentID, *currentHead)
	headMoved := false
	if nextHead != "" {
		if err := selectCheckpointGroupHead(ctx, group, nextHead); err != nil {
			return fmt.Errorf("move checkpoint group head before removal: %w", err)
		}
		headMoved = true
	}

	// A snapshot's parent is only lineage: each snapshot directory holds full copies of the
	// sandbox's disk layers, so a child restores intact without it (checked 2026-10-15 with
	// msb v0.7.7 by restoring a third snapshot after force-removing the two before it).
	// The SDK refuses a parent without force, which would keep scheduled checkpoints from
	// pruning their oldest.
	if _, err := handle.Remove(ctx, msb.CheckpointRemoveOptions{Force: true}); err != nil {
		if msb.IsKind(err, msb.ErrSnapshotNotFound) {
			return nil
		}
		removeErr := fmt.Errorf("remove checkpoint: %w", err)
		if !headMoved {
			return removeErr
		}

		rollbackCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		rollbackErr := restoreCheckpointGroupHead(rollbackCtx, group, nextHead, handle.ID())
		cancel()
		if rollbackErr != nil {
			return errors.Join(removeErr, fmt.Errorf("restore checkpoint group head after failed removal: %w", rollbackErr))
		}
		return removeErr
	}
	return nil
}

type checkpointRecord struct {
	id       string
	group    string
	parentID string
}

// checkpointRecords returns the indexed checkpoints with their groups, and the parents of
// those in group. Since SDK v0.8 a parent is a lookup per checkpoint, so other groups skip it.
func checkpointRecords(ctx context.Context, handles []*msb.Checkpoint, group string) ([]checkpointRecord, error) {
	records := make([]checkpointRecord, 0, len(handles))
	for _, handle := range handles {
		if handle == nil {
			return nil, errors.New("SDK returned an empty indexed checkpoint")
		}
		record := checkpointRecord{id: handle.ID()}
		if g := handle.Group(); g != nil {
			record.group = *g
		}
		if record.group == group {
			// The field is named ParentDigest but holds the parent snapshot's ID (v0.7.7
			// through v0.8.3), which is also the member SetSnapshotGroupHead takes.
			parentID, err := handle.ParentDigest(ctx)
			if err != nil {
				return nil, err
			}
			if parentID != nil {
				record.parentID = *parentID
			}
		}
		records = append(records, record)
	}
	return records, nil
}

func checkpointRemovalParent(records []checkpointRecord, group, targetID string) (string, error) {
	var parentID string
	targetFound := false
	for _, record := range records {
		if record.group == group && record.id == targetID {
			targetFound = true
			parentID = record.parentID
		}
	}
	if !targetFound {
		return "", errors.New("inspect indexed checkpoints for removal: target is missing from its Studio-owned snapshot group")
	}
	return parentID, nil
}

func checkpointRemovalHead(records []checkpointRecord, group, targetID, parentID, currentHeadID string) string {
	if currentHeadID != targetID {
		return ""
	}
	if parentID != "" {
		for _, record := range records {
			if record.group == group && record.id == parentID && record.id != targetID {
				return parentID
			}
		}
	}

	// The recorded parent may no longer be indexed. Select a deterministic
	// surviving member, but never cross into another sandbox's group.
	survivors := make([]string, 0, len(records))
	seen := make(map[string]struct{}, len(records))
	for _, record := range records {
		if record.group != group || record.id == targetID || record.id == "" {
			continue
		}
		if _, ok := seen[record.id]; ok {
			continue
		}
		seen[record.id] = struct{}{}
		survivors = append(survivors, record.id)
	}
	sort.Strings(survivors)
	if len(survivors) == 0 {
		return ""
	}
	return survivors[0]
}

func selectCheckpointGroupHead(ctx context.Context, group, memberID string) error {
	update, err := setSnapshotGroupHead(ctx, group, memberID)
	if err != nil {
		return err
	}
	if update == nil || update.Group != group || update.Head == nil || *update.Head != memberID {
		return errors.New("SDK did not select the requested checkpoint group head")
	}
	return nil
}

func restoreCheckpointGroupHead(ctx context.Context, group, selectedHeadID, previousHeadID string) error {
	current, err := snapshotGroupHead(ctx, group)
	if err != nil {
		return err
	}
	// Do not overwrite a newer head choice made by another SDK process after
	// Studio selected selectedHeadID.
	if current == nil || *current != selectedHeadID {
		return nil
	}
	return selectCheckpointGroupHead(ctx, group, previousHeadID)
}

// RestoreCheckpoint creates a cold candidate from the named checkpoint. The
// group selector is scoped by this Studio sandbox ID, so resource inheritance
// can only refer to the same Studio identity. RestoreSandbox returns detached
// sandboxes; Stop observes their graceful transition to stopped before this
// method reports success. The checkpoint source remains untouched.
//
// The candidate boots without an init even when the source had one (upstream #1676);
// Start runs `studio-agent boot`, which starts its services either way. egress is what
// the sandbox's traffic must go through: a candidate that lost it is refused.
func (r *Runtime) RestoreCheckpoint(ctx context.Context, sandboxID, checkpointID, newVMName string, egress Egress) error {
	if !r.CheckpointRestoreSupported() {
		return ErrCheckpointRestoreUnavailable
	}

	indexed, err := listSnapshots(ctx)
	if err != nil {
		return fmt.Errorf("look up checkpoint for restore: %w", err)
	}
	handle := findCheckpoint(indexed, sandboxID, checkpointID)
	if handle == nil {
		return errors.New("look up checkpoint for restore: microsandbox has no such checkpoint")
	}

	sandbox, err := msb.RestoreSandbox(ctx, handle, newVMName, msb.WithDangerouslyInheritResources())
	if err != nil {
		return fmt.Errorf("restore checkpoint: %w", err)
	}
	if sandbox == nil {
		return errors.New("restore checkpoint: SDK returned an empty sandbox")
	}

	// Without its network policy, resolver and gateway proxy the candidate would reach the
	// internet directly. The manager removes a refused candidate.
	restored, err := lookup(ctx, newVMName)
	if err == nil {
		var spec json.RawMessage
		if spec, err = specJSON(ctx, restored); err == nil {
			err = checkEgress(spec, egress)
		}
		err = errors.Join(err, release(ctx, restored))
	}
	if err != nil {
		detachCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		detachErr := sandbox.Detach(detachCtx)
		cancel()
		return errors.Join(fmt.Errorf("checkpoint restore was refused and the original sandbox is retained: %w", err), detachErr)
	}

	if err := sandbox.Stop(ctx); err != nil {
		// The manager's durable restore record owns candidate cleanup. Detach the
		// SDK handle without closing (which can stop the candidate as a side
		// effect) so reconciliation can inspect and remove it by generation.
		detachErr := sandbox.Detach(context.Background())
		if detachErr != nil {
			return errors.Join(fmt.Errorf("stop restored checkpoint candidate: %w", err), fmt.Errorf("detach restored checkpoint candidate: %w", detachErr))
		}
		return fmt.Errorf("stop restored checkpoint candidate: %w", err)
	}
	if err := sandbox.Close(); err != nil {
		return fmt.Errorf("close stopped checkpoint candidate: %w", err)
	}
	return nil
}

// specJSON returns msb's stored configuration of the local VM sb, the spec of its ConfigJSON.
func specJSON(ctx context.Context, sb *msb.Sandbox) (json.RawMessage, error) {
	raw, err := sb.ConfigJSON(ctx)
	if err != nil {
		return nil, err
	}
	var inspection struct {
		Kind string          `json:"kind"`
		Spec json.RawMessage `json:"spec"`
	}
	if err := json.Unmarshal([]byte(raw), &inspection); err != nil {
		return nil, fmt.Errorf("read sandbox configuration: %w", err)
	}
	if inspection.Kind != "local" || len(inspection.Spec) == 0 {
		return nil, fmt.Errorf("read sandbox configuration: not a local sandbox (%q)", inspection.Kind)
	}
	return inspection.Spec, nil
}

// checkEgress verifies that msb's stored configuration of a sandbox (its spec) sends its
// traffic through egress, as Create configures it.
func checkEgress(configJSON []byte, egress Egress) error {
	var config struct {
		Network struct {
			Policy *struct {
				DefaultEgress string `json:"default_egress"`
				Rules         []struct {
					Direction   string `json:"direction"`
					Action      string `json:"action"`
					Destination struct {
						Group string `json:"group"`
					} `json:"destination"`
					Protocol  string   `json:"protocol"`
					Protocols []string `json:"protocols"`
					Port      string   `json:"port"`
					Ports     []struct {
						Start int `json:"start"`
						End   int `json:"end"`
					} `json:"ports"`
				} `json:"rules"`
			} `json:"policy"`
			DNS *struct {
				Nameservers []string `json:"nameservers"`
			} `json:"dns"`
			Proxy *struct {
				Protocol    string `json:"protocol"`
				Address     string `json:"address"`
				Credentials *struct {
					Username string `json:"username"`
					Password struct {
						Kind string `json:"kind"`
						Var  string `json:"var"`
					} `json:"password"`
				} `json:"credentials"`
			} `json:"outbound_proxy"`
		} `json:"network"`
	}
	if err := json.Unmarshal(configJSON, &config); err != nil {
		return fmt.Errorf("read sandbox configuration: %w", err)
	}
	n := config.Network
	switch {
	case n.Policy == nil || n.Policy.DefaultEgress != string(msb.PolicyActionDeny):
		return errors.New("the sandbox lost its network policy")
	}
	// Only the two allowances Create makes: DNS to the host, which lands on the sandbox's
	// resolver, and TCP to public addresses, which the proxy carries to the gateway. The
	// stored ConfigJSON shape uses protocols/ports arrays; reject legacy singular fields too,
	// since the SDK accepts them as additional values on FFI input. The public allowance must come
	// after the denial of port 53, or msb sends queries to resolvers the guest picks directly
	// (egressNetwork).
	var hasDNS, hasPublicTCP, deniesPublicDNS bool
	for _, rule := range n.Policy.Rules {
		if rule.Action == string(msb.PolicyActionDeny) && rule.Direction == string(msb.PolicyDirectionEgress) &&
			rule.Destination.Group == "public" && slices.Equal(rule.Protocols, []string{"tcp"}) &&
			len(rule.Ports) == 1 && rule.Ports[0].Start == 53 && rule.Ports[0].End == 53 {
			deniesPublicDNS = true
		}
		if rule.Action != string(msb.PolicyActionAllow) {
			continue
		}
		if rule.Direction == string(msb.PolicyDirectionIngress) {
			continue
		}
		if rule.Direction != string(msb.PolicyDirectionEgress) || rule.Protocol != "" || rule.Port != "" {
			return errors.New("the sandbox's network policy allows more than Studio's")
		}
		dns := rule.Destination.Group == "host" &&
			slices.Equal(rule.Protocols, []string{"udp", "tcp"}) &&
			len(rule.Ports) == 1 && rule.Ports[0].Start == 53 && rule.Ports[0].End == 53
		publicTCP := rule.Destination.Group == "public" &&
			slices.Equal(rule.Protocols, []string{"tcp"}) && len(rule.Ports) == 0
		if !dns && !publicTCP {
			return errors.New("the sandbox's network policy allows more than Studio's")
		}
		if publicTCP && !deniesPublicDNS {
			return errors.New("the sandbox's network policy lets it reach other resolvers")
		}
		hasDNS = hasDNS || dns
		hasPublicTCP = hasPublicTCP || publicTCP
	}
	if !hasDNS || !hasPublicTCP {
		return errors.New("the sandbox lost a required egress allowance")
	}
	switch {
	case n.DNS == nil || !slices.Equal(n.DNS.Nameservers, []string{egress.Nameserver}):
		return errors.New("the sandbox lost its resolver")
	case n.Proxy == nil || n.Proxy.Protocol != "socks5" || n.Proxy.Address != egress.Proxy ||
		n.Proxy.Credentials == nil || n.Proxy.Credentials.Username != egress.User ||
		n.Proxy.Credentials.Password.Kind != "env" || n.Proxy.Credentials.Password.Var != egress.PasswordEnv:
		return errors.New("the sandbox lost its gateway proxy")
	}
	return nil
}

// RemoveCheckpoints removes every checkpoint of these sandboxes and leaves other snapshots alone,
// another Studio's included, for an uninstall that keeps microsandbox.
func RemoveCheckpoints(ctx context.Context, sandboxIDs []string) error {
	ids := make(map[string]bool, len(sandboxIDs))
	for _, id := range sandboxIDs {
		ids[id] = true
	}
	indexed, err := listSnapshots(ctx)
	if err != nil {
		return err
	}
	var failed []error
	for _, handle := range indexed {
		if handle == nil || handle.Group() == nil {
			continue
		}
		if id, ok := checkpointSandbox(*handle.Group()); ok && ids[id] {
			if _, err := handle.Remove(ctx, msb.CheckpointRemoveOptions{Force: true}); err != nil && !msb.IsKind(err, msb.ErrSnapshotNotFound) {
				failed = append(failed, err)
			}
		}
	}
	return errors.Join(failed...)
}

func checkpointGroup(sandboxID string) string {
	return "sbx-" + sandboxID
}
