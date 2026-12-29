package store

import (
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"

	"conduit/internal/engine"
	"conduit/internal/protocol"
)

const leaseTTL = 20 * time.Second

var workerID = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.-]{0,79}$`)

func token() string {
	var b [24]byte
	rand.Read(b[:])
	return hex.EncodeToString(b[:])
}

func (s *Store) Register(w protocol.Registration, generation int64) (protocol.Session, error) {
	session := protocol.Session{WorkerID: w.ID, Session: token(), Generation: generation}
	if !workerID.MatchString(w.ID) || strings.TrimSpace(w.Name) == "" || len(w.Name) > 128 || len(w.Hardware) > 2048 || len(w.Capabilities) > 256 {
		return session, ErrInvalid
	}
	if w.Capabilities == nil {
		w.Capabilities = []string{}
	}
	blocked := ""
	if !slices.Contains(w.Capabilities, protocol.SafetyCapability) {
		blocked = upgradeRequired
	}
	err := changed(s.db.Exec(`INSERT INTO workers(id,name,capabilities,hardware,session,last_seen,blocked,paused)
		SELECT worker_id,?,?,?,?,?,?,generation>1 FROM worker_credentials
		WHERE worker_id=? AND generation=? AND revoked IS NULL
		ON CONFLICT(id) DO UPDATE SET name=excluded.name,capabilities=excluded.capabilities,hardware=excluded.hardware,
		session=excluded.session,last_seen=excluded.last_seen,blocked=excluded.blocked,measured=0,admission='{}'`,
		w.Name, encode(w.Capabilities), w.Hardware, session.Session, s.millis(), blocked, w.ID, generation))
	if errors.Is(err, ErrConflict) {
		return protocol.Session{}, ErrSession
	}
	return session, err
}

func (s *Store) Workers() ([]Worker, error) {
	rows, err := s.db.Query(`SELECT coalesce(w.id,c.worker_id),coalesce(w.name,c.worker_id),coalesce(w.capabilities,'[]'),
		coalesce(w.hardware,''),coalesce(w.last_seen,0),coalesce(w.paused,c.generation>1),coalesce(w.admission,'{}'),
		coalesce(w.blocked,''),coalesce(w.measured,0),w.id IS NOT NULL,
		CASE WHEN c.worker_id IS NULL THEN 'unassigned' WHEN c.revoked IS NOT NULL THEN 'revoked' ELSE 'active' END
		FROM workers w FULL OUTER JOIN worker_credentials c ON w.id=c.worker_id ORDER BY 2,1`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Worker{}
	for rows.Next() {
		var w Worker
		var caps, admission string
		if err := rows.Scan(&w.ID, &w.Name, &caps, &w.Hardware, &w.LastSeen, &w.Paused, &admission, &w.Blocked, &w.Measured, &w.Registered, &w.Credential); err != nil {
			return nil, err
		}
		if err := json.Unmarshal([]byte(admission), &w.Admission); err != nil {
			return nil, err
		}
		if err := json.Unmarshal([]byte(caps), &w.Capabilities); err != nil {
			return nil, err
		}
		w.Online = w.Credential == "active" && w.LastSeen != 0 && w.LastSeen > s.millis()-leaseTTL.Milliseconds()
		out = append(out, w)
	}
	return out, rows.Err()
}

// DiscardableUpload excludes foreign directories and any attempt still
// entitled to publish. Tokens are unique and never reused, even on retry.
func (s *Store) DiscardableUpload(token string) (bool, error) {
	var discard bool
	err := s.db.QueryRow(`SELECT EXISTS(SELECT 1 FROM attempts WHERE token=? AND status<>'running')`, token).Scan(&discard)
	return discard, err
}

func (s *Store) Pause(id string, paused bool) error {
	return changed(s.db.Exec(`UPDATE workers SET paused=? WHERE id=? AND
		EXISTS(SELECT 1 FROM worker_credentials WHERE worker_id=workers.id AND revoked IS NULL)`, paused, id))
}

func touch(tx *sql.Tx, session protocol.Session, now int64) error {
	err := changed(tx.Exec(`UPDATE workers SET last_seen=? WHERE id=? AND session=? AND session<>''
		AND EXISTS(SELECT 1 FROM worker_credentials WHERE worker_id=workers.id AND generation=? AND revoked IS NULL)`,
		now, session.WorkerID, session.Session, session.Generation))
	if errors.Is(err, ErrConflict) {
		return ErrSession
	}
	return err
}

func (s *Store) Claim(session protocol.Session, capacity Admission) (*protocol.Lease, error) {
	var lease *protocol.Lease
	err := s.write(func(tx *sql.Tx) error {
		now := s.millis()
		if err := touch(tx, session, now); err != nil {
			return err
		}
		candidate, reason, err := s.admit(tx, session.WorkerID, now, capacity)
		if err != nil {
			return err
		}
		if _, err := tx.Exec(`UPDATE workers SET admission=?,measured=?,blocked=? WHERE id=?`,
			encode(capacity), now, reason, session.WorkerID); err != nil || candidate == nil {
			return err
		}
		candidate.Token = token()
		candidate.TTLSeconds = int(leaseTTL / time.Second)
		if err := changed(tx.Exec(`UPDATE jobs SET status='running',worker_id=?,error='' WHERE id=? AND status='queued'`, session.WorkerID, candidate.JobID)); err != nil {
			return err
		}
		_, err = tx.Exec(`INSERT INTO attempts(job_id,worker_id,token,status,started,expires,reserved_stage_bytes,reserved_cache_bytes,shared_cache,cache_pool)
			VALUES(?,?,?,'running',?,?,?,?,?,?)`, candidate.JobID, session.WorkerID, candidate.Token, now, now+leaseTTL.Milliseconds(),
			candidate.StageBudgetBytes, candidate.CacheBudgetBytes, capacity.shared(), capacity.Cache.Pool)
		lease = candidate
		return err
	})
	if err != nil {
		return nil, err
	}
	return lease, nil
}

func (s *Store) Heartbeat(r protocol.Report) error {
	if r.Progress < 0 || r.Progress > 1 || len(r.Step) > 128 {
		return ErrInvalid
	}
	return s.write(func(tx *sql.Tx) error {
		now := s.millis()
		if err := touch(tx, r.Session, now); err != nil {
			return err
		}
		if r.Token == "" {
			return nil
		}
		var jobID int64
		err := tx.QueryRow(`UPDATE attempts SET expires=? WHERE token=? AND worker_id=? AND status='running' AND expires>? RETURNING job_id`, now+leaseTTL.Milliseconds(), r.Token, r.WorkerID, now).Scan(&jobID)
		if errors.Is(err, sql.ErrNoRows) {
			return ErrLease
		}
		if err != nil {
			return err
		}
		return changed(tx.Exec(`UPDATE jobs SET step=CASE WHEN progress<=? THEN ? ELSE step END,progress=max(progress,?) WHERE id=? AND status='running'`, r.Progress, r.Step, r.Progress, jobID))
	})
}

// Execution is an immutable source and workflow snapshot, not a grant of ownership.
// Finish rechecks the session, lease deadline and source after filesystem I/O.
type Execution struct {
	JobID     int64
	AttemptID int64
	Source    File
	Workflow  engine.Workflow
}

func (s *Store) Execution(r protocol.Report) (Execution, error) {
	var x Execution
	var meta, definition string
	err := s.db.QueryRow(`SELECT j.id,a.id,f.id,f.library_id,f.path,j.revision,j.metadata,v.definition
		FROM attempts a JOIN jobs j ON a.job_id=j.id JOIN files f ON j.file_id=f.id
		JOIN workflow_versions v ON j.workflow_id=v.workflow_id AND j.version=v.version JOIN workers w ON w.id=a.worker_id
		JOIN worker_credentials c ON c.worker_id=w.id AND c.revoked IS NULL AND c.generation=?
		WHERE a.token=? AND a.worker_id=? AND w.session=? AND w.session<>'' AND a.status='running' AND a.expires>?`,
		r.Generation, r.Token, r.WorkerID, r.Session.Session, s.millis()).Scan(&x.JobID, &x.AttemptID, &x.Source.ID, &x.Source.LibraryID, &x.Source.Path, &x.Source.Revision, &meta, &definition)
	if errors.Is(err, sql.ErrNoRows) {
		return x, ErrLease
	}
	if err != nil {
		return x, err
	}
	if err := json.Unmarshal([]byte(meta), &x.Source.Metadata); err != nil {
		return x, err
	}
	return x, json.Unmarshal([]byte(definition), &x.Workflow)
}

func (s *Store) Finish(r protocol.Report, outputs []Artifact, evidence FinishEvidence) error {
	if len(r.Step) > 128 {
		return ErrInvalid
	}
	if len(outputs) == 0 && r.Error == "" {
		return fmt.Errorf("%w: no artifacts or failure reported", ErrInvalid)
	}
	reports, err := prepareReports(r, evidence)
	if err != nil {
		return err
	}
	return s.write(func(tx *sql.Tx) error {
		now := s.millis()
		if err := touch(tx, r.Session, now); err != nil {
			return err
		}
		status := "succeeded"
		if r.Error != "" {
			status = "failed"
		}
		var attemptID, id int64
		err := tx.QueryRow(`UPDATE attempts SET status=?,finished=?,error=? WHERE token=? AND worker_id=? AND status='running' AND expires>? RETURNING id,job_id`, status, now, r.Error, r.Token, r.WorkerID, now).Scan(&attemptID, &id)
		if errors.Is(err, sql.ErrNoRows) {
			return ErrLease
		}
		if err != nil {
			return err
		}
		if _, err := tx.Exec(`INSERT INTO attempt_reports(attempt_id,worker_json,server_json,failure_kind,recorded) VALUES(?,?,?,?,?)`,
			attemptID, reports.worker, reports.server, reports.failureKind, now); err != nil {
			return err
		}
		if err := recordOutcome(tx, now, id, r.WorkerID, reports.failureKind); err != nil {
			return err
		}
		if status == "failed" {
			if reports.failureKind == "validation" {
				if _, err := tx.Exec(`UPDATE rejections SET state='retained' WHERE attempt_id=? AND state='moved'`, attemptID); err != nil {
					return err
				}
			}
			return changed(tx.Exec(`UPDATE jobs SET status='failed',finished=?,error=? WHERE id=?`, now, r.Error, id))
		}
		if err := changed(tx.Exec(`UPDATE jobs AS j SET status='succeeded',finished=?,progress=1,step=coalesce(nullif(?,''),step)
			WHERE id=? AND EXISTS(SELECT 1 FROM files WHERE id=j.file_id AND present AND revision=j.revision)
			AND NOT EXISTS(SELECT 1 FROM fenced_files WHERE file_id=j.file_id)`, now, r.Step, id)); err != nil {
			return err
		}
		if _, err := tx.Exec(`DELETE FROM rejections WHERE attempt_id=? AND state='publishing'`, attemptID); err != nil {
			return err
		}
		var sourceBytes int64
		sourceRead := false
		readSourceBytes := func() (int64, error) {
			if sourceRead {
				return sourceBytes, nil
			}
			err := tx.QueryRow(`SELECT f.size FROM jobs j JOIN files f ON f.id=j.file_id
				WHERE j.id=? AND j.status='succeeded' AND f.present AND f.revision=j.revision`, id).Scan(&sourceBytes)
			if err != nil {
				return 0, err
			}
			sourceRead = true
			return sourceBytes, nil
		}
		for _, out := range outputs {
			check, checked := reports.checks[out.Step]
			if checked && check.review != nil {
				size, err := readSourceBytes()
				if err != nil {
					return err
				}
				if check.review.beforeBytes != size || check.review.afterBytes != out.Size {
					check.Decision = "ineligible"
					check.review = nil
				}
			}
			var artifactID int64
			if err := tx.QueryRow(`INSERT INTO artifacts(job_id,step,path,size,replaceable) VALUES(?,?,?,?,?) RETURNING id`,
				id, out.Step, out.Path, out.Size, out.Replaceable && (check.Decision == "verified" || check.Decision == "review")).Scan(&artifactID); err != nil {
				return err
			}
			if checked {
				if _, err := tx.Exec(`INSERT INTO artifact_checks(artifact_id,source_sha256,output_sha256,decision,report_json) VALUES(?,?,?,?,?)`,
					artifactID, check.SourceSHA256, check.OutputSHA256, check.Decision, check.raw); err != nil {
					return err
				}
				if check.review != nil && (check.Decision == "verified" || check.Decision == "review") {
					if err := check.review.insert(tx, artifactID); err != nil {
						return err
					}
				}
			}
		}
		return nil
	})
}

// Expire fences all abandoned attempts in the same transaction that exposes
// their jobs for reassignment. User retries reset the automatic retry budget.
func (s *Store) Expire() (int64, error) {
	var count int64
	err := s.write(func(tx *sql.Tx) error {
		now := s.millis()
		result, err := tx.Exec(`UPDATE jobs SET
			status=CASE WHEN expirations+1 >= (SELECT max_attempts FROM settings) THEN 'failed' ELSE 'queued' END,
			finished=CASE WHEN expirations+1 >= (SELECT max_attempts FROM settings) THEN ? ELSE 0 END,
			expirations=expirations+1,progress=0,step='',error='Worker lease expired',worker_id=''
			WHERE id IN (SELECT job_id FROM attempts WHERE status='running' AND expires<=?)`, now, now)
		if err != nil {
			return err
		}
		count, err = result.RowsAffected()
		if err != nil || count == 0 {
			return err
		}
		rows, err := tx.Query(`UPDATE attempts SET status='expired',finished=?,error='Worker lease expired'
			WHERE status='running' AND expires<=? RETURNING worker_id`, now, now)
		if err != nil {
			return err
		}
		workers := make([]string, 0, count)
		for rows.Next() {
			var worker string
			if err := rows.Scan(&worker); err != nil {
				rows.Close()
				return err
			}
			workers = append(workers, worker)
		}
		if err := rows.Err(); err != nil {
			return err
		}
		for _, worker := range workers {
			if err := recordOutcome(tx, now, 0, worker, "expired"); err != nil {
				return err
			}
		}
		// A scan may have replaced the indexed revision while this lease was running.
		_, err = tx.Exec(`UPDATE jobs AS j SET status='failed',finished=?,error='Source removed or changed during processing'
			WHERE status='queued' AND NOT EXISTS(SELECT 1 FROM files WHERE id=j.file_id AND present AND revision=j.revision)`, now)
		return err
	})
	return count, err
}
