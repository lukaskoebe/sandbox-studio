package preview

import (
	"bytes"
	"encoding/json"
	"fmt"
	"html"
	"io"
	"math"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/lukaskoebe/sandbox-studio/internal/webauth"
)

// An app in a computer writes its own addresses as it sees them, such as
// http://localhost:3000/login from a base URL in its config. The browser showing the preview
// would take that to the user's own computer, so the proxy points the Location and Refresh
// headers that name the computer (a loopback or unspecified address, localhost, the computer's
// own name, or one of its preview hosts) at the preview of that port, keeping the path, query
// and fragment. Addresses on other sites are left as they are.

// Redirects is what the proxy needs to send a page to another port's preview. A nil
// Redirects knows no computer name, and sends such a page to the plain preview address, which
// only lets in a browser already logged in there.
type Redirects struct {
	// Auth logs a page an app sends to another port of the computer into that port's preview.
	Auth *webauth.Auth
	// Hostname is the computer's own name, which an app may write as it would localhost; ""
	// when unknown.
	Hostname func(sandboxID string) string
}

// origin is the preview a response answers, as the browser addressed it.
type origin struct {
	id       string
	port     int
	host     string // the Host the browser sent, keyed or not
	suffix   string // what follows ".localhost" in it: Studio's port, such as ":7878"
	scheme   string // how the browser reached Studio
	keyed    bool
	hostname string // the computer's own name, lowercase; "" when unknown
	auth     *webauth.Auth
}

// originOf is the preview that r, the request sent to the guest, came to.
func (rd *Redirects) originOf(r *http.Request) (origin, bool) {
	id, port, ok := Parse(r.Host)
	if !ok {
		return origin{}, false
	}
	o := origin{id: id, port: port, host: r.Host, scheme: "http", keyed: keyed(r.Host)}
	_, o.suffix, _ = strings.Cut(strings.ToLower(r.Host), ".localhost")
	// SetXForwarded wrote this from the browser's connection, over whatever the browser sent.
	if r.Header.Get("X-Forwarded-Proto") == "https" {
		o.scheme = "https"
	}
	if rd != nil {
		o.auth = rd.Auth
		if rd.Hostname != nil {
			o.hostname = strings.ToLower(rd.Hostname(id))
		}
	}
	return o, true
}

// local reports whether host, lowercase and without brackets, names the computer from inside it.
func (o origin) local(host string) bool {
	host = strings.TrimSuffix(host, ".")
	if host == "localhost" || (o.hostname != "" && host == o.hostname) {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && (ip.IsLoopback() || ip.IsUnspecified())
}

// computerPort reports whether u is an address of one of the computer's ports, which port,
// and whether it asks for HTTPS from a preview reached over plain HTTP, which the preview can't
// give: Studio speaks plain HTTP to the computer, and serves its previews over plain HTTP.
func (o origin) computerPort(u *url.URL) (port int, tls, ok bool) {
	if !webAddress(u) {
		return 0, false, false
	}
	scheme := u.Scheme
	if scheme == "" {
		scheme = o.scheme // "//localhost:3000/" goes on the page's own scheme
	}
	if id, p, isPreview := Parse(u.Host); isPreview {
		// A preview host of this computer on this Studio, such as one the app built from the
		// Host header of another port's request. Another computer's stays as it is.
		// An app that insists on HTTPS often builds its redirect from the Host header, which
		// is the preview's: following it to http would loop.
		_, suffix, _ := strings.Cut(strings.ToLower(u.Host), ".localhost")
		return p, scheme == "https" && o.scheme == "http", id == o.id && suffix == o.suffix
	}
	if !o.local(strings.ToLower(u.Hostname())) {
		return 0, false, false
	}
	p := u.Port()
	if p == "" {
		p = map[string]string{"http": "80", "https": "443"}[scheme]
	}
	n, err := strconv.Atoi(p)
	if err != nil || n < 1 || n > 65535 {
		return 0, false, false
	}
	return n, scheme == "https" && o.scheme == "http", true
}

// webAddress reports whether u is an http or https address with a host, scheme-relative
// included: one the browser would go to over the web.
func webAddress(u *url.URL) bool {
	return u.Host != "" && (u.Scheme == "http" || u.Scheme == "https" || u.Scheme == "")
}

// hostOf is the preview host of port, keyed like the one the browser came to.
func (o origin) hostOf(port int) string {
	if port == o.port {
		return o.host
	}
	host := fmt.Sprintf("%d-%s.localhost%s", port, o.id, o.suffix)
	if o.keyed && o.auth != nil {
		if k, err := o.auth.KeyedHost(host); err == nil {
			return k
		}
	}
	return host
}

// previewURL is u, an address of the computer, on the preview of port.
func (o origin) previewURL(port int, u *url.URL) *url.URL {
	out := &url.URL{Scheme: o.scheme, Host: o.hostOf(port), Path: u.Path, RawPath: u.RawPath,
		RawQuery: u.RawQuery, Fragment: u.Fragment, RawFragment: u.RawFragment}
	if out.Path == "" {
		out.Path = "/"
	}
	return out
}

// loginURL is u on the preview of another port, through a one-time login there, since that
// preview's cookie is its own, and reports whether it carries such a ticket: a response that
// names it must not be cached, or the browser would come back to a ticket already used. A
// keyed host needs none. embed logs in for a frame. The fragment stays on the login, and the
// browser keeps it across the login's redirect to the page.
func (o origin) loginURL(port int, u *url.URL, embed bool) (*url.URL, bool) {
	page := o.previewURL(port, u)
	if port == o.port || o.keyed || o.auth == nil {
		return page, false
	}
	token, err := o.auth.IssuePreviewRedirect(page.Host, o.id)
	if err != nil {
		return page, false
	}
	q := url.Values{"token": {token}}
	if next := page.RequestURI(); next != "/" {
		q.Set("next", next)
	}
	if embed {
		q.Set("embed", "1")
	}
	return &url.URL{Scheme: page.Scheme, Host: page.Host, Path: webauth.PreviewLoginPath, RawQuery: q.Encode(),
		Fragment: page.Fragment, RawFragment: page.RawFragment}, true
}

// ticketRefresh is the longest Refresh delay that goes through another port's login. The
// browser counts the delay from when the page has loaded, and the ticket lasts
// webauth.PreviewTicketLifetime from the response, so a longer one would find it gone.
const ticketRefresh = webauth.PreviewTicketLifetime / 2

// refreshDelay is the delay of a Refresh header as browsers read it, whole seconds up to the
// first other character; ok is false for one they ignore.
func refreshDelay(v string) (time.Duration, bool) {
	digits := v[:len(v)-len(strings.TrimLeft(v, "0123456789"))]
	switch {
	case digits == "":
		return 0, strings.HasPrefix(v, ".")
	case len(digits) > 6:
		return time.Duration(math.MaxInt64), true
	}
	n, _ := strconv.Atoi(digits)
	return time.Duration(n) * time.Second, true
}

// noStore keeps a response that hands out a one-time ticket out of every cache: a 301 or 308
// without caching headers, which browsers keep for good, would otherwise send the browser to
// a used ticket from then on.
func noStore(resp *http.Response) {
	resp.Header.Set("Cache-Control", "no-store")
	resp.Header.Del("Expires")
}

// isRedirect reports a status the browser follows the Location of.
func isRedirect(status int) bool {
	switch status {
	case http.StatusMovedPermanently, http.StatusFound, http.StatusSeeOther, http.StatusTemporaryRedirect, http.StatusPermanentRedirect:
		return true
	}
	return false
}

// redirect points the Location and Refresh headers of resp at the computer's previews, and
// reports whether it answered with a page of Studio's instead: in Studio's preview panel for a
// redirect to another port or another site, and for a redirect to HTTPS on the computer.
func (rd *Redirects) redirect(resp *http.Response) bool {
	req := resp.Request
	o, ok := rd.originOf(req)
	if !ok {
		return false
	}
	nav := req.Header.Get("Sec-Fetch-Mode") == "navigate"
	frame := nav && req.Header.Get("Sec-Fetch-Dest") == "iframe"
	if loc := resp.Header.Get("Location"); loc != "" {
		if u, err := url.Parse(loc); err == nil {
			follows := nav && isRedirect(resp.StatusCode)
			port, tls, ok := o.computerPort(u)
			switch {
			case ok && tls:
				// Following it would leave the preview, or loop on an app that insists on HTTPS.
				if follows {
					tlsPage(resp, o, port, u)
					return true
				}
			case ok && (!follows || port == o.port):
				resp.Header.Set("Location", o.previewURL(port, u).String())
			case ok && frame:
				portPage(resp, o, port, u)
				return true
			case ok && (resp.StatusCode == http.StatusTemporaryRedirect || resp.StatusCode == http.StatusPermanentRedirect) &&
				req.Method != http.MethodGet && req.Method != http.MethodHead:
				// The browser would send the body on to the login, which takes none.
				resp.Header.Set("Location", o.previewURL(port, u).String())
			case ok:
				to, ticket := o.loginURL(port, u, false)
				resp.Header.Set("Location", to.String())
				if ticket {
					noStore(resp)
				}
			case follows && frame && webAddress(u):
				awayPage(resp, o, u)
				return true
			}
		}
	}
	if refresh := resp.Header.Get("Refresh"); refresh != "" {
		if delay, raw, ok := parseRefresh(refresh); ok {
			if u, err := url.Parse(raw); err == nil {
				if port, tls, ok := o.computerPort(u); ok && !tls {
					to := o.previewURL(port, u)
					// A longer delay goes to the plain address, which a browser logged in
					// to that port takes: a ticket would be gone by the time it is used.
					if d, ok := refreshDelay(delay); ok && d <= ticketRefresh && nav && port != o.port {
						var ticket bool
						if to, ticket = o.loginURL(port, u, frame); ticket {
							noStore(resp)
						}
					}
					resp.Header.Set("Refresh", delay+"; url="+to.String())
				}
			}
		}
	}
	return false
}

// parseRefresh splits a Refresh header, "5; url=/next" or "0;/next" or "3, URL='/next'", into
// its delay and URL; ok is false without a URL.
func parseRefresh(v string) (delay, raw string, ok bool) {
	i := strings.IndexAny(v, ";,")
	if i < 0 {
		return "", "", false
	}
	delay, raw = strings.TrimSpace(v[:i]), strings.TrimSpace(v[i+1:])
	if len(raw) >= 3 && strings.EqualFold(raw[:3], "url") {
		if rest := strings.TrimSpace(raw[3:]); strings.HasPrefix(rest, "=") {
			raw = strings.TrimSpace(rest[1:])
		}
	}
	if len(raw) >= 2 && (raw[0] == '"' || raw[0] == '\'') && raw[len(raw)-1] == raw[0] {
		raw = raw[1 : len(raw)-1]
	}
	return delay, raw, raw != ""
}

// frameScript runs in a page of Studio's that stands in for a redirect in a frame. Only the
// frame of Studio's preview panel shows the page: its parent is the top window, on a loopback
// host at the preview's port (the frame's ancestor, where the browser names it), and of another
// origin than the page. Any other frame, such as one of the app's own, goes on to d.next at once,
// as the redirect would have. In the panel it posts d.post, if any, to Studio, and wires the
// page's buttons: Open in new tab asks Studio to open d.path in a tab of its own, Continue
// here goes to d.next.
const frameScript = `<script>(function(){var d=%s,T="studio-preview-nav";
var s=location.protocol+"//",q=location.port?":"+location.port:"",ok=[s+"localhost"+q,s+"127.0.0.1"+q,s+"[::1]"+q],a=location.ancestorOrigins;
if(a&&a.length)ok=ok.indexOf(a[0])>=0?[a[0]]:[];
var studio=window.parent!==window&&parent===top&&ok.length>0;if(studio)try{if(parent.location.href)studio=false}catch(e){}
if(!studio){location.replace(d.next);return}
function post(m){m.type=T;for(var i=0;i<ok.length;i++)try{parent.postMessage(m,ok[i])}catch(e){}}
document.getElementById("studio").hidden=false;if(d.post)post(d.post);
var o=document.getElementById("open");if(o)o.onclick=function(e){e.preventDefault();post({event:"open",path:d.path})};
var h=document.getElementById("here");if(h)h.onclick=function(e){e.preventDefault();location.replace(d.next)}})()</script>`

// pageStyle is the look of the pages the proxy answers with itself.
const pageStyle = `font:15px system-ui;margin:clamp(1rem,6vw,3rem);color:#444;max-width:40rem`

// studioPage answers in place of the app's response with a page of Studio's. The app's cookies
// stay, so a redirect that also signed in still does.
func studioPage(resp *http.Response, page []byte) {
	resp.Body.Close()
	resp.Body = io.NopCloser(bytes.NewReader(page))
	resp.ContentLength = int64(len(page))
	resp.StatusCode, resp.Status = http.StatusOK, "200 OK"
	for _, h := range []string{"Location", "Refresh", "Content-Encoding", "Content-Security-Policy",
		"Content-Security-Policy-Report-Only", "X-Frame-Options", "ETag", "Last-Modified", "Content-Disposition"} {
		resp.Header.Del(h)
	}
	resp.Header.Set("Content-Type", "text/html; charset=utf-8")
	resp.Header.Set("Content-Length", fmt.Sprint(len(page)))
	resp.Header.Set("Cache-Control", "no-store")
}

// framePage is a page for the panel's frame, hidden until frameScript finds itself there.
// Without scripts it goes on to next as the redirect would have.
func framePage(resp *http.Response, title, body, next string, data map[string]any) {
	data["next"] = next
	js, _ := json.Marshal(data)
	page := fmt.Appendf(nil, `<!doctype html><meta charset="utf-8"><title>%s</title>
<noscript><meta http-equiv="refresh" content="0;url=%s"></noscript>
<body style="%s"><div id="studio" hidden>%s</div>
`+webauth.FramedAt(frameScript, webauth.ShownAtFrom(resp.Request.Context())), html.EscapeString(title), html.EscapeString(next), pageStyle, body, js)
	studioPage(resp, page)
}

// portPage stands in for a redirect to another port in the panel's frame. It asks Studio to
// show that port, as a link there would (the bridge's link message): the panel switches to it,
// or says that nothing listens there. Elsewhere it goes on through that port's login.
func portPage(resp *http.Response, o origin, port int, u *url.URL) {
	// The panel reads a link to localhost:<port> as one to that port of the computer.
	where := (&url.URL{Scheme: "http", Host: "localhost:" + strconv.Itoa(port), Path: u.Path, RawPath: u.RawPath,
		RawQuery: u.RawQuery, Fragment: u.Fragment, RawFragment: u.RawFragment}).String()
	body := fmt.Sprintf(`<h1 style="font-size:1.2rem">The app sent you to port %d</h1>
<p>Port %d redirected to <code style="word-break:break-all">%s</code>, another port of this computer. Studio shows it here once something listens on port %d: if nothing does yet, start it, then reload.</p>`,
		port, o.port, html.EscapeString(u.String()), port)
	next, _ := o.loginURL(port, u, true) // the page is never stored (studioPage)
	framePage(resp, fmt.Sprintf("Opening port %d", port), body, next.String(),
		map[string]any{"post": map[string]string{"event": "link", "href": where}})
}

// awayPage stands in for a redirect to another site in the panel's frame. Sign-in pages, like
// many sites, refuse to be framed, which leaves the frame with the browser's error; and a
// cookie the app set in the frame, such as a sign-in's state, stays there. So the page offers
// to open the page that redirected in a tab of its own, where the app sends the browser on, or
// to go on in the frame.
func awayPage(resp *http.Response, o origin, u *url.URL) {
	path := ""
	if resp.Request.Method == http.MethodGet {
		path = resp.Request.URL.RequestURI()
	}
	button := `display:inline-block;margin:0 .5rem .5rem 0;padding:.4rem .8rem;border-radius:.4rem;text-decoration:none;font:inherit;cursor:pointer`
	body := fmt.Sprintf(`<h1 style="font-size:1.2rem">The app sent you to %s</h1>
<p>Port %d redirected to <code style="word-break:break-all">%s</code>. Sign-in pages and many other sites refuse to show inside Studio.</p>
<p>Open in new tab opens this page of the preview in a tab of its own, where the app sends you on and keeps its cookies, as a sign-in needs. Continue here tries it in this frame.</p>
<p><a id="open" href="#" style="%s;background:#222;color:#fff">Open in new tab</a><a id="here" href="%s" style="%s;border:1px solid #ccc;color:#222">Continue here</a></p>`,
		html.EscapeString(u.Host), o.port, html.EscapeString(u.String()), button, html.EscapeString(u.String()), button)
	framePage(resp, "Leaving the preview", body, u.String(), map[string]any{"path": path})
}

// tlsPage stands in for a redirect to HTTPS on port of the computer, or on its preview, in a
// tab as in a frame.
func tlsPage(resp *http.Response, o origin, port int, u *url.URL) {
	page := fmt.Appendf(nil, `<!doctype html><meta charset="utf-8"><title>The app asks for HTTPS</title>
<body style="%s"><h1 style="font-size:1.2rem">The app sent you to HTTPS</h1>
<p>Port %d redirected to <code style="word-break:break-all">%s</code>. Studio reaches the computer's ports and serves its previews over plain HTTP, so a preview can't follow it to HTTPS on port %d.</p>
<p>Have the app serve plain HTTP while you develop, such as by turning off its redirect to HTTPS, then reload. Each request tells it the preview came over HTTP, in X-Forwarded-Proto.</p>`,
		pageStyle, o.port, html.EscapeString(u.String()), port)
	studioPage(resp, page)
}

// ownDomain reports whether a cookie's Domain names the computer or the preview itself, as an
// app's cookie for localhost does: such a cookie is the preview's own, host-only.
func (o origin) ownDomain(domain string) bool {
	d := strings.ToLower(strings.TrimPrefix(strings.TrimSpace(domain), "."))
	host, _, err := net.SplitHostPort(o.host)
	if err != nil {
		host = o.host
	}
	return o.local(d) || d == strings.ToLower(host)
}
