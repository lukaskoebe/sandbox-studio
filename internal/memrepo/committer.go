package memrepo

import (
	"context"
	"sync"
)

// Who commits a change of memory (docs/design/studio-repository.md#committers).
const (
	// ByMemory is Studio Memory: automatic memory, what extraction learned and what a dream
	// tidied, one commit per run.
	ByMemory = "memory"
	// ByUser is the user, for edits in Studio's UI.
	ByUser = "user"
	// ByTeammate is the teammate, for its memory tools.
	ByTeammate = "teammate"
	// ByStudio is Studio, for the files it generates and the move into the repository.
	ByStudio = "studio"
)

// Sources of an automatic memory commit, its Source: trailer.
const (
	SourceInferred      = "inferred"
	SourceConsolidation = "consolidation"
)

// Committer says who commits the memory writes a context makes, and with what message.
type Committer struct {
	By string
	// Session names the session the change came from: the Session: trailer.
	Session string
	// Source is the Source: trailer of an automatic memory commit.
	Source string
	// Message is the commit's subject; empty for the default of By.
	Message string
}

type committerKey struct{}

// WithCommitter has the memory writes made with ctx committed by c.
func WithCommitter(ctx context.Context, c Committer) context.Context {
	return context.WithValue(ctx, committerKey{}, c)
}

// committerOf is ctx's committer: Studio Memory when it names none, as for a background
// task.
func committerOf(ctx context.Context) Committer {
	if c, ok := ctx.Value(committerKey{}).(Committer); ok && c.By != "" {
		return c
	}
	return Committer{By: ByMemory, Source: SourceInferred}
}

// batch holds the scopes a run touched until it ends.
type batch struct {
	mu     sync.Mutex
	scopes map[[2]string]bool // environment, teammate
	order  [][2]string
}

type batchKey struct{}

// Batch has the memory writes made with the returned context wait for done, which writes
// them into the repository in one commit per teammate, by c: extraction and the dream make one
// commit per run this way, never one per fact. done may be called once.
func (s *Service) Batch(ctx context.Context, c Committer) (context.Context, func(context.Context) error) {
	b := &batch{scopes: map[[2]string]bool{}}
	ctx = context.WithValue(WithCommitter(ctx, c), batchKey{}, b)
	return ctx, func(ctx context.Context) error {
		b.mu.Lock()
		order := b.order
		b.order, b.scopes = nil, map[[2]string]bool{}
		b.mu.Unlock()
		var first error
		for _, k := range order {
			if err := s.flush(ctx, k[0], k[1], c); err != nil && first == nil {
				first = err
			}
		}
		return first
	}
}

func (b *batch) add(env, teammate string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	k := [2]string{env, teammate}
	if !b.scopes[k] {
		b.scopes[k] = true
		b.order = append(b.order, k)
	}
}
