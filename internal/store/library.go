package store

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
)

func (s *Store) Libraries() ([]Library, error) {
	rows, err := s.db.Query(`SELECT id,name,path,last_scan,scanning,error,
		(SELECT count(*) FROM files f WHERE f.library_id=l.id AND f.present=1)
		FROM libraries l WHERE archived=0 ORDER BY id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Library{}
	for rows.Next() {
		var v Library
		if err := rows.Scan(&v.ID, &v.Name, &v.Path, &v.LastScan, &v.Scanning, &v.Error, &v.FileCount); err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, rows.Err()
}

func (s *Store) AddLibrary(name, path string) (Library, error) {
	l := Library{Name: strings.TrimSpace(name), Path: path}
	if l.Name == "" || len(l.Name) > 100 {
		return l, fmt.Errorf("%w: provide a library name (1–100 bytes)", ErrInvalid)
	}
	err := s.write(func(tx *sql.Tx) error {
		var overlap bool
		if err := tx.QueryRow(`SELECT EXISTS(SELECT 1 FROM libraries WHERE archived=0 AND
			(path='.' OR ?='.' OR instr(path||'/',?||'/')=1 OR instr(?||'/',path||'/')=1))`, path, path, path).Scan(&overlap); err != nil {
			return err
		}
		if overlap {
			return fmt.Errorf("%w: directory overlaps an existing library", ErrConflict)
		}
		return tx.QueryRow(`INSERT INTO libraries(name,path) VALUES(?,?) RETURNING id`, l.Name, path).Scan(&l.ID)
	})
	return l, err
}

func (s *Store) ArchiveLibrary(id int64) error {
	return s.write(func(tx *sql.Tx) error {
		if err := changed(tx.Exec(`UPDATE libraries SET archived=1 WHERE id=? AND archived=0 AND scanning=0
			AND NOT EXISTS(SELECT 1 FROM jobs j JOIN files f ON f.id=j.file_id WHERE f.library_id=? AND j.finished=0)
			AND NOT EXISTS(SELECT 1 FROM promotions p JOIN files f ON f.id=p.file_id WHERE f.library_id=? AND p.pending=1)`, id, id, id)); err != nil {
			return err
		}
		_, err := tx.Exec(`UPDATE files SET present=0 WHERE library_id=?`, id)
		return err
	})
}

type Scan struct {
	LibraryID  int64
	Path       string
	Generation int64
}

func (s *Store) BeginScan(id int64) (Scan, error) {
	v := Scan{LibraryID: id}
	err := s.db.QueryRow(`UPDATE libraries SET scanning=1,error='',generation=generation+1
		WHERE id=? AND NOT archived AND NOT scanning RETURNING path,generation`, id).Scan(&v.Path, &v.Generation)
	if errors.Is(err, sql.ErrNoRows) {
		return v, fmt.Errorf("%w: library missing or already scanning", ErrConflict)
	}
	return v, err
}

// Cached lets scans avoid re-probing unchanged files. The generation is advanced by Index.
func (s *Store) Cached(f *File) (bool, error) {
	var meta string
	err := s.db.QueryRow(`SELECT id,metadata FROM files WHERE library_id=? AND path=? AND revision=?`, f.LibraryID, f.Path, f.Revision).Scan(&f.ID, &meta)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return true, json.Unmarshal([]byte(meta), &f.Metadata)
}

func (s *Store) Index(scan Scan, f *File) error {
	return s.db.QueryRow(`INSERT INTO files(library_id,path,size,modified,revision,metadata,generation) VALUES(?,?,?,?,?,?,?)
		ON CONFLICT(library_id,path) DO UPDATE SET present=1,size=excluded.size,modified=excluded.modified,
		revision=excluded.revision,metadata=excluded.metadata,generation=excluded.generation RETURNING id`,
		scan.LibraryID, f.Path, f.Size, f.Modified, f.Revision, encode(f.Metadata), scan.Generation).Scan(&f.ID)
}

// Missing files are only reconciled after a complete walk. A disconnected share
// or a permissions error must not silently empty the last known library.
func (s *Store) FinishScan(scan Scan, scanErr error) error {
	message := ""
	if scanErr != nil {
		message = scanErr.Error()
	}
	return s.write(func(tx *sql.Tx) error {
		if err := changed(tx.Exec(`UPDATE libraries SET scanning=0,error=?,last_scan=? WHERE id=? AND generation=? AND scanning=1`, message, s.millis(), scan.LibraryID, scan.Generation)); err != nil {
			return err
		}
		if scanErr != nil {
			return nil
		}
		if _, err := tx.Exec(`UPDATE files SET present=0 WHERE library_id=? AND generation<>? AND present=1`, scan.LibraryID, scan.Generation); err != nil {
			return err
		}
		_, err := tx.Exec(`UPDATE jobs AS j SET status='failed',finished=?,error='Source removed or changed; rescan and queue the new revision'
			WHERE status='queued' AND EXISTS(SELECT 1 FROM files WHERE id=j.file_id AND library_id=? AND (NOT present OR revision<>j.revision))`, s.millis(), scan.LibraryID)
		return err
	})
}

func (s *Store) Files(libraryID int64, q string, limit, offset int) (Page[File], error) {
	v := Page[File]{Items: []File{}}
	const filter = ` FROM files WHERE present=1 AND (?=0 OR library_id=?) AND instr(lower(path),lower(?))>0`
	if err := s.db.QueryRow(`SELECT count(*)`+filter, libraryID, libraryID, q).Scan(&v.Total); err != nil {
		return v, err
	}
	rows, err := s.db.Query(`SELECT id,library_id,path,size,modified,metadata`+filter+` ORDER BY path LIMIT ? OFFSET ?`, libraryID, libraryID, q, limit, offset)
	if err != nil {
		return v, err
	}
	defer rows.Close()
	for rows.Next() {
		var f File
		var raw string
		if err := rows.Scan(&f.ID, &f.LibraryID, &f.Path, &f.Size, &f.Modified, &raw); err != nil {
			return v, err
		}
		if err := json.Unmarshal([]byte(raw), &f.Metadata); err != nil {
			return v, err
		}
		v.Items = append(v.Items, f)
	}
	return v, rows.Err()
}
