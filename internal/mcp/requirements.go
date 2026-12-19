package mcp

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/lukaskoebe/sandbox-studio/internal/agentproto"
	"github.com/lukaskoebe/sandbox-studio/internal/store"
)

// A PyPI release may need another Python than the image's: Studio reads its requires-python
// from PyPI before the setup and again before each install, and has uv download the newest
// Python that fits (docs/mcp.md#local-servers). A release no Python fits fails at once, saying
// what it needs; one whose requires-python Studio can't read installs on the image's Python,
// and its install log says so.

// checkReleasesFor bounds the lookups of one setup form.
const checkReleasesFor = 10 * time.Second

// CheckReleases reads each usable PyPI package of p from PyPI and picks the Python it runs on,
// and resolves its container images (checkImages). A release no Python satisfies, or one PyPI doesn't have, becomes unusable, saying why. One
// Studio can't look up stays as it is: the install looks again.
func (s *Service) CheckReleases(ctx context.Context, p *Parsed) {
	n := len(p.Server.Packages)
	for len(p.Unusable) < n {
		p.Unusable = append(p.Unusable, "")
	}
	p.Pythons, p.RequiresPython = make([]string, n), make([]string, n)
	ctx, cancel := context.WithTimeout(ctx, checkReleasesFor)
	defer cancel()
	s.checkImages(ctx, p)
	if s.Index == nil {
		return
	}
	for i, pkg := range p.Server.Packages {
		if p.Unusable[i] != "" || pkg.RegistryType != agentproto.RegistryPyPI {
			continue
		}
		python, requires, err := s.pythonFor(ctx, pkg.Identifier, pkg.Version)
		switch {
		case errors.Is(err, ErrIndex):
			s.log().Debug("looking up a PyPI release", "package", pkg.Identifier, "err", err)
		case err != nil:
			p.Unusable[i] = err.Error()
		default:
			p.Pythons[i], p.RequiresPython[i] = python, requires
		}
	}
}

// pythonFor reads a PyPI release's requires-python and picks the Python it runs on
// (PythonFor). An ErrIndex error is PyPI failing; any other names what's wrong with the
// release. A requires-python Studio can't read keeps the image's Python, and pythonNote says so.
func (s *Service) pythonFor(ctx context.Context, pkg, version string) (python, requires string, err error) {
	r, err := s.Index.Release(ctx, agentproto.RegistryPyPI, pkg, version)
	if err != nil {
		return "", "", err
	}
	python, err = pythonOf(r)
	if errors.Is(err, errPySpec) {
		s.log().Warn("a PyPI release's requires-python Studio can't read: it installs on the image's Python", "package", pkg, "version", version, "err", err)
		return "", r.RequiresPython, nil
	}
	return python, r.RequiresPython, err
}

// installPython picks the Python an install of in runs on, again: PyPI or Studio's uv may have
// changed since the setup. A reinstall keeps the Python the server's files were pinned with
// while it still fits: on another, pip picks other wheels, and the reinstall would fail the
// integrity check. When PyPI can't be reached, in keeps what it had.
func (s *Service) installPython(ctx context.Context, m store.MCPServer, in *store.MCPInstall) error {
	if s.Index == nil || in.Registry != agentproto.RegistryPyPI {
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, 2*checkReleasesFor)
	defer cancel()
	python, requires, err := s.pythonFor(ctx, in.Package, in.Version)
	if errors.Is(err, ErrIndex) {
		s.log().Warn("looking up an MCP server's PyPI release; the install keeps its Python", "mcp", m.Slug, "err", err)
		return nil
	}
	if err != nil {
		return err
	}
	if in.Integrity != "" && python != in.Python && pythonFits(in.Python, requires) {
		s.log().Info("an MCP server's reinstall keeps the Python its files were pinned with", "mcp", m.Slug, "python", cmp.Or(in.Python, agentproto.ImagePython),
			"newest", cmp.Or(python, agentproto.ImagePython))
		python = in.Python
	}
	in.Python, in.RequiresPython = python, requires
	return nil
}

// pythonFits tells whether Python p, empty for the image's, is one Studio offers and requires
// allows. A requires-python Studio can't read refuses none.
func pythonFits(p, requires string) bool {
	text := cmp.Or(p, agentproto.ImagePython)
	if p != "" && !slices.Contains(agentproto.UVPythons, p) {
		return false
	}
	spec, err := parsePySpec(requires)
	if err != nil {
		return true
	}
	v, ok := parsePyVersion(text)
	return ok && spec.allows(v, text)
}

// pythonNote says which Python an install of in runs on when it isn't the image's, or that
// Studio couldn't read what the release needs, for its log.
func pythonNote(in store.MCPInstall) string {
	_, unreadable := parsePySpec(in.RequiresPython)
	switch {
	case in.Python == "" && unreadable != nil:
		return fmt.Sprintf("%s %s has a requires-python Studio can't read, %q: it installs on the image's Python %s", in.Package, in.Version,
			in.RequiresPython, agentproto.ImagePython)
	case in.Python == "":
		return ""
	case unreadable != nil || pythonFits("", in.RequiresPython):
		// A reinstall that kept the Python its files were pinned with (installPython).
		return fmt.Sprintf("%s %s keeps CPython %s, which its files were pinned with at the first install: uv installs it", in.Package, in.Version, in.Python)
	}
	return fmt.Sprintf("%s %s needs Python %s, which the image's %s doesn't satisfy: uv installs CPython %s", in.Package, in.Version,
		specText(in.RequiresPython), agentproto.ImagePython, in.Python)
}

// specText writes a requires-python as people read it, lower bounds first.
func specText(requires string) string {
	if spec, err := parsePySpec(requires); err == nil {
		return spec.String()
	}
	return requires
}
