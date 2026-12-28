package dashes

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestText(t *testing.T) {
	for in, want := range map[string]string{
		"":                                 "",
		"no dash - or – en dash":           "no dash - or – en dash",
		"fast — and small":                 "fast - and small",
		"fast—and small":                   "fast - and small",
		"fast— and small":                  "fast - and small",
		"fast —and small":                  "fast - and small",
		"fast\u00a0— and":                  "fast\u00a0- and",
		"pages 10—20":                      "pages 10-20",
		"10 — 20":                          "10 - 20",
		"in 2020—a year":                   "in 2020 - a year",
		"— a quote's author":               "- a quote's author",
		"one\n  —two\n— three":             "one\n  - two\n- three",
		"ends —\nnext":                     "ends -\nnext",
		"ends—":                            "ends -",
		"a—b—c":                            "a - b - c",
		"broken off —— then":               "broken off - then",
		"**Bold**—text":                    "**Bold** - text",
		"| — |\r\n| x |":                   "| - |\r\n| x |",
		`strings.Split(s, "—")`:            `strings.Split(s, "—")`,
		`c == '—' || "a — b"`:              `c == '—' || "a - b"`,
		"the `—` character — an em dash":   "the `—` character - an em dash",
		`{"sep":"\"—\""}`:                  `{"sep":"\"—\""}`,
		"s/—/-/g":                          "s/—/-/g",
		"/[—–-]/ and [^—]":                 "/[—–-]/ and [^—]",
		"see https://example.com/a—b — it": "see https://example.com/a—b - it",
		"{{attach:shots/a — b.png}} — it":  "{{attach:shots/a — b.png}} - it",
	} {
		if got := Text(in); got != want {
			t.Errorf("Text(%q) = %q, want %q", in, got, want)
		}
		if again := Text(Text(in)); again != Text(in) {
			t.Errorf("Text(%q) isn't stable: %q", in, again)
		}
	}
}

func TestNewKeepsWhatWasThere(t *testing.T) {
	for _, c := range []struct{ old, in, want string }{
		{"a fox — brown", "a fox — red", "a fox — red"},       // beside the same word before
		{"the fox — brown", "a cat — brown", "a cat — brown"}, // and after
		{"a fox — brown", "a fox — brown. It ran — fast", "a fox — brown. It ran - fast"},
		{"a fox, brown", "a fox — brown", "a fox - brown"},
		{"a fox — brown", "a firefox— red", "a firefox - red"}, // not the same words
		{"—", "—\nnew — line", "—\nnew - line"},
	} {
		if got := New(c.in, c.old); got != c.want {
			t.Errorf("New(%q, %q) = %q, want %q", c.in, c.old, got, c.want)
		}
	}
	// A whole file needs both sides the same.
	if got := Over("the fox — red\nthe dog — grey\n", "the dog — grey\nthe fox — brown\n"); got != "the fox - red\nthe dog — grey\n" {
		t.Errorf("Over: %q", got)
	}
}

func TestPatch(t *testing.T) {
	in := `*** Begin Patch
*** Add File: docs/a — b.md
+# Title — more
*** Update File: x.md
@@ func a() — here
 context — stays
-old — line
+old — line, longer
+a new — one
*** End Patch
`
	want := strings.NewReplacer("# Title — more", "# Title - more", "a new — one", "a new - one").Replace(in)
	if got := Patch(in); got != want {
		t.Errorf("got\n%s\nwant\n%s", got, want)
	}
	for _, other := range []string{"+ not — a patch", "--- a\n+++ b\n+x — y\n"} {
		if got := Patch(other); got != other {
			t.Errorf("%q became %q", other, got)
		}
	}
}

func TestCommand(t *testing.T) {
	for in, want := range map[string]string{
		`git commit -m "Fix — it"`:                                                `git commit -m "Fix - it"`,
		`git commit -m 'Fix — it'`:                                                `git commit -m 'Fix - it'`,
		`git commit -m"Fix — it"`:                                                 `git commit -m"Fix - it"`,
		`git commit --message="Fix — it"`:                                         `git commit --message="Fix - it"`,
		`cd /w && git add -A && git -C sub commit -qam "a—b" -m "c — $D"`:         `cd /w && git add -A && git -C sub commit -qam "a - b" -m "c - $D"`,
		`GIT_EDITOR=true git commit -m "a — b" 2>&1 | tail -3`:                    `GIT_EDITOR=true git commit -m "a - b" 2>&1 | tail -3`,
		`grep -rn "—" . ; git commit -m "a — b"`:                                  `grep -rn "—" . ; git commit -m "a - b"`,
		"# note — this\ngit commit -m \"a — b\"":                                  "# note — this\ngit commit -m \"a - b\"",
		"git commit -m \"$(cat <<'EOF'\nTitle — x\n\n— one\nEOF\n)\" && git push": "git commit -m \"$(cat <<'EOF'\nTitle - x\n\n- one\nEOF\n)\" && git push",
		`gh pr create --title "a — b" --body "c — d" --base main`:                 `gh pr create --title "a - b" --body "c - d" --base main`,
		`gh issue comment 3 -b "c — d"`:                                           `gh issue comment 3 -b "c - d"`,
	} {
		if got := Command(in); got != want {
			t.Errorf("Command(%q)\n got %q\nwant %q", in, got, want)
		}
	}
	for _, same := range []string{
		`grep -rn "—" .`,
		`sed -i "s/ — / - /g" a.md`,
		`git log --grep "a — b"`,
		`git commit --author "A — B" -m x`,
		`git commit -m "$(git log -1 — x)"`,
		"git commit -m \"a `echo —` b\"",
		`git commit -m "a — b" "$(x)"`,
		`git commit -m "a — b"'c'`,
		`git commit -m "a — b`,
		`echo git commit -m "a — b"`,
		"cat > f <<'EOF'\ngit commit -m \"a — b\"\nEOF",
		"git commit -m \"$(cat <<EOF\na — $(b)\nEOF\n)\"",
		`(git commit -m "a — b")`,
		`gh pr list --search "a — b"`,
		`git commit -- "a — b"`,
	} {
		if got := Command(same); got != same {
			t.Errorf("Command changed %q to %q", same, got)
		}
	}
}

func TestArgs(t *testing.T) {
	for _, c := range []struct{ name, in, def, want string }{
		{"texts", `{"title":"a — b","body":"c—d","n":12345678901234567890}`, ``, `{"body":"c - d","n":12345678901234567890,"title":"a - b"}`},
		{"escaped", `{"text":"a \u2014 b <c>"}`, ``, `{"text":"a - b <c>"}`},
		{"what it looks for", `{"query":"a — b","old_text":"a — b","filePath":"x — y","name":"p — q","filter":{"title":"a — b"},"text_to_replace":"r — s"}`, ``, ``},
		{"addresses", `{"where_to":"—","page":"https://example.com/a—b","at":"/w/a — b.md","in":"./a — b"}`, ``, ``},
		{"kept beside its old text", `{"edits":[{"oldText":"a — b","newText":"a — c, d — e"}]}`, ``, `{"edits":[{"newText":"a — c, d - e","oldText":"a — b"}]}`},
		{"old text of the whole call", `{"old_str":"a — b","new_str":"a — c"}`, ``, ``},
		{"files with contents", `{"files":[{"path":"a — b","content":"c — d"}]}`, ``, `{"files":[{"content":"c - d","path":"a — b"}]}`},
		{"a choice the tool lists", `{"status":"Open — new","text":"x — y"}`, `{"inputSchema":{"properties":{"status":{"enum":["Open — new"]}}}}`, `{"status":"Open — new","text":"x - y"}`},
		{"no JSON", `{"text":"a — b"`, ``, ``},
	} {
		want := c.want
		if want == "" {
			want = c.in
		}
		if got := Args(json.RawMessage(c.in), json.RawMessage(c.def)); string(got) != want {
			t.Errorf("%s: got %s, want %s", c.name, got, want)
		}
	}
}

func FuzzCommand(f *testing.F) {
	f.Add(`git commit -m "a — b" && git push`)
	f.Add("git commit -m \"$(cat <<'EOF'\na — b\nEOF\n)\"")
	f.Add("*** Begin Patch\n*** Add File: a\n+a — b\n")
	f.Fuzz(func(t *testing.T, s string) {
		// Whatever comes in, only em dashes and the spaces beside them change.
		bare := strings.NewReplacer(Em, "", "-", "", " ", "").Replace
		for name, fn := range map[string]func(string) string{"Command": Command, "Patch": Patch, "Text": Text} {
			if got := fn(s); bare(got) != bare(s) {
				t.Errorf("%s(%q) = %q", name, s, got)
			}
		}
	})
}
