package memfile

import (
	"fmt"
	"slices"
	"strings"
	"time"
	"unicode/utf8"
)

// The keys of a mark, in the order Studio writes them.
const (
	KeyKind       = "kind"
	KeySource     = "source"
	KeyObserved   = "observed"
	KeyValidFrom  = "valid-from"
	KeyValidUntil = "valid-until"
	KeyContext    = "context"
	KeyEntity     = "entity"
	KeyAttr       = "attr"
)

var markKeys = []string{KeyKind, KeySource, KeyObserved, KeyValidFrom, KeyValidUntil, KeyContext, KeyEntity, KeyAttr}

// ParseMark reads the inside of a mark, key=value pairs separated by spaces; a value with a
// space is quoted ("…", with \" and \\). It returns what it read and what is wrong with it.
func ParseMark(s string, opt Options) (Mark, []string) {
	m := Mark{Has: map[string]bool{}}
	var problems []string
	bad := func(format string, args ...any) { problems = append(problems, fmt.Sprintf(format, args...)) }
	rest := strings.TrimSpace(s)
	for rest != "" {
		eq := strings.IndexByte(rest, '=')
		if eq <= 0 {
			bad("%q is not key=value; a mark is <!-- kind=fact source=inferred observed=2026-12-11 -->", firstWord(rest))
			break
		}
		key := rest[:eq]
		rest = rest[eq+1:]
		var val string
		if strings.HasPrefix(rest, `"`) {
			v, after, ok := unquoteValue(rest)
			if !ok {
				bad("the value of %s has no closing quote", key)
				break
			}
			val, rest = v, after
		} else {
			end := strings.IndexAny(rest, " \t")
			if end < 0 {
				end = len(rest)
			}
			val, rest = rest[:end], rest[end:]
		}
		rest = strings.TrimLeft(rest, " \t")
		if !slices.Contains(markKeys, key) {
			bad("%s is not a key of a mark; the keys are %s", key, strings.Join(markKeys, ", "))
			continue
		}
		if m.Has[key] {
			bad("%s is named twice", key)
			continue
		}
		m.Has[key] = true
		day := func() time.Time {
			t, err := time.Parse(time.DateOnly, val)
			if err != nil {
				bad("%s=%s is not a day (yyyy-mm-dd)", key, val)
			}
			return t
		}
		switch key {
		case KeyKind:
			m.Kind = val
			if !slices.Contains(FactKinds, val) {
				bad("kind=%s is not a kind of fact; one of %s", val, strings.Join(FactKinds, ", "))
			}
		case KeySource:
			m.Source = val
			if !slices.Contains(Sources, val) {
				bad("source=%s is one of %s", val, strings.Join(Sources, ", "))
			}
		case KeyObserved:
			m.Observed = day()
		case KeyValidFrom:
			m.ValidFrom = day()
		case KeyValidUntil:
			m.ValidUntil = day()
		case KeyContext:
			m.Context = strings.TrimSpace(val)
			if opt.ValidContext != nil {
				if err := opt.ValidContext(m.Context); err != nil {
					bad("context: %s", strings.TrimPrefix(err.Error(), "invalid memory request: "))
				}
			} else if m.Context == "" || utf8.RuneCountInString(m.Context) > 200 {
				bad("context is 1 to 200 characters")
			}
		case KeyEntity:
			for e := range strings.SplitSeq(val, ",") {
				if e = strings.TrimSpace(e); e != "" {
					m.Entities = append(m.Entities, e)
				}
			}
			if len(m.Entities) == 0 || len(m.Entities) > 32 {
				bad("entity names 1 to 32 entities, separated by commas")
			}
		case KeyAttr:
			m.Attr = val
			if val == "" || len(val) > 128 {
				bad("attr is 1 to 128 characters, such as deploy.command")
			}
		}
	}
	if !m.ValidFrom.IsZero() && !m.ValidUntil.IsZero() && m.ValidUntil.Before(m.ValidFrom) {
		bad("valid-until is before valid-from")
	}
	return m, problems
}

func firstWord(s string) string {
	if i := strings.IndexAny(s, " \t"); i >= 0 {
		return s[:i]
	}
	return s
}

func unquoteValue(s string) (val, rest string, ok bool) {
	var b strings.Builder
	for i := 1; i < len(s); i++ {
		switch s[i] {
		case '\\':
			if i+1 < len(s) {
				i++
				b.WriteByte(s[i])
			}
		case '"':
			return b.String(), s[i+1:], true
		default:
			b.WriteByte(s[i])
		}
	}
	return "", "", false
}

// String is the mark as Studio writes it, without the comment's fences: the keys it has, in
// order, values with a space or a quote quoted.
func (m Mark) String() string {
	var parts []string
	add := func(k, v string) {
		if strings.ContainsAny(v, " \t\"\\") || v == "" || strings.Contains(v, "--") {
			v = `"` + strings.NewReplacer(`\`, `\\`, `"`, `\"`, "--", `-\-`).Replace(v) + `"`
		}
		parts = append(parts, k+"="+v)
	}
	day := func(t time.Time) string { return t.UTC().Format(time.DateOnly) }
	if m.Kind != "" {
		add(KeyKind, m.Kind)
	}
	if m.Source != "" {
		add(KeySource, m.Source)
	}
	if !m.Observed.IsZero() {
		add(KeyObserved, day(m.Observed))
	}
	if !m.ValidFrom.IsZero() {
		add(KeyValidFrom, day(m.ValidFrom))
	}
	if !m.ValidUntil.IsZero() {
		add(KeyValidUntil, day(m.ValidUntil))
	}
	if m.Context != "" {
		add(KeyContext, m.Context)
	}
	if len(m.Entities) > 0 {
		add(KeyEntity, strings.Join(m.Entities, ","))
	}
	if m.Attr != "" {
		add(KeyAttr, m.Attr)
	}
	return strings.Join(parts, " ")
}
