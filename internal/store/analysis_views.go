package store

import (
	"encoding/json"
	"slices"
)

// An analysis owns only jobs it queued. Match other jobs (including jobs
// inserted since analysis) without claiming them as part of this batch.
const matchingJob = ` LEFT JOIN jobs j ON j.file_id=i.file_id AND j.revision=i.revision AND j.workflow_id=a.workflow_id AND j.version=a.version `

var analysisCategories = []string{"skipped", "compliant", "encode", "tracks", "remux", "sample", "other", "blocked"}

func (s *Store) Analyses(limit, offset int) (Page[Analysis], error) {
	var page Page[Analysis]
	if err := s.db.QueryRow(`SELECT count(*) FROM analyses`).Scan(&page.Total); err != nil {
		return page, err
	}
	items, err := s.analysisSummaries(`ORDER BY a.id DESC LIMIT ? OFFSET ?`, limit, offset)
	page.Items = items
	return page, err
}

func (s *Store) Analysis(id int64) (Analysis, error) {
	items, err := s.analysisSummaries(`WHERE a.id=?`, id)
	if err != nil {
		return Analysis{}, err
	}
	if len(items) == 0 {
		return Analysis{}, ErrNotFound
	}
	a := items[0]
	if a.Status == "completed" && a.Current {
		a.Estimate, err = s.estimate(a)
	}
	return a, err
}

func (s *Store) analysisSummaries(filter string, args ...any) ([]Analysis, error) {
	rows, err := s.db.Query(`WITH page AS (SELECT a.*,`+analysisCurrent+` AS is_current`+analysisSources+filter+`)
		SELECT a.id,a.library_id,a.generation,a.workflow_id,a.version,a.status,a.created,a.finished,a.error,a.is_current,
		i.category,count(i.file_id),coalesce(sum(i.size),0),count(*) FILTER(WHERE i.protected),count(*) FILTER(WHERE i.needs_review),
		count(*) FILTER(WHERE i.provisional),count(*) FILTER(WHERE i.job_id IS NULL AND j.id IS NOT NULL),
		count(*) FILTER(WHERE i.excluded),count(*) FILTER(WHERE i.reviewed),count(i.job_id)
		FROM page a LEFT JOIN analysis_items i ON i.analysis_id=a.id`+matchingJob+`GROUP BY a.id,i.category ORDER BY a.id DESC`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Analysis{}
	for rows.Next() {
		var a Analysis
		var category *string
		var n, protected, review, provisional, duplicate, excluded, reviewed, queued int
		if err := rows.Scan(&a.ID, &a.LibraryID, &a.Generation, &a.WorkflowID, &a.Version, &a.Status, &a.Created, &a.Finished, &a.Error, &a.Current,
			&category, &n, &a.Bytes, &protected, &review, &provisional, &duplicate, &excluded, &reviewed, &queued); err != nil {
			return nil, err
		}
		if len(out) == 0 || out[len(out)-1].ID != a.ID {
			a.Totals = make(map[string]int)
			for _, key := range analysisCategories {
				a.Totals[key] = 0
			}
			out = append(out, a)
		} else {
			out[len(out)-1].Bytes += a.Bytes
		}
		run := &out[len(out)-1]
		run.Total += n
		if category != nil && *category != "" {
			run.Processed += n
			run.Totals[*category] = n
		}
		run.Totals["protected"] += protected
		run.Totals["needsReview"] += review
		run.Totals["provisional"] += provisional
		run.Totals["duplicate"] += duplicate
		run.Totals["excluded"] += excluded
		run.Totals["reviewed"] += reviewed
		run.Totals["queued"] += queued
	}
	return out, rows.Err()
}

const itemFrom = ` FROM analysis_items i JOIN analyses a ON a.id=i.analysis_id` + matchingJob + `WHERE i.analysis_id=?`

func (s *Store) AnalysisItems(id int64, category, flag, q string, limit, offset int) (Page[AnalysisItem], error) {
	var page Page[AnalysisItem]
	filter := itemFrom
	args := []any{id}
	if category != "" {
		if !slices.Contains(analysisCategories, category) {
			return page, ErrInvalid
		}
		filter += ` AND i.category=?`
		args = append(args, category)
	}
	switch flag {
	case "":
	case "protected":
		filter += ` AND i.protected`
	case "needsReview":
		filter += ` AND i.needs_review`
	case "provisional":
		filter += ` AND i.provisional`
	case "duplicate":
		filter += ` AND i.job_id IS NULL AND j.id IS NOT NULL`
	case "excluded":
		filter += ` AND i.excluded`
	case "reviewed":
		filter += ` AND i.reviewed`
	case "queued":
		filter += ` AND i.job_id IS NOT NULL`
	default:
		return page, ErrInvalid
	}
	if q != "" {
		filter += ` AND instr(lower(i.path),lower(?))>0`
		args = append(args, q)
	}
	if err := s.db.QueryRow(`SELECT (SELECT count(*)`+filter+`) FROM analyses WHERE id=?`, append(args, id)...).Scan(&page.Total); err != nil {
		return page, lookup(err)
	}
	items, err := s.analysisItems(false, filter+` ORDER BY i.path LIMIT ? OFFSET ?`, append(args, limit, offset)...)
	page.Items = items
	return page, err
}

func (s *Store) AnalysisItem(id, fileID int64) (AnalysisItem, error) {
	items, err := s.analysisItems(true, itemFrom+` AND i.file_id=?`, id, fileID)
	if err != nil {
		return AnalysisItem{}, err
	}
	if len(items) == 0 {
		return AnalysisItem{}, ErrNotFound
	}
	return items[0], nil
}

func (s *Store) analysisItems(detail bool, filter string, args ...any) ([]AnalysisItem, error) {
	// Leave potentially large operation projections in SQLite until the
	// operator opens the individual report.
	projection := `NULL,i.details->>'$.cacheBudgetBytes',i.details->>'$.stageBudgetBytes'`
	if detail {
		projection = `i.details,NULL,NULL`
	}
	rows, err := s.db.Query(`SELECT i.analysis_id,i.file_id,i.revision,i.path,i.size,i.category,`+projection+`,i.excluded,i.reviewed,i.overrides,
		i.protected,i.needs_review,i.provisional,
		coalesce(i.job_id,j.id,0),i.job_id IS NULL AND j.id IS NOT NULL`+filter, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []AnalysisItem{}
	for rows.Next() {
		var item AnalysisItem
		var details, overrides []byte
		var duplicate bool
		if err := rows.Scan(&item.AnalysisID, &item.FileID, &item.Revision, &item.Path, &item.Size, &item.Category, &details,
			&item.Details.CacheBudgetBytes, &item.Details.StageBudgetBytes, &item.Excluded, &item.Reviewed, &overrides,
			&item.Details.Protected, &item.Details.NeedsReview, &item.Details.Provisional, &item.JobID, &duplicate); err != nil {
			return nil, err
		}
		if detail {
			if err := json.Unmarshal(details, &item.Details); err != nil {
				return nil, err
			}
		}
		if err := json.Unmarshal(overrides, &item.Overrides); err != nil {
			return nil, err
		}
		item.Details.Duplicate = duplicate
		out = append(out, item)
	}
	return out, rows.Err()
}
