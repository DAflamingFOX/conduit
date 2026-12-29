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
	"conduit/internal/protocol"
	"conduit/internal/safefile"
)

const scratchPrefix = ".conduit-attempt-"

var scratchName = regexp.MustCompile(`^\.conduit-attempt-[0-9]+$`)

// Scratch is private to one worker. Hold the directory lock for its entire
// lifetime so restart cleanup cannot race an encoder still using the cache.
func acquireCache(dir string) (*os.File, error) {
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
	return cache, nil
}

func cleanCache(cache *os.File, root *os.Root) error {
	source, err := root.Stat(".")
	if err != nil {
		return err
	}
	info, err := cache.Stat()
	if err != nil {
		return err
	}
	if !os.SameFile(source, info) {
		return errors.New("worker cache changed during startup")
	}
	entries, err := cache.ReadDir(-1)
	if err != nil {
		return err
	}
	for _, entry := range entries {
		if entry.IsDir() && scratchName.MatchString(entry.Name()) {
			if err := root.RemoveAll(entry.Name()); err != nil {
				return err
			}
		}
	}
	return nil
}

func openIncoming(staging string, create bool) (*os.Root, error) {
	if create {
		if err := os.MkdirAll(staging, 0755); err != nil {
			return nil, err
		}
	}
	root, err := os.OpenRoot(staging)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	if create {
		if err := root.Mkdir("incoming", 0755); err != nil && !errors.Is(err, fs.ErrExist) {
			return nil, err
		}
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
	if err := a.checkSpace(ctx, l.CacheBudgetBytes, l.StageBudgetBytes); err != nil {
		return err
	}
	source, info, err := safefile.OpenIn(a.media, l.Path)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return errors.Join(errSourceChanged, err)
		}
		return err
	}
	defer source.Close()
	if !matchesRevision(info, l.Metadata) {
		return errSourceChanged
	}
	cacheBudget, stageBudget, err := protocol.Budget(plan, info.Size())
	if err != nil || cacheBudget != l.CacheBudgetBytes || stageBudget != l.StageBudgetBytes {
		return errors.New("lease budgets do not match plan")
	}
	cache, err := os.MkdirTemp(safefile.Path(a.cache), scratchPrefix)
	if err != nil {
		return err
	}
	defer func() {
		if err := os.RemoveAll(cache); err != nil {
			log.Printf("cleaning job %d cache: %v", l.JobID, err)
		}
	}()
	if err := a.execute(ctx, plan, safefile.Path(source), cache); err != nil {
		return err
	}
	if err := a.checkSpace(ctx, 0, l.StageBudgetBytes); err != nil {
		return err
	}
	scratch, err := os.OpenRoot(cache)
	if err != nil {
		return err
	}
	defer scratch.Close()
	return a.upload(ctx, scratch, plan)
}

func (a *attempt) upload(ctx context.Context, scratch *os.Root, plan engine.Plan) (err error) {
	token := a.lease.Token
	if err := a.incoming.Mkdir(token, 0755); err != nil {
		return err
	}
	// Only a partial upload is ours to remove. After handoff, NFS can still
	// resolve the old incoming name to a directory now in the server's results.
	// The server reclaims abandoned uploads even if the completion reply is lost.
	defer func() {
		if err != nil {
			if cleanupErr := a.incoming.RemoveAll(token); cleanupErr != nil {
				log.Printf("cleaning partial upload for job %d: %s", a.lease.JobID, a.diagnostic(cleanupErr))
			}
		}
	}()
	dest, err := openDirectory(a.incoming, token)
	if err != nil {
		return err
	}
	defer dest.Close()
	remaining := a.lease.StageBudgetBytes
	for _, op := range plan {
		if op.Publish {
			if err := publish(ctx, scratch, dest, op.Filename(), &remaining); err != nil {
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

func publish(ctx context.Context, scratch, dest *os.Root, name string, remaining *int64) error {
	src, info, err := safefile.OpenIn(scratch, name)
	if err != nil {
		return err
	}
	defer src.Close()
	if info.Size() > *remaining {
		return errStorage
	}
	*remaining -= info.Size()
	out, err := dest.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0644)
	if err != nil {
		return err
	}
	_, err = io.CopyN(out, cancelReader{ctx, src}, info.Size())
	return errors.Join(err, out.Close())
}
