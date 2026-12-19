package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"time"
)

// When a served app's program runs.
const (
	// AppOnOpen starts it when the user opens the app, and stops it once it went unused for
	// IdleStop.
	AppOnOpen = "on-open"
	// AppKeep keeps it running for as long as its computer runs, and starts it with the computer.
	AppKeep = "keep"
)

// AppServe is how a served app runs: the program, as a job of the computer, and when.
type AppServe struct {
	Job        string `json:"job" doc:"The name of the job that runs it"`
	Computer   string `json:"computer,omitempty" doc:"The computer it runs in, by name; absent for the teammate's latest"`
	Command    string `json:"command" doc:"One shell command line"`
	Dir        string `json:"dir,omitempty" doc:"The directory it starts in; absent for the home directory"`
	Port       int    `json:"port" doc:"The port it serves on, in the computer"`
	Restart    string `json:"restart" enum:"never,on-failure,always" doc:"When Studio starts it again after it ends by itself"`
	MaxRetries int    `json:"maxRetries" doc:"How often in a row"`
	Start      string `json:"start" enum:"on-open,keep" doc:"on-open: opening the app starts it, and it stops once unused for idleStop; keep: it runs for as long as its computer does"`
	IdleStop   int    `json:"idleStop,omitempty" doc:"on-open: the minutes without use after which it stops"`
}

// App is a small tool a teammate keeps for the user (docs/design/apps.md): a page of its Studio
// repository, or a program in its computer (Serve).
type App struct {
	ID            string    `json:"id"`
	EnvironmentID string    `json:"environmentId"`
	TeammateID    string    `json:"teammateId"`
	Name          string    `json:"name" doc:"Its folder, apps/<name>/"`
	Title         string    `json:"title"`
	Icon          string    `json:"icon,omitempty"`
	Page          string    `json:"page,omitempty" doc:"A static app: the file of the teammate's Studio repository it shows, as main has it"`
	Serve         *AppServe `json:"serve,omitempty" doc:"A served app: the program that runs it"`
	SandboxID     string    `json:"sandboxId,omitempty" doc:"The computer a served app was set up in"`
	ChatID        string    `json:"chatId,omitempty"`
	// Devices is the host's switch, never the teammate's: no file or proposal sets it.
	Devices    bool      `json:"devices,omitempty" doc:"A served app that paired devices may open too"`
	DevicePort int       `json:"devicePort,omitempty" doc:"The port devices open it on, its own for good"`
	CreatedAt  time.Time `json:"createdAt"`
	UpdatedAt  time.Time `json:"updatedAt"`
}

// Same reports whether a and b show and run the same, whatever their rows' IDs and times.
func (a App) Same(b App) bool {
	if (a.Serve == nil) != (b.Serve == nil) || a.Serve != nil && *a.Serve != *b.Serve {
		return false
	}
	return a.Name == b.Name && a.Title == b.Title && a.Icon == b.Icon && a.Page == b.Page
}

const appCols = "id, environment_id, teammate_id, name, title, icon, page, serve, sandbox_id, chat_id, devices, device_port, created_at, updated_at"

func scanApp(row interface{ Scan(...any) error }) (App, error) {
	var a App
	var serve string
	var created, updated int64
	err := row.Scan(&a.ID, &a.EnvironmentID, &a.TeammateID, &a.Name, &a.Title, &a.Icon, &a.Page, &serve, &a.SandboxID, &a.ChatID, &a.Devices, &a.DevicePort, &created, &updated)
	if errors.Is(err, sql.ErrNoRows) {
		return a, ErrNotFound
	}
	if err != nil {
		return a, err
	}
	if serve != "" {
		a.Serve = &AppServe{}
		if err := json.Unmarshal([]byte(serve), a.Serve); err != nil {
			return a, err
		}
	}
	a.CreatedAt, a.UpdatedAt = time.Unix(created, 0), time.Unix(updated, 0)
	return a, nil
}

func (s *Store) apps(ctx context.Context, where string, args ...any) ([]App, error) {
	rows, err := s.db.QueryContext(ctx, "SELECT "+appCols+" FROM apps WHERE "+where+" ORDER BY title COLLATE NOCASE, id", args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []App{}
	for rows.Next() {
		a, err := scanApp(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

// Apps are an environment's apps, by title.
func (s *Store) Apps(ctx context.Context, envID string) ([]App, error) {
	return s.apps(ctx, "environment_id = ?", envID)
}

// TeammateApps are a teammate's apps, by title.
func (s *Store) TeammateApps(ctx context.Context, envID, teammateID string) ([]App, error) {
	return s.apps(ctx, "environment_id = ? AND teammate_id = ?", envID, teammateID)
}

// DeviceApps are the apps of every environment that paired devices may open.
func (s *Store) DeviceApps(ctx context.Context) ([]App, error) {
	return s.apps(ctx, "devices = 1 AND device_port > 0 AND serve <> ''")
}

// DeviceApp returns the app of any environment that paired devices may open as id.
func (s *Store) DeviceApp(ctx context.Context, id string) (App, error) {
	return scanApp(s.db.QueryRowContext(ctx, "SELECT "+appCols+" FROM apps WHERE id = ? AND devices = 1 AND device_port > 0 AND serve <> ''", id))
}

// AppPorts are the ports ever given to apps, which no other app gets.
func (s *Store) AppPorts(ctx context.Context) (map[int]bool, error) {
	rows, err := s.db.QueryContext(ctx, "SELECT port FROM app_ports")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[int]bool{}
	for rows.Next() {
		var p int
		if err := rows.Scan(&p); err != nil {
			return nil, err
		}
		out[p] = true
	}
	return out, rows.Err()
}

// SetAppDevices lets paired devices open a served app, or no longer. An app without a port yet
// gets port, which must be one no app ever had; it keeps it for good.
func (s *Store) SetAppDevices(ctx context.Context, envID, id string, on bool, port int) (App, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return App{}, err
	}
	defer tx.Rollback()
	a, err := scanApp(tx.QueryRowContext(ctx, "SELECT "+appCols+" FROM apps WHERE environment_id = ? AND id = ?", envID, id))
	if err != nil {
		return a, err
	}
	if on && a.DevicePort == 0 {
		if _, err := tx.ExecContext(ctx, "INSERT INTO app_ports (port, app_id) VALUES (?, ?)", port, id); err != nil {
			return a, err
		}
		a.DevicePort = port
	}
	a, err = scanApp(tx.QueryRowContext(ctx, "UPDATE apps SET devices = ?, device_port = ? WHERE id = ? RETURNING "+appCols, on, a.DevicePort, id))
	if err != nil {
		return a, err
	}
	return a, tx.Commit()
}

// ServedApps are the apps of every environment that run in a computer.
func (s *Store) ServedApps(ctx context.Context) ([]App, error) { return s.apps(ctx, "serve <> ''") }

// App returns an environment's app.
func (s *Store) App(ctx context.Context, envID, id string) (App, error) {
	return scanApp(s.db.QueryRowContext(ctx, "SELECT "+appCols+" FROM apps WHERE environment_id = ? AND id = ?", envID, id))
}

// SetApp makes the teammate's app a.Name what a says: a new row, or the one it has, which keeps
// its ID. An empty SandboxID or ChatID keeps the row's. Devices and DevicePort stay the row's,
// whatever a says; an app that is a page now is closed to devices' ports. It returns the row.
func (s *Store) SetApp(ctx context.Context, a App) (App, error) {
	serve := ""
	if a.Serve != nil {
		raw, err := json.Marshal(a.Serve)
		if err != nil {
			return a, err
		}
		serve = string(raw)
	}
	now := time.Now().Unix()
	return scanApp(s.db.QueryRowContext(ctx, "INSERT INTO apps ("+appCols+`) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, 0, 0, ?, ?)
		ON CONFLICT (teammate_id, name) DO UPDATE SET title = excluded.title, icon = excluded.icon, page = excluded.page, serve = excluded.serve,
			sandbox_id = CASE excluded.sandbox_id WHEN '' THEN sandbox_id ELSE excluded.sandbox_id END,
			chat_id = CASE excluded.chat_id WHEN '' THEN chat_id ELSE excluded.chat_id END,
			devices = CASE excluded.serve WHEN '' THEN 0 ELSE devices END, updated_at = excluded.updated_at
		RETURNING `+appCols,
		NewID(), a.EnvironmentID, a.TeammateID, a.Name, a.Title, a.Icon, a.Page, serve, a.SandboxID, a.ChatID, now, now))
}

// DeleteApp forgets an app.
func (s *Store) DeleteApp(ctx context.Context, envID, id string) error {
	res, err := s.db.ExecContext(ctx, "DELETE FROM apps WHERE environment_id = ? AND id = ?", envID, id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}
