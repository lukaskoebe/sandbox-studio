// Command near is the throwaway proxy of the connected-Studios spike
// (docs/design/connected-studios.md, "To check first"): it reaches a far Studio by the system's
// ssh, takes a login there, and serves the far UI at an address of its own.
package main

import (
	"bytes"
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"log"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

func main() {
	listen := flag.String("listen", "127.0.0.1:7900", "")
	host := flag.String("host", "", "the ssh name")
	far := flag.String("far", "127.0.0.1:7979", "the far Studio's own address")
	login := flag.String("login", "", "the command there that prints a login link")
	name := flag.String("name", "far", "")
	flag.Parse()
	dir, err := os.MkdirTemp("", "near-")
	if err != nil {
		log.Fatal(err)
	}
	sock := filepath.Join(dir, "far.sock")
	start := time.Now()
	fwd := exec.Command("ssh", "-N", "-o", "BatchMode=yes", "-o", "ExitOnForwardFailure=yes", "-o", "ServerAliveInterval=15",
		"-L", sock+":"+*far, *host)
	fwd.Stderr = os.Stderr
	if err := fwd.Start(); err != nil {
		log.Fatal(err)
	}
	go func() { log.Fatalf("ssh ended: %v", fwd.Wait()) }()
	for i := 0; ; i++ {
		if _, err := os.Stat(sock); err == nil {
			break
		}
		if i > 600 {
			log.Fatal("no forward after 60 s")
		}
		time.Sleep(100 * time.Millisecond)
	}
	log.Printf("forward up after %s", time.Since(start).Round(time.Millisecond))

	start = time.Now()
	out, err := exec.Command("ssh", "-o", "BatchMode=yes", *host, *login).Output()
	if err != nil {
		log.Fatalf("login-url: %v", err)
	}
	link, err := url.Parse(strings.TrimSpace(string(out)))
	if err != nil {
		log.Fatal(err)
	}
	token := strings.TrimPrefix(link.Fragment, "studio-login=")
	log.Printf("login link after %s", time.Since(start).Round(time.Millisecond))

	tr := &http.Transport{MaxIdleConnsPerHost: 32, DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "unix", sock)
	}}
	body, _ := json.Marshal(map[string]string{"token": token})
	req, _ := http.NewRequest(http.MethodPost, "http://"+*far+"/api/auth/exchange", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	resp, err := tr.RoundTrip(req)
	if err != nil {
		log.Fatal(err)
	}
	var session *http.Cookie
	for _, c := range resp.Cookies() {
		if c.Name == "studio_session" {
			session = c
		}
	}
	if session == nil {
		log.Fatalf("no session: %s", resp.Status)
	}

	_, port, _ := net.SplitHostPort(*listen)
	own := "studio-" + *name + ".localhost:" + port
	proxy := &httputil.ReverseProxy{
		Transport:     tr,
		FlushInterval: -1,
		Rewrite: func(r *httputil.ProxyRequest) {
			r.Out.URL.Scheme, r.Out.URL.Host, r.Out.Host = "http", *far, *far
			if strings.EqualFold(r.In.Header.Get("Origin"), "http://"+own) {
				r.Out.Header.Set("Origin", "http://"+*far)
			}
			r.Out.Header.Del("Cookie")
			r.Out.AddCookie(&http.Cookie{Name: session.Name, Value: session.Value})
		},
		ModifyResponse: func(r *http.Response) error {
			r.Header.Del("Set-Cookie") // the browser never gets the far login
			// An artifact's policy names the address its page may load from.
			for _, h := range []string{"Content-Security-Policy", "Allow-CSP-From"} {
				if v := r.Header.Get(h); v != "" {
					r.Header.Set(h, strings.ReplaceAll(v, "http://"+*far, "http://"+own))
				}
			}
			return nil
		},
	}
	mux := http.NewServeMux()
	// The feature would want the near Studio's own login here; the spike lets anyone in.
	mux.HandleFunc("POST /api/auth/exchange", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNoContent) })
	mux.Handle("/", proxy)
	ln, err := net.Listen("tcp", *listen)
	if err != nil {
		log.Fatal(err)
	}
	fmt.Printf("ready http://%s\n", own)
	log.Fatal(http.Serve(ln, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.EqualFold(r.Host, own) {
			http.Error(w, "unknown host", http.StatusMisdirectedRequest)
			return
		}
		mux.ServeHTTP(w, r)
	})))
}
