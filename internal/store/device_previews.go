package store

import (
	"context"
	"database/sql"
	"errors"
	"time"
)

// DevicePreview is the TLS port on which paired devices open the preview of a computer's port.
type DevicePreview struct {
	DevicePort int
	SandboxID  string
	Port       int
	OpenedAt   time.Time
	// Reused: another preview had the port before, and may have left data in a device's browser.
	Reused bool
}

// ErrNoDevicePort is when each port for previews is taken by one opened lately.
var ErrNoDevicePort = errors.New("no port is left for another preview on devices")

// SkipDevicePort takes the port from the preview of a computer's port, which couldn't open there, so
// that the next OpenDevicePreview gives it another. The port is left for as long as one in use.
func (s *Store) SkipDevicePort(ctx context.Context, sandboxID string, port int) error {
	_, err := s.db.ExecContext(ctx, "UPDATE device_previews SET sandbox_id = '', port = device_port, reused = 1 WHERE sandbox_id = ? AND port = ?", sandboxID, port)
	return err
}

// OpenDevicePreview notes that the preview of a computer's port is opened on a device now, and
// gives it its port: the one it had, else the first of ports that no preview has, else the one
// whose preview wasn't opened for the longest, if that is before stale.
func (s *Store) OpenDevicePreview(ctx context.Context, sandboxID string, port int, ports []int, stale time.Time) (DevicePreview, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return DevicePreview{}, err
	}
	defer func() { _ = tx.Rollback() }()
	p := DevicePreview{SandboxID: sandboxID, Port: port, OpenedAt: time.Now()}
	err = tx.QueryRowContext(ctx, "SELECT device_port, reused FROM device_previews WHERE sandbox_id = ? AND port = ?", sandboxID, port).
		Scan(&p.DevicePort, &p.Reused)
	switch {
	case err == nil:
		if _, err := tx.ExecContext(ctx, "UPDATE device_previews SET opened_at = ? WHERE device_port = ?", p.OpenedAt.Unix(), p.DevicePort); err != nil {
			return DevicePreview{}, err
		}
		return p, tx.Commit()
	case !errors.Is(err, sql.ErrNoRows):
		return DevicePreview{}, err
	}
	taken := map[int]time.Time{}
	rows, err := tx.QueryContext(ctx, "SELECT device_port, opened_at FROM device_previews")
	if err != nil {
		return DevicePreview{}, err
	}
	defer rows.Close()
	for rows.Next() {
		var n int
		var at int64
		if err := rows.Scan(&n, &at); err != nil {
			return DevicePreview{}, err
		}
		taken[n] = time.Unix(at, 0)
	}
	if err := rows.Err(); err != nil {
		return DevicePreview{}, err
	}
	var oldest time.Time
	for _, n := range ports {
		at, ok := taken[n]
		if !ok {
			p.DevicePort, p.Reused = n, false
			break
		}
		if at.Before(stale) && (p.DevicePort == 0 || at.Before(oldest)) {
			p.DevicePort, p.Reused, oldest = n, true, at
		}
	}
	if p.DevicePort == 0 {
		return DevicePreview{}, ErrNoDevicePort
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO device_previews (device_port, sandbox_id, port, opened_at, reused) VALUES (?, ?, ?, ?, ?)
		ON CONFLICT (device_port) DO UPDATE SET sandbox_id = excluded.sandbox_id, port = excluded.port, opened_at = excluded.opened_at, reused = excluded.reused`,
		p.DevicePort, sandboxID, port, p.OpenedAt.Unix(), p.Reused); err != nil {
		return DevicePreview{}, err
	}
	return p, tx.Commit()
}
