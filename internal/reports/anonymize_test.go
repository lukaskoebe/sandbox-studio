package reports

import (
	"fmt"
	"strings"
	"testing"
	"time"
)

func TestAnonymize(t *testing.T) {
	names := []Name{{"checkout-service", "computer"}, {"Maximiliane", "teammate"}, {"acme/webshop", "repository"}, {"webshop", "repository"}, {"Al", "teammate"}, {"computer", "computer"}}
	for _, c := range []struct{ in, want string }{
		{"Maximiliane in checkout-service saw it", "<teammate> in <computer> saw it"},
		{"checkout-service checkout-service", "<computer> <computer>"},
		{"the computer computer", "the <computer> <computer>"},
		{"ask al and Al", "ask al and Al"},
		{"cloned https://github.com/acme/webshop.git into /workspace/webshop", "cloned https://github.com/<path> into /workspace/<project>"},
		{"fetch https://user:pw@git.company.local/x/y?token=1 failed.", "fetch https://<host>/<path> failed."},
		{"push to https://git.studio.internal/fj/acme/webshop.git", "push to https://git.studio.internal/<forge>/<repository>"},
		{"npm GET https://registry.npmjs.org/vite/-/vite-6.3.5.tgz 403", "npm GET https://registry.npmjs.org/vite/-/vite-6.3.5.tgz 403"},
		{"git@gitlab.example.org:team/app.git and git@github.com:acme/webshop.git", "git@<host>:<repository> and git@github.com:<repository>"},
		{"mail sam.k@example.com", "mail <email>"},
		{"pushed to git.corp.internal, nas.local and Printer.LAN", "pushed to <host>, <host> and <host>"},
		{"see .env.local, settings.local.json and api.studio.internal", "see .env.local, settings.local.json and api.studio.internal"},
		{"10.0.0.12 and 192.168.178.0/24 but 127.0.0.1 and 0.0.0.0", "<ip> and <ip> but 127.0.0.1 and 0.0.0.0"},
		{"fe80::1 and 2001:db8::8a2e:370:7334 at 12:30:45 and ::1", "<ip> and <ip> at 12:30:45 and ::1"},
		{"/home/sam/.config and /home/agent/x and C:\\Users\\Sam\\AppData", "/home/<user>/.config and /home/agent/x and C:\\Users\\<user>\\AppData"},
		{"key sk-ant-api03-abcdefghijklmnopqrstuv and ghp_abcdefghijklmnopqrstuvwxyz0123", "key <secret> and <secret>"},
		{"commit 3f2a9c1e5b7d4a6f8e0c2b4d6f8a0c2e4b6d8f0a ok", "commit 3f2a9c1e5b7d4a6f8e0c2b4d6f8a0c2e4b6d8f0a ok"},
		{"token AbCdEfGhIjKlMnOpQrStUvWxYz0123456789", "token <secret>"},
		{"see http://localhost:5173/app and http://localhost:3000.", "see http://localhost:5173/app and http://localhost:3000."},
	} {
		got, _ := Anonymize(c.in, names)
		if got != c.want {
			t.Errorf("Anonymize(%q)\n got %q\nwant %q", c.in, got, c.want)
		}
	}
	if _, n := Anonymize("Maximiliane and Maximiliane in checkout-service", names); n != 3 {
		t.Errorf("count %d", n)
	}
}

func TestReplacerGivesEachValueItsOwnStandIn(t *testing.T) {
	names := []Name{{"checkout-service", "computer"}, {"billing", "computer"}, {"devbox", "machine"}}
	var r Replacer
	got, n := r.Anonymize("checkout-service reached git.corp.internal from 10.0.0.12; billing reached nas.local; "+
		"checkout-service again reached GIT.corp.internal as sam@example.com from /home/sam/data on devbox", names)
	want := "<computer-1> reached <host-1> from <ip-1>; <computer-2> reached <host-2>; " +
		"<computer-1> again reached <host-1> as <email-1> from /home/<user-1>/data on <machine-1>"
	if got != want {
		t.Errorf("Replacer\n got %q\nwant %q", got, want)
	}
	if n != 10 {
		t.Errorf("count %d", n)
	}
	// The same replacer keeps its stand-ins across texts.
	if got, _ := r.Anonymize("then nas.local and mia@example.com and sam@example.com", nil); got != "then <host-2> and <email-2> and <email-1>" {
		t.Errorf("second text: %q", got)
	}
	// A URL's host and path each get theirs.
	if got, _ := r.Anonymize("https://git.corp.internal/team/app and https://git.corp.internal/team/app", nil); got != "https://<host-1>/<path-1> and https://<host-1>/<path-1>" {
		t.Errorf("URL: %q", got)
	}
}

// A log holds what nobody read: the Replacer also takes hosts under public domains, hex runs,
// the values of host=, repo=, ref= and secret= keys, credentials in headers, and paths under
// roots that aren't the system's. Secret values go before every pattern.
func TestReplacerOnLogs(t *testing.T) {
	names := []Name{{"hunter2-but-longer", "secret"}, {"jira.example.com", "secret"}}
	for _, c := range []struct{ in, want string }{
		{"lookup jira.acmecorp.com: no such host", "lookup <host-1>: no such host"},
		{"msg=\"intercepted request failed\" host=wiki.acmecorp.io:443 status=403", "msg=\"intercepted request failed\" host=<host-1>:443 status=403"},
		{"host=api.github.com:443 and api.anthropic.com and ghcr.io/x", "host=api.github.com:443 and api.anthropic.com and ghcr.io/x"},
		{"read main.go, install.sh, studio.log and libfoo.so", "read main.go, install.sh, studio.log and libfoo.so"},
		{"Authorization: Basic dXNlcjpwYXNz and Cookie: session=abc; theme=dark", "Authorization: Basic <secret-1> and Cookie: <secret-2>"},
		{"Set-Cookie: sid=xyz123; Path=/", "Set-Cookie: <secret-1>"},
		{"key 0123456789abcdef0123456789abcdef seen", "key <hex-1> seen"},
		{"issued credentials secret=PROD_DB_PASSWORD kind=postgres", "issued credentials secret=<secret-name-1> kind=postgres"},
		{"git remote: fetch forge=hub repo=acme/payments ref=refs/heads/fix-invoices", "git remote: fetch forge=hub repo=<repository-1> ref=refs/heads/<branch-1>"},
		{"ref=refs/heads/main branch=master", "ref=refs/heads/main branch=master"},
		{"open /mnt/projects/acme/data.db: denied, /srv/customer/x and /usr/lib/x.so /tmp/a/b", "open /mnt/<path-1>: denied, /srv/<path-2> and /usr/lib/x.so /tmp/a/b"},
		{"GET /api/environments/e1/sandboxes path=/e/e1/computers", "GET /api/environments/e1/sandboxes path=/e/e1/computers"},
		{"value hunter2-but-longer leaked in sk_hunter2-but-longer_x", "value <secret-1> leaked in sk_<secret-1>_x"},
		{"a secret like a host: jira.example.com", "a secret like a host: <secret-1>"},
	} {
		var r Replacer
		if got, _ := r.Anonymize(c.in, names); got != c.want {
			t.Errorf("Replacer(%q)\n got %q\nwant %q", c.in, got, c.want)
		}
	}
}

// Many names over a few MiB of log take seconds, not minutes: the archive is made while
// `studio diagnostics` waits for it, two minutes at most. Six logs of 1 MiB with 150 names and
// 150 secret values took 3 minutes with a regexp per name, and take about 5 s now.
func TestReplacerIsFastWithManyNames(t *testing.T) {
	var names []Name
	for i := range 150 {
		names = append(names, Name{Text: fmt.Sprintf("computer-%03d-name", i), Label: "computer"}, Name{Text: fmt.Sprintf("secretvalue%05d", i), Label: "secret"})
	}
	line := "time=2026-12-14T10:00:00Z level=INFO msg=\"sandbox status\" sandbox=computer-042-name vm=ss-abc-g1 path=/api/environments/e1 took=12ms\n"
	text := strings.Repeat(line, (1<<20)/len(line))
	start := time.Now()
	var r Replacer
	for range 6 {
		out, n := r.Anonymize(text, names)
		if n == 0 || strings.Contains(out, "computer-042-name") {
			t.Fatalf("not replaced: %d", n)
		}
	}
	if d := time.Since(start); d > 40*time.Second {
		t.Fatalf("6 MiB with %d names took %s", len(names), d)
	} else {
		t.Logf("6 MiB with %d names took %s", len(names), d)
	}
}
