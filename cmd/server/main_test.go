package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestWorkerTokenProvisioning(t *testing.T) {
	file := filepath.Join(t.TempDir(), "worker-token")
	t.Setenv("WORKER_TOKEN", "")
	t.Setenv("WORKER_TOKEN_FILE", file)
	first, err := workerToken()
	if err != nil || len(first) != 64 {
		t.Fatalf("provision token: %v", err)
	}
	info, err := os.Stat(file)
	if err != nil || info.Mode().Perm() != 0600 {
		t.Fatalf("private token: %v", err)
	}
	second, err := workerToken()
	if err != nil || first != second {
		t.Fatalf("credential changed across starts: %v", err)
	}
	t.Setenv("WORKER_TOKEN", "override")
	if v, err := workerToken(); err != nil || v != "override" {
		t.Fatal("explicit credential ignored")
	}
}
