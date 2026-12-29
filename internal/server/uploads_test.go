package server

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"

	"conduit/internal/engine"
	"conduit/internal/protocol"
	"conduit/internal/store"
)

func TestValidationReportPublicationRecovery(t *testing.T) {
	for _, bad := range []bool{false, true} {
		s := newSite(t, false)
		checked(t, os.WriteFile(filepath.Join(s.cfg.MediaDir, "input.txt"), []byte("source"), 0600))
		s.library(engine.Workflow{Name: "Mirror", Automatic: true, Steps: []engine.Step{{ID: "copy", Processor: "file.copy", Input: "source", Publish: true}}})
		gen, err := s.app.db.AuthenticateWorker("worker-1", s.cfg.WorkerToken)
		checked(t, err)
		session, err := s.app.db.Register(protocol.Registration{ID: "worker-1", Name: "Node", Capabilities: []string{"file.copy", "conduit.safety.v1"}}, gen)
		checked(t, err)
		lease, err := s.app.db.Claim(session, s.app.admission(testClaim(session)))
		checked(t, err)
		if lease == nil {
			t.Fatal("no lease")
		}
		const dir = "results/job-1-attempt-1"
		checked(t, s.app.stage.Mkdir(dir, 0700))
		data := []byte("source")
		if bad {
			data = []byte("broken")
		}
		checked(t, os.WriteFile(filepath.Join(s.cfg.StagingDir, dir, "copy.txt"), data, 0600))
		inv, n, err := s.app.inventory(dir, map[string]uploadIdentity{"copy.txt": {}})
		checked(t, err)
		checked(t, s.app.db.BeginUploadMove(store.UploadIntent{AttemptID: 1, Token: lease.Token, Path: dir, State: "publishing", Inventory: inv, Bytes: n}))
		checked(t, s.app.reconcileUploads())
		status := 204
		if bad {
			status = 422
		}
		s.request("POST", "/api/worker/complete", protocol.Report{Session: session, Token: lease.Token}, nil, status)
		var report store.JobReport
		raw := s.request("GET", "/api/jobs/1/report", nil, &report, 200)
		if bytes.Contains(raw, []byte(lease.Token)) || bytes.Contains(raw, []byte(s.cfg.StagingDir)) || len(report.Attempts) != 1 || len(report.Attempts[0].Server) == 0 {
			t.Fatalf("unsafe or missing evidence: %s", raw)
		}
		checked(t, s.app.cleanUploads())
		location := dir
		if bad {
			location = rejectedPath(1)
			if len(report.Artifacts) != 0 || report.Attempts[0].RejectionState != "retained" {
				t.Fatalf("missing quarantine evidence %s", raw)
			}
		}
		got, err := os.ReadFile(filepath.Join(s.cfg.StagingDir, location, "copy.txt"))
		checked(t, err)
		if !bytes.Equal(data, got) {
			t.Fatal("published or quarantined bytes changed")
		}
	}
}
