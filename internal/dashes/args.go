package dashes

import (
	"bytes"
	"encoding/json"
	"regexp"
	"slices"
	"strings"
	"unicode"
)

// Args are the arguments of a tool call, as JSON, with the em dashes of the texts they write
// replaced. Left alone are the arguments that look for something or name it, by their names
// (old_text, query, path, url, id, name), and values that are a path or an address; an em dash
// that an old_… argument has too, beside the same word, stays in its neighbours. def is the
// tool's definition: a value it lists, such as a choice, stays. What it can't read, and
// arguments without an em dash, come back as they are.
func Args(args, def json.RawMessage) json.RawMessage {
	if !HasEm(args) {
		return args
	}
	dec := json.NewDecoder(bytes.NewReader(args))
	dec.UseNumber()
	var v any
	if dec.Decode(&v) != nil {
		return args
	}
	listed := listedIn(def)
	v, changed := value(v, "", listed)
	if !changed {
		return args
	}
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	if enc.Encode(v) != nil {
		return args
	}
	return bytes.TrimSuffix(b.Bytes(), []byte("\n"))
}

// HasEm tells whether JSON may hold an em dash, as itself or escaped.
func HasEm(raw []byte) bool {
	return bytes.Contains(raw, []byte(Em)) || bytes.Contains(raw, []byte(`\u2014`))
}

// listedIn are the strings of a tool's definition that have an em dash.
func listedIn(def json.RawMessage) map[string]bool {
	if !HasEm(def) {
		return nil
	}
	out := map[string]bool{}
	var v any
	if json.Unmarshal(def, &v) != nil {
		return nil
	}
	var walk func(any)
	walk = func(v any) {
		switch v := v.(type) {
		case string:
			if strings.Contains(v, Em) {
				out[v] = true
			}
		case []any:
			for _, e := range v {
				walk(e)
			}
		case map[string]any:
			for _, e := range v {
				walk(e)
			}
		}
	}
	walk(v)
	return out
}

// value is v, the value of an argument, with its texts' em dashes replaced. old is the text of
// the arguments beside it that name what is replaced.
func value(v any, old string, listed map[string]bool) (any, bool) {
	changed := false
	switch t := v.(type) {
	case string:
		if listed[t] || address(t) {
			return v, false
		}
		n := New(t, old)
		return n, n != t
	case []any:
		for i, e := range t {
			n, c := value(e, old, listed)
			t[i], changed = n, changed || c
		}
	case map[string]any:
		var was strings.Builder
		was.WriteString(old)
		for k, e := range t {
			if searches(k) {
				texts(e, &was)
			}
		}
		for k, e := range t {
			if searches(k) || names(k) && !object(e) {
				continue
			}
			n, c := value(e, was.String(), listed)
			t[k], changed = n, changed || c
		}
	}
	return v, changed
}

// texts writes the strings of v to b, a line each.
func texts(v any, b *strings.Builder) {
	switch v := v.(type) {
	case string:
		b.WriteString(v + "\n")
	case []any:
		for _, e := range v {
			texts(e, b)
		}
	}
}

// object tells whether v is an object or a list of them, whose members have names of their own.
func object(v any) bool {
	if l, ok := v.([]any); ok && len(l) > 0 {
		v = l[0]
	}
	_, ok := v.(map[string]any)
	return ok
}

var addressStart = regexp.MustCompile(`^(?:[a-zA-Z][a-zA-Z0-9+.-]*://|mailto:|~?/[^/\s]|\.\.?/)`)

// address tells whether s is a path or a URL and nothing else.
func address(s string) bool { return addressStart.MatchString(s) && !strings.Contains(s, "\n") }

// searchWords in an argument's name make it one that says what to look for or what is there
// now, or a quotation.
var searchWords = []string{"old", "original", "previous", "current", "before", "expected", "search", "find", "query", "match",
	"pattern", "regex", "regexp", "filter", "filters", "where", "quote", "evidence", "sql", "jq"}

// nameWords at the end of an argument's name make it one that names something: a thing that
// exists, or a file.
var nameWords = []string{"path", "paths", "file", "files", "filename", "filenames", "dir", "directory", "folder", "url", "urls", "uri", "link",
	"links", "href", "id", "ids", "uuid", "key", "keys", "cursor", "token", "name", "names", "slug", "selector", "branch", "base", "head", "ref",
	"sha", "repo", "repository", "tag", "tags", "label", "labels", "email", "anchor", "target", "after", "attach", "command", "script", "code"}

func searches(name string) bool {
	w := wordsOf(name)
	return slices.ContainsFunc(w, func(s string) bool { return slices.Contains(searchWords, s) }) ||
		len(w) > 1 && w[len(w)-2] == "to" && w[len(w)-1] == "replace"
}

func names(name string) bool {
	w := wordsOf(name)
	return len(w) > 0 && slices.Contains(nameWords, w[len(w)-1])
}

// wordsOf splits an argument's name into its lowercase words: old_string, oldString, OldString.
func wordsOf(name string) []string {
	var b strings.Builder
	lower := false
	for _, r := range name {
		if unicode.IsUpper(r) && lower {
			b.WriteByte(' ')
		}
		lower = unicode.IsLower(r) || unicode.IsDigit(r)
		if !unicode.IsLetter(r) && !unicode.IsDigit(r) {
			r = ' '
		}
		b.WriteRune(unicode.ToLower(r))
	}
	return strings.Fields(b.String())
}
