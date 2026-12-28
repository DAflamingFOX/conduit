package worker

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"syscall"

	"conduit/internal/engine"
)

const scratchPrefix = ".conduit-attempt-"

var scratchName = regexp.MustCompile(`^\.conduit-attempt-[0-9]+$`)

// Scratch is private to one worker. Hold the directory lock for its entire
// lifetime so restart cleanup cannot race an encoder still using the cache.
func acquireCache(dir string, media *os.Root) (*os.File, error) {
	if err := os.MkdirAll(dir, 0700); err != nil {
		return nil, err
	}
	cache, err := os.Open(dir)
	if err != nil {
		return nil, err
	}
	if err := syscall.Flock(int(cache.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		cache.Close()
		return nil, fmt.Errorf("lock private worker cache: %w", err)
	}
	if err := cleanCache(cache, media); err != nil {
		cache.Close()
		return nil, err
	}
	return cache, nil
}

func cleanCache(cache *os.File, media *os.Root) error {
	source, err := media.Stat(".")
	if err != nil {
		return err
	}
	info, err := cache.Stat()
	if err != nil {
		return err
	}
	if os.SameFile(source, info) {
		return errors.New("worker cache must be separate from media")
	}
	entries, err := cache.ReadDir(-1)
	if err != nil {
		return err
	}
	for _, entry := range entries {
		if entry.IsDir() && scratchName.MatchString(entry.Name()) {
			if err := os.RemoveAll(filepath.Join(cache.Name(), entry.Name())); err != nil {
				return err
			}
		}
	}
	return nil
}

func openIncoming(staging string) (*os.Root, error) {
	if err := os.MkdirAll(staging, 0755); err != nil {
		return nil, err
	}
	root, err := os.OpenRoot(staging)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	if err := root.Mkdir("incoming", 0755); err != nil && !errors.Is(err, fs.ErrExist) {
		return nil, err
	}
	return openDirectory(root, "incoming")
}

// A link into another subtree (especially results) is unsafe even when it
// remains inside the parent root. Verify the opened directory, not just a path.
func openDirectory(parent *os.Root, name string) (*os.Root, error) {
	info, err := parent.Lstat(name)
	if err != nil {
		return nil, err
	}
	if !info.IsDir() {
		return nil, fmt.Errorf("%s is not a directory", name)
	}
	dir, err := parent.OpenRoot(name)
	if err != nil {
		return nil, err
	}
	actual, err := dir.Stat(".")
	if err != nil || !os.SameFile(info, actual) {
		dir.Close()
		return nil, fmt.Errorf("%s changed while opening directory", name)
	}
	return dir, nil
}

func openRegular(root *os.Root, name string) (*os.File, fs.FileInfo, error) {
	file, err := root.OpenFile(name, os.O_RDONLY|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, nil, err
	}
	info, err := file.Stat()
	if err == nil && !info.Mode().IsRegular() {
		err = fmt.Errorf("%s is not a regular file", name)
	}
	if err != nil {
		file.Close()
		return nil, nil, err
	}
	return file, info, nil
}

func matchesRevision(info fs.FileInfo, meta engine.Metadata) bool {
	matches := func(key string, value int64) bool {
		return meta[key] == "" || meta[key] == strconv.FormatInt(value, 10)
	}
	return matches("file.size", info.Size()) && matches("file.modified", info.ModTime().UnixMilli()) &&
		matches("file.mtimeNs", info.ModTime().UnixNano())
}

func (a *attempt) process(ctx context.Context) error {
	l := a.lease
	if !fs.ValidPath(l.Token) || l.Token == "." || strings.ContainsAny(l.Token, "/\\\x00") {
		return errors.New("invalid lease token")
	}
	if !fs.ValidPath(l.Path) || !filepath.IsLocal(l.Path) {
		return errors.New("invalid source path")
	}
	plan, err := a.registry.Plan(l.Workflow, l.LibraryID, l.Metadata)
	if err != nil {
		return err
	}
	if !plan.Compatible(a.registration.Capabilities) {
		return errors.New("assigned workflow requires unavailable capabilities")
	}
	source, info, err := openRegular(a.media, l.Path)
	if err != nil {
		return err
	}
	defer source.Close()
	if !matchesRevision(info, l.Metadata) {
		return errors.New("source changed since indexing")
	}
	cache, err := os.MkdirTemp(a.config.CacheDir, scratchPrefix)
	if err != nil {
		return err
	}
	defer func() {
		if err := os.RemoveAll(cache); err != nil {
			log.Printf("cleaning job %d cache: %v", l.JobID, err)
		}
	}()
	// Processors reopen this pinned file, never the mutable media path.
	pinned := fmt.Sprintf("/proc/self/fd/%d", source.Fd())
	if err := a.registry.Execute(ctx, plan, pinned, cache, l.Metadata, a.progress); err != nil {
		return err
	}
	scratch, err := os.OpenRoot(cache)
	if err != nil {
		return err
	}
	defer scratch.Close()
	if err := a.incoming.Mkdir(l.Token, 0755); err != nil {
		return err
	}
	a.staged = true
	dest, err := openDirectory(a.incoming, l.Token)
	if err != nil {
		return err
	}
	defer dest.Close()
	for _, op := range plan {
		if op.Publish {
			if err := publish(ctx, scratch, dest, op.Filename()); err != nil {
				return fmt.Errorf("publish %s: %w", op.ID, err)
			}
		}
	}
	return ctx.Err()
}

type cancelReader struct {
	ctx context.Context
	r   io.Reader
}

func (r cancelReader) Read(p []byte) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	return r.r.Read(p)
}

func publish(ctx context.Context, scratch, dest *os.Root, name string) error {
	src, _, err := openRegular(scratch, name)
	if err != nil {
		return err
	}
	defer src.Close()
	out, err := dest.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0644)
	if err != nil {
		return err
	}
	_, err = io.Copy(out, cancelReader{ctx, src})
	return errors.Join(err, out.Close())
}
