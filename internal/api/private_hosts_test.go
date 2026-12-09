package api

import (
	"context"
	"net/http"
	"reflect"
	"strings"
	"testing"

	"github.com/lukaskoebe/sandbox-studio/internal/policy"
	"github.com/lukaskoebe/sandbox-studio/internal/store"
)

func TestPrivateHostsCRUD(t *testing.T) {
	h, s := newTestServer(t)
	env := newEnvironment(t, s, "work")
	url := testOrigin + "/api/environments/" + env.ID + "/private-hosts"

	if list := decode[[]store.PrivateHost](t, do(h, "GET", url, "")); len(list) != 0 {
		t.Fatalf("new environment: %+v", list)
	}
	rec := do(h, "PUT", url, `{"hosts":[{"host":"GIT.company.local.","ports":[443,22]},{"host":"*.corp.local"}]}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("set: %d %s", rec.Code, rec.Body)
	}
	want := []store.PrivateHost{{Host: "*.corp.local", Ports: []int{}}, {Host: "git.company.local", Ports: []int{22, 443}}}
	if got := decode[[]store.PrivateHost](t, do(h, "GET", url, "")); !reflect.DeepEqual(got, want) {
		t.Fatalf("list: %+v, want %+v", got, want)
	}

	for _, body := range []string{
		`{"hosts":[{"host":"*.com"}]}`,
		`{"hosts":[{"host":"*"}]}`,
		`{"hosts":[{"host":"8.8.8.8"}]}`,
		`{"hosts":[{"host":"127.0.0.1"}]}`,
		`{"hosts":[{"host":"a.corp.local"},{"host":"A.corp.local."}]}`,
		`{"hosts":[{"host":"a.corp.local","ports":[70000]}]}`,
	} {
		if rec := do(h, "PUT", url, body); rec.Code != http.StatusUnprocessableEntity {
			t.Errorf("%s: %d %s, want 422", body, rec.Code, rec.Body)
		}
	}
	if got := decode[[]store.PrivateHost](t, do(h, "GET", url, "")); !reflect.DeepEqual(got, want) {
		t.Fatalf("refused lists changed the list: %+v", got)
	}

	if rec := do(h, "GET", testOrigin+"/api/environments/missing/private-hosts", ""); rec.Code != http.StatusNotFound {
		t.Fatalf("unknown environment: %d", rec.Code)
	}
}

func TestHostPortsCRUD(t *testing.T) {
	h, s := newTestServer(t)
	env := newEnvironment(t, s, "work")
	url := testOrigin + "/api/environments/" + env.ID + "/host-ports"
	if ports := decode[[]int](t, do(h, "GET", url, "")); len(ports) != 0 {
		t.Fatalf("new environment: %v", ports)
	}
	if rec := do(h, "PUT", url, `{"ports":[8080,22,8080]}`); rec.Code != http.StatusOK {
		t.Fatalf("set: %d %s", rec.Code, rec.Body)
	}
	if ports := decode[[]int](t, do(h, "GET", url, "")); !reflect.DeepEqual(ports, []int{22, 8080}) {
		t.Fatalf("list: %v", ports)
	}
	for _, body := range []string{`{"ports":[0]}`, `{"ports":[65536]}`} {
		if rec := do(h, "PUT", url, body); rec.Code != http.StatusUnprocessableEntity {
			t.Errorf("%s: %d, want 422", body, rec.Code)
		}
	}
	if rec := do(h, "PUT", url, `{"ports":[]}`); rec.Code != http.StatusOK {
		t.Fatalf("clear: %d %s", rec.Code, rec.Body)
	}
	if ports := decode[[]int](t, do(h, "GET", url, "")); len(ports) != 0 {
		t.Fatalf("cleared: %v", ports)
	}
}

type fakeReach map[string]string // by host

func (f fakeReach) Unreachable(_ context.Context, r store.Rule) string { return f[r.Host] }

func (f fakeReach) PrivateHostUnreachable(h store.PrivateHost) string { return f[h.Host] }

func TestRulesSayWhenNoSandboxReachesThem(t *testing.T) {
	h, s := newTestServer(t)
	s.Reach = fakeReach{"192.168.178.40": "an address of this computer"}
	env := newEnvironment(t, s, "work")
	url := testOrigin + "/api/environments/" + env.ID + "/rules"
	rec := do(h, "POST", url, `{"host":"192.168.178.40","ports":[22],"action":"allow"}`)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create: %d %s", rec.Code, rec.Body)
	}
	if r := decode[store.Rule](t, rec); r.Unreachable != "an address of this computer" {
		t.Fatalf("created: %+v", r)
	}
	if rec := do(h, "POST", url, `{"host":"github.com","action":"allow"}`); rec.Code != http.StatusCreated {
		t.Fatalf("create: %d %s", rec.Code, rec.Body)
	}
	for _, r := range decode[[]store.Rule](t, do(h, "GET", url, "")) {
		if want := s.Reach.Unreachable(context.Background(), r); r.Unreachable != want {
			t.Errorf("%s: %q, want %q", r.Host, r.Unreachable, want)
		}
	}
}

// TestPrivateHostsSayWhenSandboxesDontReachThem: an entry for an address of this computer is
// saved, and the list marks it, in the answer to the change and when read; the mark is never
// stored.
func TestPrivateHostsSayWhenSandboxesDontReachThem(t *testing.T) {
	h, s := newTestServer(t)
	s.Reach = fakeReach{"192.168.178.40": "this machine's own address"}
	env := newEnvironment(t, s, "work")
	url := testOrigin + "/api/environments/" + env.ID + "/private-hosts"
	rec := do(h, "PUT", url, `{"hosts":[{"host":"192.168.178.40","ports":[8123]},{"host":"192.168.178.20"}]}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("set: %d %s", rec.Code, rec.Body)
	}
	marked := func(list []store.PrivateHost) map[string]string {
		out := map[string]string{}
		for _, e := range list {
			out[e.Host] = e.Unreachable
		}
		return out
	}
	want := map[string]string{"192.168.178.20": "", "192.168.178.40": "this machine's own address"}
	if got := marked(decode[[]store.PrivateHost](t, rec)); !reflect.DeepEqual(got, want) {
		t.Errorf("saved: %v", got)
	}
	if got := marked(decode[[]store.PrivateHost](t, do(h, "GET", url, ""))); !reflect.DeepEqual(got, want) {
		t.Errorf("listed: %v", got)
	}
	stored, err := s.Store.PrivateHosts(context.Background(), env.ID)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range stored {
		if e.Unreachable != "" {
			t.Errorf("stored a mark: %+v", e)
		}
	}
}

// TestApprovalsCannotAddPrivateHosts: an approval allows a host through the policy, but never
// lists it as a private host, whatever the answer.
func TestApprovalsCannotAddPrivateHosts(t *testing.T) {
	ctx := context.Background()
	h, s := newTestServer(t)
	env := newEnvironment(t, s, "work")
	base := testOrigin + "/api/environments/" + env.ID

	go func() {
		_, _ = s.Policy.Decide(ctx, policy.Request{EnvironmentID: env.ID, Host: "git.company.local", Port: 443})
	}()
	pending := awaitApproval(t, h, "git.company.local", 443)
	rec := do(h, "POST", base+"/approvals/"+pending.ID+"/decide", `{"action":"allow","scope":"environment","host":"*.company.local"}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("allow: %d %s", rec.Code, rec.Body)
	}
	if rules := decode[[]store.Rule](t, do(h, "GET", base+"/rules", "")); len(rules) != 1 {
		t.Fatalf("the approval should create its rule: %+v", rules)
	}
	if list := decode[[]store.PrivateHost](t, do(h, "GET", base+"/private-hosts", "")); len(list) != 0 {
		t.Fatalf("an approval listed private hosts: %+v", list)
	}
}

// TestEnvironmentFileLeavesPrivateHostsOut: an export doesn't carry the private hosts, and an
// import creates an environment without any, so a file can't list a host. A file that names
// private hosts is refused, since its fields are checked strictly.
func TestEnvironmentFileLeavesPrivateHostsOut(t *testing.T) {
	h, s := newTestServer(t)
	work := newEnvironment(t, s, "work")
	base := testOrigin + "/api/environments/" + work.ID
	if rec := do(h, "PUT", base+"/private-hosts", `{"hosts":[{"host":"git.company.local"}]}`); rec.Code != http.StatusOK {
		t.Fatalf("set: %d %s", rec.Code, rec.Body)
	}
	if rec := do(h, "PUT", base+"/host-ports", `{"ports":[2222]}`); rec.Code != http.StatusOK {
		t.Fatalf("set host ports: %d %s", rec.Code, rec.Body)
	}
	rec := do(h, "GET", base+"/export", "")
	exported := rec.Body.String()
	if rec.Code != http.StatusOK || strings.Contains(exported, "company.local") || strings.Contains(exported, "privateHosts") || strings.Contains(exported, "2222") {
		t.Fatalf("export: %d %s", rec.Code, exported)
	}

	rec = do(h, "POST", environmentImportURL, exported)
	if rec.Code != http.StatusCreated {
		t.Fatalf("import: %d %s", rec.Code, rec.Body)
	}
	imported := testOrigin + "/api/environments/" + decode[ImportedEnvironment](t, rec).Environment.ID + "/private-hosts"
	if list := decode[[]store.PrivateHost](t, do(h, "GET", imported, "")); len(list) != 0 {
		t.Fatalf("import listed private hosts: %+v", list)
	}

	named := strings.Replace(exported, "{", `{"privateHosts":[{"host":"git.company.local","ports":[]}],`, 1)
	if rec := do(h, "POST", environmentImportURL, named); rec.Code == http.StatusCreated {
		t.Fatalf("a file naming private hosts was imported: %s", rec.Body)
	}
}
