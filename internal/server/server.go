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
	"conduit/internal/safefile"
	"conduit/internal/store"
)

type Config struct {
	AdminProxyTokenFile, AdminUsers, BootstrapWorkerID   string
	MediaCheckPath, MediaCheckSHA256, StagingCheckSHA256 string
	MediaDir, StagingDir, ConfigDir                      string
	WorkerToken, TokenFile                               string
	EnableReplacement                                    bool
	Web                                                  fs.FS
}

type Server struct {
	access                   adminAccess
	mediaHealth, stageHealth *safefile.Monitor
	cfg                      Config
	db                       *store.Store
	media, stage             *os.Root
	registry                 engine.Registry
	analyzers                []engine.Analyzer
	excluded                 []os.FileInfo
	ctx                      context.Context
	cancel                   context.CancelFunc
	wg                       sync.WaitGroup
	events                   events
	comparisons              comparisonSessions
	// Scans may run in parallel, but never index a half-promoted revision.
	indexMu         sync.RWMutex
	purgeMu         sync.Mutex
	finalizing      sync.Map
	analysisCancels sync.Map
	usage           usageTracker
	handler         http.Handler
}

func New(parent context.Context, cfg Config) (*Server, error) {
	if cfg.WorkerToken == "" {
		return nil, errors.New("worker token required")
	}
	access, err := readAdmin(cfg)
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(cfg.ConfigDir, 0700); err != nil {
		return nil, err
	}
	marked := cfg.MediaCheckPath != "" || cfg.MediaCheckSHA256 != "" || cfg.StagingCheckSHA256 != ""
	if marked && (cfg.MediaCheckPath == "" || cfg.MediaCheckSHA256 == "" || cfg.StagingCheckSHA256 == "") {
		return nil, errors.New("configure both media and staging checks")
	}
	if !marked {
		if err := os.MkdirAll(cfg.StagingDir, 0755); err != nil {
			return nil, err
		}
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
	if err := db.SeedWorker(cfg.BootstrapWorkerID, cfg.WorkerToken); err != nil {
		return nil, errors.Join(err, db.Close(), stage.Close(), media.Close())
	}
	cfg.WorkerToken = ""
	ctx, cancel := context.WithCancel(parent)
	s := &Server{
		access: access,
		cfg:    cfg, db: db, media: media, stage: stage, registry: registry,
		analyzers: []engine.Analyzer{processors.Probe{}}, excluded: excluded,
		ctx: ctx, cancel: cancel,
	}
	if err := s.watchRoots(marked); err != nil {
		s.Close()
		return nil, err
	}
	if err := s.reconcileUploads(); err != nil {
		s.Close()
		return nil, fmt.Errorf("recover uploads: %w", err)
	}
	if err := s.reconcileChanges(0); err != nil {
		s.Close()
		return nil, fmt.Errorf("recover replacements: %w", err)
	}
	s.handler = s.routes()
	s.wg.Go(s.maintain)
	s.wg.Go(s.storageMaintenance)
	s.wg.Go(s.purgeSchedule)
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
			if n%10 == 0 {
				s.events.send() // also refresh idle worker liveness
			}
		}
	}
}

func (s *Server) scheduledScans() error {
	if held, err := s.db.Held(); held || err != nil {
		return err
	}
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
			if err := s.startScan(l.ID, false); err != nil && !errors.Is(err, store.ErrConflict) {
				return err
			}
		}
	}
	return nil
}
