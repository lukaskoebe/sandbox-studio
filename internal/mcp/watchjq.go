package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/itchyny/gojq"
	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
)

// A watch's condition is jq (gojq), run in Studio's own process on each answer of the tool: so
// it reads nothing but that answer. It has no environment ($ENV and env are empty), no modules
// (import and include fail) and no inputs (input and inputs fail), and runs for at most
// jqTimeout, its output cut at maxJQOutput (docs/design/mcp-scripting.md#conditions).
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

// jqInput is what a watch's condition reads of a tool's answer: its structuredContent where it
// has one, else its text parsed as JSON where it parses, else the text as a string.
func jqInput(res *sdk.CallToolResult) (any, error) {
	if res.StructuredContent != nil {
		return normalizeJSON(res.StructuredContent)
	}
	text := resultText(res)
	var v any
	if err := json.Unmarshal([]byte(text), &v); err == nil {
		return normalizeJSON(v)
	}
	return text, nil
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

// normalizeJSON makes any value the plain JSON types gojq takes: maps, slices, float64s and
// such, through a round trip.
func normalizeJSON(v any) (any, error) {
	b, err := json.Marshal(v)
	if err != nil {
		return nil, err
	}
	var out any
	dec := json.NewDecoder(strings.NewReader(string(b)))
	dec.UseNumber()
	if err := dec.Decode(&out); err != nil {
		return nil, err
	}
	return numbers(out), nil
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

// judge runs the condition on a tool's answer: --select picks the value, which --until tests
// where it is set.
func (c condition) judge(ctx context.Context, res *sdk.CallToolResult) (verdict, error) {
	v, err := jqInput(res)
	if err != nil {
		return verdict{}, err
	}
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
