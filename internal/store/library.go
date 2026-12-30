package store

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
)

var defaultExtensions = []string{
	"mkv", "mk3d", "mka", "webm", "mp4", "mov", "m4v", "m4a", "3gp", "3g2",
	"mpeg", "mpg", "vob", "m2ts", "mts", "ts", "avi", "asf", "wmv", "flv",
	"ogg", "ogv", "mxf", "h264", "h265", "hevc", "av1", "ivf", "mp3", "aac",
	"flac", "wav", "aiff", "ac3", "eac3", "opus",
}

var extensionPattern = regexp.MustCompile(`^[a-z0-9][a-z0-9+_-]{0,15}$`)

// DefaultExtensions returns the probe-supported media extensions in display order.
func DefaultExtensions() []string { return slices.Clone(defaultExtensions) }

// NormalizeExtensions validates, lowercases and deduplicates a library allowlist.
func NormalizeExtensions(extensions []string) ([]string, error) {
	if len(extensions) == 0 {
		return nil, fmt.Errorf("%w: provide at least one file extension", ErrInvalid)
	}
	if len(extensions) > 64 {
		return nil, fmt.Errorf("%w: at most 64 file extensions", ErrInvalid)
	}
	out := make([]string, 0, len(extensions))
	seen := make(map[string]struct{}, len(extensions))
	for _, ext := range extensions {
		token := strings.TrimPrefix(strings.ToLower(strings.TrimSpace(ext)), ".")
		if !extensionPattern.MatchString(token) {
			return nil, fmt.Errorf("%w: invalid file extension %q", ErrInvalid, ext)
		}
		if _, ok := seen[token]; ok {
			continue
		}
		seen[token] = struct{}{}
		out = append(out, token)
	}
	return out, nil
}

func (s *Store) Libraries() ([]Library, error) {
	rows, err := s.db.Query(`SELECT id,name,path,last_scan,scanning,error,extensions,
		(SELECT count(*) FROM files f WHERE f.library_id=l.id AND f.present=1)
		FROM libraries l WHERE archived=0 ORDER BY id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Library{}
	for rows.Next() {
		var v Library
		var raw string
		if err := rows.Scan(&v.ID, &v.Name, &v.Path, &v.LastScan, &v.Scanning, &v.Error, &raw, &v.FileCount); err != nil {
			return nil, err
		}
		if err := json.Unmarshal([]byte(raw), &v.Extensions); err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, rows.Err()
}

func (s *Store) AddLibrary(name, path string, extensions []string) (Library, error) {
	l := Library{Name: strings.TrimSpace(name), Path: path}
	if l.Name == "" || len(l.Name) > 100 {
		return l, fmt.Errorf("%w: provide a library name (1–100 bytes)", ErrInvalid)
	}
	if extensions == nil {
		l.Extensions = DefaultExtensions()
	} else {
		list, err := NormalizeExtensions(extensions)
		if err != nil {
			return l, err
		}
		l.Extensions = list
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
		return tx.QueryRow(`INSERT INTO libraries(name,path,extensions) VALUES(?,?,?) RETURNING id`,
			l.Name, path, encode(l.Extensions)).Scan(&l.ID)
	})
	return l, err
}

func (s *Store) SetLibraryExtensions(id int64, extensions []string) (Library, error) {
	list, err := NormalizeExtensions(extensions)
	if err != nil {
		return Library{}, err
	}
	raw := encode(list)
	var v Library
	err = s.write(func(tx *sql.Tx) error {
		var archived, scanning bool
		err := tx.QueryRow(`SELECT archived,scanning FROM libraries WHERE id=?`, id).Scan(&archived, &scanning)
		if errors.Is(err, sql.ErrNoRows) || archived {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		if scanning {
			return fmt.Errorf("%w: wait for the scan to finish before editing file types", ErrConflict)
		}
		if _, err := tx.Exec(`UPDATE libraries SET extensions=? WHERE id=?`, raw, id); err != nil {
			return err
		}
		var stored string
		if err := tx.QueryRow(`SELECT id,name,path,last_scan,scanning,error,extensions,
			(SELECT count(*) FROM files f WHERE f.library_id=l.id AND f.present=1)
			FROM libraries l WHERE id=?`, id).Scan(&v.ID, &v.Name, &v.Path, &v.LastScan, &v.Scanning, &v.Error, &stored, &v.FileCount); err != nil {
			return err
		}
		return json.Unmarshal([]byte(stored), &v.Extensions)
	})
	return v, err
}

func (s *Store) ArchiveLibrary(id int64) error {
	return s.write(func(tx *sql.Tx) error {
		if err := changed(tx.Exec(`UPDATE libraries SET archived=1 WHERE id=? AND archived=0 AND scanning=0
			AND NOT EXISTS(SELECT 1 FROM jobs j JOIN files f ON f.id=j.file_id WHERE f.library_id=? AND j.finished=0)
			AND NOT EXISTS(SELECT 1 FROM fenced_files p JOIN files f ON f.id=p.file_id WHERE f.library_id=?)`, id, id, id)); err != nil {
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
	Extensions []string
}

func (s *Store) BeginScan(id int64) (Scan, error) {
	v := Scan{LibraryID: id}
	var raw string
	err := s.db.QueryRow(`UPDATE libraries SET scanning=1,error='',generation=generation+1
		WHERE id=? AND NOT archived AND NOT scanning
		AND NOT EXISTS(SELECT 1 FROM pending_changes p JOIN files f ON f.id=p.file_id WHERE f.library_id=libraries.id)
		RETURNING path,generation,extensions`, id).Scan(&v.Path, &v.Generation, &raw)
	if errors.Is(err, sql.ErrNoRows) {
		return v, fmt.Errorf("%w: library missing, scanning or awaiting change recovery", ErrConflict)
	}
	if err != nil {
		return v, err
	}
	return v, json.Unmarshal([]byte(raw), &v.Extensions)
}

// Cached lets scans avoid re-probing unchanged files. The generation is advanced by Index.
func (s *Store) Cached(f *File, digest func() (string, error)) (bool, error) {
	f.Metadata = nil
	var meta, expected, mixes string
	var current, conflict, legacy bool
	err := s.db.QueryRow(`SELECT f.id,f.metadata,f.revision=?,f.managed_conflict,
		coalesce(m.digest,''),coalesce(m.mixes,''),coalesce(m.kind='legacy',0)
		FROM files f LEFT JOIN managed_revisions m ON m.file_id=f.id AND m.revision=?
		WHERE f.library_id=? AND f.path=? ORDER BY m.digest<>'' DESC,m.artifact_id DESC LIMIT 1`,
		f.Revision, f.Revision, f.LibraryID, f.Path).Scan(&f.ID, &meta, &current, &conflict, &expected, &mixes, &legacy)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	// A stat tuple is not proof that managed bytes (or their mixes) survived.
	// Hash outside SQL, before decoding any cached metadata. A conflict stays
	// fenced until a rescan proves the known bytes have been put back.
	if expected != "" {
		actual, err := digest()
		if err != nil {
			return false, err
		}
		if actual != expected {
			if err := changed(s.db.Exec(`UPDATE files SET metadata='{}',managed_conflict=1
				WHERE id=? AND NOT EXISTS(SELECT 1 FROM pending_changes WHERE file_id=files.id)`, f.ID)); err != nil {
				return false, err
			}
			return false, fmt.Errorf("%w: managed digest mismatch for %s; inspect and restore known bytes before rescanning", ErrConflict, f.Path)
		}
	} else if conflict {
		return false, fmt.Errorf("%w: unresolved managed digest mismatch for %s", ErrConflict, f.Path)
	}
	cached := current && !conflict && !legacy
	if cached {
		if err := json.Unmarshal([]byte(meta), &f.Metadata); err != nil {
			return false, err
		}
		delete(f.Metadata, "media.verifiedMixes")
		delete(f.Metadata, "media.verifiedDigest")
	}
	if expected != "" && !legacy {
		if f.Metadata == nil {
			f.Metadata = make(map[string]string)
		}
		f.Metadata["media.verifiedDigest"] = expected
		if mixes != "" && mixes != "[]" {
			f.Metadata["media.verifiedMixes"] = mixes
		}
	}
	return cached, nil
}

func (s *Store) Index(scan Scan, f *File) error {
	err := s.db.QueryRow(`INSERT INTO files(library_id,path,size,modified,revision,metadata,generation)
		SELECT id,?,?,?,?,?,generation FROM libraries WHERE id=? AND scanning AND generation=?
		ON CONFLICT(library_id,path) DO UPDATE SET present=1,size=excluded.size,modified=excluded.modified,
		revision=excluded.revision,metadata=excluded.metadata,generation=excluded.generation,managed_conflict=0
		WHERE NOT EXISTS(SELECT 1 FROM pending_changes WHERE file_id=files.id)
		AND (NOT files.managed_conflict OR EXISTS(SELECT 1 FROM managed_revisions m WHERE m.file_id=files.id
			AND m.revision=excluded.revision AND m.digest<>'' AND m.digest=json_extract(excluded.metadata,'$."media.verifiedDigest"')))
		RETURNING id`, f.Path, f.Size, f.Modified, f.Revision, encode(f.Metadata), scan.LibraryID, scan.Generation).Scan(&f.ID)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrConflict
	}
	return err
}

// ScanWouldEmpty reports whether reconciliation would hide every visible file.
func (s *Store) ScanWouldEmpty(scan Scan) (bool, error) {
	var empty bool
	err := s.db.QueryRow(`SELECT EXISTS(SELECT 1 FROM files WHERE library_id=l.id AND present=1)
		AND NOT EXISTS(SELECT 1 FROM files WHERE library_id=l.id AND present=1 AND generation=l.generation)
		FROM libraries l WHERE id=? AND generation=? AND scanning=1`, scan.LibraryID, scan.Generation).Scan(&empty)
	if errors.Is(err, sql.ErrNoRows) {
		return false, ErrConflict
	}
	return empty, err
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
