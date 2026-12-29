package server

import (
	"encoding/json"
	"errors"
	"os"
	"path"

	"conduit/internal/safefile"
	"conduit/internal/store"
	"golang.org/x/sys/unix"
)

func (s *Server) retireRejected() error {
	rows, err := s.db.ExpiredRejections()
	if err != nil {
		return err
	}
	for _, u := range rows {
		if err := s.storageReady(); err != nil {
			return err
		}
		if u.Path != rejectedPath(u.AttemptID) || !s.matchesUpload(u.Path, u) {
			if err := s.db.SetUploadState(u, "attention"); err != nil {
				return err
			}
			continue
		}
		if err := s.db.SetUploadState(u, "retiring"); err != nil {
			return err
		}
		u.State = "retiring"
		if err := s.unlinkRejected(u); err != nil {
			return errors.Join(err, s.db.SetUploadState(u, "attention"))
		}
		if err := s.db.SetUploadState(u, "retired"); err != nil {
			return err
		}
		s.events.send()
	}
	return nil
}

func (s *Server) unlinkRejected(u store.UploadIntent) error {
	var entries map[string]uploadIdentity
	if err := json.Unmarshal([]byte(u.Inventory), &entries); err != nil {
		return err
	}
	dir, err := s.stage.OpenFile(u.Path, os.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW, 0)
	if err != nil {
		return err
	}
	defer dir.Close()
	st, err := dir.Stat()
	if err != nil {
		return err
	}
	id := fileIdentity(st)
	id.Size = 0
	id.Modified = 0
	if id != entries["."] {
		return store.ErrConflict
	}
	delete(entries, ".")
	for name, identity := range entries {
		if name != path.Base(name) || name == ".." {
			return store.ErrConflict
		}
		current, err := os.Lstat(path.Join(safefile.Path(dir), name))
		if err != nil || !singleRegular(current) || fileIdentity(current) != identity {
			return store.ErrConflict
		}
		if err := unix.Unlinkat(int(dir.Fd()), name, 0); err != nil {
			return err
		}
	}
	current, err := s.stage.Lstat(u.Path)
	if err != nil || !os.SameFile(current, st) {
		return store.ErrConflict
	}
	return s.stage.Remove(u.Path)
}
