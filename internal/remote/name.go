package remote

import (
	"bufio"
	"bytes"
	"context"
	"os"
	"os/exec"
	"runtime"
	"slices"
	"strings"
	"time"
)

// The listener's name. The default is the router's name for the host, such as
// studio-host.fritz.box: a FRITZ!Box names every device so, and its WireGuard sends phones to
// the box for DNS, so the name works at home and over the VPN alike. Studio finds the DNS
// domain the network hands out, adds the hostname, and uses the name only if it resolves to
// an address the listener binds. Otherwise <hostname>.local, which multicast DNS answers on
// the local network only. One name everywhere: a device's cookie belongs to the name it
// paired on.

// Hostname is the host's name as a DNS label: its first label, lowercased, with anything but
// letters, digits and hyphens turned into hyphens.
func Hostname() string {
	h, err := os.Hostname()
	if err != nil {
		return ""
	}
	return dnsLabel(h)
}

func dnsLabel(h string) string {
	h, _, _ = strings.Cut(strings.ToLower(strings.TrimSpace(h)), ".")
	var b strings.Builder
	for _, c := range h {
		if c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '-' {
			b.WriteRune(c)
		} else {
			b.WriteByte('-')
		}
	}
	return strings.Trim(b.String(), "-")
}

// DNSDomains returns the DNS search domains the host's network handed out, lowercased, the
// most likely first and without .local: systemd-resolved's per link, then
// /etc/resolv.conf's search and domain lines on Linux; scutil's search domains on macOS.
// Windows has none here, and gets <hostname>.local.
func DNSDomains(ctx context.Context) []string {
	var found []string
	switch runtime.GOOS {
	case "linux":
		found = append(found, resolvectlDomains(ctx)...)
		if data, err := os.ReadFile("/etc/resolv.conf"); err == nil {
			found = append(found, resolvConfDomains(data)...)
		}
	case "darwin":
		found = append(found, scutilDomains(ctx)...)
	}
	return cleanDomains(found)
}

// cleanDomains drops what can't be a home network's suffix. It answers an empty list, never
// nil, so that the API says [] when the network hands out none.
func cleanDomains(found []string) []string {
	out := []string{}
	seen := map[string]bool{}
	for _, d := range found {
		d = strings.ToLower(strings.Trim(strings.TrimSpace(d), "."))
		if d == "" || strings.HasPrefix(d, "~") || d == "local" || seen[d] || (d != "home.arpa" && ValidSuffix(d) != nil) {
			continue
		}
		seen[d] = true
		out = append(out, d)
	}
	return out
}

// resolvConfDomains reads the search and domain lines of resolv.conf.
func resolvConfDomains(data []byte) []string {
	var out []string
	sc := bufio.NewScanner(bytes.NewReader(data))
	for sc.Scan() {
		f := strings.Fields(sc.Text())
		if len(f) > 1 && (f[0] == "search" || f[0] == "domain") {
			out = append(out, f[1:]...)
		}
	}
	return out
}

// resolvectlDomains reads `resolvectl domain`: "Link 3 (wlp4s0): fritz.box".
func resolvectlDomains(ctx context.Context) []string {
	out, err := command(ctx, "resolvectl", "domain")
	if err != nil {
		return nil
	}
	return parseResolvectl(out)
}

func parseResolvectl(out []byte) []string {
	var found []string
	sc := bufio.NewScanner(bytes.NewReader(out))
	for sc.Scan() {
		_, rest, ok := strings.Cut(sc.Text(), ":")
		if ok {
			found = append(found, strings.Fields(rest)...)
		}
	}
	return found
}

// scutilDomains reads `scutil --dns`: "search domain[0] : fritz.box".
func scutilDomains(ctx context.Context) []string {
	out, err := command(ctx, "scutil", "--dns")
	if err != nil {
		return nil
	}
	return parseScutil(out)
}

func parseScutil(out []byte) []string {
	var found []string
	sc := bufio.NewScanner(bytes.NewReader(out))
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if strings.HasPrefix(line, "search domain[") || strings.HasPrefix(line, "domain ") {
			if _, v, ok := strings.Cut(line, ":"); ok {
				found = append(found, strings.TrimSpace(v))
			}
		}
	}
	return found
}

func command(ctx context.Context, name string, args ...string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	return exec.CommandContext(ctx, name, args...).Output()
}

// suggestSuffix is the suffix setup suggests for the CA: the first of domains it doesn't
// permit anyway.
func suggestSuffix(domains []string) string {
	for _, d := range domains {
		if !slices.Contains(FixedSuffixes, d) && ValidSuffix(d) == nil {
			return d
		}
	}
	return ""
}
