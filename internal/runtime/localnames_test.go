package runtime

import (
	"slices"
	"testing"

	msb "github.com/superradcompany/microsandbox/sdk/go"
)

func TestRefusesLocalNames(t *testing.T) {
	for spec, want := range map[string]bool{
		`{"network":{"dns":{"nameservers":["127.0.0.1:5300"],"rebind_protection":false}}}`: false,
		`{"network":{"dns":{"nameservers":["127.0.0.1:5300"],"rebind_protection":true}}}`:  true,
		// A VM from before the setting was stored has microsandbox's default, which is on.
		`{"network":{"dns":{"nameservers":["127.0.0.1:5300"]}}}`: true,
		`{"network":{}}`: true,
	} {
		got, err := refusesLocalNames([]byte(spec))
		if err != nil || got != want {
			t.Errorf("%s: %v, %v; want %v", spec, got, err, want)
		}
	}
	if _, err := refusesLocalNames([]byte(`{`)); err == nil {
		t.Error("a configuration that can't be read gave no error")
	}
}

// A new VM is created with microsandbox's rebind protection off, or it could not look up a
// name under .local, and with nothing but the sandbox's resolver to ask.
func TestEgressNetworkLooksUpLocalNames(t *testing.T) {
	n := egressNetwork(Egress{Nameserver: "127.0.0.1:5300"})
	if n.DNS == nil || n.DNS.RebindProtection == nil || *n.DNS.RebindProtection {
		t.Fatalf("rebind protection isn't off: %+v", n.DNS)
	}
	if len(n.DNS.Nameservers) != 1 || n.DNS.Nameservers[0] != "127.0.0.1:5300" {
		t.Fatalf("nameservers: %q", n.DNS.Nameservers)
	}
	if n.DefaultEgress != msb.PolicyActionDeny || len(n.Rules) != 3 {
		t.Fatalf("the firewall changed: default %q, %d rules", n.DefaultEgress, len(n.Rules))
	}
}

// msb sends a query over TCP to a resolver the guest picked there directly, past the sandbox's
// resolver and the gateway, if the first rule that matches port 53 of its address allows it.
func TestEgressNetworkDeniesOtherResolvers(t *testing.T) {
	for _, rule := range egressNetwork(Egress{Nameserver: "127.0.0.1:5300"}).Rules {
		if rule.Destination != "public" || !slices.Contains(rule.Protocols, msb.PolicyProtocolTCP) || rule.Port != "" && rule.Port != "53" {
			continue
		}
		if rule.Action != msb.PolicyActionDeny {
			t.Fatalf("the first rule for TCP to port 53 of a public address is %+v", rule)
		}
		return
	}
	t.Fatal("no rule for TCP to public addresses")
}
