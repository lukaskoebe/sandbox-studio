package artifacts

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"html"
	"path"
	"regexp"
	"sort"
	"strings"

	nethtml "golang.org/x/net/html"
)

// Inject adds Studio's frame script to an HTML page served under base: first in <head>, or
// before the first element of the body when the page has no <head>. theme and style are the
// look Studio's viewer asks for, or empty.
func Inject(page []byte, base, theme, style string) []byte {
	tag := fmt.Sprintf(`<script src="%s%s" data-base="%s"`, Prefix, FrameScript, html.EscapeString(base))
	if theme != "" {
		tag += ` data-theme="` + html.EscapeString(theme) + `"`
	}
	if style != "" {
		tag += ` data-style="` + html.EscapeString(style) + `"`
	}
	tag += "></script>"
	at := headEnd(page)
	out := make([]byte, 0, len(page)+len(tag))
	out = append(out, page[:at]...)
	out = append(out, tag...)
	return append(out, page[at:]...)
}

// headEnd is where a script goes first in page: right after <head>, or before the first element
// or text that isn't <html> or <head>, or at the end of what came before (a doctype, comments).
func headEnd(page []byte) int {
	z := nethtml.NewTokenizer(bytes.NewReader(page))
	at := 0
	for {
		tt := z.Next()
		raw := len(z.Raw())
		switch tt {
		case nethtml.ErrorToken:
			return at
		case nethtml.DoctypeToken, nethtml.CommentToken:
			at += raw
			continue
		case nethtml.TextToken:
			if len(bytes.TrimSpace(z.Raw())) == 0 {
				at += raw
				continue
			}
			return at
		case nethtml.StartTagToken, nethtml.SelfClosingTagToken:
			name, _ := z.TagName()
			switch string(name) {
			case "html":
				at += raw
				continue
			case "head":
				return at + raw
			}
			return at
		default:
			return at
		}
	}
}

// MaxInlined is the largest file of the artifact's version a download takes in: a larger one is
// left out and named at the top of the file.
const MaxInlined = 1 << 20

// maxInlinedTotal bounds what one download takes in, from the repository and Studio's files
// alike, counted as written (base64 for a data: address).
const maxInlinedTotal = 16 << 20

// maxDownload bounds a download: the page itself (at most studiorepo.MaxFileSize) and what it
// takes in.
const maxDownload = 24 << 20

// DownloadPolicy is the policy a downloaded page carries in a <meta>, first in its <head>, so
// opened from the disk it still reaches no network: its inline scripts and styles run, the
// files written in load from data: and blob: addresses, and nothing else loads.
const DownloadPolicy = "default-src 'none'; script-src 'unsafe-inline' blob:; style-src 'unsafe-inline'; " +
	"img-src data: blob:; font-src data:; media-src data: blob:; connect-src blob: data:; form-action 'none'; base-uri 'none'"

// Download makes an HTML artifact at path p one plain file: Studio's stylesheets and scripts it
// links are written in as <style> and <script>, its own relative ones too, pictures as data:
// addresses, and the files of its version its scripts name (a data.csv a chart fetches) as data
// a small script hands to fetch() and XMLHttpRequest. read reads a file of the same version:
// false for none, and nil contents for one larger than MaxInlined. Files over MaxInlined are left out and named in a comment at the top. commit names the
// version in that comment.
func Download(page []byte, p, commit string, read func(string) ([]byte, bool)) []byte {
	d := &downloader{from: p, read: read, data: map[string][]byte{}, cache: map[string]cached{}, written: map[string]bool{}, gone: map[string]bool{}}
	body := d.rewrite(page)
	var head strings.Builder
	fmt.Fprintf(&head, "<!-- %s, downloaded from Sandbox Studio at %s. -->\n", commentSafe(p), commentSafe(shortCommit(commit)))
	if len(d.left) > 0 {
		sort.Strings(d.left)
		fmt.Fprintf(&head, "<!-- Left out, larger than %d MB or too much in all: %s -->\n", MaxInlined>>20, commentSafe(strings.Join(d.left, ", ")))
	}
	if shim := d.fetchShim(); shim != "" {
		body = injectAt(body, shim)
	}
	// Last, so it is first in <head>.
	body = injectAt(body, `<meta http-equiv="Content-Security-Policy" content="`+DownloadPolicy+`">`)
	at := doctypeEnd(body)
	out := make([]byte, 0, len(body)+head.Len())
	out = append(out, body[:at]...)
	if at > 0 {
		out = append(out, '\n')
	}
	out = append(out, head.String()...)
	return append(out, body[at:]...)
}

func shortCommit(c string) string {
	if len(c) > 12 {
		return c[:12]
	}
	return c
}

func commentSafe(s string) string { return strings.ReplaceAll(s, "--", "- -") }

// injectAt adds tag where Inject adds the frame script.
func injectAt(page []byte, tag string) []byte {
	at := headEnd(page)
	out := make([]byte, 0, len(page)+len(tag))
	out = append(out, page[:at]...)
	out = append(out, tag...)
	return append(out, page[at:]...)
}

// doctypeEnd is the end of the page's doctype, or 0.
func doctypeEnd(page []byte) int {
	z := nethtml.NewTokenizer(bytes.NewReader(page))
	at := 0
	for {
		tt := z.Next()
		raw := len(z.Raw())
		switch tt {
		case nethtml.DoctypeToken:
			return at + raw
		case nethtml.TextToken:
			if len(bytes.TrimSpace(z.Raw())) == 0 {
				at += raw
				continue
			}
		}
		return 0
	}
}

type downloader struct {
	from  string
	read  func(string) ([]byte, bool)
	total int
	// data are the files of the version the page's scripts name, by repository path.
	data map[string][]byte
	left []string
	gone map[string]bool
	// cache has each file read once, by its name (a repository path, or /_studio/…).
	cache map[string]cached
	// written are the scripts and stylesheets written in already: a second <script> or <link>
	// of one is dropped.
	written map[string]bool
}

type cached struct {
	b  []byte
	ok bool
}

// resolve reads a page's reference: a file Studio serves (/_studio/… or a relative path that
// reaches _studio/ at the top), or a file of the repository relative to the page.
func (d *downloader) resolve(ref string) (repoPath string, studio bool, ok bool) {
	return resolveFrom(d.from, ref)
}

func resolveFrom(from, ref string) (repoPath string, studio bool, ok bool) {
	ref = strings.TrimSpace(ref)
	if ref == "" || strings.HasPrefix(ref, "#") || strings.HasPrefix(ref, "//") || scheme.MatchString(ref) {
		return "", false, false
	}
	ref, _, _ = strings.Cut(ref, "#")
	ref, _, _ = strings.Cut(ref, "?")
	if rest, found := strings.CutPrefix(ref, Prefix); found {
		return rest, true, Has(rest)
	}
	if strings.HasPrefix(ref, "/") {
		return "", false, false
	}
	p := path.Join(path.Dir(from), ref)
	if p == ".." || strings.HasPrefix(p, "../") {
		return "", false, false
	}
	if rest, found := strings.CutPrefix(p, "_studio/"); found {
		return rest, true, Has(rest)
	}
	return p, false, true
}

var scheme = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9+.-]*:`)

// load reads a reference's file within the limits; a file over them is named as left out.
func (d *downloader) load(ref string) ([]byte, string, bool) { return d.loadFrom(d.from, ref) }

// loadFrom is load for a reference in the file from. It reads each file once; what it costs the
// download is the caller's to charge.
func (d *downloader) loadFrom(from, ref string) ([]byte, string, bool) {
	p, studio, ok := resolveFrom(from, ref)
	if !ok {
		return nil, "", false
	}
	name := p
	if studio {
		name = Prefix + p
	}
	if c, seen := d.cache[name]; seen {
		return c.b, name, c.ok
	}
	var b []byte
	if studio {
		b, ok = file(p)
	} else if b, ok = d.read(p); ok && (b == nil || len(b) > MaxInlined) {
		d.leave(p)
		b, ok = nil, false
	}
	d.cache[name] = cached{b, ok}
	return b, name, ok
}

// charge counts n more bytes of name against what one download takes in: false, and name left
// out, past it.
func (d *downloader) charge(name string, n int) bool {
	if d.total+n > maxInlinedTotal {
		d.leave(name)
		return false
	}
	d.total += n
	return true
}

func (d *downloader) leave(p string) {
	if d.gone[p] {
		return
	}
	d.gone[p] = true
	d.left = append(d.left, p)
}

// rewrite writes the page with what it links written in.
func (d *downloader) rewrite(page []byte) []byte {
	z := nethtml.NewTokenizer(bytes.NewReader(page))
	var out bytes.Buffer
	skipScriptBody := false
	for {
		tt := z.Next()
		if tt == nethtml.ErrorToken {
			break
		}
		raw := append([]byte(nil), z.Raw()...)
		switch tt {
		case nethtml.StartTagToken, nethtml.SelfClosingTagToken:
			tok := z.Token()
			switch tok.Data {
			case "link":
				if css, ok := d.stylesheet(tok); ok {
					if css != "" {
						out.WriteString("<style>" + css + "</style>")
					}
					continue
				}
			case "script":
				if src := attr(tok, "src"); src != "" {
					if js, name, ok := d.load(src); ok {
						if d.written[name] {
							out.WriteString("<!-- " + commentSafe(name) + ": written in above -->")
							skipScriptBody = tt == nethtml.StartTagToken
							continue
						}
						if d.charge(name, len(js)) {
							d.written[name] = true
							if !strings.HasPrefix(name, Prefix) {
								// Studio's files name no files of the version.
								d.scan(string(js))
							}
							out.WriteString(scriptOpen(tok) + escapeScript(string(js)) + "</script>")
							skipScriptBody = tt == nethtml.StartTagToken
							continue
						}
					}
				}
			case "img", "source", "video", "audio":
				if changed, ok := d.media(tok); ok {
					out.WriteString(changed)
					continue
				}
			}
		case nethtml.EndTagToken:
			if skipScriptBody {
				name, _ := z.TagName()
				if string(name) == "script" {
					skipScriptBody = false
					continue
				}
			}
		case nethtml.TextToken:
			if skipScriptBody {
				continue
			}
			d.scan(string(raw))
		}
		out.Write(raw)
	}
	return out.Bytes()
}

func attr(t nethtml.Token, key string) string {
	for _, a := range t.Attr {
		if a.Key == key {
			return a.Val
		}
	}
	return ""
}

// scriptOpen is a <script> tag without its src, its other attributes kept.
func scriptOpen(t nethtml.Token) string {
	var b strings.Builder
	b.WriteString("<script")
	for _, a := range t.Attr {
		if a.Key == "src" || a.Key == "integrity" || a.Key == "crossorigin" || a.Key == "defer" || a.Key == "async" {
			continue
		}
		fmt.Fprintf(&b, ` %s="%s"`, a.Key, html.EscapeString(a.Val))
	}
	b.WriteString(">")
	return b.String()
}

var scriptEnd = regexp.MustCompile(`(?i)</(script)`)

// escapeScript keeps a script's text from ending its <script> early.
func escapeScript(js string) string { return scriptEnd.ReplaceAllString(js, `<\/$1`) }

var styleEnd = regexp.MustCompile(`(?i)</(style)`)

// stylesheet reads a <link rel=stylesheet> the download can write in, its url()s made data:.
func (d *downloader) stylesheet(t nethtml.Token) (string, bool) {
	rel := strings.ToLower(attr(t, "rel"))
	if !strings.Contains(" "+rel+" ", " stylesheet ") {
		return "", false
	}
	href := attr(t, "href")
	b, where, ok := d.load(href)
	if !ok {
		return "", false
	}
	if d.written[where] {
		// Written in above already.
		return "", true
	}
	if !d.charge(where, len(b)) {
		return "", false
	}
	d.written[where] = true
	css := d.cssURLs(string(b), where)
	return styleEnd.ReplaceAllString(css, `<\/$1`), true
}

var cssURL = regexp.MustCompile(`url\(\s*(['"]?)([^'")]+)(['"]?)\s*\)`)

// cssURLs makes the url()s of a stylesheet at where (a repository path, or /_studio/…) data:
// addresses.
func (d *downloader) cssURLs(css, where string) string {
	return cssURL.ReplaceAllStringFunc(css, func(m string) string {
		sub := cssURL.FindStringSubmatch(m)
		ref := sub[2]
		if strings.HasPrefix(ref, "data:") || strings.HasPrefix(ref, "#") || scheme.MatchString(ref) {
			return m
		}
		var b []byte
		var name string
		if rest, ok := strings.CutPrefix(where, Prefix); ok {
			target := path.Join(path.Dir(rest), ref)
			if strings.HasPrefix(ref, Prefix) {
				target = strings.TrimPrefix(ref, Prefix)
			}
			var found bool
			if b, name, found = d.loadFrom("", Prefix+target); !found {
				return m
			}
		} else {
			var found bool
			if b, name, found = d.loadFrom(where, ref); !found {
				return m
			}
		}
		if !d.charge(name, base64.StdEncoding.EncodedLen(len(b))) {
			return m
		}
		return `url("data:` + ContentType(name) + ";base64," + base64.StdEncoding.EncodeToString(b) + `")`
	})
}

// media makes a picture's, video's or sound's relative src a data: address.
func (d *downloader) media(t nethtml.Token) (string, bool) {
	src := attr(t, "src")
	if src == "" {
		return "", false
	}
	b, name, ok := d.load(src)
	if !ok || !d.charge(name, base64.StdEncoding.EncodedLen(len(b))) {
		return "", false
	}
	var out strings.Builder
	out.WriteString("<" + t.Data)
	for _, a := range t.Attr {
		v := a.Val
		if a.Key == "src" {
			v = "data:" + ContentType(name) + ";base64," + base64.StdEncoding.EncodeToString(b)
		}
		fmt.Fprintf(&out, ` %s="%s"`, a.Key, html.EscapeString(v))
	}
	if t.Type == nethtml.SelfClosingTagToken {
		out.WriteString(" /")
	}
	out.WriteString(">")
	return out.String(), true
}

// quoted finds the strings of a script that look like a relative path to a data file.
var quoted = regexp.MustCompile("[\"'`]([^\"'`\\s<>]{1,512}\\.(?i:csv|tsv|json|geojson|txt|md|xml|svg|png|jpe?g|gif|webp))[\"'`]")

// scan notes the files of the version a script names, which it may fetch.
func (d *downloader) scan(js string) {
	for _, m := range quoted.FindAllStringSubmatch(js, -1) {
		p, studio, ok := d.resolve(m[1])
		if !ok || studio {
			continue
		}
		if _, seen := d.data[p]; seen {
			continue
		}
		if b, name, ok := d.load(m[1]); ok && d.charge(name, base64.StdEncoding.EncodedLen(len(b))) {
			d.data[p] = b
		}
	}
}

// fetchShim is the script that answers fetch() and XMLHttpRequest for the files written in,
// from blob: addresses; none when there are none.
func (d *downloader) fetchShim() string {
	if len(d.data) == 0 {
		return ""
	}
	type entry struct {
		Type string `json:"t"`
		Data string `json:"d"`
	}
	files := map[string]entry{}
	for p, b := range d.data {
		files[p] = entry{Type: ContentType(p), Data: base64.StdEncoding.EncodeToString(b)}
	}
	j, _ := json.Marshal(files)
	from, _ := json.Marshal(d.from)
	return "<script>/* Files of this artifact's version, written in by Sandbox Studio's download. */(function(){" +
		"var files=" + escapeScript(string(j)) + ",from=" + string(from) + ",urls={},origin='https://artifact.invalid/';" +
		"for(var p in files){var s=atob(files[p].d),a=new Uint8Array(s.length);for(var i=0;i<s.length;i++)a[i]=s.charCodeAt(i);" +
		"urls[p]=URL.createObjectURL(new Blob([a],{type:files[p].t}));}" +
		"function map(u){try{var s=String(u);if(/^[a-z][a-z0-9+.-]*:/i.test(s)||s.slice(0,2)==='//')return u;" +
		"var r=new URL(s,origin+from);var p=decodeURIComponent(r.pathname.slice(1));return urls[p]||u;}catch(e){return u;}}" +
		"var f=window.fetch;if(f)window.fetch=function(i,o){if(typeof i==='string'||i instanceof URL)i=map(i);return f.call(this,i,o);};" +
		"var x=XMLHttpRequest.prototype.open;XMLHttpRequest.prototype.open=function(m,u){var a=Array.prototype.slice.call(arguments);a[1]=map(u);return x.apply(this,a);};" +
		"})();</script>"
}
