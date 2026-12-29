package store

import "conduit/internal/safefile"

// InstallBudget reads the current policy, time and reservation totals for an
// advisory write blocker without holding or reserving anything.
func (s *Store) InstallBudget(media safefile.Capacity) (InstallBudget, error) {
	policy, err := s.Safety()
	if err != nil {
		return InstallBudget{}, err
	}
	return installBudget(s.db, policy, media, s.millis())
}

// Write fences are deliberately not selection criteria: a drain, scan or
// read-only deployment must not hide a staged comparison.
const pendingFrom = ` FROM artifacts a
 JOIN jobs j ON j.id=a.job_id
 JOIN files f ON f.id=j.file_id AND f.revision=j.revision
 JOIN libraries l ON l.id=f.library_id
 JOIN workflows wf ON wf.id=j.workflow_id AND wf.version=j.version
 JOIN workflow_versions w ON w.workflow_id=j.workflow_id AND w.version=j.version
 JOIN attempts t ON t.job_id=j.id AND t.status='succeeded'
 JOIN attempt_reports ar ON ar.attempt_id=t.id
 JOIN artifact_checks c ON c.artifact_id=a.id
 WHERE a.replaceable AND NOT a.retired AND NOT a.replaced
 AND j.status='succeeded' AND f.present AND NOT l.archived AND NOT wf.archived
 AND NOT ar.sampled AND c.decision IN ('verified','review')
 AND NOT EXISTS(SELECT 1 FROM artifacts other WHERE other.job_id=j.id AND other.id<>a.id)
 AND NOT EXISTS(SELECT 1 FROM file_changes WHERE artifact_id=a.id AND action='install' AND phase='committed')`

func pendingReplacement(r reader, artifactID int64) (bool, error) {
	var pending bool
	err := r.QueryRow(`SELECT EXISTS(SELECT 1`+pendingFrom+` AND a.id=?)`, artifactID).Scan(&pending)
	return pending, err
}

func (s *Store) PendingReplacement(id int64) (ChangeSource, string, string, error) {
	tx, err := s.db.Begin()
	if err != nil {
		return ChangeSource{}, "", "", err
	}
	defer tx.Rollback()
	ok, err := pendingReplacement(tx, id)
	if err != nil {
		return ChangeSource{}, "", "", err
	}
	if !ok {
		return ChangeSource{}, "", "", ErrConflict
	}
	v, err := loadChange(tx, id, 0)
	return v.ChangeSource, v.reportHash, v.blocked, err
}

type Replacement struct {
	ArtifactID  int64  `json:"artifactId"`
	JobID       int64  `json:"jobId"`
	Path        string `json:"path"`
	Workflow    string `json:"workflow"`
	Version     int64  `json:"version"`
	BeforeBytes int64  `json:"beforeBytes"`
	AfterBytes  int64  `json:"afterBytes"`
	Finished    int64  `json:"finished"`
	Blocked     string `json:"blocked"`
}

func (s *Store) Replacements(q string, limit, offset int) (Page[Replacement], error) {
	p := Page[Replacement]{Items: []Replacement{}}
	from := pendingFrom
	var args []any
	if q != "" {
		from += ` AND (instr(lower(f.path),lower(?)) OR instr(lower(json_extract(w.definition,'$.name')),lower(?)))`
		args = []any{q, q}
	}
	tx, err := s.db.Begin()
	if err != nil {
		return p, err
	}
	defer tx.Rollback()
	if err := tx.QueryRow(`SELECT count(*)`+from, args...).Scan(&p.Total); err != nil || offset >= p.Total {
		return p, err
	}
	rows, err := tx.Query(`SELECT a.id,j.id,f.path,json_extract(w.definition,'$.name'),j.version,f.size,a.size,j.finished,
	 CASE WHEN EXISTS(SELECT 1 FROM safety_holds) THEN 'Safety hold active'
	 WHEN l.scanning THEN 'Library scan in progress'
	 WHEN f.managed_conflict THEN 'Managed file identity conflict'
	 WHEN EXISTS(SELECT 1 FROM jobs WHERE file_id=f.id AND finished=0) THEN 'File has active jobs'
	 WHEN EXISTS(SELECT 1 FROM pending_changes WHERE file_id=f.id) THEN 'File has an unsettled change'
	 ELSE '' END`+from+` ORDER BY j.finished DESC,j.id DESC LIMIT ? OFFSET ?`, append(args, limit, offset)...)
	if err != nil {
		return p, err
	}
	defer rows.Close()
	for rows.Next() {
		var v Replacement
		if err := rows.Scan(&v.ArtifactID, &v.JobID, &v.Path, &v.Workflow, &v.Version, &v.BeforeBytes, &v.AfterBytes, &v.Finished, &v.Blocked); err != nil {
			return p, err
		}
		p.Items = append(p.Items, v)
	}
	return p, rows.Err()
}
