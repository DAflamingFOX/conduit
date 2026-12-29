package store

import (
	"database/sql"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"

	"golang.org/x/sys/unix"
)

// Never unlink the lock: another opener must always contend on the same inode.
func lockDatabase(path string) (*os.File, error) {
	f, err := os.OpenFile(path+".lock", os.O_CREATE|os.O_RDWR|unix.O_NOFOLLOW, 0600)
	if err != nil {
		return nil, err
	}
	if err := unix.Flock(int(f.Fd()), unix.LOCK_EX|unix.LOCK_NB); err != nil {
		f.Close()
		return nil, fmt.Errorf("exclusive database lock: %w", err)
	}
	return f, nil
}

func backupDatabase(db *sql.DB, path string, version int) error {
	parent := filepath.Dir(path)
	dir := filepath.Join(parent, "backups")
	if err := os.Mkdir(dir, 0700); err != nil && !errors.Is(err, os.ErrExist) {
		return err
	}
	info, err := os.Lstat(dir)
	if err != nil {
		return err
	}
	if !info.IsDir() || info.Mode().Perm()&0077 != 0 {
		return errors.New("backups must be a private directory (0700)")
	}
	// Reserve the name with mode 0600. VACUUM INTO accepts an empty file,
	// includes committed WAL pages, and fails on insufficient space.
	f, err := os.CreateTemp(dir, fmt.Sprintf("%s-v%d-*", filepath.Base(path), version))
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	_, err = db.Exec(`VACUUM INTO ?`, f.Name())
	if err == nil {
		err = f.Sync()
	}
	if err := errors.Join(err, f.Close()); err != nil {
		return err
	}
	if err := verifyBackup(f.Name(), version); err != nil {
		return err
	}
	if err := unix.Renameat2(unix.AT_FDCWD, f.Name(), unix.AT_FDCWD, f.Name()+".db", unix.RENAME_NOREPLACE); err != nil {
		return err
	}
	// Persist both the verified snapshot name and a newly created directory.
	for _, name := range []string{dir, parent} {
		d, err := os.Open(name)
		if err != nil {
			return err
		}
		if err := errors.Join(d.Sync(), d.Close()); err != nil {
			return err
		}
	}
	return nil
}

func verifyBackup(path string, version int) error {
	u := url.URL{Scheme: "file", Path: path, RawQuery: "mode=ro&immutable=1"}
	db, err := sql.Open("sqlite3", u.String())
	if err != nil {
		return err
	}
	defer db.Close()
	var result string
	if err := db.QueryRow(`PRAGMA integrity_check`).Scan(&result); err != nil {
		return err
	}
	if result != "ok" {
		return errors.New("backup failed SQLite integrity check")
	}
	var got int
	if err := db.QueryRow(`PRAGMA user_version`).Scan(&got); err != nil {
		return err
	}
	if got != version {
		return fmt.Errorf("backup schema version %d, expected %d", got, version)
	}
	return nil
}
