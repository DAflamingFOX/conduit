package server

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"testing"

	"conduit/internal/engine"
	"conduit/internal/store"
)

func TestComparisonRegeneratesLegacyMeasurements(t *testing.T) {
	s, artifact, _, _ := changeFixture(t)
	db, err := sql.Open("sqlite3", filepath.Join(s.cfg.ConfigDir, "conduit.db"))
	checked(t, err)
	defer db.Close()
	// Simulate the old independent report: no quality manifest, stream
	// labels or playback offsets. Do not change the attempt or file hashes.
	var raw string
	checked(t, db.QueryRow(`SELECT report_json FROM artifact_checks WHERE artifact_id=?`, artifact.ID).Scan(&raw))
	var old struct {
		Version  int              `json:"version"`
		Findings []engine.Finding `json:"findings"`
	}
	checked(t, json.Unmarshal([]byte(raw), &old))
	kept := old.Findings[:0]
	for _, f := range old.Findings {
		if f.Kind == "quality" && f.Reason == "Measured replacement quality" {
			continue
		}
		if f.Kind == "streams" || f.Kind == "timing" {
			f.Data = nil
		}
		kept = append(kept, f)
	}
	old.Findings = kept
	legacy, err := json.Marshal(old)
	checked(t, err)
	_, err = db.Exec(`DELETE FROM review_evidence WHERE artifact_id=?`, artifact.ID)
	checked(t, err)
	_, err = db.Exec(`UPDATE artifact_checks SET report_json=? WHERE artifact_id=?`, string(legacy), artifact.ID)
	checked(t, err)
	if _, err := s.app.db.ReviewEvidence(artifact.ID); !errors.Is(err, store.ErrLegacyEvidence) {
		t.Fatal(err)
	}
	url := fmt.Sprintf("/api/replacements/%d/compare", artifact.ID)
	for range 2 {
		var result struct {
			Quality  engine.Quality
			Findings []engine.Finding
		}
		s.request("POST", url, struct{}{}, &result, 200)
		var streams struct {
			BeforeBytes int64
			AfterBytes  int64
		}
		for _, f := range result.Findings {
			if f.Kind == "streams" && f.Status == "pass" {
				checked(t, json.Unmarshal(f.Data, &streams))
			}
		}
		if !result.Quality.Copied || result.Quality.Version != 1 || streams.BeforeBytes <= 0 || streams.AfterBytes != artifact.Size {
			t.Fatalf("incomplete regenerated evidence: %+v %+v", result.Quality, streams)
		}
	}
	checked(t, db.QueryRow(`SELECT report_json FROM artifact_checks WHERE artifact_id=?`, artifact.ID).Scan(&raw))
	if raw != string(legacy) {
		t.Fatal("legacy report rewritten")
	}
	_, err = db.Exec(`UPDATE review_evidence SET regenerated='{}' WHERE artifact_id=?`, artifact.ID)
	checked(t, err)
	s.request("POST", url, struct{}{}, nil, 409)
}
