package store

import (
	"context"
	"database/sql"
	"errors"
	"slices"
	"time"
)

// RemoteDevice is a phone or computer paired with the remote listener (internal/remote). Its
// cookie holds its ID and a secret, of which only the hash is kept.
type RemoteDevice struct {
	ID         string
	Name       string
	UserAgent  string
	SecretHash []byte
	PairedAt   time.Time
	LastSeen   time.Time
	LastIP     string
}

const remoteDeviceCols = "id, name, user_agent, secret_hash, paired_at, last_seen, last_ip"

func scanRemoteDevice(row interface{ Scan(...any) error }) (RemoteDevice, error) {
	var d RemoteDevice
	var paired, seen int64
	err := row.Scan(&d.ID, &d.Name, &d.UserAgent, &d.SecretHash, &paired, &seen, &d.LastIP)
	d.PairedAt, d.LastSeen = time.Unix(paired, 0), time.Unix(seen, 0)
	return d, err
}

// RemoteDevices returns the paired devices that aren't revoked, oldest first.
func (s *Store) RemoteDevices(ctx context.Context) ([]RemoteDevice, error) {
	rows, err := s.db.QueryContext(ctx, "SELECT "+remoteDeviceCols+" FROM remote_devices WHERE revoked_at IS NULL ORDER BY paired_at, id")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []RemoteDevice
	for rows.Next() {
		d, err := scanRemoteDevice(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, d)
	}
	return out, rows.Err()
}

// AddRemoteDevice records a device the owner allowed to pair.
func (s *Store) AddRemoteDevice(ctx context.Context, d RemoteDevice) error {
	_, err := s.db.ExecContext(ctx, "INSERT INTO remote_devices ("+remoteDeviceCols+") VALUES (?, ?, ?, ?, ?, ?, ?)",
		d.ID, d.Name, d.UserAgent, d.SecretHash, d.PairedAt.Unix(), d.LastSeen.Unix(), d.LastIP)
	return err
}

// TouchRemoteDevice records when a device was last seen, and from where.
func (s *Store) TouchRemoteDevice(ctx context.Context, id string, seen time.Time, ip string) error {
	_, err := s.db.ExecContext(ctx, "UPDATE remote_devices SET last_seen = ?, last_ip = ? WHERE id = ?", seen.Unix(), ip, id)
	return err
}

// RenameRemoteDevice names a device, or answers ErrNotFound.
func (s *Store) RenameRemoteDevice(ctx context.Context, id, name string) error {
	res, err := s.db.ExecContext(ctx, "UPDATE remote_devices SET name = ? WHERE id = ? AND revoked_at IS NULL", name, id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// RevokeRemoteDevices revokes the devices named, or every device without ids, and returns the
// ones that were revoked now.
func (s *Store) RevokeRemoteDevices(ctx context.Context, at time.Time, ids ...string) ([]RemoteDevice, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	rows, err := tx.QueryContext(ctx, "SELECT "+remoteDeviceCols+" FROM remote_devices WHERE revoked_at IS NULL ORDER BY paired_at, id")
	if err != nil {
		return nil, err
	}
	var revoked []RemoteDevice
	for rows.Next() {
		d, err := scanRemoteDevice(rows)
		if err != nil {
			rows.Close()
			return nil, err
		}
		if len(ids) == 0 || slices.Contains(ids, d.ID) {
			revoked = append(revoked, d)
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	for _, d := range revoked {
		if _, err := tx.ExecContext(ctx, "UPDATE remote_devices SET revoked_at = ? WHERE id = ?", at.Unix(), d.ID); err != nil {
			return nil, err
		}
	}
	return revoked, tx.Commit()
}

// RemoteCA is the CA the devices trust: its certificate, its key sealed by the vault, and the
// user's own DNS suffix among its name constraints.
type RemoteCA struct {
	Cert      []byte
	SealedKey []byte
	Suffix    string
	CreatedAt time.Time
}

// RemoteCA returns the remote listener's CA, or ErrNotFound before the first is made.
func (s *Store) RemoteCA(ctx context.Context) (RemoteCA, error) {
	var ca RemoteCA
	var created int64
	err := s.db.QueryRowContext(ctx, "SELECT cert, sealed_key, suffix, created_at FROM remote_ca WHERE id = 1").Scan(&ca.Cert, &ca.SealedKey, &ca.Suffix, &created)
	if errors.Is(err, sql.ErrNoRows) {
		return RemoteCA{}, ErrNotFound
	}
	ca.CreatedAt = time.Unix(created, 0)
	return ca, err
}

// SetRemoteCA replaces the remote listener's CA.
func (s *Store) SetRemoteCA(ctx context.Context, ca RemoteCA) error {
	_, err := s.db.ExecContext(ctx, `INSERT INTO remote_ca (id, cert, sealed_key, suffix, created_at) VALUES (1, ?, ?, ?, ?)
		ON CONFLICT(id) DO UPDATE SET cert = excluded.cert, sealed_key = excluded.sealed_key, suffix = excluded.suffix, created_at = excluded.created_at`,
		ca.Cert, ca.SealedKey, ca.Suffix, ca.CreatedAt.Unix())
	return err
}

// RemoteLogEntry is one line of the remote access log.
type RemoteLogEntry struct {
	ID       int64
	At       time.Time
	Kind     string
	DeviceID string
	Device   string
	IP       string
	Detail   string
	Count    int
	// Bucket groups entries: one with the bucket of an earlier one counts once more in it.
	Bucket string
}

// remoteLogKept is how many entries the log keeps.
const remoteLogKept = 1000

// AddRemoteLog appends an entry, or counts it once more in the entry of its bucket.
func (s *Store) AddRemoteLog(ctx context.Context, e RemoteLogEntry) error {
	if e.Count < 1 {
		e.Count = 1
	}
	if e.Bucket != "" {
		res, err := s.db.ExecContext(ctx, "UPDATE remote_log SET count = count + ?, at = ?, detail = ? WHERE bucket = ?", e.Count, e.At.Unix(), e.Detail, e.Bucket)
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n > 0 {
			return nil
		}
	}
	if _, err := s.db.ExecContext(ctx, "INSERT INTO remote_log (at, kind, device_id, device, ip, detail, count, bucket) VALUES (?, ?, ?, ?, ?, ?, ?, ?)",
		e.At.Unix(), e.Kind, e.DeviceID, e.Device, e.IP, e.Detail, e.Count, e.Bucket); err != nil {
		return err
	}
	_, err := s.db.ExecContext(ctx, "DELETE FROM remote_log WHERE id <= (SELECT MAX(id) FROM remote_log) - ?", remoteLogKept)
	return err
}

// RemoteLog returns the newest entries of the remote access log, newest first.
func (s *Store) RemoteLog(ctx context.Context, limit int) ([]RemoteLogEntry, error) {
	rows, err := s.db.QueryContext(ctx, "SELECT id, at, kind, device_id, device, ip, detail, count, bucket FROM remote_log ORDER BY at DESC, id DESC LIMIT ?", limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []RemoteLogEntry
	for rows.Next() {
		var e RemoteLogEntry
		var at int64
		if err := rows.Scan(&e.ID, &at, &e.Kind, &e.DeviceID, &e.Device, &e.IP, &e.Detail, &e.Count, &e.Bucket); err != nil {
			return nil, err
		}
		e.At = time.Unix(at, 0)
		out = append(out, e)
	}
	return out, rows.Err()
}
