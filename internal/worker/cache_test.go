package worker

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestExclusiveCacheRecovery(t *testing.T) {
	c, _ := fixture(t)
	c.CacheDir = c.MediaDir
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	if err := Run(ctx, c); err == nil || ctx.Err() != nil {
		t.Fatal("media accepted as scratch")
	}
	dir := t.TempDir()
	first, err := acquireCache(dir)
	if err != nil {
		t.Fatal(err)
	}
	attempt, err := os.MkdirTemp(dir, scratchPrefix)
	if err != nil {
		t.Fatal(err)
	}
	unrelated := filepath.Join(dir, "other")
	if err := os.Mkdir(unrelated, 0700); err != nil {
		t.Fatal(err)
	}
	if f, err := acquireCache(dir); err == nil {
		f.Close()
		t.Fatal("two workers shared active scratch")
	}
	if _, err := os.Stat(attempt); err != nil {
		t.Fatalf("active scratch removed: %v", err)
	}
	first.Close()
	second, err := acquireCache(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer second.Close()
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	if err := cleanCache(second, root); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(attempt); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("abandoned scratch retained")
	}
	if _, err := os.Stat(unrelated); err != nil {
		t.Fatal("unowned cache data removed")
	}
}
