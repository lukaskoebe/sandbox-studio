package approvals

import (
	"strings"
	"testing"
)

func show(lines []PatchLine) string {
	var b strings.Builder
	for _, l := range lines {
		mark := map[string]string{PatchKey: "  ", PatchSame: "  ", PatchAdd: "+ ", PatchDel: "- ", PatchSkip: "…"}[l.Op]
		b.WriteString(mark + l.Text + "\n")
	}
	return b.String()
}

func TestPatch(t *testing.T) {
	before := "- host: registry.npmjs.org"
	after := "- host: registry.npmjs.org\n- host: api.example.com\n  ports: [443]\n  computer: ada-dev"
	want := `  network:
    rules:
      - host: registry.npmjs.org
+     - host: api.example.com
+       ports: [443]
+       computer: ada-dev
`
	if got := show(Patch("network.rules", before, after)); got != want {
		t.Errorf("an added rule:\n%s\nwant:\n%s", got, want)
	}

	// Nothing before: every line is added, under the path's keys.
	want = `  mcp:
    servers:
      issues:
        computers:
+         - finn-dev
`
	if got := show(Patch("mcp.servers.issues.computers", "", "- finn-dev")); got != want {
		t.Errorf("a first entry:\n%s\nwant:\n%s", got, want)
	}

	// A changed line is removed and added; in a long object, lines far from it are left out.
	var long []string
	for _, l := range strings.Split("abcdefghijklmnopqrstuvwxyz", "") {
		long = append(long, "line "+l)
	}
	changed := append([]string{}, long...)
	changed[5] = "line F"
	want = `…
  line c
  line d
  line e
- line f
+ line F
  line g
  line h
  line i
…
`
	if got := show(Patch("", strings.Join(long, "\n"), strings.Join(changed, "\n"))); got != want {
		t.Errorf("a changed line in a long object:\n%s\nwant:\n%s", got, want)
	}
	changed[5], changed[20] = "line f", "line U"
	want = `…
  line r
  line s
  line t
- line u
+ line U
  line v
  line w
  line x
…
`
	if got := show(Patch("", strings.Join(long, "\n"), strings.Join(changed, "\n"))); got != want {
		t.Errorf("a changed line:\n%s\nwant:\n%s", got, want)
	}

	// A removal, and no change at all.
	if got := show(Patch("", "a\nb", "a")); got != "  a\n- b\n" {
		t.Errorf("a removed line:\n%s", got)
	}
	if got := Patch("", "", ""); len(got) != 0 {
		t.Errorf("nothing to nothing: %v", got)
	}

	// A patch a card shows is bounded.
	if got := Patch("", "", strings.Repeat("x\n", 500)); len(got) != maxPatchLines+1 || got[len(got)-1].Op != PatchSkip {
		t.Errorf("a long patch has %d lines", len(got))
	}
}

func TestPatchText(t *testing.T) {
	want := `  teammates:
    ada:
      instructions: |
-       Ask before adding a dependency.
+       Add a dependency when a task needs it.
        Keep commits small.
`
	got := show(PatchText("teammates.ada.instructions", "Ask before adding a dependency.\nKeep commits small.", "Add a dependency when a task needs it.\nKeep commits small.\n"))
	if got != want {
		t.Errorf("a changed text:\n%s\nwant:\n%s", got, want)
	}
}
