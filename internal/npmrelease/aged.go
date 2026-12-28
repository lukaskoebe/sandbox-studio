package npmrelease

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/lukaskoebe/sandbox-studio/internal/agentproto"
)

// Release is a stable release of a harness.
type Release struct {
	Version   string    `json:"version"`
	Published time.Time `json:"publishedAt"`
}

// ErrNoneAged means that every stable release is younger than asked for.
var ErrNoneAged = errors.New("no stable release is old enough yet")

const (
	// agedTimeout bounds a look at all of a package's releases: Codex's list is 24 MB.
	agedTimeout = 2 * time.Minute
	maxList     = 128 << 20
)

// Aged is harness's newest stable release that was published at or before by. What Studio installs
// by itself waits a day, in which a bad release is usually withdrawn. For a package with a "stable"
// dist-tag, as Claude Code has, only the tagged release counts; for another the newest at or below
// "latest" that isn't deprecated. It asks each time.
func (f *Finder) Aged(ctx context.Context, harness string, by time.Time) (Release, error) {
	ctx, cancel := context.WithTimeout(ctx, agedTimeout)
	defer cancel()
	if harness == "opencode" {
		return f.agedGitHub(ctx, agentproto.OpenCodeRepo, by)
	}
	pkg, ok := agentproto.HarnessPackages[harness]
	if !ok {
		return Release{}, fmt.Errorf("no release of %q is known", harness)
	}
	return f.agedNPM(ctx, pkg, by)
}

// list asks url for a list of releases, whose body read reads.
func (f *Finder) list(ctx context.Context, url, accept string, read func(io.Reader) error) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return err
	}
	req.Header.Set("Accept", accept)
	req.Header.Set("User-Agent", "sandbox-studio")
	client := f.client()
	if f.Client == nil {
		client = &http.Client{} // ctx bounds it
	}
	res, err := client.Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return errors.New(res.Status)
	}
	return read(io.LimitReader(res.Body, maxList))
}

func (f *Finder) agedNPM(ctx context.Context, pkg string, by time.Time) (Release, error) {
	registry := f.Registry
	if registry == "" {
		registry = Registry
	}
	var p packument
	err := f.list(ctx, strings.TrimSuffix(registry, "/")+"/"+strings.ReplaceAll(pkg, "/", "%2f"), "application/json", p.read)
	if err != nil {
		return Release{}, fmt.Errorf("asking npm for %s's releases: %w", pkg, err)
	}
	r, err := p.pick(by)
	if err != nil {
		return r, fmt.Errorf("%s: %w", pkg, err)
	}
	return r, nil
}

// packument is what Aged needs of npm's document about a package.
type packument struct {
	tags       map[string]string
	times      map[string]time.Time
	deprecated map[string]bool
}

// read reads the document a value at a time: whole, Codex's would take a few hundred MB.
func (p *packument) read(r io.Reader) error {
	p.deprecated = map[string]bool{}
	dec := json.NewDecoder(r)
	return eachKey(dec, func(key string) error {
		switch key {
		case "dist-tags":
			return dec.Decode(&p.tags)
		case "time":
			var raw map[string]any // an unpublished package has an object in it
			if err := dec.Decode(&raw); err != nil {
				return err
			}
			p.times = map[string]time.Time{}
			for v, at := range raw {
				if s, ok := at.(string); ok {
					if t, err := time.Parse(time.RFC3339, s); err == nil {
						p.times[v] = t
					}
				}
			}
			return nil
		case "versions":
			return eachKey(dec, func(version string) error {
				var v struct {
					Deprecated any `json:"deprecated"`
				}
				if err := dec.Decode(&v); err != nil {
					return err
				}
				if v.Deprecated != nil && v.Deprecated != "" && v.Deprecated != false {
					p.deprecated[version] = true
				}
				return nil
			})
		}
		var skip json.RawMessage
		return dec.Decode(&skip)
	})
}

// eachKey reads an object, calling value for each key to read its value.
func eachKey(dec *json.Decoder, value func(key string) error) error {
	if t, err := dec.Token(); err != nil {
		return err
	} else if t != json.Delim('{') {
		return errors.New("the answer isn't an object")
	}
	for dec.More() {
		t, err := dec.Token()
		if err != nil {
			return err
		}
		key, _ := t.(string)
		if err := value(key); err != nil {
			return err
		}
	}
	_, err := dec.Token()
	return err
}

func (p packument) pick(by time.Time) (Release, error) {
	stable, latest := p.tags["stable"], p.tags["latest"]
	var best Release
	for v, at := range p.times {
		if !Stable(v) || p.deprecated[v] || at.After(by) {
			continue
		}
		if stable != "" && v != stable || stable == "" && Compare(v, latest) > 0 {
			continue
		}
		if best.Version == "" || Compare(v, best.Version) > 0 {
			best = Release{v, at}
		}
	}
	if best.Version == "" {
		return best, ErrNoneAged
	}
	return best, nil
}

func (f *Finder) agedGitHub(ctx context.Context, repo string, by time.Time) (Release, error) {
	api := f.GitHub
	if api == "" {
		api = GitHub
	}
	var list []struct {
		Tag        string    `json:"tag_name"`
		Draft      bool      `json:"draft"`
		Prerelease bool      `json:"prerelease"`
		Published  time.Time `json:"published_at"`
	}
	err := f.list(ctx, strings.TrimSuffix(api, "/")+"/repos/"+repo+"/releases?per_page=50", "application/vnd.github+json",
		func(r io.Reader) error { return json.NewDecoder(r).Decode(&list) })
	if err != nil {
		return Release{}, fmt.Errorf("asking GitHub for %s's releases: %w", repo, err)
	}
	var best Release
	for _, r := range list {
		v := strings.TrimPrefix(r.Tag, "v")
		if r.Draft || r.Prerelease || !Stable(v) || r.Published.IsZero() || r.Published.After(by) {
			continue
		}
		if best.Version == "" || Compare(v, best.Version) > 0 {
			best = Release{v, r.Published}
		}
	}
	if best.Version == "" {
		return best, fmt.Errorf("%s: %w", repo, ErrNoneAged)
	}
	return best, nil
}

// Stable reports whether v is an exact version without a prerelease part.
func Stable(v string) bool {
	return agentproto.HarnessVersionPattern.MatchString(v) && !strings.Contains(v, "-")
}

// Compare orders two versions: negative when a is older than b. A prerelease is older than its
// release; what isn't a version is older than any.
func Compare(a, b string) int {
	x, xp := parts(a)
	y, yp := parts(b)
	for i := range x {
		if x[i] != y[i] {
			return x[i] - y[i]
		}
	}
	switch {
	case xp == yp:
		return 0
	case xp == "":
		return 1
	case yp == "":
		return -1
	}
	return strings.Compare(xp, yp)
}

func parts(v string) (n [3]int, pre string) {
	if !agentproto.HarnessVersionPattern.MatchString(v) {
		return [3]int{-1, -1, -1}, ""
	}
	v, pre, _ = strings.Cut(v, "-")
	for i, s := range strings.SplitN(v, ".", 3) {
		n[i], _ = strconv.Atoi(s) // the pattern has at most six digits
	}
	return n, pre
}
