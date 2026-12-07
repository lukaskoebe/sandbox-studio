package mcp

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/itchyny/gojq"
	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
)

// A watch's condition is jq (gojq), run on each answer of the tool in a process of its own
// (watchjqchild.go): so it reads nothing but that answer, and what it allocates can't take
// Studio's memory. It has no environment ($ENV and env are empty), no modules (import and
// include fail) and no inputs (input and inputs fail), and runs for at most jqTimeout, its
// output cut at maxJQOutput (docs/design/mcp-scripting.md#conditions). Parsing and compiling
// one evaluates nothing but its number literals, so Studio does those in its own process.
const (
	maxJQExpr   = 1024
	jqTimeout   = time.Second
	maxJQOutput = 64 << 10
	maxJQValues = 100
)

// noEnviron is the environment jq sees: none of Studio's.
func noEnviron() []string { return nil }

// compileJQ compiles a watch's --select or --until, or says what is wrong with it, in gojq's
// words.
func compileJQ(flag, src string) (*gojq.Code, error) {
	if len(src) > maxJQExpr {
		return nil, fmt.Errorf("--%s is %d bytes, longer than Studio takes (%d)", flag, len(src), maxJQExpr)
	}
	q, err := gojq.Parse(src)
	if err != nil {
		return nil, fmt.Errorf("--%s doesn't parse: %v", flag, err)
	}
	code, err := gojq.Compile(q, gojq.WithEnvironLoader(noEnviron))
	if err != nil {
		return nil, fmt.Errorf("--%s doesn't compile: %v", flag, err)
	}
	return code, nil
}

// errJQOutput is a condition whose output went past maxJQOutput or maxJQValues.
var errJQOutput = errors.New("its output is larger than Studio keeps")

// runJQ runs code on v for at most jqTimeout and returns its outputs.
func runJQ(ctx context.Context, code *gojq.Code, v any) ([]any, error) {
	ctx, cancel := context.WithTimeout(ctx, jqTimeout)
	defer cancel()
	iter := code.RunWithContext(ctx, v)
	var out []any
	size := 0
	for {
		x, ok := iter.Next()
		if !ok {
			return out, nil
		}
		if err, ok := x.(error); ok {
			var halt *gojq.HaltError
			if errors.As(err, &halt) && halt.Value() == nil {
				return out, nil
			}
			if errors.Is(err, context.DeadlineExceeded) {
				return nil, fmt.Errorf("it ran longer than %s", jqTimeout)
			}
			return nil, err
		}
		b, err := gojq.Marshal(x)
		if err != nil {
			return nil, err
		}
		size += len(b)
		out = append(out, x)
		if size > maxJQOutput || len(out) > maxJQValues {
			return nil, errJQOutput
		}
	}
}

// jqInputJSON is what a watch's condition reads of a tool's answer, as JSON: its
// structuredContent where it has one, else its text where that is JSON, else the text as a
// string.
func jqInputJSON(res *sdk.CallToolResult) (json.RawMessage, error) {
	if res.StructuredContent != nil {
		return json.Marshal(res.StructuredContent)
	}
	text := resultText(res)
	if json.Valid([]byte(text)) {
		return json.RawMessage(text), nil
	}
	return json.Marshal(text)
}

// jqInput is jqInputJSON as the values gojq takes.
func jqInput(res *sdk.CallToolResult) (any, error) {
	raw, err := jqInputJSON(res)
	if err != nil {
		return nil, err
	}
	return decodeJQ(raw)
}

// decodeJQ decodes JSON into the plain values gojq takes: maps, slices, ints, float64s and
// such.
func decodeJQ(raw []byte) (any, error) {
	var out any
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	if err := dec.Decode(&out); err != nil {
		return nil, err
	}
	return numbers(out), nil
}

// resultText is the text of a result's content, its parts on lines of their own.
func resultText(res *sdk.CallToolResult) string {
	var parts []string
	for _, c := range res.Content {
		if t, ok := c.(*sdk.TextContent); ok {
			parts = append(parts, t.Text)
		}
	}
	return strings.Join(parts, "\n")
}

// numbers turns json.Numbers into the ints and float64s gojq takes.
func numbers(v any) any {
	switch x := v.(type) {
	case json.Number:
		if i, err := x.Int64(); err == nil && i >= -(1<<53) && i <= 1<<53 {
			return int(i)
		}
		f, _ := x.Float64()
		return f
	case map[string]any:
		for k, e := range x {
			x[k] = numbers(e)
		}
	case []any:
		for i, e := range x {
			x[i] = numbers(e)
		}
	}
	return v
}

// one is a condition's outputs as one value: the value itself when there is one, else all of
// them in an array (none is an empty array).
func one(out []any) any {
	if len(out) == 1 {
		return out[0]
	}
	if out == nil {
		return []any{}
	}
	return out
}

// truthy says whether --until's outputs fire the watch: any output other than false or null.
func truthy(out []any) bool {
	for _, v := range out {
		if v != nil && v != false {
			return true
		}
	}
	return false
}

// jqKey is a value's comparable form: JSON with its keys sorted, as gojq marshals it.
func jqKey(v any) (string, error) {
	b, err := gojq.Marshal(v)
	return string(b), err
}

// hashKey is what Studio keeps of a comparable form, as a watch's baseline: its SHA-256, so a
// large answer isn't stored and read again on every call.
func hashKey(key string) string {
	sum := sha256.Sum256([]byte(key))
	return hex.EncodeToString(sum[:])
}

// shown is a value as the agent reads it: a string as it is, anything else as indented JSON.
func shown(v any) string {
	if s, ok := v.(string); ok {
		return s
	}
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return fmt.Sprint(v)
	}
	return string(b)
}

// condition is a watch's --select and --until, compiled.
type condition struct {
	sel, until *gojq.Code
}

// compileCondition compiles a watch's expressions, either of which may be empty.
func compileCondition(sel, until string) (condition, error) {
	var c condition
	var err error
	if strings.TrimSpace(sel) != "" {
		if c.sel, err = compileJQ("select", sel); err != nil {
			return c, err
		}
	}
	if strings.TrimSpace(until) != "" {
		if c.until, err = compileJQ("until", until); err != nil {
			return c, err
		}
	}
	return c, nil
}

// verdict is what a condition made of an answer: the value it compares or shows, its
// comparable form, and for --until whether it fired.
type verdict struct {
	value any
	key   string
	fired bool
}

// judge runs the condition on v, a tool's answer as jqInput makes it: --select picks the
// value, which --until tests where it is set. It runs in the condition's own process
// (RunJQChild), and in tests.
func (c condition) judge(ctx context.Context, v any) (verdict, error) {
	if c.sel != nil {
		out, err := runJQ(ctx, c.sel, v)
		if err != nil {
			return verdict{}, fmt.Errorf("--select failed: %w", err)
		}
		v = one(out)
	}
	key, err := jqKey(v)
	if err != nil {
		return verdict{}, err
	}
	d := verdict{value: v, key: key}
	if c.until != nil {
		out, err := runJQ(ctx, c.until, v)
		if err != nil {
			return verdict{}, fmt.Errorf("--until failed: %w", err)
		}
		d.fired = truthy(out)
	}
	return d, nil
}

// judgeAnswer judges a tool's answer for a watch: with neither --select nor --until, in
// Studio's process, as it only compares the answer; else in a process of its own (evalJQ).
func judgeAnswer(ctx context.Context, sel, until string, res *sdk.CallToolResult) (jqReply, error) {
	in, err := jqInputJSON(res)
	if err != nil {
		return jqReply{}, err
	}
	if strings.TrimSpace(sel) == "" && strings.TrimSpace(until) == "" {
		v, err := decodeJQ(in)
		if err != nil {
			return jqReply{}, err
		}
		key, err := jqKey(v)
		if err != nil {
			return jqReply{}, err
		}
		return jqReply{Key: hashKey(key), Shown: cut(shown(v))}, nil
	}
	return evalJQ(ctx, jqRequest{Select: sel, Until: until, Input: in})
}
