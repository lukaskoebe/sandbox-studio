//go:build linux

package guest

import (
	"encoding/base64"
	"strings"
	"testing"

	"github.com/lukaskoebe/sandbox-studio/internal/agentproto"
)

func TestFindTextArgs(t *testing.T) {
	args, err := findTextArgs(agentproto.BrowserCommand{Args: []string{agentproto.BrowserFind,
		`{"text":"a\"); alert(1); (\"</script>\u2028","matchCase":true,"go":2,"other":"x"}`}})
	if err != nil {
		t.Fatal(err)
	}
	if len(args) != 3 || args[0] != "eval" || args[1] != "-b" {
		t.Fatalf("args = %q", args)
	}
	script, err := base64.StdEncoding.DecodeString(args[2])
	if err != nil {
		t.Fatal(err)
	}
	// The query is one JSON literal in the script, whatever is in it.
	want := `const query = {"text":"a\"); alert(1); (\"\u003c/script\u003e\u2028","matchCase":true,"go":2};`
	if !strings.Contains(string(script), want) || strings.Contains(string(script), "__QUERY__") {
		t.Errorf("the script starts %q", string(script[:200]))
	}

	for name, req := range map[string]agentproto.BrowserCommand{
		"no query":     {Args: []string{agentproto.BrowserFind}},
		"no JSON":      {Args: []string{agentproto.BrowserFind, "text"}},
		"a long text":  {Args: []string{agentproto.BrowserFind, `{"text":"` + strings.Repeat("a", agentproto.MaxBrowserFind+1) + `"}`}},
		"stdin":        {Args: []string{agentproto.BrowserFind, `{"text":"a"}`}, Stdin: "x"},
		"a screenshot": {Args: []string{agentproto.BrowserFind, `{"text":"a"}`}, Screenshot: true},
	} {
		if _, err := findTextArgs(req); err == nil {
			t.Errorf("%s allowed", name)
		}
	}
	if err := checkBrowserBatch(`[["find-text","{}"]]`); err == nil {
		t.Error("a batch runs the find")
	}
}

// Like the lookups, the find hands back nothing a form field holds, and changes only what
// scrolls and what is marked.
func TestFindTextScriptReadsNoFieldValues(t *testing.T) {
	readsNoFieldValues(t, "find-text", findTextScript)
	if !strings.Contains(findTextScript, `"textarea", "select", "option", "input"`) {
		t.Error("the text walker no longer skips fields")
	}
}
