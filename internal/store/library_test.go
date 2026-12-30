package store

import (
	"errors"
	"path/filepath"
	"slices"
	"testing"

	"conduit/internal/engine"
)

func TestLibraryExtensions(t *testing.T) {
	s := must(Open(filepath.Join(t.TempDir(), "jobs.db"), engine.Registry{}))
	t.Cleanup(func() { s.Close() })

	defaults := DefaultExtensions()
	if len(defaults) == 0 || !slices.Contains(defaults, "mkv") || slices.Contains(defaults, "srt") {
		t.Fatalf("unexpected defaults: %v", defaults)
	}
	defaults[0] = "mutated"
	if DefaultExtensions()[0] == "mutated" {
		t.Fatal("DefaultExtensions returned shared slice")
	}

	l := must(s.AddLibrary("Defaults", "defaults", nil))
	if !slices.Equal(l.Extensions, DefaultExtensions()) {
		t.Fatalf("nil did not use defaults: %v", l.Extensions)
	}
	libraries := must(s.Libraries())
	if len(libraries) != 1 || !slices.Equal(libraries[0].Extensions, DefaultExtensions()) {
		t.Fatalf("libraries did not include defaults: %+v", libraries)
	}

	normalized := must(s.AddLibrary("Media", "media", []string{" .MKV ", "srt", "mkv", ".srt", "MP4"}))
	if want := []string{"mkv", "srt", "mp4"}; !slices.Equal(normalized.Extensions, want) {
		t.Fatalf("normalized extensions: %v, want %v", normalized.Extensions, want)
	}

	if _, err := NormalizeExtensions(nil); !errors.Is(err, ErrInvalid) {
		t.Fatalf("NormalizeExtensions(nil): %v", err)
	}
	for _, bad := range [][]string{{}, {"mkv", ""}, {"."}, {"..mkv"}, {"a.b"}, {"-mkv"}, {"mkv!"}, {"a b"}, {"abcdefghijklmnopq"}, {"é"}} {
		if _, err := s.AddLibrary("Bad", "bad", bad); !errors.Is(err, ErrInvalid) {
			t.Fatalf("AddLibrary(%q) error: %v", bad, err)
		}
		if _, err := NormalizeExtensions(bad); !errors.Is(err, ErrInvalid) {
			t.Fatalf("NormalizeExtensions(%q) error: %v", bad, err)
		}
	}
	tooMany := make([]string, 65)
	for i := range tooMany {
		tooMany[i] = "mkv"
	}
	if _, err := NormalizeExtensions(tooMany); !errors.Is(err, ErrInvalid) {
		t.Fatalf("65 entries accepted: %v", err)
	}
	if _, err := s.SetLibraryExtensions(l.ID, nil); !errors.Is(err, ErrInvalid) {
		t.Fatalf("SetLibraryExtensions(nil) error: %v", err)
	}
	if _, err := s.SetLibraryExtensions(l.ID, []string{"mkv", "../bad"}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("invalid update accepted: %v", err)
	}

	updated := must(s.SetLibraryExtensions(l.ID, []string{"mkv", ".SRT", "srt"}))
	if updated.ID != l.ID || !slices.Equal(updated.Extensions, []string{"mkv", "srt"}) {
		t.Fatalf("updated library: %+v", updated)
	}

	scan := must(s.BeginScan(l.ID))
	if !slices.Equal(scan.Extensions, []string{"mkv", "srt"}) {
		t.Fatalf("scan captured extensions: %v", scan.Extensions)
	}
	if _, err := s.SetLibraryExtensions(l.ID, []string{"mkv"}); !errors.Is(err, ErrConflict) {
		t.Fatalf("edit during scan: %v", err)
	}
	ok(t, s.FinishScan(scan, nil))

	after := must(s.SetLibraryExtensions(l.ID, []string{"mp4"}))
	if !slices.Equal(after.Extensions, []string{"mp4"}) {
		t.Fatalf("update after scan: %+v", after)
	}
	next := must(s.BeginScan(l.ID))
	if !slices.Equal(next.Extensions, []string{"mp4"}) {
		t.Fatalf("next scan captured extensions: %v", next.Extensions)
	}
	ok(t, s.FinishScan(next, nil))

	if _, err := s.SetLibraryExtensions(999, []string{"mkv"}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("missing library update: %v", err)
	}
}
