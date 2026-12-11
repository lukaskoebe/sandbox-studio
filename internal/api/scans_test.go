package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/lukaskoebe/sandbox-studio/internal/policy"
	"github.com/lukaskoebe/sandbox-studio/internal/store"
)

// A scan's requests carry the scan in their view, and one of them answered with the option
// range makes one rule for the whole scan.
func TestDecideAScanWithOneRule(t *testing.T) {
	ctx := context.Background()
	h, s := newTestServer(t)
	env := newEnvironment(t, s, "work")
	if err := s.Store.SetSecurityLevel(ctx, env.ID, store.LevelLocked); err != nil {
		t.Fatal(err)
	}
	sb := newSandbox(t, s, env, "dev")
	s.Policy.Hold = time.Millisecond
	for i := 1; i <= 9; i++ {
		_, _ = s.Policy.Decide(ctx, policy.Request{EnvironmentID: env.ID, SandboxID: sb.ID, SandboxName: sb.Name, Host: fmt.Sprintf("198.18.0.%d", i), Port: 8080})
	}
	rec := do(h, "GET", testOrigin+"/api/environments/"+env.ID+"/approvals?status=pending", "")
	var list []ApprovalView
	if err := json.Unmarshal(rec.Body.Bytes(), &list); err != nil || len(list) != policy.ScanMin {
		t.Fatalf("pending: %v %s", err, rec.Body)
	}
	for _, a := range list {
		if a.Scan == nil || a.Scan.Host != "198.18.0.0/24" || a.Scan.Port != 8080 || a.Scan.Count != 9 || a.Scan.Refused != 1 {
			t.Fatalf("view of %s: %+v", a.Network.Host, a.Scan)
		}
	}
	base := testOrigin + "/api/environments/" + env.ID + "/approvals/" + list[0].ID + "/decide"
	for body, says := range map[string]string{
		`{"action":"allow","options":{"range":true,"host":"198.18.0.1"}}`: "give neither",
		`{"action":"allow","lifetime":"once","options":{"range":true}}`:   "makes a rule",
	} {
		if rec := do(h, "POST", base, body); rec.Code != http.StatusUnprocessableEntity || !strings.Contains(rec.Body.String(), says) {
			t.Errorf("%s: %d %s", body, rec.Code, rec.Body)
		}
	}
	if rec := do(h, "POST", base, `{"action":"allow","scope":"sandbox","options":{"range":true}}`); rec.Code != http.StatusOK {
		t.Fatalf("allow range: %d %s", rec.Code, rec.Body)
	}
	rules, _ := s.Store.Rules(ctx, env.ID)
	if len(rules) != 1 || rules[0].Host != "198.18.0.0/24" || !slices.Equal(rules[0].Ports, []int{8080}) {
		t.Fatalf("rules: %+v", rules)
	}
	if left, _ := s.Store.Approvals(ctx, env.ID, store.StatusPending, 100); len(left) != 0 {
		t.Fatalf("left pending: %d", len(left))
	}
}

// A rule names a range of addresses and ranges of ports through the API, and the environment
// file carries them.
func TestRuleRangesThroughTheAPI(t *testing.T) {
	h, s := newTestServer(t)
	env := newEnvironment(t, s, "work")
	url := testOrigin + "/api/environments/" + env.ID + "/rules"
	rec := do(h, "POST", url, `{"host":"10.0.4.0/24","ports":[22],"portRanges":[{"from":8000,"to":8100}],"action":"allow"}`)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create: %d %s", rec.Code, rec.Body)
	}
	var r store.Rule
	if err := json.Unmarshal(rec.Body.Bytes(), &r); err != nil || r.Host != "10.0.4.0/24" || !slices.Equal(r.PortRanges, []store.PortRange{{From: 8000, To: 8100}}) {
		t.Fatalf("created: %v %+v", err, r)
	}
	for _, body := range []string{
		`{"host":"10.0.4.7/24","action":"allow"}`,
		`{"host":"10.0.4.0/24","portRanges":[{"from":9000,"to":8000}],"action":"allow"}`,
	} {
		if rec := do(h, "POST", url, body); rec.Code != http.StatusUnprocessableEntity {
			t.Errorf("%s: %d %s", body, rec.Code, rec.Body)
		}
	}
	rec = do(h, "GET", testOrigin+"/api/environments/"+env.ID+"/export", "")
	var file EnvironmentFile
	if err := json.Unmarshal(rec.Body.Bytes(), &file); err != nil || len(file.Rules) != 1 ||
		!slices.Equal(file.Rules[0].PortRanges, []store.PortRange{{From: 8000, To: 8100}}) || file.Rules[0].Host != "10.0.4.0/24" {
		t.Fatalf("export: %v %s", err, rec.Body)
	}
	rec = do(h, "POST", environmentImportURL, rec.Body.String())
	if rec.Code != http.StatusCreated {
		t.Fatalf("import: %d %s", rec.Code, rec.Body)
	}
	imported := decode[ImportedEnvironment](t, rec)
	rules, _ := s.Store.Rules(context.Background(), imported.Environment.ID)
	if len(rules) != 1 || rules[0].Host != "10.0.4.0/24" || !slices.Equal(rules[0].Ports, []int{22}) ||
		!slices.Equal(rules[0].PortRanges, []store.PortRange{{From: 8000, To: 8100}}) {
		t.Fatalf("imported rules: %+v", rules)
	}
}
