package envrepo

import (
	"context"
	"fmt"

	git "github.com/go-git/go-git/v5"
	"github.com/go-git/go-git/v5/plumbing"
	"github.com/go-git/go-git/v5/plumbing/object"

	"github.com/lukaskoebe/sandbox-studio/internal/store"
	"github.com/lukaskoebe/sandbox-studio/internal/studiorepo"
)

// Which of the environment's files a teammate may read, and so gets a copy of in its own
// repository (docs/design/studio-repository.md#phase-5):
//
//   - network/rules.yaml and network/settings.yaml, as network/environment/: they apply to every
//     computer, its own too.
//   - mcp/<slug>.yaml, as tools/mcp/<slug>.yaml, for each server one of its computers has (or
//     every computer has): its title and tools, their policies and the user's notes, never how
//     it is set up or its fields' values (studiorepo.EnvMCPCopy). A change to a copy's tools is
//     a proposal the user decides, applied here and copied back.
//
// The local network list, forges, secrets and the notifications are the user's: no teammate
// gets a copy. Shared memory is memory's (memory/shared/), not the environment's.

// copies brings every teammate's copies to what main of the environment's repository says, each
// in one commit by Studio that names main's commit. Failures are logged: the next change tries
// again.
func (s *Service) copies(ctx context.Context, env store.Environment, repo *git.Repository) {
	head, err := tip(repo)
	if err != nil {
		return
	}
	tree, err := commitTree(repo, head)
	if err != nil {
		return
	}
	tms, err := s.Store.Teammates(ctx, env.ID)
	if err != nil {
		s.log().Warn("environment settings: copies", "environment", env.ID, "err", err)
		return
	}
	has, err := s.serversOf(ctx, env.ID)
	if err != nil {
		s.log().Warn("environment settings: copies", "environment", env.ID, "err", err)
		return
	}
	for _, tm := range tms {
		if !tm.StudioRepo {
			continue
		}
		files, err := s.CopiesFor(tm, tree, has[tm.ID])
		if err == nil {
			_, err = s.Repos.WriteEnvCopies(tm, files, head.String())
		}
		if err != nil {
			s.log().Warn("environment settings: copying into a teammate's repository", "environment", env.ID, "teammate", tm.ID, "err", err)
		}
	}
}

// CopiesFor are tm's copies of the environment's files in tree, by their path in its
// repository; nil for a copy it has that it should no longer: a server none of its computers
// has. servers are the slugs of the servers it has.
func (s *Service) CopiesFor(tm store.Teammate, tree *object.Tree, servers map[string]bool) (map[string][]byte, error) {
	out := map[string][]byte{}
	err := tree.Files().ForEach(func(f *object.File) error {
		dst := studiorepo.EnvCopy(f.Name)
		if dst == "" {
			return nil
		}
		if slug := studiorepo.MCPSlugOf(f.Name); slug != "" && !servers[slug] {
			return nil
		}
		c, err := f.Contents()
		if err != nil {
			return err
		}
		b := []byte(c)
		if studiorepo.MCPSlugOf(f.Name) != "" {
			if b, err = studiorepo.EnvMCPCopy(b); err != nil {
				return fmt.Errorf("%s: %w", f.Name, err)
			}
		}
		out[dst] = append([]byte(studiorepo.EnvCopyHeader(f.Name)), b...)
		return nil
	})
	if err != nil {
		return nil, err
	}
	have, err := s.Repos.ReadStudioFiles(tm, func(p string) bool { return studiorepo.EnvSource(p) != "" || isNetworkCopy(p) })
	if err != nil {
		return nil, err
	}
	for p := range have {
		if _, ok := out[p]; !ok {
			out[p] = nil
		}
	}
	return out, nil
}

func isNetworkCopy(p string) bool {
	return p == studiorepo.EnvCopy(studiorepo.EnvRulesFile) || p == studiorepo.EnvCopy(studiorepo.EnvNetworkFile)
}

// serversOf are, by teammate, the slugs of the MCP servers one of its computers has.
func (s *Service) serversOf(ctx context.Context, env string) (map[string]map[string]bool, error) {
	servers, err := s.Store.MCPServers(ctx, env)
	if err != nil {
		return nil, err
	}
	sbs, err := s.Store.Sandboxes(ctx, env)
	if err != nil {
		return nil, err
	}
	owner := map[string]string{}
	var teammates []string
	for _, sb := range sbs {
		if sb.TeammateID != "" && sb.Kind == "" && sb.BuildJobID == "" {
			owner[sb.ID] = sb.TeammateID
		}
	}
	tms, err := s.Store.Teammates(ctx, env)
	if err != nil {
		return nil, err
	}
	for _, tm := range tms {
		teammates = append(teammates, tm.ID)
	}
	out := map[string]map[string]bool{}
	add := func(tm, slug string) {
		if out[tm] == nil {
			out[tm] = map[string]bool{}
		}
		out[tm][slug] = true
	}
	for _, m := range servers {
		if m.AssignAll {
			for _, tm := range teammates {
				add(tm, m.Slug)
			}
			continue
		}
		ids, err := s.Store.MCPAssignments(ctx, m.ID)
		if err != nil {
			return nil, err
		}
		for _, id := range ids {
			if tm := owner[id]; tm != "" {
				add(tm, m.Slug)
			}
		}
	}
	return out, nil
}

// --- proposals ------------------------------------------------------------------------------------

// Proposal applies a teammate's approved proposal of the environment's files: files are what it
// proposes by the environment's path (nil removes one), bases the copies it proposed them
// against. A file whose environment version changed since is ErrStale. The change is the user's
// commit, naming the approval, comments aside: a teammate's comments never reach the
// environment. It returns the commit.
func (s *Service) Proposal(ctx context.Context, tm store.Teammate, approval string, files, bases map[string][]byte) (string, error) {
	env, err := s.Store.Environment(ctx, tm.EnvironmentID)
	if err != nil {
		return "", err
	}
	if !InRepository(env) {
		return "", fmt.Errorf("%w: the environment's settings moved back to the database; decline it", ErrStale)
	}
	var out plumbing.Hash
	err = s.withRepo(ctx, env, func(ctx context.Context, repo *git.Repository, commit studiorepo.CommitFunc) error {
		// Moved back while the answer waited for the lock.
		now, err := s.Store.Environment(ctx, env.ID)
		if err != nil {
			return err
		}
		if !InRepository(now) {
			return fmt.Errorf("%w: the environment's settings moved back to the database; decline it", ErrStale)
		}
		env = now
		tree, err := mainTree(repo)
		if err != nil {
			return err
		}
		write := map[string][]byte{}
		var paths []string
		for _, src := range sortedKeys(files) {
			if studiorepo.MCPSlugOf(src) == "" {
				return fmt.Errorf("%w: %s is not an environment file a teammate may propose", ErrRefused, src)
			}
			// A copy is the file's title and tools: those are what must not have changed since,
			// and what the proposal changes. A new server is a request, never a file.
			cur := read(tree, src)
			if cur == nil {
				return fmt.Errorf("%w: %s is no server of the environment's; a teammate asks for a new one with `studio mcp request`", ErrRefused, src)
			}
			was, err1 := studiorepo.EnvMCPCopy(cur)
			base, err2 := studiorepo.EnvMCPCopy(bases[src])
			if err1 != nil || err2 != nil || bases[src] == nil || !same(was, base) {
				return fmt.Errorf("%w: %s", ErrStale, src)
			}
			if files[src] == nil {
				write[src] = nil
			} else {
				merged, ds := studiorepo.MergeEnvMCPCopy(src, cur, studiorepo.StripComments(files[src]))
				if studiorepo.Errors(ds) > 0 || merged == nil {
					return fmt.Errorf("%w: %s", ErrRefused, refusedText(&studiorepo.Refused{Diagnostics: ds}))
				}
				write[src] = merged
			}
			paths = append(paths, src)
		}
		sig := s.user(ctx)
		msg := fmt.Sprintf("Apply %s's proposal: %s", tm.Name, touchMessage(paths)[len("Edit "):])
		h, err := commit(studiorepo.CommitRequest{Files: write, Author: sig, Message: msg, Gated: true, Trailers: [][2]string{{"Approval", approval}}})
		if err != nil {
			return err
		}
		out = h
		if h.IsZero() {
			if out, err = tip(repo); err != nil {
				return err
			}
		}
		_, err = s.landed(ctx, env, repo, studiorepo.Landing{By: studiorepo.ByUser, Approval: approval})
		if err != nil {
			s.log().Info("environment settings: a proposal's files wait", "environment", env.ID, "err", err)
		}
		return nil
	})
	if err == nil && s.Changed != nil {
		s.Changed(env.ID)
	}
	return out.String(), err
}
