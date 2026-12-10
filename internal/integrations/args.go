package integrations

import (
	"bytes"
	"encoding/json"
	"fmt"
	"reflect"
	"strings"
)

// DecodeArgs reads a tool's arguments into the struct v points at, strictly: an argument the
// tool doesn't take is refused rather than ignored, and the error names the ones it takes, so
// the agent's next call is right.
//
// A field tagged `also:"content,body"` takes its value under those names too, when the
// argument isn't there under its own: for the one text a tool is about, which agents name
// from habit.
func DecodeArgs(params json.RawMessage, v any) error {
	names, also := argNames(v)
	if len(also) > 0 {
		params = renamed(params, also)
	}
	dec := json.NewDecoder(bytes.NewReader(params))
	dec.DisallowUnknownFields()
	err := dec.Decode(v)
	if err == nil {
		return nil
	}
	const unknown = "json: unknown field "
	if msg := err.Error(); strings.HasPrefix(msg, unknown) && len(names) > 0 {
		return fmt.Errorf("unknown argument %s: this tool takes %s", strings.TrimPrefix(msg, unknown), strings.Join(names, ", "))
	}
	return err
}

// argNames are the JSON names of v's fields, in order, and the other names its fields take.
func argNames(v any) (names []string, also map[string]string) {
	t := reflect.TypeOf(v)
	for t != nil && t.Kind() == reflect.Pointer {
		t = t.Elem()
	}
	if t == nil || t.Kind() != reflect.Struct {
		return nil, nil
	}
	for i := range t.NumField() {
		f := t.Field(i)
		name, _, _ := strings.Cut(f.Tag.Get("json"), ",")
		if !f.IsExported() || name == "" || name == "-" {
			continue
		}
		names = append(names, name)
		for other := range strings.SplitSeq(f.Tag.Get("also"), ",") {
			if other = strings.TrimSpace(other); other != "" {
				if also == nil {
					also = map[string]string{}
				}
				also[other] = name
			}
		}
	}
	return names, also
}

// renamed is params with each argument given under another name moved to its own, unless the
// argument is there too. Anything that isn't an object is left for the decoder to refuse.
func renamed(params json.RawMessage, also map[string]string) json.RawMessage {
	var m map[string]json.RawMessage
	if err := json.Unmarshal(params, &m); err != nil {
		return params
	}
	changed := false
	for other, name := range also {
		val, ok := m[other]
		if !ok {
			continue
		}
		if _, has := m[name]; has {
			continue
		}
		m[name] = val
		delete(m, other)
		changed = true
	}
	if !changed {
		return params
	}
	out, err := json.Marshal(m)
	if err != nil {
		return params
	}
	return out
}
