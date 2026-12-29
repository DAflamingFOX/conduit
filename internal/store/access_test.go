package store

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"strings"
	"testing"

	"conduit/internal/protocol"
)

func TestCredentialUpgradeBinding(t *testing.T) {
	s, _, _ := fixture(t)
	_, err := s.db.Exec(`INSERT INTO workers(id,name,capabilities,hardware,session,last_seen,paused)
		VALUES('a','a','[]','','',0,1),('b','b','[]','','',0,0)`)
	ok(t, err)
	for _, id := range []string{"", "unknown", "a,b"} {
		if !errors.Is(s.SeedWorker(id, "shared"), ErrInvalid) {
			t.Fatal("accepted ambiguous or unknown bootstrap identity")
		}
	}
	ok(t, s.SeedWorker("a", "shared"))
	ok(t, s.SeedWorker("b", "shared"))
	if _, err := s.AuthenticateWorker("b", "shared"); !errors.Is(err, ErrSession) {
		t.Fatal("bootstrap credential reused")
	}
	must(s.Register(protocol.Registration{ID: "a", Name: "a"}, must(s.AuthenticateWorker("a", "shared"))))
	workers := must(s.Workers())
	if !workers[0].Paused || workers[1].Credential != "unassigned" || workers[1].Online {
		t.Fatal("incorrect imported worker state")
	}
	key := must(s.Credential("b", "issue"))
	must(s.AuthenticateWorker("b", key))
}

func TestCredentialRevocationDuringValidation(t *testing.T) {
	for _, action := range []string{"rotate", "revoke"} {
		t.Run(action, func(t *testing.T) {
			s, file, workflow := fixture(t)
			const id = "worker-1"
			ok(t, s.SeedWorker("", "bootstrap"))
			if w := must(s.Workers())[0]; w.Registered || w.Online || w.Credential != "active" {
				t.Fatal("unregistered credential missing or online")
			}
			if _, err := s.Credential(id, "issue"); !errors.Is(err, ErrConflict) {
				t.Fatal("overwrote active credential")
			}
			reg := protocol.Registration{ID: id, Name: id, Capabilities: []string{protocol.SafetyCapability, "encode", "h264"}}
			generation := must(s.AuthenticateWorker(id, "bootstrap"))
			session := must(s.Register(reg, generation))
			job := must(s.Enqueue(file.ID, workflow.ID))
			r := protocol.Report{Session: session, Token: must(s.Claim(session, ample())).Token}
			must(s.Execution(r))
			stale := r
			stale.Generation--
			if _, err := s.Execution(stale); !errors.Is(err, ErrLease) || !errors.Is(s.Heartbeat(stale), ErrSession) {
				t.Fatal("accepted stale generation with matching session")
			}
			key := must(s.Credential(id, action))
			ok(t, s.SeedWorker("", "bootstrap"))
			if _, err := s.AuthenticateWorker(id, "bootstrap"); !errors.Is(err, ErrSession) {
				t.Fatal("bootstrap reactivated retired credential")
			}
			if _, err := s.Register(reg, generation); !errors.Is(err, ErrSession) {
				t.Fatal("in-flight registration crossed credential change")
			}
			if err := s.Finish(r, []Artifact{{Step: "convert", Path: "late"}}, FinishEvidence{}); !errors.Is(err, ErrSession) {
				t.Fatalf("late finish: %v", err)
			}
			if j := must(s.History("", 1, 0)).Items[0]; j.Status != "cancelled" || j.Attempts[0].Status != "cancelled" {
				t.Fatal("credential change did not cancel work")
			}
			if action == "revoke" {
				if key != "" || must(s.Workers())[0].Credential != "revoked" {
					t.Fatal("revocation issued a key or left worker active")
				}
				key = must(s.Credential(id, "issue"))
			}
			if raw, err := hex.DecodeString(key); err != nil || len(raw) != 32 {
				t.Fatal("invalid key format")
			}
			state := encode(must(s.State()))
			digest := sha256.Sum256([]byte(key))
			if strings.Contains(state, key) || strings.Contains(state, hex.EncodeToString(digest[:])) {
				t.Fatal("credential leaked to state")
			}
			newSession := must(s.Register(reg, must(s.AuthenticateWorker(id, key))))
			ok(t, s.Retry(job))
			if must(s.Claim(newSession, ample())) != nil {
				t.Fatal("worker resumed without operator action")
			}
			ok(t, s.Pause(id, false))
			if lease := must(s.Claim(newSession, ample())); lease == nil || lease.JobID != job {
				t.Fatal("retry blocked after resume")
			}
		})
	}
}
