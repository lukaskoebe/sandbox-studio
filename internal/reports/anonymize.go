package reports

import (
	"net"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

// Name is a word Studio knows identifies the user, and what stands in for it in a report.
type Name struct {
	Text  string // as it may appear, matched ignoring case
	Label string // such as computer or teammate, shown as <computer>
}

// minName is the shortest known name that is replaced: a teammate called "Al" would take
// every "al" in the text with it.
const minName = 3

var (
	secretPattern = regexp.MustCompile(`\b(?:` +
		`sk-[A-Za-z0-9_-]{16,}` + // Anthropic and OpenAI keys
		`|gh[pousr]_[A-Za-z0-9]{20,}|github_pat_[A-Za-z0-9_]{20,}` +
		`|glpat-[A-Za-z0-9_-]{16,}` +
		`|xox[abprs]-[A-Za-z0-9-]{10,}` +
		`|AKIA[0-9A-Z]{16}` +
		`|eyJ[A-Za-z0-9_-]{8,}\.eyJ[A-Za-z0-9_-]{8,}\.[A-Za-z0-9_-]{8,}` + // a JWT
		`)`)
	// A long run of letters and digits mixing both cases and digits reads as a token; commit
	// hashes are lowercase hex, so they stay.
	tokenPattern = regexp.MustCompile(`\b[A-Za-z0-9+/_-]{32,}={0,2}`)
	emailPattern = regexp.MustCompile(`[A-Za-z0-9._%+-]+@[A-Za-z0-9.-]+\.[A-Za-z]{2,}`)
	urlPattern   = regexp.MustCompile(`\b(?:https?|ssh|git)://[^\s<>"'()\[\]{}` + "`" + `]+`)
	scpPattern   = regexp.MustCompile(`\b[A-Za-z0-9._-]+@([A-Za-z0-9.-]+\.[A-Za-z]{2,}):[A-Za-z0-9._/-]+`)
	ipv4Pattern  = regexp.MustCompile(`\b(?:\d{1,3}\.){3}\d{1,3}(?:/\d{1,2})?\b`)
	// IPv6: at least three groups and a "::", or all eight; times such as 12:30:45 have neither.
	ipv6Pattern = regexp.MustCompile(`(?i)\b(?:[0-9a-f]{1,4}:){1,7}:(?:[0-9a-f]{1,4}(?::[0-9a-f]{1,4})*)?\b|\b(?:[0-9a-f]{1,4}:){7}[0-9a-f]{1,4}\b`)
	homePattern = regexp.MustCompile(`(/home/|/Users/|[A-Za-z]:\\Users\\|[A-Za-z]:/Users/)([^/\\\s:'"]+)`)
	workspace   = regexp.MustCompile(`/workspace/([^/\s:'"]+)`)
	// A host under a suffix for private use names a machine on someone's network, never a
	// public service: git.corp.internal, nas.local, printer.lan.
	privateHostPattern = regexp.MustCompile(`(?i)\b(?:[a-z0-9](?:[a-z0-9-]*[a-z0-9])?\.)+(?:internal|local|localdomain|lan|home|corp|intranet)\b`)
	// An HTTP header's credentials: the scheme stays, the value goes.
	authPattern   = regexp.MustCompile(`(?i)\b((?:proxy-)?authorization)(\s*[:=]\s*"?)((?:basic|bearer|token|digest|negotiate)\s+)?([^\s",]+)`)
	cookiePattern = regexp.MustCompile(`(?i)\b(set-cookie|cookie)(\s*[:=]\s*"?)([^\r\n"]+)`)

	// The rules below are the Replacer's only, for logs: a report's text is the user's own,
	// which they read before sending it, while a log holds what nobody looked at.

	// A host under a public top-level domain, such as jira.example.com in "lookup
	// jira.example.com: no such host". Lower case only, and not the ones that are also file
	// extensions (.sh, .so, .cc, .rs, .pl, .md, .py, .zip): main.go, install.sh, studio.log
	// stay.
	fqdnPattern = regexp.MustCompile(`\b(?:[a-z0-9](?:[a-z0-9-]*[a-z0-9])?\.)+(?:com|org|net|io|dev|app|co|ai|de|uk|eu|fr|nl|ch|at|us|ca|au|jp|cn|ru|br|es|it|se|fi|dk|be|cz|ie|nz|xyz|tech|cloud|online|site|gg|tv|me|ly|gov|edu)\b`)
	// A run of lower-case hex: a commit, a key's fingerprint, a token or a session ID.
	hexPattern = regexp.MustCompile(`\b[0-9a-f]{32,}\b`)
	// A log line's key=value naming a host, a repository, a branch or a secret.
	keyPattern = regexp.MustCompile(`\b(host|origin|remote|repo|repository|owner|ref|branch|secret)=("(?:[^"\\]|\\.)*"|[^\s"]+)`)
	// An absolute path, whose first segment says whether it is the system's (/usr, /tmp) or
	// someone's (/mnt/projects/acme, /srv/customer).
	pathPattern = regexp.MustCompile(`(^|[\s"'=(\[,])(/[A-Za-z0-9._-]+)(/[^\s"'<>,;:)\]]+)`)
)

// publicDomains are the services whose hosts, and subdomains, a log keeps: Studio, its agents
// and the usual package registries talk to them, and they say nothing about whose project it
// was. Go's module hosts are here for the stacks of crash files.
var publicDomains = []string{
	"github.com", "githubusercontent.com", "gitlab.com", "codeberg.org", "bitbucket.org",
	"npmjs.org", "npmjs.com", "pypi.org", "pythonhosted.org", "golang.org", "go.dev", "crates.io",
	"rubygems.org", "apache.org", "debian.org", "ubuntu.com", "docker.io", "docker.com", "ghcr.io",
	"jdx.dev", "nodejs.org", "anthropic.com", "claude.ai", "claude.com", "openai.com", "chatgpt.com",
	"microsandbox.dev", "googleapis.com", "google.com", "gstatic.com", "huggingface.co",
	"modernc.org", "gopkg.in", "go.opentelemetry.io", "k8s.io", "sigs.k8s.io",
}

// publicHost is whether host is one of the publicDomains or under one.
func publicHost(host string) bool {
	if _, ok := publicHosts[host]; ok {
		return true
	}
	for _, d := range publicDomains {
		if host == d || strings.HasSuffix(host, "."+d) {
			return true
		}
	}
	return false
}

// systemRoots are the first segments of absolute paths a log keeps whole: the system's own
// directories, Studio's guest paths, and the web UI's and API's routes.
var systemRoots = map[string]bool{
	"usr": true, "bin": true, "sbin": true, "etc": true, "proc": true, "sys": true, "dev": true,
	"tmp": true, "var": true, "opt": true, "run": true, "lib": true, "lib32": true, "lib64": true,
	"libx32": true, "boot": true, "home": true, "Users": true, "root": true, "nix": true, "snap": true,
	"System": true, "Library": true, "Applications": true, "private": true, "workspace": true,
	"api": true, "e": true, "assets": true, "ws": true, "healthz": true,
}

// commonBranches name no one's work, and "main" is in every Go file name.
var commonBranches = map[string]bool{"main": true, "master": true, "develop": true, "dev": true, "trunk": true, "HEAD": true}

// publicHosts keep their name in a report, and registries their path too: they say which
// service misbehaved without saying whose project it was.
var publicHosts = map[string]bool{
	"github.com": false, "gitlab.com": false, "codeberg.org": false, "bitbucket.org": false,
	"api.github.com": false, "raw.githubusercontent.com": false, "objects.githubusercontent.com": false,
	"registry.npmjs.org": true, "www.npmjs.com": true, "pypi.org": true, "files.pythonhosted.org": true,
	"proxy.golang.org": true, "sum.golang.org": true, "crates.io": true, "static.crates.io": true,
	"rubygems.org": true, "repo.maven.apache.org": true, "deb.debian.org": true, "security.debian.org": true,
	"archive.ubuntu.com": true, "registry-1.docker.io": true, "auth.docker.io": true, "docker.io": true,
	"ghcr.io": true, "mise.jdx.dev": true, "mise-versions.jdx.dev": true, "nodejs.org": true,
	"api.anthropic.com": true, "claude.ai": true, "console.anthropic.com": true, "api.openai.com": true,
	"chatgpt.com": true, "docs.anthropic.com": true,
}

// Anonymize takes out of text what could tell who sent it: the names Studio knows (the
// computer's, the teammate's, repositories and hosts), email addresses, IP addresses, the
// user part of home folders, the names of projects under /workspace, hosts that aren't
// public services, credentials in HTTP headers, and secrets. It returns the text and how many
// things it replaced. Every replacement is its kind's label, such as <host>.
func Anonymize(text string, names []Name) (string, int) {
	return anonymize(text, names, false, func(label, _ string) string { return "<" + label + ">" })
}

// Replacer anonymizes as Anonymize does, but gives each value a stand-in of its own that
// stays the same for every text it replaces: the first host it meets reads <host-1> wherever
// it appears, the next <host-2>. Diagnostics reports use it, so a log still says which lines
// are about the same computer. The zero value is ready to use; it is not safe for concurrent
// use.
type Replacer struct {
	seen map[string]string // label and value, lower case, → stand-in
	next map[string]int    // label → the last number given
}

// Anonymize replaces what Anonymize would, each value by its own numbered stand-in, and what a
// log holds besides: every host under a public top-level domain other than the publicDomains,
// runs of 32 or more hex digits, the values of host=, repo=, ref=, branch= and secret= keys,
// and absolute paths outside the systemRoots after their first segment.
func (r *Replacer) Anonymize(text string, names []Name) (string, int) {
	return anonymize(text, names, true, r.stand)
}

func (r *Replacer) stand(label, value string) string {
	if r.seen == nil {
		r.seen, r.next = map[string]string{}, map[string]int{}
	}
	key := label + "\x00" + strings.ToLower(value)
	if s, ok := r.seen[key]; ok {
		return s
	}
	r.next[label]++
	s := "<" + label + "-" + strconv.Itoa(r.next[label]) + ">"
	r.seen[key] = s
	return s
}

// anonymize is Anonymize with stand giving the stand-in for a value of a kind (label), and
// strict adding the rules for logs. Secret values go first, so no pattern takes part of one.
func anonymize(text string, names []Name, strict bool, stand func(label, value string) string) (string, int) {
	n := 0
	// A pattern that needs a word the text lacks is skipped: each costs about 0.1 s a MiB.
	lower := asciiLower(text)
	has := func(words ...string) bool {
		for _, w := range words {
			if strings.Contains(lower, w) {
				return true
			}
		}
		return false
	}
	sub := func(re *regexp.Regexp, s string, f func(m string) string) string {
		return re.ReplaceAllStringFunc(s, func(m string) string {
			r := f(m)
			if r != m {
				n++
			}
			return r
		})
	}
	var secrets, others []Name
	for _, nm := range names {
		if nm.Label == "secret" {
			secrets = append(secrets, nm)
		} else {
			others = append(others, nm)
		}
	}
	text = replaceNames(text, secrets, false, &n, stand)
	if has("sk-", "gh", "glpat-", "xox", "akia", "eyj") {
		text = sub(secretPattern, text, func(m string) string { return stand("secret", m) })
	}
	if has("authorization") {
		text = sub(authPattern, text, func(m string) string {
			g := authPattern.FindStringSubmatch(m)
			return g[1] + g[2] + g[3] + stand("secret", g[4])
		})
	}
	if has("cookie") {
		text = sub(cookiePattern, text, func(m string) string {
			g := cookiePattern.FindStringSubmatch(m)
			return g[1] + g[2] + stand("secret", g[3])
		})
	}
	text = sub(tokenPattern, text, func(m string) string {
		if looksLikeToken(m) {
			return stand("secret", m)
		}
		return m
	})
	if has("://") {
		text = sub(urlPattern, text, func(m string) string { return anonymizeURL(m, stand) })
	}
	if has("@") {
		text = sub(scpPattern, text, func(m string) string {
			g := scpPattern.FindStringSubmatch(m)
			host := strings.ToLower(g[1])
			if _, ok := publicHosts[host]; !ok {
				host = stand("host", host)
			}
			return "git@" + host + ":" + stand("repository", m[strings.LastIndexByte(m, ':')+1:])
		})
	}
	if strict {
		text = sub(keyPattern, text, func(m string) string { return keyValue(m, stand) })
	}
	text = privateHosts(text, privateHostPattern, &n, stand)
	if has("@") {
		text = sub(emailPattern, text, func(m string) string {
			if strings.HasPrefix(m, "git@") {
				return m // an SSH remote's user, kept above
			}
			return stand("email", m)
		})
	}
	if strict {
		text = privateHosts(text, fqdnPattern, &n, stand)
		text = sub(hexPattern, text, func(m string) string { return stand("hex", m) })
	}
	text = sub(ipv4Pattern, text, func(m string) string {
		ip := net.ParseIP(strings.Split(m, "/")[0])
		if ip == nil || ip.IsLoopback() || ip.IsUnspecified() {
			return m
		}
		return stand("ip", m)
	})
	text = sub(ipv6Pattern, text, func(m string) string {
		ip := net.ParseIP(m)
		if ip == nil || ip.IsLoopback() || ip.IsUnspecified() {
			return m
		}
		return stand("ip", m)
	})
	if has("/home/", "/users/", "\\users\\") {
		text = sub(homePattern, text, func(m string) string {
			g := homePattern.FindStringSubmatch(m)
			if g[2] == "agent" || strings.HasPrefix(g[2], "<") {
				return m
			}
			return g[1] + stand("user", g[2])
		})
	}
	text = sub(workspace, text, func(m string) string {
		if strings.HasPrefix(m, "/workspace/<") {
			return m
		}
		return "/workspace/" + stand("project", strings.TrimPrefix(m, "/workspace/"))
	})
	if strict {
		text = sub(pathPattern, text, func(m string) string {
			g := pathPattern.FindStringSubmatch(m)
			rest := strings.TrimRight(g[3], ".")
			if systemRoots[g[2][1:]] || strings.Trim(rest, "/") == "" {
				return m
			}
			return g[1] + g[2] + "/" + stand("path", strings.TrimPrefix(rest, "/")) + g[3][len(rest):]
		})
	}
	return replaceNames(text, others, true, &n, stand), n
}

// keyValue replaces the value of a log line's key=value as its key says: a host that isn't
// public, a repository, a branch other than the usual ones, a secret's name.
func keyValue(m string, stand func(label, value string) string) string {
	g := keyPattern.FindStringSubmatch(m)
	key, v, quote := g[1], g[2], ""
	if strings.HasPrefix(v, `"`) {
		v, quote = strings.Trim(v, `"`), `"`
	}
	if v == "" || strings.Contains(v, "<") {
		return m
	}
	var out string
	switch key {
	case "host", "origin", "remote":
		host, port := v, ""
		if h, p, err := net.SplitHostPort(v); err == nil {
			host, port = h, ":"+p
		}
		if strings.Contains(host, "/") || net.ParseIP(host) != nil || publicHost(strings.ToLower(host)) ||
			host == "localhost" || strings.HasSuffix(strings.ToLower(host), "studio.internal") {
			return m // a URL is the URL rule's, an IP address the IP rule's
		}
		out = stand("host", strings.ToLower(host)) + port
	case "repo", "repository", "owner":
		out = stand("repository", v)
	case "ref", "branch":
		b := strings.TrimPrefix(strings.TrimPrefix(v, "refs/heads/"), "refs/tags/")
		if commonBranches[b] || hexPattern.MatchString(b) {
			return m
		}
		out = strings.TrimSuffix(v, b) + stand("branch", b)
	case "secret":
		out = stand("secret-name", v)
	}
	return key + "=" + quote + out + quote
}

// replaceNames replaces each of names wherever it appears, ignoring case, the longest first so
// that a repository named after its computer is replaced whole. Bounded, a name counts only as
// a word of its own, and never inside a stand-in already put in (<computer-1>); unbounded, as
// secret values are, anywhere. It searches the text once per name, with strings.Index on a
// lower-case copy, as a log of a few MiB and a hundred names must take a moment, not minutes.
func replaceNames(text string, names []Name, bounded bool, n *int, stand func(label, value string) string) string {
	if len(names) == 0 || text == "" {
		return text
	}
	type match struct {
		start, end int
		label      string
	}
	// One of each name, longest first.
	seen := map[string]bool{}
	var list []Name
	for _, nm := range names {
		t := strings.TrimSpace(nm.Text)
		key := strings.ToLower(t)
		if utf8.RuneCountInString(t) < minName || strings.EqualFold(t, "agent") || seen[key] {
			continue
		}
		seen[key] = true
		list = append(list, Name{Text: t, Label: nm.Label})
	}
	slices.SortStableFunc(list, func(a, b Name) int { return len(b.Text) - len(a.Text) })

	lower := asciiLower(text)
	taken := make([]bool, len(text))
	var found []match
	for _, nm := range list {
		var at [][]int
		if isASCII(nm.Text) {
			needle := asciiLower(nm.Text)
			for from := 0; ; {
				i := strings.Index(lower[from:], needle)
				if i < 0 {
					break
				}
				at = append(at, []int{from + i, from + i + len(needle)})
				from += i + 1
			}
		} else {
			at = regexp.MustCompile(`(?i)`+regexp.QuoteMeta(nm.Text)).FindAllStringIndex(text, -1)
		}
		label := ""
		for _, m := range at {
			if bounded && !wordAt(text, m[0], m[1]) || slices.Contains(taken[m[0]:m[1]], true) {
				continue
			}
			for i := m[0]; i < m[1]; i++ {
				taken[i] = true
			}
			if label == "" {
				label = stand(nm.Label, nm.Text)
			}
			found = append(found, match{m[0], m[1], label})
		}
	}
	if len(found) == 0 {
		return text
	}
	slices.SortFunc(found, func(a, b match) int { return a.start - b.start })
	var b strings.Builder
	last := 0
	for _, m := range found {
		b.WriteString(text[last:m.start])
		b.WriteString(m.label)
		last = m.end
	}
	b.WriteString(text[last:])
	*n += len(found)
	return b.String()
}

// wordAt is whether text[start:end] stands as a word of its own, outside a stand-in.
func wordAt(text string, start, end int) bool {
	if start > 0 {
		r, _ := utf8.DecodeLastRuneInString(text[:start])
		if r == '<' || r == '_' || unicode.IsLetter(r) || unicode.IsDigit(r) {
			return false
		}
	}
	if end < len(text) {
		r, _ := utf8.DecodeRuneInString(text[end:])
		if r == '>' || r == '_' || unicode.IsLetter(r) || unicode.IsDigit(r) {
			return false
		}
	}
	return true
}

// asciiLower lowers the ASCII letters of s only, so that byte offsets stay the same.
func asciiLower(s string) string {
	b := []byte(s)
	for i, c := range b {
		if c >= 'A' && c <= 'Z' {
			b[i] = c + 'a' - 'A'
		}
	}
	return string(b)
}

func isASCII(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] >= utf8.RuneSelf {
			return false
		}
	}
	return true
}

// looksLikeToken is whether a long run of characters mixes upper case, lower case and digits,
// as keys do and words, paths and hex hashes don't.
func looksLikeToken(s string) bool {
	var upper, lower, digit bool
	for _, r := range s {
		switch {
		case r >= 'A' && r <= 'Z':
			upper = true
		case r >= 'a' && r <= 'z':
			lower = true
		case r >= '0' && r <= '9':
			digit = true
		}
	}
	return upper && lower && digit
}

// anonymizeURL keeps a URL's scheme, and its host where that is a public service or one of
// Studio's own; it drops credentials, query and fragment, and the path except on registries
// and Studio's hosts, since a path names the user's repository or page.
func anonymizeURL(raw string, stand func(label, value string) string) string {
	trail := ""
	for strings.ContainsAny(raw[len(raw)-1:], ".,;:!?") {
		trail = raw[len(raw)-1:] + trail
		raw = raw[:len(raw)-1]
	}
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" {
		return stand("url", raw) + trail
	}
	host := strings.ToLower(u.Hostname())
	keepPath, public := publicHosts[host]
	studio := host == "studio.internal" || strings.HasSuffix(host, ".studio.internal")
	local := host == "localhost" || host == "127.0.0.1" || host == "::1"
	out := u.Scheme + "://"
	switch {
	case studio, local, public:
		out += u.Host
	default:
		out += stand("host", host)
	}
	switch {
	case u.Path == "" || u.Path == "/":
		out += u.Path
	case host == "git.studio.internal":
		// git.studio.internal/<forge>/<owner>/<repo>.git
		out += "/" + stand("forge", firstSegment(u.Path)) + "/" + stand("repository", u.Path)
	case studio || local || keepPath:
		out += u.EscapedPath()
	default:
		out += "/" + stand("path", u.Path)
	}
	return out + trail
}

// privateHosts replaces the hosts under a suffix for private use that the URL and SSH remote
// rules left, but not Studio's own, nor a file name such as .env.local or settings.local.json.
// With fqdnPattern it replaces the hosts under a public top-level domain that aren't public
// services, nor an email's domain, nor a name inside a path, which the path rule takes.
func privateHosts(text string, pattern *regexp.Regexp, n *int, stand func(label, value string) string) string {
	var b strings.Builder
	last := 0
	for _, m := range pattern.FindAllStringIndex(text, -1) {
		host := strings.ToLower(text[m[0]:m[1]])
		before, after := text[:m[0]], text[m[1]:]
		file := strings.HasSuffix(before, ".") || len(after) > 1 && after[0] == '.' && isLetter(after[1])
		if file || host == "studio.internal" || strings.HasSuffix(host, ".studio.internal") || strings.Contains(host, "<") ||
			pattern == fqdnPattern && (publicHost(host) || strings.HasSuffix(before, "@") || strings.HasSuffix(before, "/")) {
			continue
		}
		b.WriteString(text[last:m[0]])
		b.WriteString(stand("host", host))
		last = m[1]
		*n++
	}
	b.WriteString(text[last:])
	return b.String()
}

func isLetter(c byte) bool { return c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' }

// firstSegment is the first segment of a URL's path.
func firstSegment(p string) string {
	p = strings.TrimPrefix(p, "/")
	if i := strings.IndexByte(p, '/'); i >= 0 {
		return p[:i]
	}
	return p
}
