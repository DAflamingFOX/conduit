package safefile

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"io/fs"
	"math"
	"os"
	"path/filepath"
	"strings"
	"syscall"

	"golang.org/x/sys/unix"
)

// Pool identifies a filesystem within a host, including its bind mounts.
type Capacity struct {
	Available uint64 `json:"available"`
	Total     uint64 `json:"total"`
	Healthy   bool   `json:"healthy"`
	Reason    string `json:"reason"`
	Pool      string `json:"pool"`
}

type Marker struct {
	Path, SHA256 string
}

func (m Marker) valid() bool {
	if !fs.ValidPath(m.Path) || m.Path == "." || strings.ContainsRune(m.Path, 0) || len(m.SHA256) != 2*sha256.Size {
		return false
	}
	_, err := hex.DecodeString(m.SHA256)
	return err == nil
}

// Markers allows either local mode or a complete set of volume checks. The
// staging path is relative to the worker's incoming directory.
func Markers(mediaPath, mediaSHA, stageSHA string) (Marker, Marker, error) {
	if mediaPath == "" && mediaSHA == "" && stageSHA == "" {
		return Marker{}, Marker{}, nil
	}
	media := Marker{mediaPath, mediaSHA}
	stage := Marker{".conduit-volume", stageSHA}
	if !media.valid() || !stage.valid() {
		return Marker{}, Marker{}, errors.New("provide a relative MEDIA_CHECK_PATH and both MEDIA_CHECK_SHA256 and STAGING_CHECK_SHA256 hex digests")
	}
	return media, stage, nil
}

type identity struct {
	major, minor uint32
	inode, mount uint64
}

func identify(f *os.File) (identity, error) {
	var st unix.Statx_t
	const fields = unix.STATX_MNT_ID | unix.STATX_INO
	if err := unix.Statx(int(f.Fd()), "", unix.AT_EMPTY_PATH, fields, &st); err != nil {
		return identity{}, err
	}
	if st.Mask&fields != fields {
		return identity{}, errors.New("mount identity unavailable")
	}
	return identity{st.Dev_major, st.Dev_minor, st.Ino, st.Mnt_id}, nil
}

func lookup(dir int, name string, directory bool) (*os.File, error) {
	how := unix.OpenHow{Flags: unix.O_CLOEXEC | unix.O_PATH, Resolve: unix.RESOLVE_NO_SYMLINKS}
	if directory {
		how.Flags |= unix.O_DIRECTORY
	}
	if dir != unix.AT_FDCWD {
		how.Resolve |= unix.RESOLVE_BENEATH | unix.RESOLVE_NO_XDEV
	}
	fd, err := unix.Openat2(dir, name, &how)
	if err != nil {
		return nil, err
	}
	return os.NewFile(uintptr(fd), name), nil
}

func pinned(root *os.Root) (identity, error) {
	f, err := root.OpenFile(".", unix.O_PATH|unix.O_DIRECTORY, 0)
	if err != nil {
		return identity{}, err
	}
	defer f.Close()
	return identify(f)
}

// Unaliased rejects identical roots even when reached by different bind mounts.
func Unaliased(roots ...*os.Root) error { return separate(false, roots) }

// Distinct additionally rejects one root reachable as an ancestor of another.
func Distinct(roots ...*os.Root) error { return separate(true, roots) }

func separate(ancestors bool, roots []*os.Root) error {
	ids := make([]identity, len(roots))
	for i, root := range roots {
		id, err := pinned(root)
		if err != nil {
			return err
		}
		id.mount = 0
		for _, other := range ids[:i] {
			if id == other {
				return errors.New("storage roots alias")
			}
		}
		ids[i] = id
	}
	if !ancestors {
		return nil
	}
	for _, root := range roots {
		name, err := filepath.Abs(root.Name())
		if err != nil {
			return err
		}
		for name != "/" {
			name = filepath.Dir(name)
			parent, err := lookup(unix.AT_FDCWD, name, true)
			if err != nil {
				return err
			}
			id, err := identify(parent)
			parent.Close()
			if err != nil {
				return err
			}
			id.mount = 0
			for _, other := range ids {
				if id == other {
					return errors.New("storage roots overlap")
				}
			}
		}
	}
	return nil
}

type volume struct {
	root     *os.Root
	origin   identity
	pool     string
	required map[string]identity
	marker   Marker
	verified os.FileInfo
}

// VerifyMarker checks the operator's marker before creating staging directories.
func VerifyMarker(root *os.Root, marker Marker) error {
	if !marker.valid() {
		return errors.New("invalid volume marker")
	}
	d, err := root.OpenFile(".", unix.O_PATH|unix.O_DIRECTORY, 0)
	if err != nil {
		return err
	}
	defer d.Close()
	return (&volume{marker: marker}).checkMarker(context.Background(), int(d.Fd()))
}

func (v *volume) checkMarker(ctx context.Context, dir int) error {
	pin, err := lookup(dir, v.marker.Path, false)
	if err != nil {
		return err
	}
	defer pin.Close()
	info, err := pin.Stat()
	if err != nil || !info.Mode().IsRegular() {
		return errors.New("volume marker is not a regular file")
	}
	if v.verified != nil && sameMarker(v.verified, info) {
		return nil
	}
	// Reopen only the pinned regular inode, never a substituted FIFO/device.
	f, err := os.Open(Path(pin))
	if err != nil {
		return err
	}
	defer f.Close()
	h := sha256.New()
	buf := make([]byte, 128<<10)
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		n, err := f.Read(buf)
		h.Write(buf[:n])
		if err == io.EOF {
			break
		}
		if err != nil {
			return err
		}
	}
	current, err := lookup(dir, v.marker.Path, false)
	if err != nil {
		return err
	}
	defer current.Close()
	after, err := current.Stat()
	if err != nil || !sameMarker(info, after) || !strings.EqualFold(hex.EncodeToString(h.Sum(nil)), v.marker.SHA256) {
		return errors.New("volume marker changed or SHA-256 mismatch")
	}
	v.verified = after
	return nil
}

func sameMarker(a, b os.FileInfo) bool {
	return os.SameFile(a, b) && a.Size() == b.Size() && a.ModTime().Equal(b.ModTime()) &&
		a.Sys().(*syscall.Stat_t).Ctim == b.Sys().(*syscall.Stat_t).Ctim
}

func (v *volume) probe(ctx context.Context) Capacity {
	d, err := lookup(unix.AT_FDCWD, v.root.Name(), true)
	if err != nil {
		return Capacity{Reason: "storage root unreachable"}
	}
	defer d.Close()
	id, err := identify(d)
	if err != nil || id != v.origin {
		return Capacity{Reason: "storage root or mount changed"}
	}
	fd := int(d.Fd())
	for name, want := range v.required {
		child, err := lookup(fd, name, true)
		if err != nil {
			return Capacity{Reason: "required storage directory unavailable"}
		}
		got, err := identify(child)
		child.Close()
		if err != nil || want != (identity{}) && got != want {
			return Capacity{Reason: "required storage directory changed"}
		}
		v.required[name] = got
	}
	if v.marker != (Marker{}) {
		if err := v.checkMarker(ctx, fd); err != nil {
			return Capacity{Reason: "volume marker unavailable or SHA-256 mismatch"}
		}
	}
	var stat unix.Statfs_t
	if err := unix.Fstatfs(fd, &stat); err != nil || stat.Bsize <= 0 || stat.Blocks == 0 || stat.Bavail > stat.Blocks || stat.Blocks > math.MaxUint64/uint64(stat.Bsize) {
		return Capacity{Reason: "storage capacity unavailable"}
	}
	return Capacity{Available: stat.Bavail * uint64(stat.Bsize), Total: stat.Blocks * uint64(stat.Bsize), Healthy: true, Pool: v.pool}
}
