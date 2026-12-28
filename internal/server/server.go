// Package server coordinates processing, including the filesystem operations
// that must never run on a worker.
package server

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"sync"
	"time"

	"conduit/internal/engine"
	"conduit/internal/processors"
	"conduit/internal/store"
)

type Config struct {
	MediaDir, StagingDir, ConfigDir string
	WorkerToken, TokenFile          string
	EnableReplacement               bool
	Web                             fs.FS
}

type Server struct {
	cfg          Config
	db           *store.Store
	media, stage *os.Root
	registry     engine.Registry
	analyzers    []engine.Analyzer
	excluded     []os.FileInfo
	ctx          context.Context
	cancel       context.CancelFunc
	wg           sync.WaitGroup
	events       events
	// Scans may run in parallel, but never index a half-promoted revision.
	indexMu    sync.RWMutex
	finalizing sync.Map
	handler    http.Handler
}

func New(parent context.Context, cfg Config) (*Server, error) {
	if cfg.WorkerToken == "" {
		return nil, errors.New("worker token required")
	}
	if err := os.MkdirAll(cfg.ConfigDir, 0700); err != nil {
		return nil, err
	}
	if err := os.MkdirAll(cfg.StagingDir, 0755); err != nil {
		return nil, err
	}
	media, err := os.OpenRoot(cfg.MediaDir)
	if err != nil {
		return nil, err
	}
	stage, err := os.OpenRoot(cfg.StagingDir)
	if err != nil {
		media.Close()
		return nil, err
	}
	excluded, err := privatePaths(cfg)
	if err != nil {
		stage.Close()
		media.Close()
		return nil, err
	}
	registry := processors.New()
	db, err := store.Open(filepath.Join(cfg.ConfigDir, "conduit.db"), registry)
	if err != nil {
		stage.Close()
		media.Close()
		return nil, err
	}
	ctx, cancel := context.WithCancel(parent)
	s := &Server{
		cfg: cfg, db: db, media: media, stage: stage, registry: registry,
		analyzers: []engine.Analyzer{processors.Probe{}}, excluded: excluded,
		ctx: ctx, cancel: cancel,
	}
	for _, dir := range []string{"incoming", ".validating", "results"} {
		if err := stage.MkdirAll(dir, 0755); err != nil {
			s.Close()
			return nil, err
		}
		if info, err := stage.Lstat(dir); err != nil || !info.IsDir() {
			s.Close()
			return nil, fmt.Errorf("staging/%s must be a directory, not a symlink", dir)
		}
	}
	if err := s.recoverPromotions(); err != nil {
		s.Close()
		return nil, fmt.Errorf("recover replacements: %w", err)
	}
	s.handler = s.routes()
	s.wg.Go(s.maintain)
	return s, nil
}

func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) { s.handler.ServeHTTP(w, r) }

// Close runs after HTTP shutdown, so no handler can start another scan.
func (s *Server) Close() error {
	s.cancel()
	s.wg.Wait()
	return errors.Join(s.media.Close(), s.stage.Close(), s.db.Close())
}

func (s *Server) maintain() {
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	for n := 0; ; n++ {
		select {
		case <-s.ctx.Done():
			return
		case <-ticker.C:
			count, err := s.db.Expire()
			if err != nil {
				slog.Error("expire leases", "error", err)
			} else if count > 0 {
				s.events.send()
			}
			if count > 0 || n%60 == 0 {
				if err := s.cleanUploads(); err != nil {
					slog.Error("clean abandoned uploads", "error", err)
				}
			}
			if n%10 == 0 {
				s.events.send() // also refresh idle worker liveness
				if err := s.scheduledScans(); err != nil {
					slog.Error("scheduled scans", "error", err)
				}
			}
		}
	}
}

func (s *Server) scheduledScans() error {
	settings, err := s.db.Settings()
	if err != nil || settings.ScanInterval == 0 {
		return err
	}
	libraries, err := s.db.Libraries()
	if err != nil {
		return err
	}
	cutoff := time.Now().Add(-time.Duration(settings.ScanInterval) * time.Minute).UnixMilli()
	for _, l := range libraries {
		if !l.Scanning && l.LastScan < cutoff {
			if err := s.startScan(l.ID); err != nil && !errors.Is(err, store.ErrConflict) {
				return err
			}
		}
	}
	return nil
}
