// Package store owns the coordinator's SQLite schema and atomic state transitions.
package store

import (
	"database/sql"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"time"

	"conduit/internal/engine"
	_ "github.com/mattn/go-sqlite3"
)

//go:embed migrations/*.sql
var migrations embed.FS

var (
	ErrNotFound = errors.New("not found")
	ErrConflict = errors.New("operation conflicts with current state")
	ErrLease    = errors.New("lease lost")
	ErrSession  = errors.New("worker must register again")
	ErrInvalid  = errors.New("invalid request")
)

type Store struct {
	db       *sql.DB
	lock     *os.File
	registry engine.Registry
	now      func() time.Time
}

type reader interface {
	Query(string, ...any) (*sql.Rows, error)
	QueryRow(string, ...any) *sql.Row
}

func Open(path string, registry engine.Registry) (*Store, error) {
	abs, err := filepath.Abs(path)
	if err != nil {
		return nil, err
	}
	lock, err := lockDatabase(abs)
	if err != nil {
		return nil, err
	}
	u := url.URL{Scheme: "file", Path: abs, RawQuery: "_foreign_keys=on&_journal_mode=WAL&_synchronous=FULL&_busy_timeout=5000&_txlock=immediate"}
	db, err := sql.Open("sqlite3", u.String())
	if err != nil {
		lock.Close()
		return nil, err
	}
	// One connection serializes short write transactions. No media I/O inside transactions.
	db.SetMaxOpenConns(1)
	s := &Store{db: db, lock: lock, registry: registry, now: time.Now}
	if err := s.migrate(abs); err != nil {
		s.Close()
		return nil, err
	}
	return s, nil
}

func (s *Store) Close() error {
	return errors.Join(s.db.Close(), s.lock.Close())
}

func (s *Store) millis() int64 { return s.now().UnixMilli() }

func (s *Store) write(fn func(*sql.Tx) error) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := fn(tx); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *Store) migrate(path string) error {
	entries, err := migrations.ReadDir("migrations")
	if err != nil {
		return err
	}
	var version int
	if err := s.db.QueryRow(`PRAGMA user_version`).Scan(&version); err != nil {
		return err
	}
	if version < 0 || version > len(entries) {
		return errors.New("database is newer than this server")
	}
	if version < len(entries) {
		var populated bool
		if err := s.db.QueryRow(`SELECT EXISTS(SELECT 1 FROM sqlite_schema)`).Scan(&populated); err != nil {
			return err
		}
		if populated || version != 0 {
			if err := backupDatabase(s.db, path, version); err != nil {
				return fmt.Errorf("pre-migration backup: %w", err)
			}
		}
	}
	return s.write(func(tx *sql.Tx) error {
		for _, entry := range entries[version:] {
			script, err := migrations.ReadFile("migrations/" + entry.Name())
			if err != nil {
				return err
			}
			if _, err := tx.Exec(string(script)); err != nil {
				return fmt.Errorf("migration %s: %w", entry.Name(), err)
			}
			version++
			if _, err := tx.Exec(fmt.Sprintf("PRAGMA user_version=%d", version)); err != nil {
				return err
			}
		}
		if _, err := tx.Exec(`UPDATE analyses SET status='interrupted',finished=?,error='Analysis interrupted by server restart' WHERE status='running'`, s.millis()); err != nil {
			return err
		}
		_, err := tx.Exec(`UPDATE libraries SET scanning=0,error='Scan interrupted by server restart' WHERE scanning=1`)
		return err
	})
}

// All persisted JSON values are structs, string maps and slices with no fallible encoders.
func encode(v any) string {
	b, err := json.Marshal(v)
	if err != nil {
		panic(err)
	}
	return string(b)
}

func changed(result sql.Result, err error) error {
	if err != nil {
		return err
	}
	n, err := result.RowsAffected()
	if err == nil && n == 0 {
		return ErrConflict
	}
	return err
}

func lookup(err error) error {
	if errors.Is(err, sql.ErrNoRows) {
		return ErrNotFound
	}
	return err
}
