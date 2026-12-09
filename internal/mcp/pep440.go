package mcp

import (
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/lukaskoebe/sandbox-studio/internal/agentproto"
)

// A PyPI release's requires-python is a PEP 440 version specifier, such as ">=3.10,<3.14".
// Studio reads it to pick the Python a package's venv runs (docs/mcp.md#local-servers): the
// image's if it fits, or else the newest one uv downloads that does.

// pyVersion is a PEP 440 version: its release numbers, and the pre-, post- and dev-release
// parts, -1 when absent. Epochs and local labels don't occur in Python's own versions.
type pyVersion struct {
	release        []int
	preKind        int // 0 a, 1 b, 2 rc; -1 none
	pre, post, dev int
}

var pyVersionRE = regexp.MustCompile(`^v?(\d+(?:\.\d+)*)(?:[-_.]?(a|alpha|b|beta|c|rc|pre|preview)[-_.]?(\d*))?(?:(?:-(\d+))|(?:[-_.]?(post|rev|r)[-_.]?(\d*)))?(?:[-_.]?dev[-_.]?(\d*))?$`)

// parsePyVersion reads a version as PEP 440 normalizes it.
func parsePyVersion(s string) (pyVersion, bool) {
	m := pyVersionRE.FindStringSubmatch(strings.ToLower(strings.TrimSpace(s)))
	if m == nil {
		return pyVersion{}, false
	}
	v := pyVersion{preKind: -1, pre: -1, post: -1, dev: -1}
	for _, part := range strings.Split(m[1], ".") {
		n, err := strconv.Atoi(part)
		if err != nil {
			return pyVersion{}, false
		}
		v.release = append(v.release, n)
	}
	if m[2] != "" {
		switch m[2] {
		case "a", "alpha":
			v.preKind = 0
		case "b", "beta":
			v.preKind = 1
		default:
			v.preKind = 2
		}
		v.pre = atoiOr0(m[3])
	}
	switch {
	case m[4] != "":
		v.post = atoiOr0(m[4])
	case m[5] != "":
		v.post = atoiOr0(m[6])
	}
	if strings.Contains(m[0], "dev") {
		v.dev = atoiOr0(m[7])
	}
	return v, true
}

func atoiOr0(s string) int {
	n, _ := strconv.Atoi(s)
	return n
}

// compareRelease compares release numbers, the shorter padded with zeros.
func compareRelease(a, b []int) int {
	for i := 0; i < max(len(a), len(b)); i++ {
		x, y := 0, 0
		if i < len(a) {
			x = a[i]
		}
		if i < len(b) {
			y = b[i]
		}
		if x != y {
			return cmpInt(x, y)
		}
	}
	return 0
}

func cmpInt(a, b int) int {
	switch {
	case a < b:
		return -1
	case a > b:
		return 1
	}
	return 0
}

// compare orders versions as PEP 440 does: a dev release before its pre-releases, those before
// the final release, and that before its post-releases.
func (v pyVersion) compare(w pyVersion) int {
	if c := compareRelease(v.release, w.release); c != 0 {
		return c
	}
	// The pre-release key: a bare dev release sorts first, a final release after every pre.
	key := func(x pyVersion) [2]int {
		switch {
		case x.preKind >= 0:
			return [2]int{x.preKind, x.pre}
		case x.post < 0 && x.dev >= 0:
			return [2]int{-1, 0}
		}
		return [2]int{3, 0}
	}
	kv, kw := key(v), key(w)
	if c := cmpInt(kv[0], kw[0]); c != 0 {
		return c
	}
	if c := cmpInt(kv[1], kw[1]); c != 0 {
		return c
	}
	if c := cmpInt(v.post, w.post); c != 0 {
		return c
	}
	// No dev part sorts after any dev release.
	dv, dw := v.dev, w.dev
	if dv < 0 {
		dv = int(^uint(0) >> 1)
	}
	if dw < 0 {
		dw = int(^uint(0) >> 1)
	}
	return cmpInt(dv, dw)
}

// pyClause is one clause of a specifier, such as ">=3.10" or "==3.*".
type pyClause struct {
	op      string
	version pyVersion
	raw     string // the version as written, for === and messages
	prefix  bool   // ==X.* or !=X.*
}

var pyClauseRE = regexp.MustCompile(`^(~=|===|==|!=|<=|>=|<|>)\s*(\S+)$`)

// pySpec is a version specifier: clauses that must all hold.
type pySpec []pyClause

// errPySpec is a requires-python Studio can't read. A release with one installs on the image's
// Python, as every release did before Studio read requires-python.
var errPySpec = errors.New("a requires-python Studio can't read")

// parsePySpec reads a specifier such as ">=3.10, <3.14". An empty one allows every version.
func parsePySpec(s string) (pySpec, error) {
	var out pySpec
	for _, part := range strings.Split(s, ",") {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		m := pyClauseRE.FindStringSubmatch(part)
		if m == nil {
			return nil, fmt.Errorf("%q isn't a version clause", part)
		}
		c := pyClause{op: m[1], raw: m[2]}
		text := m[2]
		if c.op == "===" {
			out = append(out, c)
			continue
		}
		if strings.HasSuffix(text, ".*") {
			switch c.op {
			case "==", "!=":
				c.prefix = true
			case ">=", "<":
				// A legacy form PEP 440 doesn't allow and older releases have, as >=3.6.*: the
				// series' bound, as >=3.6 and <3.6 read.
			default:
				return nil, fmt.Errorf("%q: only == and != take a .* version, and >= and < as a legacy form", part)
			}
			text = strings.TrimSuffix(text, ".*")
		}
		v, ok := parsePyVersion(text)
		if !ok {
			return nil, fmt.Errorf("%q isn't a version", m[2])
		}
		if c.op == "~=" && len(v.release) < 2 {
			return nil, fmt.Errorf("%q: ~= wants a version of two parts or more", part)
		}
		c.version = v
		out = append(out, c)
	}
	return out, nil
}

// allows reports whether every clause holds for v.
func (s pySpec) allows(v pyVersion, text string) bool {
	for _, c := range s {
		if !c.allows(v, text) {
			return false
		}
	}
	return true
}

func (c pyClause) allows(v pyVersion, text string) bool {
	switch c.op {
	case "===":
		return strings.EqualFold(strings.TrimSpace(text), c.raw)
	case "==", "!=":
		var eq bool
		if c.prefix {
			eq = prefixMatch(v, c.version)
		} else {
			eq = v.compare(c.version) == 0
		}
		return eq == (c.op == "==")
	case ">=":
		return v.compare(c.version) >= 0
	case "<=":
		return v.compare(c.version) <= 0
	case ">":
		return v.compare(c.version) > 0
	case "<":
		return v.compare(c.version) < 0
	case "~=":
		// ~=X.Y.Z is >=X.Y.Z, ==X.Y.*
		upper := c.version
		upper.release = upper.release[:len(upper.release)-1]
		upper.preKind, upper.pre, upper.post, upper.dev = -1, -1, -1, -1
		return v.compare(c.version) >= 0 && prefixMatch(v, upper)
	}
	return false
}

// prefixMatch reports whether v's release starts with p's release, as ==p.* asks.
func prefixMatch(v, p pyVersion) bool {
	for i, n := range p.release {
		x := 0
		if i < len(v.release) {
			x = v.release[i]
		}
		if x != n {
			return false
		}
	}
	return true
}

// String writes the specifier with its lower bounds first, as people read a range:
// "<3.15,>=3.14" becomes ">=3.14,<3.15".
func (s pySpec) String() string {
	rank := map[string]int{">=": 0, ">": 0, "~=": 1, "==": 1, "===": 1, "!=": 2, "<=": 3, "<": 3}
	sorted := slices.Clone(s)
	slices.SortStableFunc(sorted, func(a, b pyClause) int { return cmpInt(rank[a.op], rank[b.op]) })
	parts := make([]string, len(sorted))
	for i, c := range sorted {
		parts[i] = c.op + c.raw
	}
	return strings.Join(parts, ",")
}

// PythonFor picks the Python a release of a PyPI package runs on from its requires-python:
// empty for the image's, when it fits or the release says nothing, else the newest of
// agentproto.UVPythons that fits. It fails when none fits, naming the requirement, as in
// "pkg 1.0 needs Python >=3.16", and with errPySpec when it can't read the requirement, such as
// one with an epoch or a local label: the caller then keeps the image's Python.
func PythonFor(pkg, version, requires string) (string, error) {
	spec, err := parsePySpec(requires)
	if err != nil {
		return "", fmt.Errorf("%s %s has %w, %q: %v", pkg, version, errPySpec, requires, err)
	}
	if v, _ := parsePyVersion(agentproto.ImagePython); spec.allows(v, agentproto.ImagePython) {
		return "", nil
	}
	for _, p := range agentproto.UVPythons {
		if v, _ := parsePyVersion(p); spec.allows(v, p) {
			return p, nil
		}
	}
	return "", fmt.Errorf("%s %s needs Python %s, which neither the image's Python %s nor the ones uv %s installs (%s to %s) satisfy",
		pkg, version, spec, agentproto.ImagePython, agentproto.UVVersion,
		agentproto.UVPythons[len(agentproto.UVPythons)-1], agentproto.UVPythons[0])
}
