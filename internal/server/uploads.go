package server

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"syscall"

	"conduit/internal/store"
	"golang.org/x/sys/unix"
)

func digestFile(ctx context.Context, f *os.File) (string, error) {
	h := sha256.New()
	buf := make([]byte, 128<<10)
	for off := int64(0); ; {
		if err := ctx.Err(); err != nil {
			return "", err
		}
		n, err := f.ReadAt(buf, off)
		h.Write(buf[:n])
		off += int64(n)
		if err == io.EOF {
			return fmt.Sprintf("%x", h.Sum(nil)), nil
		}
		if err != nil {
			return "", err
		}
	}
}

type uploadIdentity struct {
	Device, Inode  uint64
	Size, Modified int64
}

func fileIdentity(info os.FileInfo) uploadIdentity {
	stat := info.Sys().(*syscall.Stat_t)
	return uploadIdentity{uint64(stat.Dev), stat.Ino, info.Size(), info.ModTime().UnixNano()}
}
func singleRegular(info os.FileInfo) bool {
	return info.Mode().IsRegular() && info.Sys().(*syscall.Stat_t).Nlink == 1
}

// No traversal, symlinks, hard links or extra names. Record directory identity
// as well as entries; sample generation may change the directory timestamp.
func (s *Server) inventory(dir string, names map[string]uploadIdentity) (string, int64, error) {
	d, err := s.stage.OpenFile(dir, os.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW, 0)
	if err != nil {
		return "", 0, err
	}
	defer d.Close()
	info, err := d.Stat()
	if err != nil {
		return "", 0, err
	}
	identity := fileIdentity(info)
	identity.Size = 0
	identity.Modified = 0
	entries, err := d.ReadDir(len(names) + 1)
	if err != nil && !errors.Is(err, io.EOF) {
		return "", 0, err
	}
	if len(entries) != len(names) {
		return "", 0, errors.New("unexpected upload inventory")
	}
	var size int64
	for _, entry := range entries {
		if _, ok := names[entry.Name()]; !ok {
			return "", 0, errors.New("unexpected output name")
		}
		// A stat before the first read-open may predate NFS write-delegation
		// recall. Pin a single regular inode first, then snapshot its final
		// attributes after recall, before budgeting or validating any bytes.
		f, err := changeOpen(d, entry.Name())
		if err != nil {
			return "", 0, err
		}
		st, err := f.Stat()
		f.Close()
		if err != nil || !singleRegular(st) {
			return "", 0, errors.New("output must be a regular file without aliases")
		}
		names[entry.Name()] = fileIdentity(st)
		size += st.Size()
	}
	names["."] = identity
	raw, err := json.Marshal(names)
	delete(names, ".")
	return string(raw), size, err
}
func (s *Server) matchesUpload(dir string, u store.UploadIntent) bool {
	var names map[string]uploadIdentity
	if json.Unmarshal([]byte(u.Inventory), &names) != nil || len(names) < 2 {
		return false
	}
	delete(names, ".")
	current, _, err := s.inventory(dir, names)
	return err == nil && current == u.Inventory
}
func (s *Server) moveUpload(from, to string) error {
	root, err := s.stage.Open(".")
	if err != nil {
		return err
	}
	defer root.Close()
	fd := int(root.Fd())
	return unix.Renameat2(fd, from, fd, to, unix.RENAME_NOREPLACE)
}
func rejectedPath(attempt int64) string { return fmt.Sprintf(".rejected/attempt-%d", attempt) }

func (s *Server) reconcileUploads() error {
	pending, err := s.db.PendingUploads()
	if err != nil {
		return err
	}
	for _, u := range pending {
		if _, busy := s.finalizing.LoadOrStore(u.Token, true); busy {
			continue
		}
		err := s.recoverUpload(u)
		s.finalizing.Delete(u.Token)
		if err != nil {
			return err
		}
	}
	return nil
}
func (s *Server) recoverUpload(u store.UploadIntent) error {
	if u.State == "retiring" {
		return s.db.SetUploadState(u, "attention")
	}
	checking := path.Join(".validating", u.Token)
	state := "attention"
	if u.State == "publishing" {
		if u.Status == "succeeded" {
			return s.db.SetUploadState(u, state)
		}
		if s.matchesUpload(u.Path, u) {
			if u.Status == "running" {
				if s.moveUpload(u.Path, checking) == nil {
					return nil
				}
			} else {
				dest := rejectedPath(u.AttemptID)
				if s.moveUpload(u.Path, dest) == nil {
					u.Path = dest
					state = "retained"
				}
			}
		} else if s.matchesUpload(checking, u) && u.Status == "running" {
			return nil
		}
	} else {
		if u.State == "intent" && s.matchesUpload(checking, u) {
			_ = s.moveUpload(checking, u.Path)
		}
		if s.matchesUpload(u.Path, u) {
			if u.Status == "failed" || u.Status == "expired" {
				state = "retained"
			} else if u.Status == "running" {
				state = "moved"
			}
		}
	}
	return s.db.SetUploadState(u, state)
}
