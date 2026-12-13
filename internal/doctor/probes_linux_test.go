package doctor

import "testing"

// The Linux probes read /proc as it is: whatever runs, they answer.
func TestLinuxMemoryProbes(t *testing.T) {
	if _, err := oomKillers(); err != nil {
		t.Fatal(err)
	}
	m, err := memInfo()
	if err != nil || m.Total == 0 || m.Available == 0 || m.Available > m.Total {
		t.Fatalf("meminfo %+v (%v)", m, err)
	}
}
