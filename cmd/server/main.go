package main

import (
	"cmp"
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"conduit/internal/server"
	"conduit/web"
)

func main() {
	if err := run(); err != nil {
		slog.Error("server stopped", "error", err)
		os.Exit(1)
	}
}

func run() error {
	token, err := workerToken()
	if err != nil {
		return err
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	cfg := server.Config{
		AdminProxyTokenFile: os.Getenv("ADMIN_PROXY_TOKEN_FILE"),
		AdminUsers:          os.Getenv("ADMIN_USERS"),
		BootstrapWorkerID:   os.Getenv("BOOTSTRAP_WORKER_ID"),
		MediaDir:            cmp.Or(os.Getenv("MEDIA_DIR"), "/media"),
		ConfigDir:           cmp.Or(os.Getenv("CONFIG_DIR"), "/config"),
		StagingDir:          cmp.Or(os.Getenv("STAGING_DIR"), "/staging"),
		WorkerToken:         token,
		EnableReplacement:   os.Getenv("ENABLE_REPLACEMENT") == "true",
		MediaCheckPath:      os.Getenv("MEDIA_CHECK_PATH"),
		MediaCheckSHA256:    os.Getenv("MEDIA_CHECK_SHA256"),
		StagingCheckSHA256:  os.Getenv("STAGING_CHECK_SHA256"),
		Web:                 web.FS(),
	}
	if strings.TrimSpace(os.Getenv("WORKER_TOKEN")) == "" {
		cfg.TokenFile = os.Getenv("WORKER_TOKEN_FILE")
	}
	app, err := server.New(ctx, cfg)
	if err != nil {
		return err
	}
	defer app.Close()
	httpd := &http.Server{Addr: cmp.Or(os.Getenv("LISTEN_ADDR"), "127.0.0.1:8080"), Handler: app, ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 15 * time.Second, IdleTimeout: 90 * time.Second,
		BaseContext: func(net.Listener) context.Context { return ctx }}
	done := make(chan error, 1)
	go func() { done <- httpd.ListenAndServe() }()
	slog.Info("Conduit server starting", "address", httpd.Addr)
	select {
	case err := <-done:
		return err
	case <-ctx.Done():
		shutdown, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		if err := httpd.Shutdown(shutdown); err != nil {
			return errors.Join(err, httpd.Close())
		}
		return nil
	}
}

// Compose provisions a dedicated secret volume. Only the server can create a
// credential; a worker starts after healthcheck and mounts the volume read-only.
func workerToken() (string, error) {
	if token := strings.TrimSpace(os.Getenv("WORKER_TOKEN")); token != "" {
		return token, nil
	}
	file := os.Getenv("WORKER_TOKEN_FILE")
	if file == "" {
		return "", errors.New("set WORKER_TOKEN or WORKER_TOKEN_FILE")
	}
	b, err := os.ReadFile(file)
	if err == nil {
		token := strings.TrimSpace(string(b))
		if token == "" {
			return "", fmt.Errorf("empty worker token file: %s", file)
		}
		return token, nil
	}
	if !errors.Is(err, os.ErrNotExist) {
		return "", err
	}
	var random [32]byte
	rand.Read(random[:])
	token := hex.EncodeToString(random[:])
	out, err := os.OpenFile(file, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return "", err
	}
	_, err = out.WriteString(token + "\n")
	return token, errors.Join(err, out.Close())
}
