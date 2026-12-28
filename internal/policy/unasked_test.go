package policy

import (
	"context"
	"errors"
	"testing"

	"github.com/lukaskoebe/sandbox-studio/internal/agentproto"
	"github.com/lukaskoebe/sandbox-studio/internal/store"
)

// While Studio updates a coding agent by itself, what would ask the user is refused at once, and
// the hosts of the update pass.
func TestUnaskedRaisesNoApproval(t *testing.T) {
	ctx := context.Background()
	e, env, sb := newEngine(t)
	req := Request{EnvironmentID: env.ID, SandboxID: sb.ID, SandboxName: sb.Name, Host: "unknown.example.org", Port: 443, Unasked: true}
	if _, err := e.Decide(ctx, req); !errors.Is(err, ErrUpdating) || !errors.Is(err, ErrUndecided) {
		t.Fatalf("an unknown host: %v", err)
	}
	if list, err := e.Store.Approvals(ctx, env.ID, "", 10); err != nil || len(list) != 0 {
		t.Fatalf("approvals: %+v, %v", list, err)
	}
	for _, h := range agentproto.UpdatableHarnesses {
		hosts := HarnessHosts(h)
		if len(hosts) == 0 {
			t.Errorf("%s: no hosts", h)
		}
		for _, host := range hosts {
			req.Host, req.Preapproved = host, hosts
			if r, err := e.Decide(ctx, req); err != nil || r.Action != store.ActionAllow {
				t.Errorf("%s from %s: %+v, %v", h, host, r, err)
			}
		}
	}
}
