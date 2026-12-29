package server

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

func TestChangePreservesAccessAndTimes(t *testing.T) {
	base := t.TempDir()
	source, err := os.Create(filepath.Join(base, "source"))
	checked(t, err)
	defer source.Close()
	candidate, err := os.Create(filepath.Join(base, "candidate"))
	checked(t, err)
	defer candidate.Close()
	_, err = source.WriteString("original bytes")
	checked(t, err)
	_, err = candidate.WriteString("different output")
	checked(t, err)
	// Linux POSIX ACL version 2: owner rw, one named reader, group none,
	// mask r, other none. Chmod alone would silently lose the named reader.
	acl := binary.LittleEndian.AppendUint32(nil, 2)
	for _, e := range [][3]uint32{{1, 6, 0xffffffff}, {2, 4, 12345}, {4, 0, 0xffffffff}, {16, 4, 0xffffffff}, {32, 0, 0xffffffff}} {
		acl = binary.LittleEndian.AppendUint16(acl, uint16(e[0]))
		acl = binary.LittleEndian.AppendUint16(acl, uint16(e[1]))
		acl = binary.LittleEndian.AppendUint32(acl, e[2])
	}
	attrs := map[string][]byte{"system.posix_acl_access": acl, "user.conduit-test": {0, 1, 0, 255}}
	for name, value := range attrs {
		checked(t, unix.Fsetxattr(int(source.Fd()), name, value, 0))
	}
	atime, mtime := time.Unix(1700000123, 452), time.Unix(1600000123, 123456789)
	checked(t, os.Chtimes(source.Name(), atime, mtime))
	_, metadata, err := changeIdentity(source)
	checked(t, err)
	checked(t, copyChangeMetadata(source, candidate, metadata))
	var st unix.Stat_t
	checked(t, unix.Fstat(int(candidate.Fd()), &st))
	if st.Mtim.Nano() != mtime.UnixNano() || st.Atim.Nano() != atime.UnixNano() || st.Mode&0777 != 0640 {
		t.Fatalf("changed timestamps or permissions: %+v", st)
	}
	for name, want := range attrs {
		got := make([]byte, len(want))
		n, err := unix.Fgetxattr(int(candidate.Fd()), name, got)
		checked(t, err)
		if !bytes.Equal(got[:n], want) {
			t.Fatalf("lost %s", name)
		}
	}
	checked(t, unix.Fchmod(int(source.Fd()), 04755))
	if _, _, err := changeIdentity(source); err == nil {
		t.Fatal("accepted set-ID source")
	}
}

func TestChangeRefusesPathSubstitution(t *testing.T) {
	base := t.TempDir()
	root, err := os.OpenRoot(base)
	checked(t, err)
	defer root.Close()
	checked(t, root.Mkdir("folder", 0700))
	checked(t, root.Symlink("folder", "alias"))
	if d, err := changeParent(root, "alias/movie"); err == nil {
		d.Close()
		t.Fatal("accepted symlink parent")
	}
	dir, err := changeParent(root, "folder/movie")
	checked(t, err)
	defer dir.Close()
	movie := filepath.Join(base, "folder/movie")
	checked(t, os.WriteFile(movie, []byte("original"), 0600))
	f, err := changeOpen(dir, "movie")
	checked(t, err)
	defer f.Close()
	checked(t, changeLock(f))
	other, err := changeOpen(dir, "movie")
	checked(t, err)
	defer other.Close()
	if changeLock(other) == nil {
		t.Fatal("allowed concurrent exchange")
	}
	id, metadata, err := changeIdentity(f)
	checked(t, err)
	info, err := f.Stat()
	checked(t, err)
	checked(t, os.WriteFile(movie, []byte("tampered"), 0600))
	checked(t, os.Chtimes(movie, info.ModTime(), info.ModTime()))
	if verifyChangeFile(t.Context(), f, id, metadata, revision(info), fmt.Sprintf("%x", sha256.Sum256([]byte("original")))) == nil {
		t.Fatal("accepted same-size, same-time substitution")
	}
	checked(t, root.Symlink("movie", "folder/link"))
	checked(t, root.Link("folder/movie", "folder/hard"))
	checked(t, unix.Mkfifoat(int(dir.Fd()), "fifo", 0600))
	for _, name := range []string{"movie", "hard", "link", "fifo"} {
		if x, err := changeOpen(dir, name); err == nil {
			x.Close()
			t.Fatalf("accepted %s", name)
		}
	}
	checked(t, root.Remove("folder/hard"))
	checked(t, root.Rename("folder", "moved"))
	checked(t, root.Mkdir("folder", 0700))
	checked(t, os.WriteFile(movie, []byte("original"), 0600))
	if changeNamed(root, dir, "folder/movie", f) == nil {
		t.Fatal("accepted detached parent")
	}
}
