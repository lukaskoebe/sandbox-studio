package store

import (
	"context"
	"reflect"
	"testing"
)

// A rule's ranges of ports are kept beside its ports, and both come back as written.
func TestRulePortRanges(t *testing.T) {
	ctx := context.Background()
	s, work, _ := openTeammateStore(t)
	r, err := s.CreateRule(ctx, Rule{EnvironmentID: work.ID, Host: "10.0.4.12", Ports: []int{22}, PortRanges: []PortRange{{From: 8000, To: 8100}}, Action: ActionAllow})
	if err != nil {
		t.Fatal(err)
	}
	got, err := s.Rule(ctx, work.ID, r.ID)
	if err != nil || !reflect.DeepEqual(got.Ports, []int{22}) || !reflect.DeepEqual(got.PortRanges, []PortRange{{From: 8000, To: 8100}}) {
		t.Fatalf("read back: %v %+v", err, got)
	}
	if !got.CoversPort(8050) || !got.CoversPort(22) || got.CoversPort(8101) || got.PortsText() != "22, 8000-8100" {
		t.Fatalf("ports of %+v", got)
	}
	got.Ports, got.PortRanges = []int{}, []PortRange{{From: 9000, To: 9001}}
	if got, err = s.UpdateRule(ctx, got); err != nil || len(got.Ports) != 0 || !reflect.DeepEqual(got.PortRanges, []PortRange{{From: 9000, To: 9001}}) {
		t.Fatalf("update: %v %+v", err, got)
	}
	// A rule without either covers every port.
	any, err := s.CreateRule(ctx, Rule{EnvironmentID: work.ID, Host: "example.com", Action: ActionAllow})
	if err != nil {
		t.Fatal(err)
	}
	if any, _ = s.Rule(ctx, work.ID, any.ID); any.HasPorts() || any.PortRanges != nil || !any.CoversPort(1) {
		t.Fatalf("any port: %+v", any)
	}
}
