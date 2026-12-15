// Package store is the SQLite persistence layer.
//
// The pool is limited to one connection: SQLite allows a single writer anyway,
// and this makes every read-check-write sequence below serialisable without
// extra locking. The (device_id, version) primary key is the backstop.
package store

import (
	"context"
	"database/sql"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	_ "modernc.org/sqlite" // pure-Go driver: no CGO, so images can be FROM scratch
)

//go:embed migrations/*.sql
var migrationsFS embed.FS

var (
	ErrNotFound  = errors.New("not found")
	ErrDuplicate = errors.New("already exists")
	ErrInUse     = errors.New("still referenced")
)

// ConflictError is returned when a write was based on a stale version.
type ConflictError struct{ Current ConfigVersion }

func (e *ConflictError) Error() string {
	return fmt.Sprintf("version conflict: current version is %d", e.Current.Version)
}

type Site struct {
	ID        int64  `json:"id"`
	Name      string `json:"name"`
	Timezone  string `json:"timezone"`
	CreatedAt string `json:"created_at"`
}

type Device struct {
	ID             int64  `json:"id"`
	SiteID         int64  `json:"site_id"`
	Name           string `json:"name"`
	Type           string `json:"type"`
	CreatedAt      string `json:"created_at"`
	CurrentVersion int    `json:"current_version"`
}

type ConfigVersion struct {
	DeviceID   int64           `json:"device_id"`
	Version    int             `json:"version"`
	Config     json.RawMessage `json:"config"`
	Author     string          `json:"author"`
	Message    string          `json:"message"`
	RollbackOf *int            `json:"rollback_of,omitempty"`
	CreatedAt  string          `json:"created_at"`
}

type Store struct{ db *sql.DB }

func nowStr() string { return time.Now().UTC().Format("2006-01-02T15:04:05.000Z") }

// Open opens (creating if needed) the database at path and applies migrations.
func Open(ctx context.Context, path string) (*Store, error) {
	dsn := "file:" + path + "?_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)&_pragma=foreign_keys(1)"
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	if err := db.PingContext(ctx); err != nil {
		db.Close()
		return nil, fmt.Errorf("open database: %w", err)
	}
	s := &Store{db: db}
	if err := s.migrate(ctx); err != nil {
		db.Close()
		return nil, fmt.Errorf("migrate: %w", err)
	}
	return s, nil
}

func (s *Store) Close() error                   { return s.db.Close() }
func (s *Store) Ping(ctx context.Context) error { return s.db.PingContext(ctx) }

// migrate applies migrations/NNN_name.sql files in order, each in its own
// transaction, recording them in schema_migrations. Safe to run repeatedly.
func (s *Store) migrate(ctx context.Context) error {
	if _, err := s.db.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS schema_migrations (
		version INTEGER PRIMARY KEY, name TEXT NOT NULL, applied_at TEXT NOT NULL)`); err != nil {
		return err
	}
	entries, err := migrationsFS.ReadDir("migrations")
	if err != nil {
		return err
	}
	for _, e := range entries { // ReadDir returns entries sorted by filename
		ver, err := strconv.Atoi(strings.SplitN(e.Name(), "_", 2)[0])
		if err != nil {
			return fmt.Errorf("bad migration name %q", e.Name())
		}
		var n int
		if err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM schema_migrations WHERE version = ?`, ver).Scan(&n); err != nil {
			return err
		}
		if n > 0 {
			continue
		}
		body, err := migrationsFS.ReadFile("migrations/" + e.Name())
		if err != nil {
			return err
		}
		tx, err := s.db.BeginTx(ctx, nil)
		if err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, string(body)); err != nil {
			tx.Rollback()
			return fmt.Errorf("%s: %w", e.Name(), err)
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO schema_migrations(version, name, applied_at) VALUES(?,?,?)`, ver, e.Name(), nowStr()); err != nil {
			tx.Rollback()
			return err
		}
		if err := tx.Commit(); err != nil {
			return err
		}
	}
	return nil
}

func mapErr(err error) error {
	msg := err.Error()
	switch {
	case strings.Contains(msg, "UNIQUE constraint failed"):
		return ErrDuplicate
	case strings.Contains(msg, "FOREIGN KEY constraint failed"):
		return ErrInUse
	}
	return err
}

// ---- sites ----

func (s *Store) CreateSite(ctx context.Context, name, tz string) (Site, error) {
	now := nowStr()
	res, err := s.db.ExecContext(ctx, `INSERT INTO sites(name, timezone, created_at) VALUES(?,?,?)`, name, tz, now)
	if err != nil {
		return Site{}, mapErr(err)
	}
	id, _ := res.LastInsertId()
	return Site{ID: id, Name: name, Timezone: tz, CreatedAt: now}, nil
}

func (s *Store) ListSites(ctx context.Context) ([]Site, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT id, name, timezone, created_at FROM sites ORDER BY id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Site{}
	for rows.Next() {
		var x Site
		if err := rows.Scan(&x.ID, &x.Name, &x.Timezone, &x.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, x)
	}
	return out, rows.Err()
}

func (s *Store) GetSite(ctx context.Context, id int64) (Site, error) {
	var x Site
	err := s.db.QueryRowContext(ctx, `SELECT id, name, timezone, created_at FROM sites WHERE id = ?`, id).
		Scan(&x.ID, &x.Name, &x.Timezone, &x.CreatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return x, ErrNotFound
	}
	return x, err
}

func (s *Store) UpdateSite(ctx context.Context, id int64, name, tz string) (Site, error) {
	res, err := s.db.ExecContext(ctx, `UPDATE sites SET name = ?, timezone = ? WHERE id = ?`, name, tz, id)
	if err != nil {
		return Site{}, mapErr(err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return Site{}, ErrNotFound
	}
	return s.GetSite(ctx, id)
}

func (s *Store) DeleteSite(ctx context.Context, id int64) error {
	res, err := s.db.ExecContext(ctx, `DELETE FROM sites WHERE id = ?`, id)
	if err != nil {
		return mapErr(err) // ErrInUse while the site still has devices
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// ---- devices ----

const deviceSelect = `SELECT d.id, d.site_id, d.name, d.type, d.created_at,
	COALESCE((SELECT MAX(version) FROM config_versions v WHERE v.device_id = d.id), 0)
	FROM devices d`

func scanDevice(sc interface{ Scan(...any) error }) (Device, error) {
	var d Device
	err := sc.Scan(&d.ID, &d.SiteID, &d.Name, &d.Type, &d.CreatedAt, &d.CurrentVersion)
	return d, err
}

// CreateDevice inserts the device and its version 1 atomically.
func (s *Store) CreateDevice(ctx context.Context, siteID int64, name, typ string, config json.RawMessage, author string) (Device, ConfigVersion, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return Device{}, ConfigVersion{}, err
	}
	defer tx.Rollback()

	var n int
	if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM sites WHERE id = ?`, siteID).Scan(&n); err != nil {
		return Device{}, ConfigVersion{}, err
	}
	if n == 0 {
		return Device{}, ConfigVersion{}, ErrNotFound
	}
	now := nowStr()
	res, err := tx.ExecContext(ctx, `INSERT INTO devices(site_id, name, type, created_at) VALUES(?,?,?,?)`, siteID, name, typ, now)
	if err != nil {
		return Device{}, ConfigVersion{}, mapErr(err)
	}
	id, _ := res.LastInsertId()
	cv := ConfigVersion{DeviceID: id, Version: 1, Config: config, Author: author, Message: "initial configuration", CreatedAt: now}
	if _, err := tx.ExecContext(ctx, `INSERT INTO config_versions(device_id, version, config, author, message, rollback_of, created_at)
		VALUES(?,?,?,?,?,NULL,?)`, id, 1, string(config), author, cv.Message, now); err != nil {
		return Device{}, ConfigVersion{}, err
	}
	if err := tx.Commit(); err != nil {
		return Device{}, ConfigVersion{}, err
	}
	return Device{ID: id, SiteID: siteID, Name: name, Type: typ, CreatedAt: now, CurrentVersion: 1}, cv, nil
}

func (s *Store) ListDevices(ctx context.Context, siteID int64) ([]Device, error) {
	q := deviceSelect
	args := []any{}
	if siteID != 0 {
		q += ` WHERE d.site_id = ?`
		args = append(args, siteID)
	}
	q += ` ORDER BY d.id`
	rows, err := s.db.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Device{}
	for rows.Next() {
		d, err := scanDevice(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, d)
	}
	return out, rows.Err()
}

func (s *Store) GetDevice(ctx context.Context, id int64) (Device, error) {
	d, err := scanDevice(s.db.QueryRowContext(ctx, deviceSelect+` WHERE d.id = ?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return d, ErrNotFound
	}
	return d, err
}

func (s *Store) UpdateDevice(ctx context.Context, id int64, name, typ string) (Device, error) {
	res, err := s.db.ExecContext(ctx, `UPDATE devices SET name = ?, type = ? WHERE id = ?`, name, typ, id)
	if err != nil {
		return Device{}, mapErr(err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return Device{}, ErrNotFound
	}
	return s.GetDevice(ctx, id)
}

// DeleteDevice removes the device and (by cascade) its history.
func (s *Store) DeleteDevice(ctx context.Context, id int64) error {
	res, err := s.db.ExecContext(ctx, `DELETE FROM devices WHERE id = ?`, id)
	if err != nil {
		return mapErr(err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// ---- config versions ----

const versionCols = `device_id, version, config, author, message, rollback_of, created_at`

func scanVersion(sc interface{ Scan(...any) error }) (ConfigVersion, error) {
	var cv ConfigVersion
	var cfg string
	var rb sql.NullInt64
	if err := sc.Scan(&cv.DeviceID, &cv.Version, &cfg, &cv.Author, &cv.Message, &rb, &cv.CreatedAt); err != nil {
		return cv, err
	}
	cv.Config = json.RawMessage(cfg)
	if rb.Valid {
		v := int(rb.Int64)
		cv.RollbackOf = &v
	}
	return cv, nil
}

type rowQuerier interface {
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

func latest(ctx context.Context, q rowQuerier, deviceID int64) (ConfigVersion, error) {
	cv, err := scanVersion(q.QueryRowContext(ctx,
		`SELECT `+versionCols+` FROM config_versions WHERE device_id = ? ORDER BY version DESC LIMIT 1`, deviceID))
	if errors.Is(err, sql.ErrNoRows) {
		return cv, ErrNotFound
	}
	return cv, err
}

// CurrentVersionNumber is the cheap query behind the agent's conditional GET.
func (s *Store) CurrentVersionNumber(ctx context.Context, deviceID int64) (int, error) {
	var n sql.NullInt64
	if err := s.db.QueryRowContext(ctx, `SELECT MAX(version) FROM config_versions WHERE device_id = ?`, deviceID).Scan(&n); err != nil {
		return 0, err
	}
	if !n.Valid {
		return 0, ErrNotFound
	}
	return int(n.Int64), nil
}

func (s *Store) GetVersion(ctx context.Context, deviceID int64, version int) (ConfigVersion, error) {
	cv, err := scanVersion(s.db.QueryRowContext(ctx,
		`SELECT `+versionCols+` FROM config_versions WHERE device_id = ? AND version = ?`, deviceID, version))
	if errors.Is(err, sql.ErrNoRows) {
		return cv, ErrNotFound
	}
	return cv, err
}

// AddVersion appends a new version iff the device's latest version is still
// baseVersion; otherwise it returns *ConflictError carrying the current one.
func (s *Store) AddVersion(ctx context.Context, deviceID int64, baseVersion int, config json.RawMessage, author, message string, rollbackOf *int) (ConfigVersion, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return ConfigVersion{}, err
	}
	defer tx.Rollback()

	cur, err := latest(ctx, tx, deviceID)
	if err != nil {
		return ConfigVersion{}, err
	}
	if cur.Version != baseVersion {
		return ConfigVersion{}, &ConflictError{Current: cur}
	}
	cv := ConfigVersion{DeviceID: deviceID, Version: cur.Version + 1, Config: config, Author: author, Message: message, RollbackOf: rollbackOf, CreatedAt: nowStr()}
	var rb any
	if rollbackOf != nil {
		rb = *rollbackOf
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO config_versions(`+versionCols+`) VALUES(?,?,?,?,?,?,?)`,
		cv.DeviceID, cv.Version, string(cv.Config), cv.Author, cv.Message, rb, cv.CreatedAt); err != nil {
		if strings.Contains(err.Error(), "UNIQUE constraint failed") {
			return ConfigVersion{}, &ConflictError{Current: cur}
		}
		return ConfigVersion{}, err
	}
	if err := tx.Commit(); err != nil {
		return ConfigVersion{}, err
	}
	return cv, nil
}

// ListVersions returns versions newest first. before is an exclusive upper
// bound on version (0 = start from the newest); next is the value to pass as
// before to get the following page, or 0 when there are no more.
func (s *Store) ListVersions(ctx context.Context, deviceID int64, limit, before int) (items []ConfigVersion, next int, err error) {
	if _, err := s.CurrentVersionNumber(ctx, deviceID); err != nil {
		return nil, 0, err
	}
	q := `SELECT ` + versionCols + ` FROM config_versions WHERE device_id = ?`
	args := []any{deviceID}
	if before > 0 {
		q += ` AND version < ?`
		args = append(args, before)
	}
	q += ` ORDER BY version DESC LIMIT ?`
	args = append(args, limit+1)
	rows, err := s.db.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	items = []ConfigVersion{}
	for rows.Next() {
		cv, err := scanVersion(rows)
		if err != nil {
			return nil, 0, err
		}
		items = append(items, cv)
	}
	if err := rows.Err(); err != nil {
		return nil, 0, err
	}
	if len(items) > limit {
		items = items[:limit]
		next = items[limit-1].Version
	}
	return items, next, nil
}
