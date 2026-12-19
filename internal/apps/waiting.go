package apps

import (
	"html/template"
	"net/http"
)

// WriteWaiting answers with a page in an app's place while its port doesn't answer: it loads
// again by itself while the app starts. It runs no script and shows an app's words as text.
func WriteWaiting(w http.ResponseWriter, v AppState) {
	h := w.Header()
	h.Set("Content-Type", "text/html; charset=utf-8")
	h.Set("Cache-Control", "no-store")
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'")
	status := http.StatusServiceUnavailable
	if v.State == StateStarting {
		h.Set("Retry-After", "2")
	}
	w.WriteHeader(status)
	_ = waitingPage.Execute(w, v)
}

var waitingPage = template.Must(template.New("waiting").Parse(`<!doctype html><html lang="en"><head><meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
{{if eq .State "starting"}}<meta http-equiv="refresh" content="2">{{end}}<title>{{.Title}}</title>
<style>:root{color-scheme:light dark}body{font:15px/1.5 system-ui,sans-serif;margin:15vh auto 0;max-width:30rem;padding:0 1.5rem}h1{font-size:1.2rem;margin:0 0 .5rem}p{margin:.25rem 0;opacity:.8;overflow-wrap:anywhere}</style></head>
<body><h1>{{if eq .State "starting"}}Starting {{.Title}}…{{else if eq .State "failed"}}{{.Title}} didn’t start{{else}}{{.Title}} isn’t running{{end}}</h1>
{{if .Reason}}<p>{{.Reason}}</p>{{end}}
{{if eq .State "starting"}}<p>This page opens it as soon as it answers.</p>{{else}}<p>Open it from Studio’s Apps page to start it again.</p>{{end}}
</body></html>`))
