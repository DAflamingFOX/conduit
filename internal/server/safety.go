package server

import (
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"time"

	"conduit/internal/protocol"
	"conduit/internal/safefile"
	"conduit/internal/store"
)

func (s *Server) watchRoots(marked bool) error {
	media, stage, err := safefile.Markers(s.cfg.MediaCheckPath, s.cfg.MediaCheckSHA256, s.cfg.StagingCheckSHA256)
	if err != nil {
		return err
	}
	if marked {
		if err := safefile.Distinct(s.media, s.stage); err != nil {
			return err
		}
		stage.Path = "incoming/" + stage.Path
		if dir, err := s.stage.Lstat("incoming"); err != nil || !dir.IsDir() {
			return errors.New("provision staging incoming before startup")
		}
	} else if err := safefile.Unaliased(s.media, s.stage); err != nil {
		return err
	}
	s.mediaHealth, err = safefile.Watch(s.ctx, s.media, media)
	if err != nil {
		return err
	}
	// Verify the independently provisioned volume before creating server-owned directories.
	if marked {
		if err := safefile.VerifyMarker(s.stage, stage); err != nil {
			return err
		}
	}
	dirs := []string{"incoming", ".validating", ".rejected", "results"}
	for _, dir := range dirs {
		if err := s.stage.Mkdir(dir, 0700); err != nil && !errors.Is(err, os.ErrExist) {
			return err
		}
		if info, err := s.stage.Lstat(dir); err != nil || !info.IsDir() {
			return fmt.Errorf("staging/%s must be a directory, not a symlink", dir)
		}
	}
	s.stageHealth, err = safefile.Watch(s.ctx, s.stage, stage, dirs...)
	return err
}

func (s *Server) storageReady() error {
	for _, reading := range []safefile.Capacity{s.mediaHealth.Check(s.ctx), s.stageHealth.Check(s.ctx)} {
		if !reading.Healthy {
			return fmt.Errorf("%w: storage unavailable: %s", store.ErrConflict, reading.Reason)
		}
	}
	return nil
}
func (s *Server) admission(r protocol.ClaimRequest) store.Admission {
	stage := s.stageHealth.Check(s.ctx)
	if media := s.mediaHealth.Check(s.ctx); !media.Healthy {
		stage.Healthy = false
		stage.Reason = media.Reason
	}
	return store.Admission{Cache: r.Cache, Incoming: r.Incoming, Stage: stage, MediaHealthy: r.MediaHealthy}
}

func (s *Server) safetyRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/safety", s.admin(func(_ *http.Request) (any, error) {
		settings, err := s.db.Safety()
		if err != nil {
			return nil, err
		}
		holds, err := s.db.Holds()
		return struct {
			store.SafetySettings
			Media   safefile.Capacity   `json:"media"`
			Stage   safefile.Capacity   `json:"stage"`
			Markers bool                `json:"markers"`
			Holds   []store.SafetyEvent `json:"holds"`
		}{settings, s.mediaHealth.Snapshot(), s.stageHealth.Snapshot(), s.cfg.MediaCheckPath != "", holds}, err
	}))
	mux.HandleFunc("PUT /api/safety", s.admin(func(r *http.Request) (any, error) {
		var settings store.SafetySettings
		if err := decode(r, &settings); err != nil {
			return nil, err
		}
		s.purgeMu.Lock()
		defer s.purgeMu.Unlock()
		if settings.AutoPurgeBackups {
			if actor(r.Context()) == "" {
				return nil, errDisabled
			}
			if err := s.changeReady("purge", 0); err != nil {
				return nil, err
			}
		}
		return nil, s.db.SetSafety(settings)
	}))
	mux.HandleFunc("GET /api/safety/events", s.admin(func(r *http.Request) (any, error) {
		_, limit, offset, err := params(r)
		if err != nil {
			return nil, err
		}
		return s.db.SafetyEvents(limit, offset)
	}))
	mux.HandleFunc("POST /api/safety/hold", s.admin(func(r *http.Request) (any, error) {
		var v struct{ Paused *bool }
		if err := decode(r, &v); err != nil {
			return nil, err
		}
		if v.Paused == nil {
			return nil, store.ErrInvalid
		}
		return nil, s.db.SetHold(*v.Paused)
	}))
	mux.HandleFunc("POST /api/safety/resume", s.admin(func(r *http.Request) (any, error) {
		var v struct{ Scope, ID string }
		if err := decode(r, &v); err != nil {
			return nil, err
		}
		cfg, err := s.db.Safety()
		if err != nil {
			return nil, err
		}
		return nil, s.db.Resume(v.Scope, v.ID, s.storageReady() == nil && protocol.Fits(s.stageHealth.Snapshot(), 0, cfg.FreePercent, 0))
	}))
}

func (s *Server) storageMaintenance() {
	ticker := time.NewTicker(5 * time.Second)
	defer ticker.Stop()
	var next time.Time
	for {
		select {
		case <-s.ctx.Done():
			return
		case now := <-ticker.C:
			if err := s.storageReady(); err != nil {
				if s.ctx.Err() != nil {
					return
				}
				if e := s.db.TripStorage(err.Error()); e != nil {
					slog.Error("persist storage trip", "error", e)
				}
				s.events.send()
				continue
			}
			if now.Before(next) {
				continue
			}
			next = now.Add(time.Minute)
			if err := s.scheduledScans(); err != nil {
				slog.Error("scheduled scans", "error", err)
			}
			if err := s.cleanUploads(); err != nil {
				slog.Error("reconcile uploads", "error", err)
			}
			if err := s.retireRejected(); err != nil {
				slog.Error("rejected retention", "error", err)
			}
		}
	}
}
