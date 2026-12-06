package remote

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestGuard(t *testing.T) {
	const host = "studio-host.fritz.box:7881"
	hosts := func() []string { return []string{host, "studio-host.local:7881", "192.168.178.20:7881"} }
	ok := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) })
	g := Guard(hosts, ok)
	cases := []struct {
		name    string
		method  string
		host    string
		path    string
		headers map[string]string
		want    int
	}{
		{"the name", "GET", host, "/api/environments", nil, 200},
		{"the name, any case", "GET", "Studio-Host.Fritz.Box:7881", "/", nil, 200},
		{"the address", "GET", "192.168.178.20:7881", "/", nil, 200},
		{"a rebinding name", "GET", "evil.example:7881", "/api/environments", nil, 421},
		{"localhost", "GET", "localhost:7881", "/api/environments", nil, 421},
		{"loopback's main host", "GET", "127.0.0.1:7878", "/api/environments", nil, 421},
		{"a preview host", "GET", "app-3000.localhost:7881", "/", nil, 421},
		{"the name on another port", "GET", "studio-host.fritz.box:7878", "/", nil, 421},
		{"no Host", "GET", "", "/", nil, 421},
		{"POST with the exact origin", "POST", host, "/api/x", map[string]string{"Origin": "https://" + host}, 200},
		{"POST without Origin", "POST", host, "/api/x", nil, 403},
		{"POST from http", "POST", host, "/api/x", map[string]string{"Origin": "http://" + host}, 403},
		{"POST from another name of the host", "POST", host, "/api/x", map[string]string{"Origin": "https://192.168.178.20:7881"}, 403},
		{"POST from another site", "POST", host, "/api/x", map[string]string{"Origin": "https://evil.example"}, 403},
		{"DELETE from null", "DELETE", host, "/api/x", map[string]string{"Origin": "null"}, 403},
		{"upgrade with the exact origin", "GET", host, "/api/t/attach", map[string]string{"Origin": "https://" + host, "Connection": "Upgrade", "Upgrade": "websocket"}, 200},
		{"upgrade without Origin", "GET", host, "/api/t/attach", map[string]string{"Connection": "keep-alive, Upgrade", "Upgrade": "websocket"}, 403},
		{"upgrade from http", "GET", host, "/api/t/attach", map[string]string{"Origin": "http://" + host, "Connection": "Upgrade", "Upgrade": "websocket"}, 403},
		{"upgrade from another site", "GET", host, "/api/t/attach", map[string]string{"Origin": "https://evil.example", "Upgrade": "websocket"}, 403},
		{"API GET same-origin", "GET", host, "/api/environments", map[string]string{"Sec-Fetch-Site": "same-origin"}, 200},
		{"API GET typed in", "GET", host, "/api/environments", map[string]string{"Sec-Fetch-Site": "none"}, 200},
		{"API GET cross-site", "GET", host, "/api/environments", map[string]string{"Sec-Fetch-Site": "cross-site"}, 403},
		{"API GET same-site", "GET", host, "/api/environments", map[string]string{"Sec-Fetch-Site": "same-site"}, 403},
		{"a page GET from a link", "GET", host, "/pair", map[string]string{"Sec-Fetch-Site": "cross-site"}, 200},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			r := httptest.NewRequest(c.method, "https://x"+c.path, nil)
			r.Host = c.host
			for k, v := range c.headers {
				r.Header.Set(k, v)
			}
			w := httptest.NewRecorder()
			g.ServeHTTP(w, r)
			if w.Code != c.want {
				t.Fatalf("status %d, want %d", w.Code, c.want)
			}
			if c.want == 200 && w.Header().Get("X-Frame-Options") != "SAMEORIGIN" {
				t.Fatalf("headers %v", w.Header())
			}
		})
	}
	// Off: no names, so every Host is refused.
	off := Guard(func() []string { return nil }, ok)
	r := httptest.NewRequest("GET", "https://x/", nil)
	r.Host = host
	w := httptest.NewRecorder()
	off.ServeHTTP(w, r)
	if w.Code != 421 {
		t.Fatalf("while off: status %d, want 421", w.Code)
	}
}

func TestTiers(t *testing.T) {
	tiers := map[string]Tier{"/read": Read, "/steer": Steer, "/stepup": StepUp, "/local": Local}
	h := Tiers(func(r *http.Request) Tier {
		if t, ok := tiers[r.URL.Path]; ok {
			return t
		}
		return Local
	}, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) }))
	for path, want := range map[string]int{"/read": 200, "/steer": 200, "/stepup": 403, "/local": 403, "/unknown": 403} {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest("POST", path, nil))
		if w.Code != want {
			t.Errorf("%s: status %d, want %d", path, w.Code, want)
		}
	}
}
