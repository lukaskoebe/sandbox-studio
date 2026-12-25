package store

import (
	"context"
	"database/sql"
	"slices"
	"time"
)

// TerminalPicture is a picture of a conversation in a computer's terminal, a file there.
type TerminalPicture struct {
	Path string
	How  string // agenthook.PicturePasted, PictureRead or PictureMade
	N    int    // its number in the prompt, for a pasted one
	At   time.Time
}

// maxTerminalPictures is how many pictures of a terminal are kept, the latest.
const maxTerminalPictures = 60

// AddTerminalPictures records the pictures list of a terminal, seen at at. One already there
// moves to the front and stays what it was, unless the agent had only read it. A pasted one
// without a path gives its number to a picture pasted before, which has none yet: the numbers
// go to the latest ones, in order.
func (s *Store) AddTerminalPictures(ctx context.Context, sandboxID, terminal string, list []TerminalPicture, at time.Time) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	var pasted, waiting []string
	if slices.ContainsFunc(list, func(p TerminalPicture) bool { return p.N > 0 }) {
		rows, err := tx.QueryContext(ctx, "SELECT path FROM terminal_pictures WHERE sandbox_id = ? AND terminal = ? AND how = 'pasted' AND n = 0 ORDER BY at DESC, rowid DESC", sandboxID, terminal)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var p string
			if err := rows.Scan(&p); err != nil {
				return err
			}
			pasted = append(pasted, p)
		}
		if err := rows.Err(); err != nil {
			return err
		}
		numbered := 0
		for _, p := range list {
			if p.N > 0 {
				numbered++
			}
		}
		if len(pasted) > 0 && len(pasted) < numbered {
			// The prompt mentions some from before again: the new ones are the rest.
			known, err := numberedPictures(ctx, tx, sandboxID, terminal)
			if err != nil {
				return err
			}
			rest := slices.DeleteFunc(slices.Clone(list), func(p TerminalPicture) bool { return p.N > 0 && known[p.N] })
			if n := numbered - (len(list) - len(rest)); n > 0 && n <= len(pasted) {
				list, numbered = rest, n
			}
		}
		// Pasted here, one for each number: those are the files, by the names the user knows.
		if len(pasted) >= numbered {
			waiting = pasted[:numbered]
			slices.Reverse(waiting)
		}
	}
	for i, p := range list {
		if p.N > 0 && len(waiting) > 0 {
			p.Path, waiting = waiting[0], waiting[1:]
		}
		if p.Path == "" {
			continue
		}
		ms := at.UnixMilli() + int64(i) // in the order given
		if _, err := tx.ExecContext(ctx, `INSERT INTO terminal_pictures (sandbox_id, terminal, path, how, n, at) VALUES (?, ?, ?, ?, ?, ?)
			ON CONFLICT (sandbox_id, terminal, path) DO UPDATE SET at = excluded.at,
				how = CASE how WHEN 'read' THEN excluded.how ELSE how END,
				n = CASE excluded.n WHEN 0 THEN n ELSE excluded.n END`, sandboxID, terminal, p.Path, p.How, p.N, ms); err != nil {
			return err
		}
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM terminal_pictures WHERE sandbox_id = ? AND terminal = ? AND path NOT IN
		(SELECT path FROM terminal_pictures WHERE sandbox_id = ? AND terminal = ? ORDER BY at DESC, rowid DESC LIMIT ?)`,
		sandboxID, terminal, sandboxID, terminal, maxTerminalPictures); err != nil {
		return err
	}
	return tx.Commit()
}

// numberedPictures are the numbers that pictures pasted into a terminal have.
func numberedPictures(ctx context.Context, tx *sql.Tx, sandboxID, terminal string) (map[int]bool, error) {
	rows, err := tx.QueryContext(ctx, "SELECT n FROM terminal_pictures WHERE sandbox_id = ? AND terminal = ? AND n > 0", sandboxID, terminal)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[int]bool{}
	for rows.Next() {
		var n int
		if err := rows.Scan(&n); err != nil {
			return nil, err
		}
		out[n] = true
	}
	return out, rows.Err()
}

// TerminalPictures lists the pictures of a terminal seen since since, the latest first.
func (s *Store) TerminalPictures(ctx context.Context, sandboxID, terminal string, since time.Time) ([]TerminalPicture, error) {
	rows, err := s.db.QueryContext(ctx, "SELECT path, how, n, at FROM terminal_pictures WHERE sandbox_id = ? AND terminal = ? AND at >= ? ORDER BY at DESC, rowid DESC",
		sandboxID, terminal, since.UnixMilli())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []TerminalPicture{}
	for rows.Next() {
		var p TerminalPicture
		var at int64
		if err := rows.Scan(&p.Path, &p.How, &p.N, &at); err != nil {
			return nil, err
		}
		p.At = time.UnixMilli(at)
		out = append(out, p)
	}
	return out, rows.Err()
}
