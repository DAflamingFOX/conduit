package worker

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestExclusiveCacheRecovery(t *testing.T) {
	media, err := os.OpenRoot(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer media.Close()
	if f, err := acquireCache(media.Name(), media); err == nil {
		f.Close()
		t.Fatal("media accepted as scratch")
	}
	dir := t.TempDir()
	first, err := acquireCache(dir, media)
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
	if f, err := acquireCache(dir, media); err == nil {
		f.Close()
		t.Fatal("two workers shared active scratch")
	}
	if _, err := os.Stat(attempt); err != nil {
		t.Fatalf("active scratch removed: %v", err)
	}
	first.Close()
	second, err := acquireCache(dir, media)
	if err != nil {
		t.Fatal(err)
	}
	defer second.Close()
	if _, err := os.Stat(attempt); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("abandoned scratch retained")
	}
	if _, err := os.Stat(unrelated); err != nil {
		t.Fatal("unowned cache data removed")
	}
}
