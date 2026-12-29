package server

import (
	"crypto/sha256"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"conduit/internal/engine"
	"conduit/internal/store"
)

func TestReplacementRequiresFullDirectEvidence(t *testing.T) {
	op := engine.Operation{Step: engine.Step{ID: "movie", Processor: "media.render", Input: "source", Publish: true}, Spec: engine.Spec{Extension: ".mkv", Replaceable: true}}
	plan := engine.Plan{op}
	full := engine.Finding{Step: op.ID, Kind: "integrity", Status: "pass", Reason: "Full render verified"}
	drop := engine.Finding{Step: op.ID, Kind: "streams", Status: "warning", Reason: "Reviewed track removal"}
	v := store.ChangeSource{Artifact: store.Artifact{Step: op.ID}, Check: store.ArtifactCheck{Decision: "review", Report: []engine.Finding{drop, full}}}
	v.Source.Path = "movie.MKV"
	if _, err := replacementStep(plan, v); err != nil {
		t.Fatal(err)
	}
	if _, err := replacementStep(engine.Plan{op, op}, v); err == nil {
		t.Fatal("accepted multiple operations")
	}
	if artifactDecision(plan, op, v.Check.Report, true) != "ineligible" {
		t.Fatal("accepted sample")
	}
	v.Source.Path = "movie.mp4"
	if _, err := replacementStep(plan, v); err == nil {
		t.Fatal("accepted extension change")
	}
	v.Source.Path = "movie.mkv"
	for _, findings := range [][]engine.Finding{
		{drop}, {full}, {full, drop, {Step: op.ID, Kind: "size", Status: "warning", Reason: "Encoded video did not shrink"}},
	} {
		v.Check.Report = findings
		if _, err := replacementStep(plan, v); err == nil {
			t.Fatalf("accepted incomplete, mismatched or ineligible report: %v", findings)
		}
	}
}

func TestChangeReviewPinsIdentityAndContent(t *testing.T) {
	d := t.TempDir()
	dir, err := os.Open(d)
	if err != nil {
		t.Fatal(err)
	}
	defer dir.Close()
	file := filepath.Join(d, "movie")
	write := func(data string) {
		t.Helper()
		if err := os.WriteFile(file, []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
	}
	write("expected")
	info, err := os.Stat(file)
	if err != nil {
		t.Fatal(err)
	}
	var id, metadata string
	check := func() error {
		_, err := reviewedFile(t.Context(), dir, "movie", &id, &metadata, revision(info), fmt.Sprintf("%x", sha256.Sum256([]byte("expected"))))
		return err
	}
	if err := check(); err != nil {
		t.Fatal(err)
	}
	write("tampered")
	if err := os.Chtimes(file, info.ModTime(), info.ModTime()); err != nil {
		t.Fatal(err)
	}
	if check() == nil {
		t.Fatal("accepted changed bytes with identical stat tuple")
	}
	if err := os.Rename(file, file+".old"); err != nil {
		t.Fatal(err)
	}
	write("expected")
	if err := os.Chtimes(file, info.ModTime(), info.ModTime()); err != nil {
		t.Fatal(err)
	}
	if check() == nil {
		t.Fatal("accepted substituted inode with identical bytes")
	}
}
