package approvals

import (
	"context"
	"errors"
	"testing"

	"github.com/lukaskoebe/sandbox-studio/internal/store"
)

type fakeSource struct {
	name    string
	grants  []Grant
	revoked []string
}

func (f *fakeSource) GrantSource() string { return f.name }
func (f *fakeSource) Grants(context.Context, string) ([]Grant, error) {
	return f.grants, nil
}
func (f *fakeSource) RevokeGrant(_ context.Context, _, id string) error {
	for _, g := range f.grants {
		if g.ID == id {
			f.revoked = append(f.revoked, id)
			return nil
		}
	}
	return store.ErrNotFound
}

func TestSourcesListAndRevoke(t *testing.T) {
	ctx := context.Background()
	rules := &fakeSource{name: "rule", grants: []Grant{{ID: "r2", Kind: "network", What: "b.example.com"}, {ID: "r1", Kind: "network", What: "a.example.com"}}}
	// A tool's own ID has what separates a source from an ID in it: only the first one counts.
	tools := &fakeSource{name: "mcp-tool", grants: []Grant{{ID: "m1/ns:create", Kind: "mcp.call", What: "tracker: ns:create"}}}
	ss := Sources{rules, tools}

	list, err := ss.List(ctx, "env")
	if err != nil {
		t.Fatal(err)
	}
	var ids []string
	for _, g := range list {
		ids = append(ids, g.ID)
		if g.Source == "" {
			t.Errorf("%s has no source", g.ID)
		}
	}
	// By kind, then by what it covers.
	if want := []string{"mcp-tool:m1/ns:create", "rule:r1", "rule:r2"}; len(ids) != 3 || ids[0] != want[0] || ids[1] != want[1] || ids[2] != want[2] {
		t.Fatalf("list %v, want %v", ids, want)
	}
	if err := ss.Revoke(ctx, "env", "mcp-tool:m1/ns:create"); err != nil || len(tools.revoked) != 1 || tools.revoked[0] != "m1/ns:create" {
		t.Fatalf("revoke a tool: %v, %v", err, tools.revoked)
	}
	for _, id := range []string{"rule:nope", "nobody:r1", "r1", "rule:", ""} {
		if err := ss.Revoke(ctx, "env", id); !errors.Is(err, store.ErrNotFound) {
			t.Errorf("revoke %q: %v", id, err)
		}
	}
	if len(rules.revoked) != 0 {
		t.Fatalf("revoked %v", rules.revoked)
	}
}
