package mcp

import (
	"encoding/json"
	"errors"
	"maps"
	"strings"
	"testing"

	"github.com/lukaskoebe/sandbox-studio/internal/store"
)

// A Claude-style entry for a mail server: the values written out are the variables' own, and
// only the ${VAR} is a field, secret by its name.
const mailEntry = `{"mcpServers":{"mail":{"command":"npx","args":["-y","@acme/tracker@1.4.2","stdio"],"env":{
	"MAIL_ACCOUNT_NAME":"work","MAIL_PASSWORD":"${MAIL_PASSWORD}","MAIL_IMAP_HOST":"imap.example.com",
	"MAIL_IMAP_PORT":"993","MAIL_IMAP_SSL":"true"}}}}`

func TestClaudeLiteralsAreValues(t *testing.T) {
	p, err := ParseCustom([]byte(mailEntry))
	if err != nil {
		t.Fatal(err)
	}
	fields := p.Server.Packages[0].Fields()
	if len(fields) != 1 || fields[0].Name != "MAIL_PASSWORD" || !fields[0].Secret || !fields[0].SecretName || len(p.Values) != 0 {
		t.Fatalf("fields %+v, values %v", fields, p.Values)
	}
	c := ParsedCommand(p, 0)
	if c.Env["MAIL_IMAP_PORT"] != "993" || c.Env["MAIL_IMAP_SSL"] != "true" || c.Env["MAIL_ACCOUNT_NAME"] != "work" || c.Env["MAIL_PASSWORD"] != "{MAIL_PASSWORD}" {
		t.Fatalf("command env %v", c.Env)
	}

	// What else becomes a field: a value that looks secret by its name or its shape (given,
	// kept in the vault), an empty one, a ${VAR} by its own name or the entry's, and a literal
	// with a {name} part, which a server.json would read as a field (given, not secret).
	p, err = ParseCustom([]byte(`{"mcpServers":{"x":{"command":"npx","args":["x@1.0.0","--team","${TEAM}"],"env":{
		"API_TOKEN":"abcdef","GH":"ghp_abcdefghijklmnopqrstuvwxyz","EMPTY":"","URL":"https://${HOST}/api","DB_PASS":"${DB}",
		"TEMPLATE":"{name}","LEVEL":"debug"}}}}`))
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]bool{}
	for _, f := range p.Server.Packages[0].Fields() {
		got[f.Name] = f.Secret
	}
	want := map[string]bool{"TEAM": false, "API_TOKEN": true, "GH": true, "EMPTY": false, "HOST": false, "DB": true, "TEMPLATE": false}
	if !maps.Equal(got, want) {
		t.Fatalf("fields %v, want %v", got, want)
	}
	if len(p.Values) != 3 || p.Values["API_TOKEN"] != "abcdef" || p.Values["GH"] == "" || p.Values["TEMPLATE"] != "{name}" {
		t.Fatalf("values %v", p.Values)
	}

	// A remote's headers alike: Authorization written out stays a secret value, X-Team is the
	// header's own, and a header's ${VAR} is secret when the header's name says so.
	p, err = ParseCustom([]byte(`{"mcpServers":{"r":{"url":"https://mcp.example.com/mcp","headers":{
		"Authorization":"Bearer abc","X-Team":"core","X-Workspace":"${WORKSPACE}","X-Api-Key":"${KEY_VALUE}"}}}}`))
	if err != nil {
		t.Fatal(err)
	}
	got = map[string]bool{}
	for _, f := range p.Server.Remotes[0].Fields() {
		got[f.Name] = f.Secret
	}
	if want := map[string]bool{"Authorization": true, "WORKSPACE": false, "KEY_VALUE": true}; !maps.Equal(got, want) {
		t.Fatalf("header fields %v, want %v", got, want)
	}
	u, h, err := resolve(p.Server.Remotes[0], map[string]string{"Authorization": "Bearer abc", "WORKSPACE": "w1", "KEY_VALUE": "k"})
	if err != nil || u != "https://mcp.example.com/mcp" || h.Get("X-Team") != "core" || h.Get("X-Workspace") != "w1" {
		t.Fatalf("resolved %s %v %v", u, h, err)
	}

	for name, want := range map[string]bool{"MAIL_PASSWORD": true, "X-Api-Key": true, "Authorization": true, "DB_CREDENTIALS": true,
		"clientSecret": true, "AUTH": true, "SMTP_PASS": true, "MAIL_IMAP_HOST": false, "ACCOUNT_NAME": false, "KEYWORDS": false, "PASSTHROUGH": false} {
		if secretByName(name) != want {
			t.Errorf("secretByName(%q) = %v", name, !want)
		}
	}
}

// Setting the mail server up keeps one secret, the password; the rest reach the process as
// they were written, and its page shows them.
func TestCreateKeepsLiteralsAsValues(t *testing.T) {
	f := newFixture(t, newFakeUpstream(t, "new"))
	_, guest := f.brokered()
	p, err := ParseCustom([]byte(mailEntry))
	if err != nil {
		t.Fatal(err)
	}
	m, err := f.svc.Create(f.ctx, f.vault, Setup{EnvironmentID: f.sb.EnvironmentID, Parsed: p, AssignAll: true,
		Values: map[string]string{"MAIL_PASSWORD": "pw-value-12345"}})
	if err != nil {
		t.Fatal(err)
	}
	m = f.waitInstall(m.ID)
	if len(m.Secrets) != 1 || m.Secrets["MAIL_PASSWORD"] == "" || len(m.FieldValues) != 0 {
		t.Fatalf("secrets %v, values %v", m.Secrets, m.FieldValues)
	}
	cmd, ok := ServerCommand(m)
	if !ok || cmd.Env["MAIL_PASSWORD"] != "****" || cmd.Env["MAIL_IMAP_SSL"] != "true" || cmd.Env["MAIL_IMAP_HOST"] != "imap.example.com" {
		t.Fatalf("command %+v", cmd)
	}
	starts := guest.startList()
	if len(starts) != 1 || starts[0].Env["MAIL_PASSWORD"] != "pw-value-12345" || starts[0].Env["MAIL_IMAP_PORT"] != "993" {
		t.Fatalf("started %+v", starts)
	}

	// The form can switch a field between a value and a secret at setup.
	p, err = ParseCustom([]byte(strings.Replace(mailEntry, `"imap.example.com"`, `"${MAIL_IMAP_HOST}"`, 1)))
	if err != nil {
		t.Fatal(err)
	}
	m, err = f.svc.Create(f.ctx, f.vault, Setup{EnvironmentID: f.sb.EnvironmentID, Parsed: p, AssignAll: true, Slug: "mail-2",
		Values:       map[string]string{"MAIL_PASSWORD": "pw-value-12345", "MAIL_IMAP_HOST": "imap.example.com"},
		SecretFields: map[string]bool{"MAIL_IMAP_HOST": true}})
	if err != nil {
		t.Fatal(err)
	}
	m = f.waitInstall(m.ID)
	if len(m.Secrets) != 2 || m.Secrets["MAIL_IMAP_HOST"] == "" || len(m.FieldValues) != 0 {
		t.Fatalf("switched at setup: secrets %v, values %v", m.Secrets, m.FieldValues)
	}
	if _, err := f.svc.Create(f.ctx, f.vault, Setup{EnvironmentID: f.sb.EnvironmentID, Parsed: p, AssignAll: true, Slug: "mail-3",
		Values: map[string]string{"MAIL_PASSWORD": "x"}, SecretFields: map[string]bool{"TEAM": true}}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("switching a field the server hasn't: %v", err)
	}
}

// A server set up before the fix keeps literal values as secrets; its Setup switches one to a
// value, which takes the secret's value while the secret goes, and back.
func TestSwitchStoredField(t *testing.T) {
	f := newFixture(t, newFakeUpstream(t, "new"))
	f.brokered()
	// What the old conversion made of the mail entry: every variable a secret field.
	p, err := ParseCustom([]byte(`{"name":"custom/mail","title":"mail","packages":[{"registryType":"npm","identifier":"@acme/tracker","version":"1.4.2",
		"runtimeHint":"npx","transport":{"type":"stdio"},"packageArguments":[{"type":"positional","value":"--host={MAIL_IMAP_HOST}","variables":{"MAIL_IMAP_HOST":{}}}],
		"environmentVariables":[{"name":"MAIL_IMAP_SSL","isRequired":true,"isSecret":true},{"name":"MAIL_PASSWORD","isRequired":true,"isSecret":true},
		{"name":"MAIL_IMAP_HOST","isRequired":true,"isSecret":false}]}]}`))
	if err != nil {
		t.Fatal(err)
	}
	m, err := f.svc.Create(f.ctx, f.vault, Setup{EnvironmentID: f.sb.EnvironmentID, Parsed: p, AssignAll: true,
		Values: map[string]string{"MAIL_IMAP_SSL": "true", "MAIL_PASSWORD": "pw-value-12345", "MAIL_IMAP_HOST": "imap.example.com"}})
	if err != nil {
		t.Fatal(err)
	}
	m = f.waitInstall(m.ID)
	old := m.Secrets["MAIL_IMAP_SSL"]
	if old == "" {
		t.Fatalf("secrets %v", m.Secrets)
	}

	m, err = f.svc.Update(f.ctx, f.vault, m, Change{SecretFields: map[string]bool{"MAIL_IMAP_SSL": false}})
	if err != nil {
		t.Fatal(err)
	}
	if m.FieldValues["MAIL_IMAP_SSL"] != "true" || m.Secrets["MAIL_IMAP_SSL"] != "" || m.Secrets["MAIL_PASSWORD"] == "" {
		t.Fatalf("switched to a value: values %v, secrets %v", m.FieldValues, m.Secrets)
	}
	if _, err := f.st.SecretByID(f.ctx, m.EnvironmentID, old); err == nil {
		t.Fatal("the secret Studio made for the field stayed")
	}
	if cmd, _ := ServerCommand(m); cmd.Env["MAIL_IMAP_SSL"] != "true" || cmd.Env["MAIL_PASSWORD"] != "****" {
		t.Fatalf("command env %v", cmd.Env)
	}

	// And back: the value goes into a secret Studio makes.
	m, err = f.svc.Update(f.ctx, f.vault, m, Change{SecretFields: map[string]bool{"MAIL_IMAP_SSL": true}})
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := m.FieldValues["MAIL_IMAP_SSL"]; ok || m.Secrets["MAIL_IMAP_SSL"] == "" {
		t.Fatalf("switched back: values %v, secrets %v", m.FieldValues, m.Secrets)
	}
	if v, _ := f.vault.Value(f.ctx, m.EnvironmentID, m.Secrets["MAIL_IMAP_SSL"]); v != "true" {
		t.Fatalf("the new secret holds %q", v)
	}

	// A field that also goes on the command line can't be secret.
	if _, err := f.svc.Update(f.ctx, f.vault, m, Change{SecretFields: map[string]bool{"MAIL_IMAP_HOST": true}}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("a command-line field made secret: %v", err)
	}
	// A field that takes a secret of the user's own needs a value to turn plain: Studio doesn't
	// copy it out of the vault.
	own, err := f.vault.Create(f.ctx, store.Secret{EnvironmentID: m.EnvironmentID, Name: "MAIL_PW"}, "own-value-123")
	if err != nil {
		t.Fatal(err)
	}
	if m, err = f.svc.Update(f.ctx, f.vault, m, Change{SecretIDs: map[string]string{"MAIL_PASSWORD": own.ID}}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.Update(f.ctx, f.vault, m, Change{SecretFields: map[string]bool{"MAIL_PASSWORD": false}}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("a secret of the user's own turned plain: %v", err)
	}
	m, err = f.svc.Update(f.ctx, f.vault, m, Change{SecretFields: map[string]bool{"MAIL_PASSWORD": false}, Values: map[string]string{"MAIL_PASSWORD": "typed"}})
	if err != nil || m.FieldValues["MAIL_PASSWORD"] != "typed" {
		t.Fatalf("with a value: %v %v", m.FieldValues, err)
	}
	if v, err := f.vault.Value(f.ctx, m.EnvironmentID, own.ID); err != nil || v != "own-value-123" {
		t.Fatalf("the user's own secret: %q %v", v, err)
	}
}

// Switching a header's part leaves the header's other parts as secret as they were.
func TestSwitchHeaderPart(t *testing.T) {
	raw := json.RawMessage(`{"name":"io.example/x","remotes":[{"type":"streamable-http","url":"https://mcp.example.com/mcp","headers":[
		{"name":"Authorization","isSecret":true,"value":"Basic {user}:{pass}","variables":{"pass":{"isRequired":true}}}]}],"_meta":{"kept":true}}`)
	out, err := switchSecret(raw, "remote:0", map[string]bool{"user": false})
	if err != nil {
		t.Fatal(err)
	}
	var sj ServerJSON
	if err := json.Unmarshal(out, &sj); err != nil {
		t.Fatal(err)
	}
	got := map[string]bool{}
	for _, f := range sj.Remotes[0].Fields() {
		got[f.Name] = f.Secret
	}
	if !maps.Equal(got, map[string]bool{"user": false, "pass": true}) || !strings.Contains(string(out), `"_meta":{"kept":true}`) {
		t.Fatalf("fields %v in %s", got, out)
	}
	if _, err := switchSecret(raw, "remote:0", map[string]bool{"Authorization": false}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("a header with parts switched whole: %v", err)
	}
}
