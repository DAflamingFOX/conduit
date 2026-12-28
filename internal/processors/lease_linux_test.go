package processors

import (
	"errors"
	"os"
	"os/signal"
	"path/filepath"
	"testing"
	"time"

	"golang.org/x/sys/unix"

	"conduit/internal/engine"
)

func TestCopyRejectsFIFOWithoutWaitingForWriter(t *testing.T) {
	dir := t.TempDir()
	task := engine.Task{Input: filepath.Join(dir, "pipe"), Output: filepath.Join(dir, "copy")}
	if err := unix.Mkfifo(task.Input, 0600); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- New()["file.copy"].Run(t.Context(), task) }()
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("copied a named pipe")
		}
	case <-time.After(3 * time.Second):
		// Release a blocked reader before failing the test.
		if writer, err := os.OpenFile(task.Input, os.O_WRONLY|unix.O_NONBLOCK, 0); err == nil {
			writer.Close()
		}
		t.Fatal("waiting for a writer on a non-regular file")
	}
}

// Model the NFS client holding a write delegation until the server opens the
// upload. Both the size and bytes must be read after the final flush.
func TestValidateDelegatedUpload(t *testing.T) {
	dir := t.TempDir()
	task := engine.Task{Input: filepath.Join(dir, "source"), Output: filepath.Join(dir, "upload"), Original: true}
	data := []byte("completed upload")
	put(t, task.Input, data)
	writer, err := os.Create(task.Output)
	if err != nil {
		t.Fatal(err)
	}
	defer writer.Close()
	recall := make(chan os.Signal, 1)
	signal.Notify(recall, unix.SIGIO)
	defer signal.Stop(recall)
	if _, err := unix.FcntlInt(writer.Fd(), unix.F_SETLEASE, unix.F_WRLCK); err != nil {
		if errors.Is(err, unix.EINVAL) || errors.Is(err, unix.EOPNOTSUPP) {
			t.Skipf("filesystem does not support write leases: %v", err)
		}
		t.Fatal(err)
	}

	done := make(chan error, 1)
	go func() { done <- New()["file.copy"].Validate(t.Context(), task) }()
	select {
	case <-recall:
		if _, err := writer.Write(data); err != nil {
			t.Fatal(err)
		}
		if err := writer.Close(); err != nil {
			t.Fatal(err)
		}
	case err := <-done:
		t.Fatalf("validation finished before lease recall: %v", err)
	case <-time.After(3 * time.Second):
		t.Fatal("no write lease recall")
	}
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("validation stalled after lease recall")
	}
}
