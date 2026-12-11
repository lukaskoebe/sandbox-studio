package main

import (
	"context"
	"encoding/json"
	"slices"
	"strings"

	"github.com/lukaskoebe/sandbox-studio/internal/agentproto"
	"github.com/lukaskoebe/sandbox-studio/internal/gitreview"
	"github.com/lukaskoebe/sandbox-studio/internal/untrusted"
)

// forgeContent are the git tools whose results carry what a forge's users wrote: titles,
// descriptions, bodies, comments and check output.
var forgeContent = map[string]bool{
	agentproto.MethodGitRepositories:      true,
	agentproto.MethodGitPullRequestList:   true,
	agentproto.MethodGitPullRequestRead:   true,
	agentproto.MethodGitPullRequestChecks: true,
}

// fromForge is a forge tool's result cleaned of what a person reading it on the forge can't
// see (untrusted), its keys in their order. An object starts with "source", where it came
// from, and says in "removed" what went when something did.
func fromForge(res any, params json.RawMessage) any {
	raw, err := json.Marshal(res)
	if err != nil {
		return res
	}
	out, removed, err := untrusted.JSON(raw)
	if err != nil || len(out) < 2 || out[0] != '{' {
		if err != nil {
			return res
		}
		return json.RawMessage(out)
	}
	var fields map[string]json.RawMessage
	if json.Unmarshal(out, &fields) != nil {
		return json.RawMessage(out)
	}
	var head []byte
	add := func(key, value string) {
		if _, taken := fields[key]; taken || value == "" {
			return
		}
		k, _ := json.Marshal(key)
		v, _ := json.Marshal(value)
		head = append(append(append(append(head, k...), ':'), v...), ',')
	}
	var named struct {
		Forge string `json:"forge"`
	}
	_ = json.Unmarshal(out, &named)
	if named.Forge == "" {
		_ = json.Unmarshal(params, &named)
	}
	what := "the forges"
	if named.Forge != "" {
		what = "the forge " + named.Forge
	}
	add("source", untrusted.Source(what))
	add("removed", removed.Note())
	if len(head) == 0 {
		return json.RawMessage(out)
	}
	rest := out[1:]
	if len(fields) == 0 {
		head = head[:len(head)-1] // no comma before the closing brace
	}
	return json.RawMessage(append(append([]byte{'{'}, head...), rest...))
}

// forgeHub is the guest hub as ~/forge's writer uses it: the files it writes, made of what a
// forge's users wrote, are cleaned as fromForge cleans a tool's result, each with a last line
// that says what went when something did.
type forgeHub struct{ gitreview.ForgeGuest }

func (h forgeHub) WriteHomeDir(ctx context.Context, id string, dir agentproto.HomeDir) error {
	dir.Files = slices.Clone(dir.Files)
	for i, f := range dir.Files {
		c, r := untrusted.Text(f.Content)
		if r.Any() {
			c = strings.TrimRight(c, "\n") + "\n\n" + r.NoteOn("this file") + "\n"
		}
		dir.Files[i].Content = c
	}
	return h.ForgeGuest.WriteHomeDir(ctx, id, dir)
}
