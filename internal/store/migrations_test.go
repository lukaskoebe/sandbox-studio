package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"io/fs"
	"slices"
	"sort"
	"strings"
	"testing"
	"time"
)

// The pre-018 schema with personas: everything a persona owned must survive the rename to
// teammates, including memory scopes and the persona keys of stored JSON.
func TestMigrateTeammates(t *testing.T) {
	ctx := context.Background()
	db, err := sql.Open("sqlite", "file::memory:?_pragma=foreign_keys(1)")
	if err != nil {
		t.Fatal(err)
	}
	db.SetMaxOpenConns(1)
	s := &Store{db: db}
	t.Cleanup(func() { s.Close() })
	if err := s.migrateTo(ctx, 17); err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{
		`INSERT INTO environments (id, name, created_at) VALUES ('env', 'Default', 1)`,
		`INSERT INTO environments (id, name, created_at) VALUES ('other', 'Other', 1)`,
		`INSERT INTO providers (id, environment_id, name, kind, created_at, updated_at) VALUES ('prov', 'env', 'Claude', 'claude_subscription', 1, 1)`,
		`INSERT INTO personas (id, environment_id, name, role, soul, harness, provider_id, git_name, git_email, created_at, updated_at)
		 VALUES ('p1', 'env', 'Ada', 'reviewer', 'Be brief.', 'claude', 'prov', 'Ada', 'ada@example.com', 1, 1)`,
		`INSERT INTO sandboxes (id, environment_id, name, cpus, memory_mib, workspace_mib, docker_mib, created_at, persona_id) VALUES ('sb1', 'env', 'api', 1, 512, 1024, 0, 1, 'p1')`,
		`INSERT INTO sandboxes (id, environment_id, name, cpus, memory_mib, workspace_mib, docker_mib, created_at, persona_id, kind) VALUES ('br1', 'env', 'browser-p1', 1, 512, 1024, 0, 1, 'p1', 'browser')`,
		`INSERT INTO rules (id, environment_id, host, ports, action, created_at, persona_id) VALUES ('r1', 'env', 'example.com', '443', 'allow', 1, 'p1')`,
		`INSERT INTO approvals (id, environment_id, sandbox_id, kind, subject, payload, created_at, updated_at) VALUES
		 ('a1', 'env', 'sb1', 'browser.action', 's1', '{"personaId":"p1","personaName":"Ada","sandboxId":"sb1","action":"click"}', 1, 1),
		 ('a2', 'env', 'sb1', 'browser.credential', 's2', '{"personaId":"p1","personaName":"Ada","credential":"GH"}', 1, 1),
		 ('a3', 'env', 'sb1', 'memory.share', 's3', '{"personaId":"p1","personaName":"Ada","text":"t","entityIds":[]}', 1, 1),
		 ('a4', 'env', 'sb1', 'git.push', 's4', '{"persona":"Ada","sandbox":"api","commits":[]}', 1, 1),
		 ('a5', 'env', NULL, 'memory.conflict', 's5', '{"conflictId":"c1","factA":{"id":"f1","scope":"persona:p1"},"factB":{"id":"f2","scope":"shared"}}', 1, 1),
		 ('a6', 'env', 'sb1', 'network', 's6', '{"host":"example.com","port":443}', 1, 1)`,
		`INSERT INTO memory_sources (id, environment_id, scope, kind, author_persona, created_at) VALUES ('s1', 'env', 'persona:p1', 'user', 'p1', 1)`,
		`INSERT INTO memory_facts (id, environment_id, scope, kind, text, observed_at, tier, author_persona, created_at, updated_at) VALUES
		 ('f1', 'env', 'persona:p1', 'fact', 'Ada deploys on Fridays', 1, 'user', 'p1', 1, 1),
		 ('f2', 'env', 'shared', 'fact', 'Deploys happen on Mondays', 1, 'user', '', 1, 1)`,
		`INSERT INTO memory_fact_sources (fact_id, source_id) VALUES ('f1', 's1')`,
		`INSERT INTO memory_pages (id, environment_id, scope, slug, title, kind, compiled, always_load, tier, author_persona, created_at, updated_at)
		 VALUES ('pg1', 'env', 'persona:p1', 'self', 'Self', 'persona-self', 'I prefer small commits.', 1, 'user', 'p1', 1, 1)`,
		`INSERT INTO memory_timeline (id, environment_id, page_id, at, text, fact_id, source_id, author_persona, created_at) VALUES ('t1', 'env', 'pg1', 1, 'joined', 'f1', 's1', 'p1', 1)`,
		`INSERT INTO memory_chunks (environment_id, scope, fact_id, text) VALUES ('env', 'persona:p1', 'f1', 'Ada deploys on Fridays')`,
		`INSERT INTO memory_chunks (environment_id, scope, page_id, title, text) VALUES ('env', 'persona:p1', 'pg1', 'Self', 'I prefer small commits.')`,
		`INSERT INTO memory_chunks (environment_id, scope, timeline_id, text) VALUES ('env', 'persona:p1', 't1', 'joined')`,
		`INSERT INTO memory_conflicts (id, environment_id, fact_a, fact_b, verdict, created_at, approval_id) VALUES ('c1', 'env', 'f1', 'f2', 'contradiction', 1, 'a5')`,
		`INSERT INTO memory_dream_runs (id, environment_id, scope, trigger, status, window_start, window_end, started_at, stats)
		 VALUES ('d1', 'env', 'shared', 'manual', 'done', 1, 2, 1, '{"facts":2,"model":"haiku","persona":"p1"}'),
		        ('d2', 'env', 'persona:p1', 'manual', 'running', 1, 2, 1, '{"facts":1}')`,
		`INSERT INTO memory_agent_sessions (id, environment_id, persona_id, sandbox_id, harness, session_ref, started_at, last_event_at) VALUES ('ms1', 'env', 'p1', 'sb1', 'claude', 'ref', 1, 1)`,
		`INSERT INTO memory_session_log (environment_id, session_id, persona_id, sandbox_id, at, kind, summary) VALUES ('env', 'ms1', 'p1', 'sb1', 1, 'context', 'pack')`,
		`INSERT INTO secrets (id, environment_id, name, value, hosts, placeholder, created_at, updated_at, studio_only) VALUES ('sec', 'env', 'FORGE', x'00', '', 'ph', 1, 1, 1)`,
		`INSERT INTO forges (id, environment_id, name, kind, base_url, secret_id, created_at, updated_at) VALUES ('fg', 'env', 'gh', 'github', 'https://github.com', 'sec', 1, 1)`,
		`INSERT INTO git_pushes (id, environment_id, sandbox_id, persona_name, forge_id, forge_name, owner, repo, ref, old_sha, new_sha, approval_id, state, created_at, updated_at)
		 VALUES ('gp1', 'env', 'sb1', 'Ada', 'fg', 'gh', 'acme', 'api', 'refs/heads/x', '0', '1', 'a4', 'pending', 1, 1)`,
		`INSERT INTO browser_patterns (id, environment_id, persona_id, action, origin, verdict, created_at) VALUES ('bp1', 'env', 'p1', 'click', 'https://example.com', 'allow', 1)`,
		`INSERT INTO browser_actions (environment_id, persona_id, session_id, actor, action, outcome, at) VALUES ('env', 'p1', 'bs1', 'agent', 'open', 'ok', 1)`,
	} {
		if _, err := db.ExecContext(ctx, q); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}

	if err := s.migrateTo(ctx, 0); err != nil {
		t.Fatal(err)
	}

	// Nothing in the schema names personas any more.
	var leftover []string
	rows, err := db.QueryContext(ctx, "SELECT name FROM sqlite_schema WHERE name LIKE '%persona%' OR sql LIKE '%persona%'")
	if err != nil {
		t.Fatal(err)
	}
	for rows.Next() {
		var n string
		if err := rows.Scan(&n); err != nil {
			t.Fatal(err)
		}
		leftover = append(leftover, n)
	}
	rows.Close()
	if len(leftover) > 0 {
		t.Fatalf("schema still names personas: %v", leftover)
	}
	var fkOn int
	if err := db.QueryRowContext(ctx, "PRAGMA foreign_keys").Scan(&fkOn); err != nil || fkOn != 1 {
		t.Fatalf("foreign keys after migrating: %d %v", fkOn, err)
	}

	// The store reads everything through its teammate names.
	tm, err := s.Teammate(ctx, "env", "p1")
	if err != nil || tm.Name != "Ada" || tm.Soul != "Be brief." || tm.ProviderID != "prov" {
		t.Fatalf("teammate %+v %v", tm, err)
	}
	if sb, err := s.Sandbox(ctx, "env", "sb1"); err != nil || sb.TeammateID != "p1" {
		t.Fatalf("sandbox %+v %v", sb, err)
	}
	if br, err := s.BrowserSandbox(ctx, "env", "p1"); err != nil || br.ID != "br1" {
		t.Fatalf("browser %+v %v", br, err)
	}
	if rules, err := s.Rules(ctx, "env"); err != nil || len(rules) != 1 || rules[0].TeammateID != "p1" {
		t.Fatalf("rules %+v %v", rules, err)
	}
	if ps, err := s.BrowserPatterns(ctx, "env", "p1"); err != nil || len(ps) != 1 || ps[0].TeammateID != "p1" {
		t.Fatalf("patterns %+v %v", ps, err)
	}
	if as, err := s.BrowserActions(ctx, "env", "p1", "", 10); err != nil || len(as) != 1 {
		t.Fatalf("actions %+v %v", as, err)
	}
	if gp, err := s.GitPush(ctx, "env", "gp1"); err != nil || gp.TeammateName != "Ada" {
		t.Fatalf("push %+v %v", gp, err)
	}

	// Approval payloads use the new keys and keep everything else.
	payload := func(id string) map[string]any {
		t.Helper()
		a, err := s.Approval(ctx, "env", id)
		if err != nil {
			t.Fatal(err)
		}
		var m map[string]any
		if err := json.Unmarshal(a.Payload, &m); err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(a.Payload), "persona") {
			t.Errorf("approval %s still names a persona: %s", id, a.Payload)
		}
		return m
	}
	for _, id := range []string{"a1", "a2", "a3"} {
		if m := payload(id); m["teammateId"] != "p1" || m["teammateName"] != "Ada" {
			t.Errorf("approval %s: %v", id, m)
		}
	}
	if m := payload("a1"); m["action"] != "click" || m["sandboxId"] != "sb1" {
		t.Errorf("browser.action lost fields: %v", m)
	}
	if m := payload("a4"); m["teammate"] != "Ada" || m["sandbox"] != "api" {
		t.Errorf("git.push: %v", m)
	}
	if m := payload("a5"); m["factA"].(map[string]any)["scope"] != "teammate:p1" || m["factB"].(map[string]any)["scope"] != "shared" {
		t.Errorf("memory.conflict: %v", m)
	}
	if m := payload("a6"); m["host"] != "example.com" {
		t.Errorf("network: %v", m)
	}

	// Memory: scopes, authors, the page kind, links and the search index.
	one := func(q string, want any) {
		t.Helper()
		var got any
		if err := db.QueryRowContext(ctx, q).Scan(&got); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
		if b, ok := got.([]byte); ok {
			got = string(b)
		}
		if got != want {
			t.Errorf("%s = %v, want %v", q, got, want)
		}
	}
	one("SELECT scope || ' ' || author_teammate FROM memory_sources WHERE id = 's1'", "teammate:p1 p1")
	one("SELECT scope || ' ' || author_teammate FROM memory_facts WHERE id = 'f1'", "teammate:p1 p1")
	one("SELECT scope || ' ' || kind || ' ' || author_teammate || ' ' || compiled FROM memory_pages WHERE id = 'pg1'", "teammate:p1 teammate-self p1 I prefer small commits.")
	one("SELECT page_id || ' ' || author_teammate FROM memory_timeline WHERE id = 't1'", "pg1 p1")
	one("SELECT COUNT(*) FROM memory_chunks WHERE scope = 'teammate:p1'", int64(3))
	one("SELECT COUNT(*) FROM memory_fact_sources", int64(1))
	one("SELECT c.page_id FROM memory_fts f JOIN memory_chunks c ON c.id = f.rowid WHERE memory_fts MATCH 'commits'", "pg1")
	one("SELECT json_extract(stats, '$.teammate') || ' ' || json_extract(stats, '$.model') FROM memory_dream_runs WHERE id = 'd1'", "p1 haiku")
	one("SELECT scope FROM memory_dream_runs WHERE id = 'd2'", "teammate:p1")
	one("SELECT teammate_id FROM memory_agent_sessions WHERE id = 'ms1'", "p1")
	one("SELECT teammate_id FROM memory_session_log WHERE session_id = 'ms1'", "p1")

	// Constraints and triggers work under their new names.
	if _, err := db.ExecContext(ctx, `INSERT INTO memory_pages (id, environment_id, scope, slug, title, kind, tier, created_at, updated_at) VALUES ('pg2', 'env', 'shared', 'x', 'X', 'persona-self', 'user', 1, 1)`); err == nil {
		t.Error("the old page kind is still allowed")
	}
	// The owner can change (migration 062), but only to a teammate of the environment.
	if _, err := db.ExecContext(ctx, `UPDATE sandboxes SET teammate_id = 'nobody' WHERE id = 'sb1'`); err == nil || !strings.Contains(err.Error(), "sandbox teammate must belong to the same environment") {
		t.Errorf("an owner from nowhere: %v", err)
	}
	if _, err := db.ExecContext(ctx, `UPDATE sandboxes SET teammate_id = NULL WHERE id = 'sb1'`); err != nil {
		t.Errorf("clearing the owner: %v", err)
	}
	if _, err := db.ExecContext(ctx, `INSERT INTO rules (id, environment_id, host, ports, action, created_at, teammate_id) VALUES ('r2', 'other', 'x', '', 'allow', 1, 'p1')`); err == nil {
		t.Error("a rule took a teammate of another environment")
	}
	if _, err := db.ExecContext(ctx, `DELETE FROM memory_pages WHERE id = 'pg1'`); err != nil {
		t.Fatal(err)
	}
	one("SELECT COUNT(*) FROM memory_timeline", int64(0))
}

// Forges from before SSH agent auth keep their secrets; their ssh forges sign with a key,
// and the studio-only check still guards every secret a forge holds.
func TestMigrateForgeAgent(t *testing.T) {
	ctx := context.Background()
	db, err := sql.Open("sqlite", "file::memory:?_pragma=foreign_keys(1)")
	if err != nil {
		t.Fatal(err)
	}
	db.SetMaxOpenConns(1)
	s := &Store{db: db}
	t.Cleanup(func() { s.Close() })
	if err := s.migrateTo(ctx, 20); err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{
		`INSERT INTO environments (id, name, created_at) VALUES ('env', 'Default', 1)`,
		`INSERT INTO secrets (id, environment_id, name, value, hosts, placeholder, created_at, updated_at, studio_only) VALUES ('s1', 'env', 'GH', x'00', '', 'ph1', 1, 1, 1), ('s2', 'env', 'BOX', x'00', '', 'ph2', 1, 1, 1)`,
		`INSERT INTO forges (id, environment_id, name, kind, base_url, username, secret_id, public_key, host_key, created_at, updated_at)
		 VALUES ('f1', 'env', 'github', 'github', 'https://github.com', '', 's1', '', '', 1, 1),
		        ('f2', 'env', 'box', 'ssh', 'ssh://git@box.example.net', 'git', 's2', 'ssh-ed25519 AAAA studio', 'ssh-ed25519 BBBB', 1, 1)`,
	} {
		if _, err := db.ExecContext(ctx, q); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	if err := s.migrateTo(ctx, 0); err != nil {
		t.Fatal(err)
	}

	var auth, secret, key string
	if err := db.QueryRowContext(ctx, "SELECT auth, secret_id, public_key || ' ' || host_key FROM forges WHERE id = 'f2'").Scan(&auth, &secret, &key); err != nil {
		t.Fatal(err)
	}
	if auth != "key" || secret != "s2" || key != "ssh-ed25519 AAAA studio ssh-ed25519 BBBB" {
		t.Fatalf("ssh forge after migrating: %q %q %q", auth, secret, key)
	}
	if err := db.QueryRowContext(ctx, "SELECT auth, secret_id FROM forges WHERE id = 'f1'").Scan(&auth, &secret); err != nil {
		t.Fatal(err)
	}
	if auth != "" || secret != "s1" {
		t.Fatalf("token forge after migrating: %q %q", auth, secret)
	}

	// A plain secret can't be a forge's key, an agent forge has no secret, and token kinds
	// have no auth.
	if _, err := db.ExecContext(ctx, `INSERT INTO secrets (id, environment_id, name, value, hosts, placeholder, created_at, updated_at) VALUES ('plain', 'env', 'PLAIN', x'00', '', 'ph3', 1, 1)`); err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{
		`INSERT INTO forges (id, environment_id, name, kind, base_url, auth, secret_id, created_at, updated_at) VALUES ('x1', 'env', 'x1', 'ssh', 'ssh://git@x1.example.net', 'key', 'plain', 1, 1)`,
		`INSERT INTO forges (id, environment_id, name, kind, base_url, auth, secret_id, created_at, updated_at) VALUES ('x2', 'env', 'x2', 'ssh', 'ssh://git@x2.example.net', 'agent', 's1', 1, 1)`,
		`INSERT INTO forges (id, environment_id, name, kind, base_url, auth, created_at, updated_at) VALUES ('x3', 'env', 'x3', 'github', 'https://github.com', 'agent', 1, 1)`,
	} {
		if _, err := db.ExecContext(ctx, q); err == nil {
			t.Errorf("accepted %s", q)
		}
	}
	if _, err := db.ExecContext(ctx, `INSERT INTO forges (id, environment_id, name, kind, base_url, auth, created_at, updated_at) VALUES ('x4', 'env', 'x4', 'ssh', 'ssh://git@x4.example.net', 'agent', 1, 1)`); err != nil {
		t.Fatalf("agent forge without a secret: %v", err)
	}
}

// Secrets created before scopes keep their values, placeholders and owners when the table
// is rebuilt, and the providers' and forges' triggers still find them.
func TestMigrateSecretScopes(t *testing.T) {
	ctx := context.Background()
	db, err := sql.Open("sqlite", "file::memory:?_pragma=foreign_keys(1)")
	if err != nil {
		t.Fatal(err)
	}
	db.SetMaxOpenConns(1)
	s := &Store{db: db}
	t.Cleanup(func() { s.Close() })
	if err := s.migrateTo(ctx, 20); err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{
		`INSERT INTO environments (id, name, created_at) VALUES ('env', 'Default', 1)`,
		`INSERT INTO secrets (id, environment_id, name, value, hosts, placeholder, note, created_at, updated_at) VALUES ('key', 'env', 'PROVIDER_A_KEY', x'01', 'api.anthropic.com', 'studio-key', 'n', 1, 2)`,
		`INSERT INTO secrets (id, environment_id, name, value, hosts, placeholder, created_at, updated_at, studio_only) VALUES ('tok', 'env', 'FORGE_GH_TOKEN', x'02', 'github.com', 'studio-tok', 1, 1, 1)`,
		`INSERT INTO providers (id, environment_id, name, kind, secret_id, created_at, updated_at) VALUES ('prov', 'env', 'A', 'anthropic_api', 'key', 1, 1)`,
		`INSERT INTO forges (id, environment_id, name, kind, base_url, secret_id, created_at, updated_at) VALUES ('fg', 'env', 'gh', 'github', 'https://github.com', 'tok', 1, 1)`,
	} {
		if _, err := db.ExecContext(ctx, q); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	if err := s.migrateTo(ctx, 0); err != nil {
		t.Fatal(err)
	}
	list, err := s.Secrets(ctx, "env")
	if err != nil || len(list) != 2 {
		t.Fatalf("secrets: %+v %v", list, err)
	}
	if k := list[1]; k.ID != "key" || string(k.Sealed) != "\x01" || k.Placeholder != "studio-key" || k.Note != "n" || k.UpdatedAt.Unix() != 2 || k.TeammateIDs != nil || k.SandboxID != "" {
		t.Fatalf("provider key: %+v", k)
	}
	if f := list[0]; f.ID != "tok" || !f.StudioOnly {
		t.Fatalf("forge token: %+v", f)
	}
	if p, err := s.SecretProvider(ctx, "env", "key"); err != nil || p != "A" {
		t.Fatalf("provider of the key: %q %v", p, err)
	}
	// The triggers naming secrets still work.
	if _, err := db.ExecContext(ctx, `INSERT INTO forges (id, environment_id, name, kind, base_url, secret_id, created_at, updated_at) VALUES ('fg2', 'env', 'gh2', 'github', 'https://github.com', 'key', 1, 1)`); err == nil {
		t.Fatal("a forge took a secret that isn't studio-only")
	}
	var leftover int
	if err := db.QueryRowContext(ctx, "SELECT COUNT(*) FROM sqlite_schema WHERE name = 'secrets_old'").Scan(&leftover); err != nil || leftover != 0 {
		t.Fatalf("secrets_old left behind: %d %v", leftover, err)
	}
}

// Sandboxes and checkpoints from before lineage get a create event each, and a checkpoint
// event for each ready checkpoint. Build and browser VMs get none.
func TestMigrateSandboxLineage(t *testing.T) {
	ctx := context.Background()
	db, err := sql.Open("sqlite", "file::memory:?_pragma=foreign_keys(1)")
	if err != nil {
		t.Fatal(err)
	}
	db.SetMaxOpenConns(1)
	s := &Store{db: db}
	t.Cleanup(func() { s.Close() })
	if err := s.migrateTo(ctx, 22); err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(ctx, `INSERT INTO environments (id, name, created_at) VALUES ('env', 'Default', 1)`); err != nil {
		t.Fatal(err)
	}
	tpl := createReadyTemplate(t, ctx, s, "env", "1")
	for _, q := range []string{
		`INSERT INTO sandboxes (id, environment_id, name, cpus, memory_mib, workspace_mib, docker_mib, created_at, template_id) VALUES ('a', 'env', 'api', 1, 512, 1024, 0, 10, '` + tpl.ID + `')`,
		`INSERT INTO sandboxes (id, environment_id, name, cpus, memory_mib, workspace_mib, docker_mib, created_at, generation) VALUES ('b', 'env', 'web', 1, 512, 1024, 0, 20, 2)`,
		`INSERT INTO sandboxes (id, environment_id, name, cpus, memory_mib, workspace_mib, docker_mib, created_at, kind) VALUES ('br', 'env', 'browser-x', 1, 512, 1024, 0, 15, 'browser')`,
		`INSERT INTO checkpoints (id, environment_id, sandbox_id, name, state, generation, created_at) VALUES ('cp1', 'env', 'a', 'snap', 'ready', 1, 30), ('cp2', 'env', 'a', 'pending', 'creating', 1, 31)`,
	} {
		if _, err := db.ExecContext(ctx, q); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	if err := s.migrateTo(ctx, 0); err != nil {
		t.Fatal(err)
	}

	rows, err := db.QueryContext(ctx, "SELECT sandbox_id, kind, generation, name, template_id, checkpoint_name FROM sandbox_events ORDER BY id")
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for rows.Next() {
		var id, kind, name, template, checkpoint string
		var generation int
		if err := rows.Scan(&id, &kind, &generation, &name, &template, &checkpoint); err != nil {
			t.Fatal(err)
		}
		got = append(got, fmt.Sprint(id, kind, generation, name, template, checkpoint))
	}
	rows.Close()
	want := []string{
		fmt.Sprint("a", "create", 1, "api", tpl.ID, ""),
		fmt.Sprint("b", "create", 1, "web", "", ""),
		fmt.Sprint("a", "checkpoint", 1, "api", "", "snap"),
	}
	if fmt.Sprint(got) != fmt.Sprint(want) {
		t.Fatalf("backfilled events = %v, want %v", got, want)
	}
	events, err := s.SandboxEvents(ctx, "env", "a")
	if err != nil || len(events) != 2 || events[0].Kind != EventCreate || events[1].CheckpointID != "cp1" {
		t.Fatalf("events of a = %+v, %v", events, err)
	}
	if sb, err := s.Sandbox(ctx, "env", "a"); err != nil || sb.ForkedFromID != "" || !sb.ForkedAt.IsZero() {
		t.Fatalf("sandbox after migrating = %+v, %v", sb, err)
	}
}

// Rules from before rule hygiene were made by hand or through the API, so they are manual.
func TestMigrateRuleOrigin(t *testing.T) {
	ctx := context.Background()
	db, err := sql.Open("sqlite", "file::memory:?_pragma=foreign_keys(1)")
	if err != nil {
		t.Fatal(err)
	}
	db.SetMaxOpenConns(1)
	s := &Store{db: db}
	t.Cleanup(func() { s.Close() })
	if err := s.migrateTo(ctx, 24); err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{
		`INSERT INTO environments (id, name, created_at) VALUES ('env', 'Default', 1)`,
		`INSERT INTO sandboxes (id, environment_id, name, cpus, memory_mib, workspace_mib, docker_mib, created_at) VALUES ('sb1', 'env', 'api', 1, 512, 1024, 0, 1)`,
		`INSERT INTO rules (id, environment_id, host, ports, action, created_at) VALUES ('r1', 'env', 'example.com', '443', 'allow', 1)`,
		`INSERT INTO rules (id, environment_id, sandbox_id, host, ports, action, created_at) VALUES ('r2', 'env', 'sb1', 'example.org', '', 'deny', 2)`,
	} {
		if _, err := db.ExecContext(ctx, q); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	if err := s.migrateTo(ctx, 0); err != nil {
		t.Fatal(err)
	}

	for _, id := range []string{"r1", "r2"} {
		r, err := s.Rule(ctx, "env", id)
		if err != nil || r.Origin != OriginManual {
			t.Fatalf("rule %s after migrating: %+v, %v", id, r, err)
		}
	}
	if _, err := db.ExecContext(ctx, `INSERT INTO rules (id, environment_id, host, ports, action, created_at, origin) VALUES ('r3', 'env', 'x.example', '', 'allow', 1, 'someone')`); err == nil {
		t.Error("an unknown origin was accepted")
	}
}

// Migration 026 adds the teammate settings and rebuilds teammates so a provider can be left
// out. Teammates, their sandboxes, secrets and rules must come through with their triggers.
func TestMigrateTeammateSettings(t *testing.T) {
	ctx := context.Background()
	db, err := sql.Open("sqlite", "file::memory:?_pragma=foreign_keys(1)")
	if err != nil {
		t.Fatal(err)
	}
	db.SetMaxOpenConns(1)
	s := &Store{db: db}
	t.Cleanup(func() { s.Close() })
	if err := s.migrateTo(ctx, 25); err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{
		`INSERT INTO environments (id, name, created_at) VALUES ('env', 'Work', 1), ('other', 'Other', 1)`,
		`INSERT INTO providers (id, environment_id, name, kind, created_at, updated_at) VALUES ('prov', 'env', 'Claude', 'claude_subscription', 1, 1)`,
		`INSERT INTO teammates (id, environment_id, name, role, soul, harness, provider_id, model, git_name, git_email, created_at, updated_at)
		 VALUES ('ada', 'env', 'Ada', 'reviewer', 'Be brief.', 'claude', 'prov', '', 'Ada', 'ada@example.com', 1, 1)`,
		`INSERT INTO sandboxes (id, environment_id, name, cpus, memory_mib, workspace_mib, docker_mib, created_at, teammate_id) VALUES ('sb1', 'env', 'api', 1, 512, 1024, 0, 1, 'ada')`,
		`INSERT INTO secrets (id, environment_id, teammate_id, name, value, hosts, placeholder, created_at, updated_at) VALUES ('sec', 'env', 'ada', 'TOKEN', x'00', 'api.example.com', 'ph', 1, 1)`,
		`INSERT INTO rules (id, environment_id, teammate_id, host, ports, action, created_at) VALUES ('r1', 'env', 'ada', 'example.com', '443', 'allow', 1)`,
	} {
		if _, err := db.ExecContext(ctx, q); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	if err := s.migrateTo(ctx, 0); err != nil {
		t.Fatal(err)
	}

	tm, err := s.Teammate(ctx, "env", "ada")
	if err != nil || tm.ProviderID != "prov" || tm.Soul != "Be brief." || tm.Avatar != "" || tm.ApprovalScope != "environment" || tm.ApprovalPattern != "" {
		t.Fatalf("migrated teammate %+v %v", tm, err)
	}
	if sb, err := s.Sandbox(ctx, "env", "sb1"); err != nil || sb.TeammateID != "ada" {
		t.Fatalf("sandbox %+v %v", sb, err)
	}
	if sec, err := s.SecretByID(ctx, "env", "sec"); err != nil || !slices.Equal(sec.TeammateIDs, []string{"ada"}) {
		t.Fatalf("secret %+v %v", sec, err)
	}
	if rules, err := s.Rules(ctx, "env"); err != nil || len(rules) != 1 || rules[0].TeammateID != "ada" {
		t.Fatalf("rules %+v %v", rules, err)
	}

	// The triggers still guard the new table: a sandbox can't take a teammate of another
	// environment, and an approval scope outside its list is refused.
	if _, err := db.ExecContext(ctx, `INSERT INTO sandboxes (id, environment_id, name, cpus, memory_mib, workspace_mib, docker_mib, created_at, teammate_id) VALUES ('sb2', 'other', 'x', 1, 512, 1024, 0, 1, 'ada')`); err == nil {
		t.Error("a sandbox took a teammate of another environment")
	}
	if _, err := db.ExecContext(ctx, `UPDATE teammates SET approval_scope = 'everywhere' WHERE id = 'ada'`); err == nil {
		t.Error("an unknown approval scope was stored")
	}
	// A teammate without a provider is allowed.
	if _, err := db.ExecContext(ctx, `INSERT INTO teammates (id, environment_id, name, harness, git_name, git_email, created_at, updated_at)
		VALUES ('none', 'env', 'Bob', 'claude', 'Bob', 'bob@example.com', 1, 1)`); err != nil {
		t.Fatalf("teammate without a provider: %v", err)
	}
	// An API-key provider may wait for its key, but a key of another environment is refused,
	// and a subscription never holds one.
	if _, err := db.ExecContext(ctx, `INSERT INTO providers (id, environment_id, name, kind, created_at, updated_at) VALUES ('keyless', 'env', 'Anthropic', 'anthropic_api', 1, 1)`); err != nil {
		t.Fatalf("API provider without a key: %v", err)
	}
	if _, err := db.ExecContext(ctx, `INSERT INTO secrets (id, environment_id, name, value, hosts, placeholder, created_at, updated_at) VALUES ('other-key', 'other', 'K', x'00', 'api.anthropic.com', 'ph-other', 1, 1)`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(ctx, `UPDATE providers SET secret_id = 'other-key' WHERE id = 'keyless'`); err == nil {
		t.Error("a provider took a key of another environment")
	}
	if _, err := db.ExecContext(ctx, `INSERT INTO secrets (id, environment_id, name, value, hosts, placeholder, created_at, updated_at) VALUES ('sub-key', 'env', 'S', x'00', 'x.example.com', 'ph-sub', 1, 1)`); err != nil {
		t.Fatal(err)
	}
	// Migration 033 lets a subscription hold its login's key (docs/teammates.md).
	if _, err := db.ExecContext(ctx, `UPDATE providers SET secret_id = 'sub-key' WHERE id = 'prov'`); err != nil {
		t.Errorf("a subscription login could not keep its key: %v", err)
	}
}

// Migration 029 accepts the context_dependent verdict and keeps the verdicts cached before it.
func TestMigrateMemoryConsolidation(t *testing.T) {
	ctx := context.Background()
	db, err := sql.Open("sqlite", "file::memory:?_pragma=foreign_keys(1)")
	if err != nil {
		t.Fatal(err)
	}
	db.SetMaxOpenConns(1)
	s := &Store{db: db}
	t.Cleanup(func() { s.Close() })
	if err := s.migrateTo(ctx, 26); err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{
		`INSERT INTO environments (id, name, created_at) VALUES ('env', 'Default', 1)`,
		`INSERT INTO memory_judgments (environment_id, pair_hash, model, prompt_version, verdict, reason, created_at)
		 VALUES ('env', 'h1', 'm', 1, 'contradiction', 'why', 1)`,
	} {
		if _, err := db.ExecContext(ctx, q); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.migrateTo(ctx, 0); err != nil {
		t.Fatal(err)
	}
	var verdict, contextA string
	if err := db.QueryRowContext(ctx, "SELECT verdict, context_a FROM memory_judgments WHERE pair_hash = 'h1'").Scan(&verdict, &contextA); err != nil || verdict != "contradiction" || contextA != "" {
		t.Fatalf("cached verdict %q %q: %v", verdict, contextA, err)
	}
	if _, err := db.ExecContext(ctx, `INSERT INTO memory_judgments (environment_id, pair_hash, model, prompt_version, verdict, reason, context_a, created_at)
		VALUES ('env', 'h2', 'm', 2, 'context_dependent', '', 'renart', 1)`); err != nil {
		t.Fatalf("context verdict refused: %v", err)
	}
	if _, err := db.ExecContext(ctx, `INSERT INTO memory_judgments (environment_id, pair_hash, model, prompt_version, verdict, reason, created_at)
		VALUES ('env', 'h3', 'm', 2, 'bogus', '', 1)`); err == nil {
		t.Fatal("unknown verdict accepted")
	}
}

// Migration 030 makes existing environments locked, which is what Studio did before levels, and
// new ones guarded. Existing approvals are not reverted.
func TestMigrateSecurityLevels(t *testing.T) {
	ctx := context.Background()
	db, err := sql.Open("sqlite", "file::memory:?_pragma=foreign_keys(1)")
	if err != nil {
		t.Fatal(err)
	}
	db.SetMaxOpenConns(1)
	s := &Store{db: db}
	t.Cleanup(func() { s.Close() })
	if err := s.migrateTo(ctx, 29); err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(ctx, `INSERT INTO environments (id, name, created_at) VALUES ('env', 'Default', 1)`); err != nil {
		t.Fatal(err)
	}
	if err := s.migrateTo(ctx, 0); err != nil {
		t.Fatal(err)
	}
	var level, off string
	if err := db.QueryRowContext(ctx, "SELECT security_level, curated_off FROM environments WHERE id = 'env'").Scan(&level, &off); err != nil || level != LevelLocked || off != "[]" {
		t.Fatalf("existing environment: level %q, curated %q: %v", level, off, err)
	}
	if _, err := db.ExecContext(ctx, `INSERT INTO environments (id, name, created_at) VALUES ('new', 'New', 1)`); err != nil {
		t.Fatal(err)
	}
	if err := db.QueryRowContext(ctx, "SELECT security_level FROM environments WHERE id = 'new'").Scan(&level); err != nil || level != LevelGuarded {
		t.Fatalf("new environment: level %q: %v", level, err)
	}
	if _, err := db.ExecContext(ctx, `UPDATE environments SET security_level = 'paranoid' WHERE id = 'env'`); err == nil {
		t.Error("an unknown level accepted")
	}
}

// Migration 031 accepts the gitlab forge kind and keeps every forge's columns.
func TestMigrateGitLabForgeKind(t *testing.T) {
	ctx := context.Background()
	db, err := sql.Open("sqlite", "file::memory:?_pragma=foreign_keys(1)")
	if err != nil {
		t.Fatal(err)
	}
	db.SetMaxOpenConns(1)
	s := &Store{db: db}
	t.Cleanup(func() { s.Close() })
	if err := s.migrateTo(ctx, 30); err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{
		`INSERT INTO environments (id, name, created_at) VALUES ('env', 'Default', 1)`,
		`INSERT INTO secrets (id, environment_id, name, value, hosts, placeholder, created_at, updated_at, studio_only) VALUES ('sec', 'env', 'FORGE', x'00', '', 'ph', 1, 1, 1), ('sec2', 'env', 'GL', x'00', '', 'ph2', 1, 1, 1)`,
		`INSERT INTO forges (id, environment_id, name, kind, base_url, secret_id, agent_slow_at, agent_hint_dismissed, created_at, updated_at)
		 VALUES ('fg', 'env', 'gh', 'github', 'https://github.com', 'sec', 5, 1, 1, 1)`,
	} {
		if _, err := db.ExecContext(ctx, q); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.migrateTo(ctx, 0); err != nil {
		t.Fatal(err)
	}
	var slow int64
	var dismissed bool
	if err := db.QueryRowContext(ctx, "SELECT agent_slow_at, agent_hint_dismissed FROM forges WHERE id = 'fg'").Scan(&slow, &dismissed); err != nil || slow != 5 || !dismissed {
		t.Fatalf("forge after the rebuild: %d %v: %v", slow, dismissed, err)
	}
	if _, err := db.ExecContext(ctx, `INSERT INTO forges (id, environment_id, name, kind, base_url, secret_id, created_at, updated_at)
		VALUES ('gl', 'env', 'gl', 'gitlab', 'https://gitlab.com', 'sec2', 1, 1)`); err != nil {
		t.Fatalf("gitlab kind refused: %v", err)
	}
	if _, err := db.ExecContext(ctx, `INSERT INTO forges (id, environment_id, name, kind, base_url, secret_id, created_at, updated_at)
		VALUES ('bad', 'env', 'bad', 'gitea', 'https://gitea.example.com', NULL, 1, 1)`); err == nil {
		t.Fatal("an unknown forge kind was accepted")
	}
}

// Migration 033 widens the kinds of sandboxes to the system VMs of subscription logins. The
// sandboxes table is rebuilt, so its rows, indexes and owner triggers must come through.
func TestMigrateSystemSandboxKinds(t *testing.T) {
	ctx := context.Background()
	db, err := sql.Open("sqlite", "file::memory:?_pragma=foreign_keys(1)")
	if err != nil {
		t.Fatal(err)
	}
	db.SetMaxOpenConns(1)
	s := &Store{db: db}
	t.Cleanup(func() { s.Close() })
	names, err := fs.Glob(migrations, "migrations/*.sql")
	if err != nil {
		t.Fatal(err)
	}
	sort.Strings(names)
	// The file's version is its position in the sorted list, so the migrations before it are
	// that many.
	before := slices.Index(names, "migrations/033_system_sandboxes.sql")
	if before < 0 {
		t.Fatal("migration 033 is missing")
	}
	if err := s.migrateTo(ctx, before); err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{
		`INSERT INTO environments (id, name, created_at) VALUES ('env', 'Work', 1)`,
		`INSERT INTO providers (id, environment_id, name, kind, created_at, updated_at) VALUES ('prov', 'env', 'Claude', 'claude_subscription', 1, 1)`,
		`INSERT INTO teammates (id, environment_id, name, role, soul, harness, provider_id, model, git_name, git_email, created_at, updated_at)
		 VALUES ('ada', 'env', 'Ada', '', '', 'claude', 'prov', '', 'Ada', 'ada@example.com', 1, 1)`,
		`INSERT INTO sandboxes (id, environment_id, name, cpus, memory_mib, workspace_mib, docker_mib, created_at) VALUES ('sb1', 'env', 'api', 1, 512, 1024, 0, 1)`,
		`INSERT INTO sandboxes (id, environment_id, name, cpus, memory_mib, workspace_mib, docker_mib, created_at, teammate_id, kind) VALUES ('br', 'env', 'browser-ada', 1, 512, 1024, 0, 1, 'ada', 'browser')`,
	} {
		if _, err := db.ExecContext(ctx, q); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	if err := s.migrateTo(ctx, 0); err != nil {
		t.Fatal(err)
	}

	if sb, err := s.Sandbox(ctx, "env", "sb1"); err != nil || sb.Kind != "" || sb.Name != "api" {
		t.Fatalf("ordinary sandbox after the rebuild: %+v, %v", sb, err)
	}
	if sb, err := s.BrowserSandbox(ctx, "env", "ada"); err != nil || sb.ID != "br" {
		t.Fatalf("browser sandbox after the rebuild: %+v, %v", sb, err)
	}
	if _, err := db.ExecContext(ctx, `INSERT INTO sandboxes (id, environment_id, name, cpus, memory_mib, workspace_mib, docker_mib, created_at, kind) VALUES ('sys', 'env', 'login-p', 1, 512, 1024, 0, 1, 'codex-login')`); err != nil {
		t.Fatalf("a system sandbox was refused: %v", err)
	}
	if _, err := db.ExecContext(ctx, `INSERT INTO sandboxes (id, environment_id, name, cpus, memory_mib, workspace_mib, docker_mib, created_at, kind) VALUES ('bad', 'env', 'x', 1, 512, 1024, 0, 1, 'other')`); err == nil {
		t.Fatal("an unknown sandbox kind was accepted")
	}
	// A subscription provider can hold its login's secret now; the OpenAI-compatible rule still holds.
	for _, q := range []string{
		`INSERT INTO secrets (id, environment_id, name, value, hosts, placeholder, note, created_at, updated_at) VALUES ('tok', 'env', 'PROVIDER_MAX_KEY', x'00', 'api.anthropic.com', 'studio-tok', '', 1, 1)`,
		`INSERT INTO providers (id, environment_id, name, kind, secret_id, created_at, updated_at) VALUES ('max', 'env', 'Max', 'claude_subscription', 'tok', 1, 1)`,
	} {
		if _, err := db.ExecContext(ctx, q); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	if _, err := db.ExecContext(ctx, `INSERT INTO providers (id, environment_id, name, kind, created_at, updated_at) VALUES ('compat', 'env', 'Local', 'openai_compatible', 1, 1)`); err == nil {
		t.Fatal("an OpenAI-compatible provider without a base URL was accepted")
	}
	if prov, err := s.Provider(ctx, "env", "max"); err != nil || prov.SecretID != "tok" {
		t.Fatalf("the subscription provider after the rebuild: %+v, %v", prov, err)
	}
	// The owner triggers still hold: a teammate of another environment is refused.
	if _, err := db.ExecContext(ctx, `INSERT INTO environments (id, name, created_at) VALUES ('other', 'Other', 1)`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(ctx, `INSERT INTO sandboxes (id, environment_id, name, cpus, memory_mib, workspace_mib, docker_mib, created_at, teammate_id) VALUES ('cross', 'other', 'x', 1, 512, 1024, 0, 1, 'ada')`); err == nil {
		t.Fatal("a sandbox took a teammate of another environment")
	}
}

// Migration 042 gives teammates that kept the earlier default soul the new one, and leaves an
// edited soul alone. The teammates package checks that the new one is its default.
func TestMigrateDefaultSoul(t *testing.T) {
	ctx := context.Background()
	db, err := sql.Open("sqlite", "file::memory:?_pragma=foreign_keys(1)")
	if err != nil {
		t.Fatal(err)
	}
	db.SetMaxOpenConns(1)
	s := &Store{db: db}
	t.Cleanup(func() { s.Close() })
	if err := s.migrateTo(ctx, 41); err != nil {
		t.Fatal(err)
	}
	const old = "Curious, careful and direct. Says what it knows and what it doesn't, explains decisions briefly, prefers small verified steps, and asks before anything risky or hard to undo."
	for _, q := range []string{
		`INSERT INTO environments (id, name, created_at) VALUES ('env', 'Work', 1)`,
		`INSERT INTO teammates (id, environment_id, name, role, soul, harness, model, git_name, git_email, created_at, updated_at)
		 VALUES ('iris', 'env', 'Iris', '', '` + strings.ReplaceAll(old, "'", "''") + `', 'claude', '', 'Iris', 'iris@agents.invalid', 1, 1),
		        ('ada', 'env', 'Ada', '', '` + strings.ReplaceAll(old, "'", "''") + ` Be brief.', 'claude', '', 'Ada', 'ada@example.com', 1, 1)`,
	} {
		if _, err := db.ExecContext(ctx, q); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	if err := s.migrateTo(ctx, 0); err != nil {
		t.Fatal(err)
	}
	if tm, err := s.Teammate(ctx, "env", "iris"); err != nil || !strings.HasPrefix(tm.Soul, "Curious, careful and direct.") || !strings.Contains(tm.Soul, "Works on its own in its sandbox") {
		t.Errorf("default soul after migrating: %q, %v", tm.Soul, err)
	}
	if tm, err := s.Teammate(ctx, "env", "ada"); err != nil || tm.Soul != old+" Be brief." {
		t.Errorf("edited soul after migrating: %q, %v", tm.Soul, err)
	}
}

// Migration 045 corrects the default OpenAI model's ID, and leaves other models alone.
func TestMigrateOpenAIModelID(t *testing.T) {
	ctx := context.Background()
	db, err := sql.Open("sqlite", "file::memory:?_pragma=foreign_keys(1)")
	if err != nil {
		t.Fatal(err)
	}
	db.SetMaxOpenConns(1)
	s := &Store{db: db}
	t.Cleanup(func() { s.Close() })
	if err := s.migrateTo(ctx, 44); err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{
		`INSERT INTO environments (id, name, created_at) VALUES ('env', 'Work', 1)`,
		`INSERT INTO teammates (id, environment_id, name, role, soul, harness, model, git_name, git_email, created_at, updated_at)
		 VALUES ('iris', 'env', 'Iris', '', '', 'codex', 'gpt-sol-6.1', 'Iris', 'iris@agents.invalid', 1, 1),
		        ('ada', 'env', 'Ada', '', '', 'codex', 'gpt-6-sol', 'Ada', 'ada@agents.invalid', 1, 1)`,
	} {
		if _, err := db.ExecContext(ctx, q); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	if err := s.migrateTo(ctx, 0); err != nil {
		t.Fatal(err)
	}
	for id, want := range map[string]string{"iris": "gpt-6.1-sol", "ada": "gpt-6-sol"} {
		if tm, err := s.Teammate(ctx, "env", id); err != nil || tm.Model != want {
			t.Errorf("%s's model after migrating: %q, %v; want %q", id, tm.Model, err, want)
		}
	}
}

// Migration 050 gives template sandboxes and pending rebases their template's base, and lets
// a rebase go onto the default image, which has no template.
func TestMigrateBaseImages(t *testing.T) {
	ctx := context.Background()
	db, err := sql.Open("sqlite", "file::memory:?_pragma=foreign_keys(1)")
	if err != nil {
		t.Fatal(err)
	}
	db.SetMaxOpenConns(1)
	s := &Store{db: db}
	t.Cleanup(func() { s.Close() })
	if err := s.migrateTo(ctx, 49); err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{
		`INSERT INTO environments (id, name, created_at) VALUES ('env', 'Work', 1)`,
		`INSERT INTO templates (id, environment_id, cache_key, spec, base_ref, base_digest, platform, exporter_version, state, created_at)
		 VALUES ('tpl', 'env', 'key', '{}', 'ghcr.io/x/base@sha256:old', 'sha256:old', 'linux/amd64', 2, 'ready', 1)`,
		`INSERT INTO sandboxes (id, environment_id, name, cpus, memory_mib, workspace_mib, docker_mib, created_at) VALUES ('plain', 'env', 'api', 1, 512, 1024, 0, 1)`,
		`INSERT INTO sandboxes (id, environment_id, name, cpus, memory_mib, workspace_mib, docker_mib, created_at, template_id) VALUES ('node', 'env', 'web', 1, 512, 1024, 0, 1, 'tpl')`,
		`INSERT INTO rebases (sandbox_id, environment_id, template_id, from_generation, to_generation, cpus, memory_mib, max_memory_mib, workspace_mib, docker_mib)
		 VALUES ('plain', 'env', 'tpl', 1, 2, 1, 512, 512, 1024, 0)`,
	} {
		if _, err := db.ExecContext(ctx, q); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	if err := s.migrateTo(ctx, 0); err != nil {
		t.Fatal(err)
	}
	for id, want := range map[string]string{"plain": "", "node": "ghcr.io/x/base@sha256:old"} {
		if sb, err := s.Sandbox(ctx, "env", id); err != nil || sb.BaseImage != want {
			t.Errorf("%s's base after migrating: %q, %v; want %q", id, sb.BaseImage, err, want)
		}
	}
	ops, err := s.Rebases(ctx)
	if err != nil || len(ops) != 1 || ops[0].TemplateID != "tpl" || ops[0].BaseImage != "ghcr.io/x/base@sha256:old" {
		t.Fatalf("rebases after migrating: %+v, %v", ops, err)
	}
	if _, err := db.ExecContext(ctx, `UPDATE templates SET state = 'deleting' WHERE id = 'tpl'`); err == nil {
		t.Fatal("a template a rebase names was marked deleting")
	}
	if _, err := db.ExecContext(ctx, `DELETE FROM rebases`); err != nil {
		t.Fatal(err)
	}
	op, err := s.BeginRebase(ctx, RebaseOperation{SandboxID: "plain", EnvironmentID: "env", CPUs: 1, MemoryMiB: 512, MaxMemoryMiB: 512, WorkspaceMiB: 1024,
		BaseImage: "ghcr.io/x/base@sha256:new", BaseVersion: "v0.8.1"})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.CommitRebase(ctx, op); err != nil {
		t.Fatal(err)
	}
	if sb, err := s.Sandbox(ctx, "env", "plain"); err != nil || sb.TemplateID != "" || sb.BaseImage != "ghcr.io/x/base@sha256:new" || sb.BaseVersion != "v0.8.1" || sb.Generation != 2 {
		t.Fatalf("after a rebase onto the default image: %+v, %v", sb, err)
	}
}

// Sandboxes that had a home disk before its size was recorded get the 4 GiB they had: those
// without a template and those of a template with a home skeleton. A legacy template's and a
// browser's have none.
func TestMigrateHomeSize(t *testing.T) {
	ctx := context.Background()
	db, err := sql.Open("sqlite", "file::memory:?_pragma=foreign_keys(1)")
	if err != nil {
		t.Fatal(err)
	}
	db.SetMaxOpenConns(1)
	s := &Store{db: db}
	t.Cleanup(func() { s.Close() })
	if err := s.migrateTo(ctx, 53); err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{
		`INSERT INTO environments (id, name, created_at) VALUES ('env', 'Work', 1)`,
		`INSERT INTO templates (id, environment_id, cache_key, spec, base_ref, base_digest, platform, exporter_version, state, created_at)
		 VALUES ('current', 'env', 'k2', '{}', 'base', 'sha256:a', 'linux/amd64', '2', 'ready', 1),
		        ('legacy', 'env', 'k1', '{}', 'base', 'sha256:a', 'linux/amd64', '1', 'ready', 1)`,
		`INSERT INTO sandboxes (id, environment_id, name, cpus, memory_mib, workspace_mib, docker_mib, created_at) VALUES ('plain', 'env', 'plain', 1, 512, 1024, 1024, 1)`,
		`INSERT INTO sandboxes (id, environment_id, name, cpus, memory_mib, workspace_mib, docker_mib, created_at, template_id) VALUES ('new', 'env', 'new', 1, 512, 1024, 1024, 1, 'current')`,
		`INSERT INTO sandboxes (id, environment_id, name, cpus, memory_mib, workspace_mib, docker_mib, created_at, template_id) VALUES ('old', 'env', 'old', 1, 512, 1024, 1024, 1, 'legacy')`,
		`INSERT INTO sandboxes (id, environment_id, name, cpus, memory_mib, workspace_mib, docker_mib, created_at, kind) VALUES ('browser', 'env', 'browser', 1, 512, 1024, 256, 1, 'browser')`,
		`INSERT INTO rebases (sandbox_id, environment_id, template_id, from_generation, to_generation, cpus, memory_mib, max_memory_mib, workspace_mib, docker_mib)
		 VALUES ('new', 'env', 'current', 1, 2, 1, 512, 512, 1024, 1024)`,
	} {
		if _, err := db.ExecContext(ctx, q); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	if err := s.migrateTo(ctx, 0); err != nil {
		t.Fatal(err)
	}
	for id, want := range map[string]int{"plain": 4096, "new": 4096, "old": 0, "browser": 0} {
		var got int
		if err := db.QueryRowContext(ctx, "SELECT home_mib FROM sandboxes WHERE id = ?", id).Scan(&got); err != nil || got != want {
			t.Errorf("%s's home after migrating: %d, %v; want %d", id, got, err, want)
		}
	}
	ops, err := s.Rebases(ctx)
	if err != nil || len(ops) != 1 || ops[0].HomeMiB != 4096 {
		t.Fatalf("rebases after migrating: %+v, %v", ops, err)
	}
	if sb, err := s.Sandbox(ctx, "env", "plain"); err != nil || sb.HomeMiB != 4096 {
		t.Fatalf("plain: %+v, %v", sb, err)
	}
}

// Sessions that watchers recorded several times at once keep one copy each; a copy opened
// later while one was open closes as it opened, and open sessions are unique from then on.
func TestMigrateSessionSpansUnique(t *testing.T) {
	ctx := context.Background()
	db, err := sql.Open("sqlite", "file::memory:?_pragma=foreign_keys(1)")
	if err != nil {
		t.Fatal(err)
	}
	db.SetMaxOpenConns(1)
	s := &Store{db: db}
	t.Cleanup(func() { s.Close() })
	if err := s.migrateTo(ctx, 58); err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{
		`INSERT INTO environments (id, name, created_at) VALUES ('env', 'Default', 1)`,
		`INSERT INTO session_spans (id, environment_id, sandbox_id, kind, key, opened_at, closed_at) VALUES
			('a1', 'env', 'sb', 'terminal', 'main@1', 100, NULL),
			('a2', 'env', 'sb', 'terminal', 'main@1', 100, NULL),
			('a3', 'env', 'sb', 'terminal', 'main@1', 100, NULL),
			('b1', 'env', 'sb', 'terminal', 'dev@2', 200, 300),
			('b2', 'env', 'sb', 'terminal', 'dev@2', 200, 300),
			('c1', 'env', 'sb', 'preview', '8080', 100, NULL),
			('c2', 'env', 'sb', 'preview', '8080', 150, NULL),
			('d1', 'env', 'other', 'terminal', 'main@1', 100, NULL)`,
	} {
		if _, err := db.ExecContext(ctx, q); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	if err := s.migrateTo(ctx, 0); err != nil {
		t.Fatal(err)
	}
	rows, err := db.QueryContext(ctx, "SELECT id, coalesce(closed_at, 0) FROM session_spans ORDER BY id")
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	got := map[string]int64{}
	for rows.Next() {
		var id string
		var closed int64
		if err := rows.Scan(&id, &closed); err != nil {
			t.Fatal(err)
		}
		got[id] = closed
	}
	want := map[string]int64{"a1": 0, "b1": 300, "c1": 0, "c2": 150, "d1": 0}
	if fmt.Sprint(got) != fmt.Sprint(want) {
		t.Fatalf("spans %v, want %v", got, want)
	}
	if _, err := db.ExecContext(ctx, `INSERT INTO session_spans (id, environment_id, sandbox_id, kind, key, opened_at) VALUES ('a4', 'env', 'sb', 'terminal', 'main@1', 400)`); err == nil {
		t.Error("a second open copy was accepted")
	}
}

// Secrets of a teammate move to secret_teammates with their browser logins, and the other
// scopes, the provider keys and the triggers naming secrets stay as they were.
func TestMigrateSecretTeammates(t *testing.T) {
	ctx := context.Background()
	db, err := sql.Open("sqlite", "file::memory:?_pragma=foreign_keys(1)")
	if err != nil {
		t.Fatal(err)
	}
	db.SetMaxOpenConns(1)
	s := &Store{db: db}
	t.Cleanup(func() { s.Close() })
	if err := s.migrateTo(ctx, 71); err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{
		`INSERT INTO environments (id, name, created_at) VALUES ('env', 'Work', 1)`,
		`INSERT INTO secrets (id, environment_id, name, value, hosts, placeholder, created_at, updated_at) VALUES ('key', 'env', 'PROVIDER_A_KEY', x'01', 'api.anthropic.com', 'studio-key', 1, 1)`,
		`INSERT INTO providers (id, environment_id, name, kind, secret_id, created_at, updated_at) VALUES ('prov', 'env', 'A', 'anthropic_api', 'key', 1, 1)`,
		`INSERT INTO teammates (id, environment_id, name, role, soul, harness, model, git_name, git_email, created_at, updated_at, provider_id)
		 VALUES ('ada', 'env', 'Ada', '', '', 'claude', '', 'Ada', 'ada@agents.invalid', 1, 1, 'prov')`,
		`INSERT INTO sandboxes (id, environment_id, name, cpus, memory_mib, workspace_mib, docker_mib, created_at) VALUES ('sb', 'env', 'sb', 1, 512, 1024, 1024, 1)`,
		`INSERT INTO secrets (id, environment_id, teammate_id, name, value, hosts, placeholder, created_at, updated_at) VALUES ('tm', 'env', 'ada', 'TOKEN', x'02', 'a.com', 'studio-tm', 1, 1)`,
		`INSERT INTO secrets (id, environment_id, teammate_id, name, value, hosts, placeholder, created_at, updated_at, browser_only, username, agent_may_use) VALUES ('login', 'env', 'ada', 'SHOP', x'03', 'shop.test', 'studio-login', 1, 1, 1, 'ada', 1)`,
		`INSERT INTO secrets (id, environment_id, sandbox_id, name, value, hosts, placeholder, created_at, updated_at) VALUES ('box', 'env', 'sb', 'TOKEN', x'04', 'a.com', 'studio-box', 1, 1)`,
		`INSERT INTO secrets (id, environment_id, name, value, hosts, placeholder, created_at, updated_at, kind, fields) VALUES ('aws', 'env', 'AWS', x'05', 'aws.amazon.com', 'studio-aws', 1, 1, 'aws', '{"accessKeyId":"AKIA"}')`,
	} {
		if _, err := db.ExecContext(ctx, q); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	if err := s.migrateTo(ctx, 0); err != nil {
		t.Fatal(err)
	}
	got := map[string]Secret{}
	list, err := s.Secrets(ctx, "env")
	if err != nil || len(list) != 5 {
		t.Fatalf("secrets: %+v %v", list, err)
	}
	for _, sec := range list {
		got[sec.ID] = sec
	}
	if tm := got["tm"]; !slices.Equal(tm.TeammateIDs, []string{"ada"}) || string(tm.Sealed) != "\x02" || tm.Placeholder != "studio-tm" {
		t.Fatalf("teammate secret: %+v", tm)
	}
	if l := got["login"]; !slices.Equal(l.TeammateIDs, []string{"ada"}) || !l.BrowserOnly || l.Username != "ada" || !l.AgentMayUse {
		t.Fatalf("browser login: %+v", l)
	}
	if b := got["box"]; b.SandboxID != "sb" || b.ForTeammates() {
		t.Fatalf("sandbox secret: %+v", b)
	}
	if a := got["aws"]; a.Kind != "aws" || a.Fields["accessKeyId"] != "AKIA" || a.ForTeammates() {
		t.Fatalf("aws secret: %+v", a)
	}
	if p, err := s.SecretProvider(ctx, "env", "key"); err != nil || p != "A" {
		t.Fatalf("provider of the key: %q %v", p, err)
	}
	if _, err := db.ExecContext(ctx, `INSERT INTO forges (id, environment_id, name, kind, base_url, secret_id, created_at, updated_at) VALUES ('fg', 'env', 'gh', 'github', 'https://github.com', 'key', 1, 1)`); err == nil {
		t.Fatal("a forge took a secret that isn't studio-only")
	}
	if err := s.DeleteTeammate(ctx, "env", "ada"); err != nil {
		t.Fatal(err)
	}
	if list, _ := s.Secrets(ctx, "env"); len(list) != 3 {
		t.Fatalf("after ada: %+v", list)
	}
}

// Migration 107 rebuilds task_runs so a run may be queued: the runs come through, and the
// trigger that logs a pinned schedule's end still does.
func TestMigrateTaskThreads(t *testing.T) {
	ctx := context.Background()
	db, err := sql.Open("sqlite", "file::memory:?_pragma=foreign_keys(1)")
	if err != nil {
		t.Fatal(err)
	}
	db.SetMaxOpenConns(1)
	s := &Store{db: db}
	t.Cleanup(func() { s.Close() })
	if err := s.migrateTo(ctx, 106); err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{
		`INSERT INTO environments (id, name, created_at) VALUES ('env', 'Work', 1)`,
		`INSERT INTO teammates (id, environment_id, name, role, soul, harness, model, git_name, git_email, created_at, updated_at)
		 VALUES ('ada', 'env', 'Ada', '', '', 'claude', '', 'Ada', 'ada@agents.invalid', 1, 1)`,
		`INSERT INTO sandboxes (id, environment_id, name, cpus, memory_mib, workspace_mib, docker_mib, created_at, teammate_id) VALUES ('sb', 'env', 'sb', 1, 512, 1024, 1024, 1, 'ada')`,
		`INSERT INTO teammate_tasks (id, environment_id, teammate_id, title, created_at, updated_at, schedule, sandbox_id, schedule_by)
		 VALUES ('task', 'env', 'ada', 'Inbox', 1, 1, '{"repeat":"days","days":["mon"],"time":"09:00"}', 'sb', 'teammate')`,
		`INSERT INTO task_runs (id, environment_id, teammate_id, task_id, due_at, at, outcome, reason, quiet) VALUES ('r1', 'env', 'ada', 'task', 5, 6, 'started', '', 1)`,
	} {
		if _, err := db.ExecContext(ctx, q); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	if err := s.migrateTo(ctx, 0); err != nil {
		t.Fatal(err)
	}
	runs, err := s.TaskRuns(ctx, "env", "task", 10)
	if err != nil || len(runs) != 1 || runs[0].ID != "r1" || runs[0].Outcome != RunStarted || !runs[0].Quiet || runs[0].TurnSeq != 0 {
		t.Fatalf("runs: %+v %v", runs, err)
	}
	if _, err := db.ExecContext(ctx, `INSERT INTO task_runs (id, environment_id, teammate_id, task_id, at, outcome) VALUES ('r2', 'env', 'ada', 'task', 7, 'queued')`); err != nil {
		t.Fatalf("a queued run: %v", err)
	}
	if _, err := db.ExecContext(ctx, `UPDATE teammate_tasks SET sandbox_id = NULL WHERE id = 'task'`); err != nil {
		t.Fatal(err)
	}
	if runs, _ = s.TaskRuns(ctx, "env", "task", 10); len(runs) != 3 || runs[0].Outcome != RunSkipped {
		t.Fatalf("the pinned schedule's end: %+v", runs)
	}
}

// Migration 111 lets check-ins continue a thread: an existing teammate's check-ins continue
// one (thread same) and aren't quiet, its logged check-ins come through, and a check-in may be
// queued.
func TestMigrateCheckInThreads(t *testing.T) {
	ctx := context.Background()
	db, err := sql.Open("sqlite", "file::memory:?_pragma=foreign_keys(1)")
	if err != nil {
		t.Fatal(err)
	}
	db.SetMaxOpenConns(1)
	s := &Store{db: db}
	t.Cleanup(func() { s.Close() })
	if err := s.migrateTo(ctx, 109); err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{
		`INSERT INTO environments (id, name, created_at) VALUES ('env', 'Work', 1)`,
		`INSERT INTO teammates (id, environment_id, name, role, soul, harness, model, git_name, git_email, created_at, updated_at, heartbeat_every, heartbeat_from, heartbeat_to)
		 VALUES ('ada', 'env', 'Ada', '', '', 'claude', '', 'Ada', 'ada@agents.invalid', 1, 1, 4, 9, 18)`,
		`INSERT INTO teammate_heartbeats (id, environment_id, teammate_id, at, outcome, reason) VALUES ('b1', 'env', 'ada', 5, 'skipped', 'no sandbox')`,
	} {
		if _, err := db.ExecContext(ctx, q); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	if err := s.migrateTo(ctx, 0); err != nil {
		t.Fatal(err)
	}
	tm, err := s.Teammate(ctx, "env", "ada")
	if err != nil || tm.Heartbeat == nil || tm.Heartbeat.NewThreads() || tm.Heartbeat.Quiet || tm.HeartbeatChatID != "" {
		t.Fatalf("teammate: %+v %v", tm.Heartbeat, err)
	}
	beats, err := s.Beats(ctx, "env", "ada", 10)
	if err != nil || len(beats) != 1 || beats[0].ID != "b1" || beats[0].Reason != "no sandbox" || beats[0].Quiet || beats[0].TurnSeq != 0 {
		t.Fatalf("beats: %+v %v", beats, err)
	}
	if err := s.RecordBeat(ctx, Beat{ID: "b2", EnvironmentID: "env", TeammateID: "ada", At: time.Unix(7, 0), Outcome: BeatQueued}); err != nil {
		t.Fatalf("a queued check-in: %v", err)
	}
	if runs, err := s.QueuedRuns(ctx); err != nil || len(runs) != 1 || runs[0].ID != "b2" {
		t.Fatalf("queued: %+v %v", runs, err)
	}
}

// Migration 112 marks a task's thread a routine's thread: the chat run_chat_id names, not a
// run's chat of its own.
func TestMigrateTaskThreadTitles(t *testing.T) {
	ctx := context.Background()
	db, err := sql.Open("sqlite", "file::memory:?_pragma=foreign_keys(1)")
	if err != nil {
		t.Fatal(err)
	}
	db.SetMaxOpenConns(1)
	s := &Store{db: db}
	t.Cleanup(func() { s.Close() })
	if err := s.migrateTo(ctx, 111); err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{
		`INSERT INTO environments (id, name, created_at) VALUES ('env', 'Work', 1)`,
		`INSERT INTO teammates (id, environment_id, name, role, soul, harness, model, git_name, git_email, created_at, updated_at)
		 VALUES ('ada', 'env', 'Ada', '', '', 'claude', '', 'Ada', 'ada@agents.invalid', 1, 1)`,
		`INSERT INTO sandboxes (id, environment_id, name, cpus, memory_mib, workspace_mib, docker_mib, created_at, teammate_id) VALUES ('sb', 'env', 'sb', 1, 512, 1024, 1024, 1, 'ada')`,
		`INSERT INTO chats (id, environment_id, sandbox_id, teammate_id, harness, title, state, rev, created_at, updated_at, task_id) VALUES ('thread', 'env', 'sb', 'ada', 'claude', 'Inbox', 'idle', 1, 1, 1, 'task')`,
		`INSERT INTO chats (id, environment_id, sandbox_id, teammate_id, harness, title, state, rev, created_at, updated_at, task_id) VALUES ('own', 'env', 'sb', 'ada', 'claude', 'Inbox · Mon 09:00', 'idle', 1, 1, 1, 'task')`,
		`INSERT INTO teammate_tasks (id, environment_id, teammate_id, title, created_at, updated_at, schedule, sandbox_id, schedule_by, run_chat_id)
		 VALUES ('task', 'env', 'ada', 'Inbox', 1, 1, '{"repeat":"days","days":["mon"],"time":"09:00"}', 'sb', 'user', 'thread')`,
	} {
		if _, err := db.ExecContext(ctx, q); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	if err := s.migrateTo(ctx, 0); err != nil {
		t.Fatal(err)
	}
	for id, want := range map[string]bool{"thread": true, "own": false} {
		c, err := s.Chat(ctx, "env", id)
		if err != nil || c.RoutineThread() != want || c.Title != map[string]string{"thread": "Inbox", "own": "Inbox · Mon 09:00"}[id] {
			t.Errorf("%s: %+v %v", id, c, err)
		}
	}
}

// Teammates keep what they run on as their default, their chats stay on it, and what each used of
// its subscription's week is kept.
func TestMigrateTeammateHarnesses(t *testing.T) {
	ctx := context.Background()
	db, err := sql.Open("sqlite", "file::memory:?_pragma=foreign_keys(1)")
	if err != nil {
		t.Fatal(err)
	}
	db.SetMaxOpenConns(1)
	s := &Store{db: db}
	t.Cleanup(func() { s.Close() })
	if err := s.migrateTo(ctx, 138); err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{
		`INSERT INTO environments (id, name, created_at) VALUES ('env', 'Work', 1)`,
		`INSERT INTO providers (id, environment_id, name, kind, created_at, updated_at) VALUES ('sub', 'env', 'Sub', 'chatgpt_subscription', 1, 1), ('api', 'env', 'API', 'anthropic_api', 1, 1)`,
		`INSERT INTO teammates (id, environment_id, name, role, soul, harness, model, provider_id, git_name, git_email, created_at, updated_at)
		 VALUES ('ada', 'env', 'Ada', '', '', 'codex', 'm', 'sub', 'Ada', 'ada@agents.invalid', 1, 1)`,
		`INSERT INTO teammate_weeks (teammate_id, provider_id, resets_at, used) VALUES ('ada', 'sub', 9, 12.5)`,
		`INSERT INTO sandboxes (id, environment_id, name, cpus, memory_mib, workspace_mib, docker_mib, created_at, teammate_id) VALUES ('sb', 'env', 'sb', 1, 512, 1024, 1024, 1, 'ada')`,
		`INSERT INTO chats (id, environment_id, sandbox_id, teammate_id, harness, title, state, rev, created_at, updated_at) VALUES ('old', 'env', 'sb', 'ada', 'claude', 'Before', 'idle', 1, 1, 1)`,
	} {
		if _, err := db.ExecContext(ctx, q); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	if err := s.migrateTo(ctx, 0); err != nil {
		t.Fatal(err)
	}
	ada, err := s.Teammate(ctx, "env", "ada")
	if err != nil || ada.Harness != "codex" || ada.ProviderID != "sub" || ada.Model != "m" || ada.Harnesses == nil || len(ada.Harnesses) != 0 {
		t.Fatalf("teammate %+v, %v", ada, err)
	}
	c, err := s.Chat(ctx, "env", "old")
	if err != nil || c.Harness != "claude" || c.HarnessID != "" {
		t.Fatalf("chat %+v, %v", c, err)
	}
	if _, ok := ada.ForChat(c); ok {
		t.Fatal("a chat of another harness runs on the default")
	}
	var used float64
	if err := db.QueryRowContext(ctx, "SELECT used FROM teammate_weeks WHERE teammate_id = 'ada' AND provider_id = 'sub' AND resets_at = 9").Scan(&used); err != nil || used != 12.5 {
		t.Fatalf("week %v, %v", used, err)
	}
}

// Turns from before chats could change their harness are marked with their chat's.
func TestMigrateChatSessions(t *testing.T) {
	ctx := context.Background()
	db, err := sql.Open("sqlite", "file::memory:?_pragma=foreign_keys(1)")
	if err != nil {
		t.Fatal(err)
	}
	db.SetMaxOpenConns(1)
	s := &Store{db: db}
	t.Cleanup(func() { s.Close() })
	if err := s.migrateTo(ctx, 139); err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{
		`INSERT INTO environments (id, name, created_at) VALUES ('env', 'Work', 1)`,
		`INSERT INTO teammates (id, environment_id, name, role, soul, harness, model, git_name, git_email, created_at, updated_at)
		 VALUES ('ada', 'env', 'Ada', '', '', 'codex', '', 'Ada', 'ada@agents.invalid', 1, 1)`,
		`INSERT INTO sandboxes (id, environment_id, name, cpus, memory_mib, workspace_mib, docker_mib, created_at, teammate_id) VALUES ('sb', 'env', 'sb', 1, 512, 1024, 1024, 1, 'ada')`,
		`INSERT INTO chats (id, environment_id, sandbox_id, teammate_id, harness, acp_session_id, title, state, rev, created_at, updated_at) VALUES ('c', 'env', 'sb', 'ada', 'claude', 'ses', 'Before', 'idle', 1, 1, 1)`,
		`INSERT INTO chat_turns (id, chat_id, seq, origin, started_at, rev) VALUES ('t', 'c', 1, 'chat', 1, 1)`,
	} {
		if _, err := db.ExecContext(ctx, q); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	if err := s.migrateTo(ctx, 0); err != nil {
		t.Fatal(err)
	}
	if turn, err := s.ChatTurn(ctx, "c", "t"); err != nil || turn.Harness != "claude" {
		t.Fatalf("turn %+v, %v", turn, err)
	}
	if _, moved, err := s.ChatSession(ctx, "c", "claude"); err != nil || moved {
		t.Fatalf("moved %v, %v", moved, err)
	}
	if err := s.SwitchChat(ctx, "c", "codex", "", ""); err != nil {
		t.Fatal(err)
	}
	if x, ok, err := s.ChatSession(ctx, "c", "claude"); err != nil || !ok || x.SessionID != "ses" || x.SeenSeq != 1 || x.FirstSeq != 1 {
		t.Fatalf("the session it left: %+v, %v, %v", x, ok, err)
	}
	if c, err := s.Chat(ctx, "env", "c"); err != nil || c.Harness != "codex" || c.ACPSessionID != "" {
		t.Fatalf("chat %+v, %v", c, err)
	}
}
