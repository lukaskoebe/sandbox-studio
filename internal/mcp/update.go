package mcp

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/lukaskoebe/sandbox-studio/internal/agentproto"
	"github.com/lukaskoebe/sandbox-studio/internal/imageref"
	"github.com/lukaskoebe/sandbox-studio/internal/store"
)

// A package server moves to another version in place (docs/mcp.md#updates): it keeps its fields,
// secrets, computers, network rules, tool settings and files. Studio looks only when the user
// asks, and installs what the user saw. The stored server names the new version once that one
// has listed its tools; one that fails is undone, by installing the old version again.

// What a version is to the one a server runs.
const (
	UpdateNone  = "none"  // the same, or nothing newer was found
	UpdateNewer = "newer" // a later version
	UpdateOlder = "older" // an earlier one, which the user asked for
	UpdateOther = "other" // another one, which Studio can't order: tags such as latest and nightly
	UpdateMoved = "moved" // the same tag, which means another image now
)

// VersionCheck is the version a package server runs, and the one it can move to.
type VersionCheck struct {
	Package string `json:"package" doc:"The package's name, or the image's full one"`
	Current string `json:"current" doc:"The version or tag the server runs; empty for an image named by its digest"`
	Version string `json:"version" doc:"The version or tag found: the one asked for, else the newest"`
	Change  string `json:"change" enum:"none,newer,older,other,moved" doc:"What version is to current: none when they are the same, moved when the image's tag means another image now, other when Studio can't order the two"`
	// CurrentImage and Image are an image server's.
	CurrentImage *MCPImageInfo `json:"currentImage,omitempty" doc:"The container image the server runs"`
	Image        *MCPImageInfo `json:"image,omitempty" doc:"The container image version means now"`
	Note         string        `json:"note,omitempty" doc:"What Studio couldn't look up, for the user"`
}

// CheckVersion looks up version of a server's package, or with none the newest: a package's
// latest release, or an image's highest tag that is written like the one it has, and failing a
// later one what that tag means now.
func (s *Service) CheckVersion(ctx context.Context, m store.MCPServer, version string) (VersionCheck, error) {
	v, _, err := s.checkVersion(ctx, m, strings.TrimSpace(version))
	return v, err
}

func (s *Service) checkVersion(ctx context.Context, m store.MCPServer, version string) (VersionCheck, *imageref.Image, error) {
	if !IsPackage(m) || m.Install == nil {
		return VersionCheck{}, nil, invalid("%s is a remote server: its versions are its provider's", m.Title)
	}
	p, err := PackageOf(m)
	if err != nil {
		return VersionCheck{}, nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, resolveFor)
	defer cancel()
	if IsImage(m) {
		return s.checkImageVersion(ctx, m, p, version)
	}
	v, err := s.checkRelease(ctx, p, version)
	return v, nil, err
}

// checkRelease looks up a release of an npm or PyPI package.
func (s *Service) checkRelease(ctx context.Context, p Package, version string) (VersionCheck, error) {
	v := VersionCheck{Package: p.Identifier, Current: p.Version, Version: p.Version, Change: UpdateNone}
	if version != "" && !agentproto.ExactVersion(p.RegistryType, version) {
		return v, invalid("%q isn't one exact version of %s: give one such as 1.2.3", version, p.Identifier)
	}
	if s.Index == nil {
		return v, errors.New("this Studio doesn't look packages up")
	}
	s.Index.forget()
	r, err := s.Index.Release(ctx, p.RegistryType, p.Identifier, version)
	if errors.Is(err, ErrIndex) {
		return v, invalid("%v", err)
	}
	if err != nil {
		return v, err
	}
	order, ok := compareVersions(p.RegistryType, r.Version, p.Version)
	if r.Version == p.Version || version == "" && ok && order <= 0 {
		return v, nil
	}
	if p.RegistryType == agentproto.RegistryPyPI {
		if _, err := pythonOf(r); err != nil {
			return v, invalid("%v", err)
		}
	}
	v.Version, v.Change = r.Version, change(order, ok)
	return v, nil
}

// checkImageVersion looks up a tag of an image.
func (s *Service) checkImageVersion(ctx context.Context, m store.MCPServer, p Package, version string) (VersionCheck, *imageref.Image, error) {
	r, err := p.imageRef()
	if err != nil {
		return VersionCheck{}, nil, invalid("%v", err)
	}
	v := VersionCheck{Package: r.Name(), Current: r.Tag, Version: version, Change: UpdateNone, CurrentImage: ImageOf(m)}
	switch {
	case version != "" && !imageref.ValidTag(version):
		return v, nil, invalid("%q isn't a tag of an image", version)
	case version == "" && r.Digest != "":
		return v, nil, invalid("%s names its image by digest, so Studio can't tell which is newer: choose a version", m.Title)
	case version == "":
		v.Version = r.Tag
		if s.Images != nil && looksLikeVersion(r.Tag) {
			tags, err := s.Images.Tags(ctx, r)
			if err != nil {
				s.log().Debug("listing a container image's tags", "image", r, "err", err)
				v.Note = "Studio couldn't list the image's versions, so it only looked at the tag the server has."
			}
			v.Version = newestTag(r.Tag, tags)
		}
	}
	next := r
	next.Tag, next.Digest = v.Version, ""
	img, err := s.image(ctx, next, true)
	if err != nil {
		return v, nil, invalid("%v", err)
	}
	c, err := p.container()
	if err != nil {
		return v, nil, invalid("%v", err)
	}
	v.Image = &MCPImageInfo{Digest: img.Digest, Size: img.Size, Created: img.Created, Keeps: c.withVolumes(img.Volumes).Volumes}
	switch {
	case v.Version != r.Tag:
		order, ok := compareTags(v.Version, r.Tag)
		v.Change = change(order, ok)
	case img.Digest != m.Install.Integrity:
		v.Change = UpdateMoved
	}
	return v, &img, nil
}

func change(order int, ok bool) string {
	switch {
	case !ok || order == 0:
		return UpdateOther
	case order > 0:
		return UpdateNewer
	}
	return UpdateOlder
}

// UpdateVersion moves a package server to version, in the background. For an image, digest is
// the one the user saw, which the tag must still mean. A server that ran goes back to its old
// version when the new one can't be installed or doesn't list its tools (undoUpdate).
func (s *Service) UpdateVersion(ctx context.Context, m store.MCPServer, version, digest string) error {
	if s.Installing(m.ID) {
		return ErrInstalling
	}
	if m.Status == "off" {
		return invalid("%s is off: turn it on to update it", m.Title)
	}
	if strings.TrimSpace(version) == "" {
		return invalid("give the version to install")
	}
	v, img, err := s.checkVersion(ctx, m, version)
	if err != nil {
		return err
	}
	if img != nil && img.Digest != digest {
		return invalid("%s:%s moved again since you looked: check for updates once more", v.Package, v.Version)
	}
	if v.Change == UpdateNone && m.Install.Path != "" {
		return invalid("%s runs that version already", m.Title)
	}
	next := m
	if next.ServerJSON, err = setVersion(m.ServerJSON, m.Target, v.Version); err != nil {
		return err
	}
	p, err := PackageOf(next)
	if err != nil {
		return err
	}
	in := store.MCPInstall{Registry: m.Install.Registry, Bin: m.Install.Bin, Companions: m.Install.Companions}
	in.Package, in.Version = p.named()
	if img != nil {
		pin(&in, *img)
	}
	next.Install = &in
	s.closeServer(m.ID)
	s.setStatus(ctx, m, "installing", "Waiting to install "+versionName(in))
	return s.startUpdate(next)
}

// versionName is an install's package and version, as a status note names them.
func versionName(in store.MCPInstall) string {
	if in.Registry == agentproto.RegistryOCI {
		if in.Version == "" {
			return in.Package + "@" + in.Integrity
		}
		return in.Package + ":" + in.Version
	}
	return in.Package + " " + in.Version
}

// setVersion rewrites the version of the package target names in a server.json. The rest stays
// as it was.
func setVersion(raw json.RawMessage, target, version string) (json.RawMessage, error) {
	var sj ServerJSON
	if err := json.Unmarshal(raw, &sj); err != nil {
		return nil, fmt.Errorf("the server.json: %w", err)
	}
	p, err := packageOf(sj, target)
	if err != nil {
		return nil, err
	}
	var doc map[string]any
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	if err := dec.Decode(&doc); err != nil {
		return nil, fmt.Errorf("the server.json: %w", err)
	}
	i, _ := strconv.Atoi(strings.TrimPrefix(target, "package:")) // packageOf read it
	list, _ := doc["packages"].([]any)
	if i >= len(list) {
		return nil, invalid("target %q isn't in the server.json", target)
	}
	item, _ := list[i].(map[string]any)
	if item == nil {
		return nil, invalid("target %q isn't in the server.json", target)
	}
	if p.RegistryType == agentproto.RegistryOCI {
		r, err := p.imageRef()
		if err != nil {
			return nil, invalid("%v", err)
		}
		// The identifier's own tag wins over version, which older entries have it in.
		item["identifier"] = r.Name() + ":" + version
		delete(item, "version")
	} else {
		item["version"] = version
	}
	out, err := json.Marshal(doc)
	if err != nil {
		return nil, err
	}
	sj = ServerJSON{}
	if err := json.Unmarshal(out, &sj); err != nil {
		return nil, err
	}
	if p, err = packageOf(sj, target); err != nil {
		return nil, err
	}
	if err := checkPackage(p); err != nil {
		return nil, invalid("%v", err)
	}
	return out, nil
}

// updateError is an update that failed, before anything of the server was recorded.
type updateError struct {
	err error
	log string
	// gone says that what the server had installed isn't in its VM any more.
	gone bool
	// path is the old version's program, when the store says meanwhile that none is installed.
	path string
}

func (e *updateError) Error() string { return e.err.Error() }
func (e *updateError) Unwrap() error { return e.err }

// undoUpdate puts a server back after a failed update: the store still has its old version, which
// is installed again when the update removed its files. m is the server as the update had it.
func (s *Service) undoUpdate(ctx context.Context, m store.MCPServer, ue *updateError) error {
	if errors.Is(ctx.Err(), context.Canceled) {
		return ue.err // the server is being deleted
	}
	old, err := s.Store.MCPServer(ctx, m.EnvironmentID, m.ID)
	if err != nil {
		return errors.Join(ue.err, err)
	}
	if ue.path != "" {
		old.Install.Path = ue.path
	}
	to, from := versionName(*m.Install), versionName(*old.Install)
	if to == from {
		to = "the newer image of " + to
	}
	note := "The update to " + to + " failed"
	if old.Install.Path == "" {
		return s.installEnded(ctx, old, *old.Install, note+": ", ue.err, ue.log)
	}
	if !ue.gone {
		return s.installEnded(ctx, old, *old.Install, note+", and the server still runs "+from+": ", ue.err, ue.log)
	}
	why := endReason(ue.err)
	s.log().Warn("an MCP server's update failed; installing the old version again", "mcp", m.Slug, "err", ue.err)
	if err := s.runInstall(ctx, old, false); err != nil {
		s.setStatus(ctx, old, "failed", fmt.Sprintf("%s: %v. Installing %s again failed too: %v", note, why, from, endReason(err)))
		return errors.Join(ue.err, err)
	}
	// The install's log is the failed one's: the other went well.
	log := strings.TrimRight(ue.log, "\n") + "\nSandbox Studio: the install failed: " + why.Error() + "\nSandbox Studio: installed " + from + " again.\n"
	fresh, err := s.Store.MCPServer(ctx, m.EnvironmentID, m.ID)
	if err == nil {
		err = s.Store.SetMCPInstall(ctx, m.EnvironmentID, m.ID, fresh.Install, strings.TrimLeft(log, "\n"))
	}
	if err != nil {
		s.log().Warn("recording an MCP server's failed update", "mcp", m.Slug, "err", err)
	}
	s.setStatus(ctx, old, "failed", note+", and the server runs "+from+" again: "+why.Error())
	return ue.err
}

// versionTag is a tag that names a version: numbers with an optional v before and a variant
// after, as v1.4.2 or 3.12-alpine. One number alone may count builds, so it isn't one.
var versionTag = regexp.MustCompile(`^(v?)([0-9]{1,9}(?:\.[0-9]{1,9}){1,3})((?:[-_.+][A-Za-z0-9_.-]*)?)$`)

func looksLikeVersion(tag string) bool { return versionTag.MatchString(tag) }

// compareTags orders two tags written alike: the same number of parts, and the same variant.
func compareTags(a, b string) (int, bool) {
	x, y := versionTag.FindStringSubmatch(a), versionTag.FindStringSubmatch(b)
	if x == nil || y == nil || x[3] != y[3] {
		return 0, false
	}
	return compareRelease(versionNumbers(x[2]), versionNumbers(y[2])), true
}

// newestTag is the highest of tags written like tag, at least tag itself.
func newestTag(tag string, tags []string) string {
	have := versionTag.FindStringSubmatch(tag)
	best := tag
	for _, t := range tags {
		m := versionTag.FindStringSubmatch(t)
		if have == nil || m == nil || m[1] != have[1] || strings.Count(m[2], ".") != strings.Count(have[2], ".") {
			continue
		}
		if n, ok := compareTags(t, best); ok && n > 0 {
			best = t
		}
	}
	return best
}

func versionNumbers(s string) []int {
	var out []int
	for part := range strings.SplitSeq(s, ".") {
		out = append(out, atoiOr0(part))
	}
	return out
}

// compareVersions orders two exact versions of a package registry.
func compareVersions(registry, a, b string) (int, bool) {
	if registry == agentproto.RegistryPyPI {
		x, okX := parsePyVersion(a)
		y, okY := parsePyVersion(b)
		return x.compare(y), okX && okY
	}
	return compareSemver(a, b), true
}

// compareSemver orders two npm versions: by their numbers, with a pre-release before its
// release, and pre-releases by their dotted parts, numbers before words.
func compareSemver(a, b string) int {
	split := func(s string) ([]int, []string) {
		s, _, _ = strings.Cut(s, "+")
		core, pre, ok := strings.Cut(s, "-")
		if !ok {
			return versionNumbers(core), nil
		}
		return versionNumbers(core), strings.Split(pre, ".")
	}
	an, ap := split(a)
	bn, bp := split(b)
	if c := compareRelease(an, bn); c != 0 {
		return c
	}
	if len(ap) == 0 || len(bp) == 0 {
		return cmpInt(len(bp), 0) - cmpInt(len(ap), 0)
	}
	return slices.CompareFunc(ap, bp, func(x, y string) int {
		n, errN := strconv.Atoi(x)
		k, errK := strconv.Atoi(y)
		switch {
		case errN == nil && errK == nil:
			return cmpInt(n, k)
		case errN == nil:
			return -1
		case errK == nil:
			return 1
		}
		return strings.Compare(x, y)
	})
}
