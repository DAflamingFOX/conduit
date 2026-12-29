package main

import (
	"context"
	"log"
	"os"
	"os/signal"
	"strings"
	"syscall"

	"conduit/internal/worker"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	token := os.Getenv("WORKER_TOKEN")
	if path := os.Getenv("WORKER_TOKEN_FILE"); token == "" && path != "" {
		data, err := os.ReadFile(path)
		if err != nil {
			log.Fatalf("reading WORKER_TOKEN_FILE: %v", err)
		}
		token = strings.TrimSpace(string(data))
		if token == "" {
			log.Fatal("WORKER_TOKEN_FILE is empty")
		}
	}
	if err := worker.Run(ctx, worker.Config{
		ServerURL:          os.Getenv("SERVER_URL"),
		Token:              token,
		ID:                 os.Getenv("WORKER_ID"),
		Name:               os.Getenv("WORKER_NAME"),
		MediaDir:           os.Getenv("MEDIA_DIR"),
		CacheDir:           os.Getenv("CACHE_DIR"),
		StagingDir:         os.Getenv("STAGING_DIR"),
		MediaCheckPath:     os.Getenv("MEDIA_CHECK_PATH"),
		MediaCheckSHA256:   os.Getenv("MEDIA_CHECK_SHA256"),
		StagingCheckSHA256: os.Getenv("STAGING_CHECK_SHA256"),
	}); err != nil {
		log.Fatal(err)
	}
}
