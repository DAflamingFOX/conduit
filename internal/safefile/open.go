// Package safefile opens regular files without blocking on special files.
package safefile

import (
	"errors"
	"fmt"
	"os"

	"golang.org/x/sys/unix"
)

// Path refers to the open file, even if its original name changes. The caller
// must keep f open while using the returned path.
func Path(f *os.File) string { return fmt.Sprintf("/proc/self/fd/%d", f.Fd()) }

// OpenIn confines the lookup to root.
func OpenIn(root *os.Root, name string) (*os.File, os.FileInfo, error) {
	return open(root.OpenFile, name, unix.O_NOFOLLOW)
}

// Open accepts a processor path, which may itself be a pinned descriptor.
func Open(name string) (*os.File, os.FileInfo, error) {
	return open(os.OpenFile, name, 0)
}

func open(openFile func(string, int, os.FileMode) (*os.File, error), name string, flags int) (*os.File, os.FileInfo, error) {
	f, err := openFile(name, flags|unix.O_NONBLOCK, 0)
	if !errors.Is(err, unix.EWOULDBLOCK) {
		return regular(f, err)
	}

	// A just-closed NFS upload can still have a write delegation. Let the
	// kernel wait for recall, but only after pinning a regular inode: a
	// blocking reopen by name could instead land on a substituted FIFO.
	pin, _, err := regular(openFile(name, flags|unix.O_PATH, 0))
	if err != nil {
		return nil, nil, err
	}
	defer pin.Close()
	// Re-stat after recall, when the writer's final size is visible.
	return regular(os.Open(Path(pin)))
}

func regular(f *os.File, err error) (*os.File, os.FileInfo, error) {
	if err != nil {
		return nil, nil, err
	}
	info, err := f.Stat()
	if err == nil && !info.Mode().IsRegular() {
		err = fmt.Errorf("%s is not a regular file", f.Name())
	}
	if err != nil {
		f.Close()
		return nil, nil, err
	}
	return f, info, nil
}
