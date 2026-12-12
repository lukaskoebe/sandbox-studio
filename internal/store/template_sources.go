package store

import (
	"context"
	"errors"
	"fmt"
	"time"
)

// MaxTemplateSources is how many templates an environment keeps: sources with a spec, as its
// repository counts template.yaml files (studiorepo's push check takes this number too).
const MaxTemplateSources = 64

// ErrTemplateLimit is a new template source past MaxTemplateSources.
var ErrTemplateLimit = fmt.Errorf("an environment keeps at most %d templates", MaxTemplateSources)

// TemplateSource is a named build source of an environment's templates: what
// templates/<name>/ of its repository holds (docs/design/studio-repository.md#phase-5). Spec is
// template.yaml as written; Setup the setup script when it lives in setup.sh beside it.
type TemplateSource struct {
	Name      string    `json:"name"`
	Spec      string    `json:"spec"`
	Setup     string    `json:"setup,omitempty"`
	UpdatedAt time.Time `json:"updatedAt"`
}

// TemplateSources lists the environment's template sources by name.
func (s *Store) TemplateSources(ctx context.Context, envID string) ([]TemplateSource, error) {
	rows, err := s.db.QueryContext(ctx, "SELECT name, spec, setup, updated_at FROM template_sources WHERE environment_id = ? ORDER BY name", envID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []TemplateSource{}
	for rows.Next() {
		var t TemplateSource
		var at int64
		if err := rows.Scan(&t.Name, &t.Spec, &t.Setup, &at); err != nil {
			return nil, err
		}
		t.UpdatedAt = time.Unix(at, 0)
		out = append(out, t)
	}
	return out, rows.Err()
}

// TemplateSource returns one template source; ErrNotFound when there is none of that name.
func (s *Store) TemplateSource(ctx context.Context, envID, name string) (TemplateSource, error) {
	list, err := s.TemplateSources(ctx, envID)
	if err != nil {
		return TemplateSource{}, err
	}
	for _, t := range list {
		if t.Name == name {
			return t, nil
		}
	}
	return TemplateSource{}, ErrNotFound
}

// SetTemplateSpec sets a template source's spec, making the source when it has none. An empty
// spec takes it away: the source goes when it has no setup script either. The caller checks it.
func (s *Store) SetTemplateSpec(ctx context.Context, envID, name, spec string) error {
	return s.setTemplatePart(ctx, envID, name, "spec", spec)
}

// PutTemplateSpec sets a template source's spec as a settings page does: a new template past
// MaxTemplateSources is ErrTemplateLimit, and with createOnly one that has a spec already is
// ErrConflict. The count and the write are one transaction, so two saves at once can't both
// pass it. spec is not empty; the caller checks it.
func (s *Store) PutTemplateSpec(ctx context.Context, envID, name, spec string, createOnly bool) error {
	if spec == "" {
		return errors.New("a template's spec is not empty")
	}
	return s.Commit(ctx, func(ctx context.Context, tx Tx) error {
		var exists, count int
		if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FILTER (WHERE name = ?), COUNT(*) FROM template_sources
			WHERE environment_id = ? AND spec != ''`, name, envID).Scan(&exists, &count); err != nil {
			return err
		}
		switch {
		case exists > 0 && createOnly:
			return fmt.Errorf("%w: there is a template named %s already", ErrConflict, name)
		case exists == 0 && count >= MaxTemplateSources:
			return ErrTemplateLimit
		}
		_, err := tx.ExecContext(ctx, `INSERT INTO template_sources (environment_id, name, spec, updated_at) VALUES (?, ?, ?, ?)
			ON CONFLICT (environment_id, name) DO UPDATE SET spec = excluded.spec, updated_at = excluded.updated_at`,
			envID, name, spec, time.Now().Unix())
		return err
	})
}

// SetTemplateSetup sets the setup script a template source keeps in setup.sh, as
// SetTemplateSpec does its spec.
func (s *Store) SetTemplateSetup(ctx context.Context, envID, name, setup string) error {
	return s.setTemplatePart(ctx, envID, name, "setup", setup)
}

func (s *Store) setTemplatePart(ctx context.Context, envID, name, col, value string) error {
	return s.Commit(ctx, func(ctx context.Context, tx Tx) error {
		now := time.Now().Unix()
		// col is spec or setup, never the caller's text.
		if _, err := tx.ExecContext(ctx, `INSERT INTO template_sources (environment_id, name, `+col+`, updated_at) VALUES (?, ?, ?, ?)
			ON CONFLICT (environment_id, name) DO UPDATE SET `+col+` = excluded.`+col+`, updated_at = excluded.updated_at`,
			envID, name, value, now); err != nil {
			return err
		}
		_, err := tx.ExecContext(ctx, "DELETE FROM template_sources WHERE environment_id = ? AND name = ? AND spec = '' AND setup = ''", envID, name)
		return err
	})
}

// DeleteTemplateSource takes a template source away, spec and setup script; ErrNotFound when
// there is none. The templates built from it stay.
func (s *Store) DeleteTemplateSource(ctx context.Context, envID, name string) error {
	res, err := s.db.ExecContext(ctx, "DELETE FROM template_sources WHERE environment_id = ? AND name = ?", envID, name)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// ModelPrice is a model's price for Studio's own model calls, in US dollars per million tokens.
type ModelPrice struct {
	Model  string  `json:"model" minLength:"1" maxLength:"128"`
	Input  float64 `json:"input" minimum:"0.01" maximum:"1000" doc:"US dollars per million input tokens"`
	Output float64 `json:"output" minimum:"0.01" maximum:"1000" doc:"US dollars per million output tokens"`
}

// ModelPrices lists the environment's model prices by model.
func (s *Store) ModelPrices(ctx context.Context, envID string) ([]ModelPrice, error) {
	rows, err := s.db.QueryContext(ctx, "SELECT model, input, output FROM model_prices WHERE environment_id = ? ORDER BY model", envID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []ModelPrice{}
	for rows.Next() {
		var p ModelPrice
		if err := rows.Scan(&p.Model, &p.Input, &p.Output); err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

// SetModelPrices changes the environment's model prices in one transaction: set are added or
// changed, remove taken away. A model in neither keeps its price. The caller checks them.
func (s *Store) SetModelPrices(ctx context.Context, envID string, set []ModelPrice, remove []string) error {
	return s.Commit(ctx, func(ctx context.Context, tx Tx) error {
		for _, p := range set {
			if _, err := tx.ExecContext(ctx, `INSERT INTO model_prices (environment_id, model, input, output) VALUES (?, ?, ?, ?)
				ON CONFLICT (environment_id, model) DO UPDATE SET input = excluded.input, output = excluded.output`,
				envID, p.Model, p.Input, p.Output); err != nil {
				return err
			}
		}
		for _, m := range remove {
			if _, err := tx.ExecContext(ctx, "DELETE FROM model_prices WHERE environment_id = ? AND model = ?", envID, m); err != nil {
				return err
			}
		}
		return nil
	})
}
