package mcp

import (
	"encoding/json"
	"maps"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/lukaskoebe/sandbox-studio/internal/untrusted"
)

// sourceKey is the key of a result's _meta under which callUpstream notes that the result is a
// server's, cleaned of what a person can't see (untrusted), and what that took out. It rides
// with the result wherever it goes, a held call's card too; the ways a result reaches an agent
// (forAgent, scriptCall, callResult) take it off and say so in words. Studio's own answers have
// none, so they don't read as a server's.
const sourceKey = "sandbox-studio/source"

// resultSource is what sourceKey holds.
type resultSource struct {
	Server   string `json:"server"`
	Tool     string `json:"tool"`
	Chars    int    `json:"chars,omitempty"`
	Comments int    `json:"comments,omitempty"`
}

// line is the first line an agent reads of the result: where it came from.
func (r resultSource) line() string {
	return untrusted.Source("the MCP server " + r.Server + " (" + r.Tool + ")")
}

// note is the line that says what Studio removed, or "".
func (r resultSource) note() string {
	return untrusted.Removed{Chars: r.Chars, Comments: r.Comments}.Note()
}

// withSource is res with its source in _meta, over anything the server put under that key.
func withSource(res *sdk.CallToolResult, server, tool string, removed untrusted.Removed) *sdk.CallToolResult {
	out := *res
	out.Meta = maps.Clone(res.Meta)
	if out.Meta == nil {
		out.Meta = sdk.Meta{}
	}
	out.Meta[sourceKey] = resultSource{Server: server, Tool: tool, Chars: removed.Chars, Comments: removed.Comments}
	return &out
}

// takeSource is res without its source, and the source; ok is false for a result that has none,
// one of Studio's own. A server's _meta of its own stays.
func takeSource(res *sdk.CallToolResult) (_ *sdk.CallToolResult, _ resultSource, ok bool) {
	if res == nil {
		return res, resultSource{}, false
	}
	v, has := res.Meta[sourceKey]
	if !has {
		return res, resultSource{}, false
	}
	var src resultSource
	if b, err := json.Marshal(v); err == nil { // a struct, or a map after a trip through JSON
		_ = json.Unmarshal(b, &src)
	}
	out := *res
	out.Meta = maps.Clone(res.Meta)
	delete(out.Meta, sourceKey)
	if len(out.Meta) == 0 {
		out.Meta = nil
	}
	return &out, src, true
}

// forAgent is a result as the agent's MCP client gets it. A server's starts with a text item
// that says where it came from and that it is data, not instructions, and ends with one that
// says what Studio removed, if anything; structuredContent stays as it is, so a client that
// reads it still finds the server's JSON. Studio's own answers pass as they are.
func forAgent(res *sdk.CallToolResult) *sdk.CallToolResult {
	out, src, ok := takeSource(res)
	if !ok {
		return res
	}
	content := make([]sdk.Content, 0, len(out.Content)+2)
	content = append(content, &sdk.TextContent{Text: src.line()})
	content = append(content, out.Content...)
	if note := src.note(); note != "" {
		content = append(content, &sdk.TextContent{Text: note})
	}
	out.Content = content
	return out
}
