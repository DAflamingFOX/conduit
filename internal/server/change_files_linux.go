package server

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"slices"
	"strings"

	"conduit/internal/safefile"
	"conduit/internal/store"
	"golang.org/x/sys/unix"
)

// Resolve the directory from the already pinned volume, never from its name.
func changeParent(root *os.Root, relative string) (*os.File, error) {
	if !fs.ValidPath(relative) || relative == "." {
		return nil, store.ErrConflict
	}
	base, err := root.Open(".")
	if err != nil {
		return nil, err
	}
	defer base.Close()
	fd, err := unix.Openat2(int(base.Fd()), path.Dir(relative), &unix.OpenHow{
		Flags:   unix.O_DIRECTORY | unix.O_CLOEXEC,
		Resolve: unix.RESOLVE_BENEATH | unix.RESOLVE_NO_SYMLINKS | unix.RESOLVE_NO_XDEV,
	})
	if err != nil {
		return nil, err
	}
	return os.NewFile(uintptr(fd), path.Dir(relative)), nil
}

func changeOpen(dir *os.File, base string) (*os.File, error) {
	if !fs.ValidPath(base) || path.Base(base) != base || base == "." {
		return nil, store.ErrConflict
	}
	fd, err := unix.Openat2(int(dir.Fd()), base, &unix.OpenHow{
		Flags:   unix.O_PATH | unix.O_CLOEXEC | unix.O_NOFOLLOW,
		Resolve: unix.RESOLVE_BENEATH | unix.RESOLVE_NO_SYMLINKS | unix.RESOLVE_NO_XDEV,
	})
	if err != nil {
		return nil, err
	}
	// Don't even open a device or FIFO for reading. Reopen the pinned inode,
	// never the path that an external writer could substitute after Stat.
	pin := os.NewFile(uintptr(fd), base)
	defer pin.Close()
	info, err := pin.Stat()
	if err != nil || !singleRegular(info) {
		return nil, errors.Join(err, store.ErrConflict)
	}
	f, current, err := safefile.Open(safefile.Path(pin))
	if err != nil {
		return nil, err
	}
	if !singleRegular(current) || !os.SameFile(info, current) {
		f.Close()
		return nil, store.ErrConflict
	}
	return f, nil
}

func changeLock(f *os.File) error {
	return unix.Flock(int(f.Fd()), unix.LOCK_EX|unix.LOCK_NB)
}

func changeWritableDir(dir *os.File) error {
	var st unix.Statfs_t
	fd := int(dir.Fd())
	if err := unix.Fstatfs(fd, &st); err != nil {
		return err
	}
	// Unknown and remote filesystems cannot guarantee local exchange semantics.
	switch uint64(st.Type) {
	case unix.EXT4_SUPER_MAGIC, unix.XFS_SUPER_MAGIC, unix.BTRFS_SUPER_MAGIC, unix.OVERLAYFS_SUPER_MAGIC, unix.TMPFS_MAGIC, 0x2fc12fc1: // ZFS
	default:
		return errors.New("replacement requires a supported local filesystem")
	}
	if st.Flags&unix.ST_RDONLY != 0 || st.Bsize <= 0 || st.Blocks == 0 {
		return store.ErrConflict
	}
	if err := unix.Faccessat(fd, ".", unix.W_OK|unix.X_OK, unix.AT_EACCESS); err != nil {
		return err
	}
	return dir.Sync()
}

func (s *Server) writableChange(dir *os.File, size int64) error {
	if err := changeWritableDir(dir); err != nil {
		return err
	}
	var st unix.Statfs_t
	if err := unix.Fstatfs(int(dir.Fd()), &st); err != nil {
		return err
	}
	if size < 0 || st.Bsize <= 0 {
		return store.ErrConflict
	}
	settings, err := s.db.Safety()
	if err != nil {
		return err
	}
	p := uint64(settings.FreePercent)
	floor := st.Blocks/100*p + (st.Blocks%100*p+99)/100
	if st.Bavail < floor || (uint64(size)+uint64(st.Bsize)-1)/uint64(st.Bsize) > st.Bavail-floor {
		return errors.New("insufficient free space for change")
	}
	return nil
}

type changeMetadata struct {
	UID, GID, Mode uint32
	Atime, Mtime   int64
	Xattrs         string
	Parent         string `json:",omitempty"`
}

func deletionMetadata(dir *os.File, raw string) (string, error) {
	var m changeMetadata
	if err := json.Unmarshal([]byte(raw), &m); err != nil {
		return "", err
	}
	var st unix.Stat_t
	if err := unix.Fstat(int(dir.Fd()), &st); err != nil {
		return "", err
	}
	m.Parent = fmt.Sprintf("%d:%d", st.Dev, st.Ino)
	b, err := json.Marshal(m)
	return string(b), err
}

func verifyChangeParent(dir *os.File, metadata string) error {
	current, err := deletionMetadata(dir, metadata)
	if err != nil || current != metadata {
		return errors.Join(err, store.ErrConflict)
	}
	return nil
}

func changeAttrs(fd int) (map[string][]byte, string, error) {
	attrs := make(map[string][]byte)
	n, err := unix.Flistxattr(fd, nil)
	if err != nil {
		return nil, "", err
	}
	buf := make([]byte, n)
	if n > 0 {
		if got, err := unix.Flistxattr(fd, buf); err != nil || got != n {
			return nil, "", errors.Join(err, store.ErrConflict)
		}
	}
	names := strings.Split(strings.TrimSuffix(string(buf), "\x00"), "\x00")
	slices.Sort(names)
	h := sha256.New()
	for _, name := range names {
		if name == "" {
			continue
		}
		if !strings.HasPrefix(name, "user.") && name != "system.posix_acl_access" && name != "security.selinux" {
			return nil, "", errors.New("unsupported file security metadata")
		}
		size, err := unix.Fgetxattr(fd, name, nil)
		if err != nil {
			return nil, "", err
		}
		value := make([]byte, size)
		if got, err := unix.Fgetxattr(fd, name, value); err != nil || got != size {
			return nil, "", errors.Join(err, store.ErrConflict)
		}
		attrs[name] = value
		fmt.Fprintf(h, "%d:%s%d:", len(name), name, size)
		h.Write(value)
	}
	return attrs, fmt.Sprintf("%x", h.Sum(nil)), nil
}

func changeIdentity(f *os.File) (string, string, error) {
	fd := int(f.Fd())
	var st unix.Stat_t
	if err := unix.Fstat(fd, &st); err != nil {
		return "", "", err
	}
	if st.Nlink != 1 || st.Mode&unix.S_IFMT != unix.S_IFREG || st.Mode&07000 != 0 {
		return "", "", store.ErrConflict
	}
	_, digest, err := changeAttrs(fd)
	if err != nil {
		return "", "", err
	}
	data, err := json.Marshal(changeMetadata{st.Uid, st.Gid, st.Mode & 0777, st.Atim.Nano(), st.Mtim.Nano(), digest, ""})
	return fmt.Sprintf("%d:%d", st.Dev, st.Ino), string(data), err
}

func checkChangeFile(f *os.File, identity, metadata, rev string) error {
	id, raw, err := changeIdentity(f)
	if err != nil {
		return err
	}
	if id != identity {
		return store.ErrConflict
	}
	if metadata != "" {
		var want, got changeMetadata
		if json.Unmarshal([]byte(metadata), &want) != nil || json.Unmarshal([]byte(raw), &got) != nil {
			return store.ErrConflict
		}
		// Validation and playback may update atime, not the other fields.
		got.Atime = want.Atime
		got.Parent = want.Parent
		if got != want {
			return store.ErrConflict
		}
	}
	if rev != "" {
		info, err := f.Stat()
		if err != nil || revision(info) != rev {
			return errors.Join(err, store.ErrConflict)
		}
	}
	return nil
}

func verifyChangeFile(ctx context.Context, f *os.File, identity, metadata, rev, hash string) error {
	if err := checkChangeFile(f, identity, metadata, rev); err != nil {
		return err
	}
	got, err := digestFile(ctx, f)
	if err != nil {
		return err
	}
	if got != hash {
		return store.ErrConflict
	}
	return checkChangeFile(f, identity, metadata, rev)
}

func changeTimes(f *os.File, metadata string) error {
	var m changeMetadata
	if err := json.Unmarshal([]byte(metadata), &m); err != nil {
		return err
	}
	times := []unix.Timespec{unix.NsecToTimespec(m.Atime), unix.NsecToTimespec(m.Mtime)}
	if err := unix.UtimesNanoAt(int(f.Fd()), "", times, unix.AT_EMPTY_PATH); err != nil {
		return err
	}
	if err := f.Sync(); err != nil {
		return err
	}
	_, got, err := changeIdentity(f)
	if err != nil || got != metadata {
		return errors.Join(err, store.ErrConflict)
	}
	return nil
}

func copyChangeMetadata(src, dst *os.File, metadata string) error {
	var m changeMetadata
	if err := json.Unmarshal([]byte(metadata), &m); err != nil {
		return err
	}
	attrs, hash, err := changeAttrs(int(src.Fd()))
	if err != nil || hash != m.Xattrs {
		return errors.Join(err, store.ErrConflict)
	}
	fd := int(dst.Fd())
	if err := dst.Chown(int(m.UID), int(m.GID)); err != nil {
		return err
	}
	if err := dst.Chmod(os.FileMode(m.Mode)); err != nil {
		return err
	}
	inherited, _, err := changeAttrs(fd)
	if err != nil {
		return err
	}
	if _, ok := attrs["system.posix_acl_access"]; !ok && inherited["system.posix_acl_access"] != nil {
		if err := unix.Fremovexattr(fd, "system.posix_acl_access"); err != nil {
			return err
		}
	}
	for name, value := range attrs {
		if name == "security.selinux" {
			if !bytes.Equal(inherited[name], value) {
				return store.ErrConflict
			}
			continue
		}
		if err := unix.Fsetxattr(fd, name, value, 0); err != nil {
			return err
		}
	}
	return changeTimes(dst, metadata)
}
