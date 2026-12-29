package store

import "testing"

func TestReplacementInbox(t *testing.T) {
	s, f, w := fixture(t)
	items := reviewArtifacts(t, s, f, w.ID, verifiedEvidence(), 12)
	must(s.db.Exec(`UPDATE artifact_checks SET decision='review' WHERE artifact_id=?`, items[0].ArtifactID))
	state := must(s.State())
	last := must(s.Replacements("FIRST", 5, 10))
	if state.PendingReplacements != 12 || len(state.Recent) >= 12 || last.Total != 12 || len(last.Items) != 2 || last.Items[1].ArtifactID != items[0].ArtifactID {
		t.Fatalf("pending %d, last page %+v", state.PendingReplacements, last)
	}
	must(s.db.Exec(`UPDATE libraries SET scanning=1`))
	one := must(s.Replacements("Review-0.mp4", 1, 0))
	if one.Total != 1 || one.Items[0].Blocked == "" || one.Items[0].AfterBytes != 17 {
		t.Fatalf("missing blocked candidate: %+v", one)
	}
	must(s.db.Exec(`UPDATE files SET revision='changed' WHERE id=?`, items[0].FileID))
	must(s.db.Exec(`UPDATE artifacts SET retired=1 WHERE id=?`, items[1].ArtifactID))
	must(s.db.Exec(`UPDATE artifacts SET replaceable=0 WHERE id=?`, items[2].ArtifactID))
	must(s.db.Exec(`UPDATE attempt_reports SET server_json=json_set(server_json,'$.sampled',1) WHERE attempt_id=4`))
	must(s.db.Exec(`UPDATE artifact_checks SET decision='ineligible' WHERE artifact_id=?`, items[4].ArtifactID))
	if got := must(s.Replacements("", 20, 0)); got.Total != 7 || must(s.State()).PendingReplacements != got.Total {
		t.Fatalf("included stale or staging-only output: %+v", got)
	}
	must(s.db.Exec(`UPDATE workflows SET archived=1`))
	if must(s.State()).PendingReplacements != 0 {
		t.Fatal("archived workflow still pending")
	}
}
