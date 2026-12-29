package safefile

import (
	"crypto/sha256"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

func openRoot(t *testing.T, name string) *os.Root {
	t.Helper()
	r, err := os.OpenRoot(name)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { r.Close() })
	return r
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func TestMountMarkers(t *testing.T) {
	root := openRoot(t, t.TempDir())
	digest := fmt.Sprintf("%x", sha256.Sum256([]byte("test")))
	for _, path := range []string{"", "../marker", "/marker", "./marker", "a//marker", "a\x00b"} {
		if _, _, err := Markers(path, digest, digest); err == nil {
			t.Errorf("accepted %q", path)
		}
	}
	if _, _, err := Markers("clip", digest, ""); err == nil {
		t.Fatal("accepted incomplete marker configuration")
	}
	media, stage, err := Markers("clips/test", digest, digest)
	must(t, err)
	must(t, root.Mkdir("clips", 0700))
	must(t, root.WriteFile(media.Path, []byte("test"), 0600))
	must(t, VerifyMarker(root, media))
	must(t, root.Symlink("clips", "alias"))
	must(t, root.Symlink(media.Path, stage.Path))
	must(t, unix.Mkfifo(filepath.Join(root.Name(), "pipe"), 0600))
	for _, path := range []string{"alias/test", stage.Path, "pipe", "clips"} {
		if err := VerifyMarker(root, Marker{path, digest}); err == nil {
			t.Errorf("accepted unsafe marker %q", path)
		}
	}
	m, err := Watch(t.Context(), root, media, "clips")
	must(t, err)
	old, err := root.Stat(media.Path)
	must(t, err)
	must(t, root.WriteFile("substitute", []byte("fake"), 0600))
	must(t, root.Rename("substitute", media.Path))
	must(t, root.Chtimes(media.Path, old.ModTime(), old.ModTime()))
	if m.Check(t.Context()).Healthy {
		t.Fatal("accepted changed marker with preserved modification time")
	}
	must(t, root.Remove(media.Path))
	if m.Check(t.Context()).Healthy {
		t.Fatal("accepted missing marker")
	}
	must(t, root.WriteFile(media.Path, []byte("test"), 0600))
	if !m.Check(t.Context()).Healthy {
		t.Fatal("marker did not recover")
	}
	must(t, root.Rename("clips", "original"))
	must(t, root.Symlink("original", "clips"))
	if m.Check(t.Context()).Healthy {
		t.Fatal("accepted symlink substitution")
	}
}

func TestMountCapacityAndIdentity(t *testing.T) {
	base := t.TempDir()
	name := filepath.Join(base, "volume")
	must(t, os.Mkdir(name, 0700))
	root := openRoot(t, name)
	must(t, root.Mkdir("incoming", 0700))
	child := openRoot(t, filepath.Join(name, "incoming"))
	if Unaliased(root, openRoot(t, name)) == nil || Distinct(child, root) == nil {
		t.Fatal("accepted overlapping roots")
	}
	must(t, Unaliased(root, child))
	m, err := Watch(t.Context(), root, Marker{}, "incoming")
	must(t, err)
	other, err := Watch(t.Context(), child, Marker{})
	must(t, err)
	c := m.Snapshot()
	if !c.Healthy || c.Pool == "" || c.Pool != other.Snapshot().Pool || c.Total == 0 || c.Available > c.Total {
		t.Fatalf("inconsistent shared filesystem: %+v", c)
	}
	must(t, root.Rename("incoming", "moved"))
	must(t, root.Mkdir("incoming", 0700))
	if m.Check(t.Context()).Healthy {
		t.Fatal("accepted substituted required directory")
	}
	must(t, root.Remove("incoming"))
	must(t, root.Rename("moved", "incoming"))
	must(t, os.Rename(name, name+".old"))
	must(t, os.Mkdir(name, 0700))
	must(t, os.Mkdir(filepath.Join(name, "incoming"), 0700))
	if m.Check(t.Context()).Healthy {
		t.Fatal("accepted substituted root")
	}
}

func TestMountStaleProbe(t *testing.T) {
	m := Monitor{ctx: t.Context(), at: time.Now().Add(-staleAfter), last: Capacity{Healthy: true, Available: 100}}
	if got := m.Snapshot(); got.Healthy || got.Reason == "" || got.Available != 0 {
		t.Fatalf("reported obsolete capacity: %+v", got)
	}
}
