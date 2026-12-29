package server

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"conduit/internal/store"
)

func TestRecoveryLegacyInventoryNeverAdoptsStatMatch(t *testing.T) {
	base := t.TempDir()
	root, err := os.OpenRoot(base)
	checked(t, err)
	defer root.Close()
	s := Server{media: root}
	live := filepath.Join(base, "live")
	backup := filepath.Join(base, ".conduit-backup-7")
	next := filepath.Join(base, ".conduit-next-7")
	checked(t, os.WriteFile(live, []byte("installed"), 0600))
	checked(t, os.WriteFile(backup, []byte("original"), 0600))
	checked(t, os.Symlink("live", next))
	before, err := os.Stat(backup)
	checked(t, err)
	after, err := os.Stat(live)
	checked(t, err)
	item := store.ChangeItem{Path: "live", ArtifactID: 7, BackupState: "legacy", OldRevision: revision(before), NewRevision: revision(after)}
	err = s.recoverChange(t.Context(), item)
	if err == nil || !strings.Contains(err.Error(), "live=target revision, next=not regular, backup=original revision") {
		t.Fatalf("unexpected legacy evidence: %v", err)
	}
	if link, err := os.Readlink(next); err != nil || link != "live" {
		t.Fatalf("foreign link altered: %q, %v", link, err)
	}
	for name, want := range map[string]string{live: "installed", backup: "original"} {
		data, err := os.ReadFile(name)
		checked(t, err)
		if string(data) != want {
			t.Fatalf("legacy file changed: %q", data)
		}
	}
}

func TestRecoveryDoesNotCleanUnpreparedSwap(t *testing.T) {
	base := t.TempDir()
	dir, err := os.Open(base)
	checked(t, err)
	defer dir.Close()
	checked(t, os.WriteFile(filepath.Join(base, "live"), []byte("original"), 0600))
	live, err := recoveryOpen(dir, "live")
	checked(t, err)
	defer live.Close()
	id, metadata, err := changeIdentity(live)
	checked(t, err)
	info, err := live.Stat()
	checked(t, err)
	name := ".conduit-swap-8"
	foreign := filepath.Join(base, name)
	checked(t, os.WriteFile(foreign, []byte("foreign"), 0600))
	item := store.ChangeItem{
		ID: 8, Path: "live", Action: "install", Phase: "reserved",
		OldIdentity: id, MetadataJSON: metadata, OldRevision: revision(info),
		OldHash: fmt.Sprintf("%x", sha256.Sum256([]byte("original"))),
	}
	s := Server{}
	err = s.recoverPair(t.Context(), item, store.ChangeSource{}, item.Phase, dir, live, name, t.Context().Err)
	if err == nil {
		t.Fatal("unprepared sibling did not fence recovery")
	}
	got, err := os.ReadFile(foreign)
	checked(t, err)
	if string(got) != "foreign" {
		t.Fatalf("unprepared sibling changed: %q", got)
	}
}

func TestRecoveryPurgeSubstitutedBackup(t *testing.T) {
	base := t.TempDir()
	dir, err := os.Open(base)
	checked(t, err)
	defer dir.Close()
	name := ".conduit-swap-5"
	backup := filepath.Join(base, name)
	checked(t, os.WriteFile(backup, []byte("original"), 0600))
	f, err := os.Open(backup)
	checked(t, err)
	info, err := f.Stat()
	checked(t, err)
	id, metadata, err := changeIdentity(f)
	checked(t, err)
	checked(t, f.Close())
	metadata, err = deletionMetadata(dir, metadata)
	checked(t, err)
	item := store.ChangeItem{Action: "purge", Phase: "prepared", NewIdentity: id, MetadataJSON: metadata, NewRevision: revision(info), NewHash: fmt.Sprintf("%x", sha256.Sum256([]byte("original")))}
	s := Server{}
	for _, tc := range []struct {
		data string
		mode os.FileMode
	}{{"tampered", 0600}, {"original", 0644}} {
		checked(t, os.WriteFile(backup, []byte(tc.data), 0600))
		checked(t, os.Chmod(backup, tc.mode))
		checked(t, os.Chtimes(backup, info.ModTime(), info.ModTime()))
		err := s.recoverDeletion(t.Context(), item, "prepared", dir, name, t.Context().Err)
		if !errors.Is(err, store.ErrConflict) {
			t.Fatalf("accepted altered backup (%q, %o): %v", tc.data, tc.mode, err)
		}
		got, err := os.ReadFile(backup)
		checked(t, err)
		if string(got) != tc.data {
			t.Fatalf("changed backup during recovery: %q", got)
		}
	}
	other, err := os.Open(t.TempDir())
	checked(t, err)
	defer other.Close()
	if err := s.recoverDeletion(t.Context(), item, "prepared", other, name, t.Context().Err); !errors.Is(err, store.ErrConflict) {
		t.Fatalf("absence under wrong directory accepted: %v", err)
	}
}
