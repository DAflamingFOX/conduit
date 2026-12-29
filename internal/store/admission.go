package store

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"math"
	"slices"

	"conduit/internal/protocol"
	"conduit/internal/safefile"
)

const upgradeRequired = "Worker upgrade required: missing " + protocol.SafetyCapability

type Admission struct {
	Cache        safefile.Capacity `json:"cache"`
	Incoming     safefile.Capacity `json:"incoming"`
	Stage        safefile.Capacity `json:"stage"`
	MediaHealthy bool              `json:"mediaHealthy"`
}

func (a Admission) shared() bool {
	return a.Cache.Pool == a.Incoming.Pool || a.Cache.Pool == a.Stage.Pool
}

// Incoming and Stage are two views of the same storage, even when
// the worker and coordinator use different mounts or filesystem IDs.
type reservations struct {
	cache, stage int64
	sharedCache  bool
}

func (a Admission) Healthy(settings SafetySettings) bool {
	return a.MediaHealthy && a.blocked(settings, reservations{}, 0, 0) == ""
}

func (a Admission) blocked(settings SafetySettings, held reservations, cache, stage int64) string {
	if cache > math.MaxInt64-held.cache || stage > math.MaxInt64-held.stage {
		return "storage reservation overflow"
	}
	cache += held.cache
	stage += held.stage
	if a.shared() {
		if cache > math.MaxInt64-stage {
			return "shared storage reservation overflow"
		}
		stage += cache
		cache = stage
	}
	if !protocol.Fits(a.Cache, cache, settings.FreePercent, settings.CacheFloorGB) {
		return "insufficient cache capacity after reservations and floor"
	}
	floor := 0
	if a.shared() || held.sharedCache {
		floor = settings.CacheFloorGB
	}
	if !protocol.Fits(a.Incoming, stage, settings.FreePercent, floor) || !protocol.Fits(a.Stage, stage, settings.FreePercent, floor) {
		return "insufficient staging capacity after reservations and floor"
	}
	return ""
}

func (s *Store) admit(tx *sql.Tx, worker string, now int64, a Admission) (*protocol.Lease, string, error) {
	var raw string
	var paused, busy, held bool
	err := tx.QueryRow(`SELECT capabilities,paused,
		EXISTS(SELECT 1 FROM attempts WHERE worker_id=w.id AND status='running'),
		EXISTS(SELECT 1 FROM safety_holds WHERE scope='server' OR (scope='worker' AND subject=w.id))
		FROM workers w WHERE id=?`, worker).Scan(&raw, &paused, &busy, &held)
	if err != nil {
		return nil, "", err
	}
	var caps []string
	if err := json.Unmarshal([]byte(raw), &caps); err != nil {
		return nil, "", err
	}
	if !slices.Contains(caps, protocol.SafetyCapability) {
		return nil, upgradeRequired, nil
	}
	if !a.MediaHealthy || !a.Cache.Healthy || !a.Incoming.Healthy {
		const reason = "Worker media, cache or incoming storage unavailable"
		return nil, reason, trip(tx, now, "worker", worker, "storage", reason)
	}
	switch {
	case !a.Stage.Healthy:
		return nil, "Server storage unavailable", nil
	case held:
		return nil, "Server or worker safety hold", nil
	case paused:
		return nil, "Worker paused", nil
	case busy:
		return nil, "Worker already running an attempt", nil
	}
	settings, err := safety(tx)
	if err != nil {
		return nil, "", err
	}
	var r reservations
	var unknown bool
	err = tx.QueryRow(`SELECT
		coalesce(sum(CASE WHEN cache_pool=? AND NOT shared_cache THEN reserved_cache_bytes ELSE 0 END),0),
		coalesce(sum(reserved_stage_bytes + CASE WHEN shared_cache THEN reserved_cache_bytes ELSE 0 END),0),
		coalesce(max(shared_cache),0),count(*)<>count(reserved_stage_bytes) OR count(*)<>count(reserved_cache_bytes)
		FROM attempts WHERE status='running'`, a.Cache.Pool).Scan(&r.cache, &r.stage, &r.sharedCache, &unknown)
	if err != nil {
		return nil, "", err
	}
	if unknown {
		return nil, "Waiting for unbudgeted legacy attempts to finish", nil
	}
	if reason := a.blocked(settings, r, 0, 0); reason != "" {
		return nil, reason, nil
	}
	return s.candidate(tx, caps, a, settings, r)
}

func (s *Store) candidate(tx *sql.Tx, caps []string, a Admission, settings SafetySettings, held reservations) (*protocol.Lease, string, error) {
	rows, err := tx.Query(`SELECT j.id,f.path,f.library_id,j.metadata,v.definition,f.size,
		EXISTS(SELECT 1 FROM safety_holds WHERE scope='workflow' AND subject=j.workflow_id||':'||j.version)
		FROM jobs j JOIN files f ON j.file_id=f.id JOIN workflow_versions v ON j.workflow_id=v.workflow_id AND j.version=v.version
		WHERE j.status='queued' AND f.present AND f.revision=j.revision
		AND NOT EXISTS(SELECT 1 FROM fenced_files WHERE file_id=f.id) ORDER BY j.priority,j.id`)
	if err != nil {
		return nil, "", err
	}
	defer rows.Close()
	var firstBlocked string
	for rows.Next() {
		var l protocol.Lease
		var metadata, definition string
		var size int64
		var paused bool
		if err := rows.Scan(&l.JobID, &l.Path, &l.LibraryID, &metadata, &definition, &size, &paused); err != nil {
			return nil, "", err
		}
		if err := json.Unmarshal([]byte(metadata), &l.Metadata); err != nil {
			return nil, "", err
		}
		if err := json.Unmarshal([]byte(definition), &l.Workflow); err != nil {
			return nil, "", err
		}
		plan, err := s.registry.Plan(l.Workflow, l.LibraryID, l.Metadata)
		if err != nil || !plan.Compatible(caps) {
			continue
		}
		reason := "workflow version held"
		if !paused {
			l.CacheBudgetBytes, l.StageBudgetBytes, err = protocol.Budget(plan, size)
			if err != nil {
				reason = "unknown or overflowing storage budget"
			} else {
				reason = a.blocked(settings, held, l.CacheBudgetBytes, l.StageBudgetBytes)
			}
		}
		if reason == "" {
			l.FreePercent, l.CacheFloorGB = settings.FreePercent, settings.CacheFloorGB
			return &l, firstBlocked, nil
		}
		if firstBlocked == "" {
			firstBlocked = fmt.Sprintf("Job %d: %s", l.JobID, reason)
		}
	}
	return nil, firstBlocked, rows.Err()
}
