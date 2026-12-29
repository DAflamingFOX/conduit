package server

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"conduit/internal/engine"
	"conduit/internal/store"
)

func TestComparisonMedia(t *testing.T) {
	s, artifact, original, before := changeFixture(t)
	base := fmt.Sprintf("/api/replacements/%d/", artifact.ID)
	result := filepath.Join(s.cfg.StagingDir, artifact.Path)
	after, err := os.ReadFile(result)
	checked(t, err)
	var response struct{ Handle, Path, Blocked string }
	open := func() string {
		t.Helper()
		s.request("POST", base+"compare", struct{}{}, &response, 200)
		if response.Handle == "" || response.Path != filepath.Base(original) {
			t.Fatalf("missing comparison: %+v", response)
		}
		return base + response.Handle + "/"
	}
	url := open()
	// Wrong artifact ids must not consume a live handle.
	wrong := fmt.Sprintf("/api/replacements/%d/", artifact.ID+1)
	s.request("POST", wrong+"compare", struct{}{}, nil, 409)
	s.request("POST", wrong+"preview", map[string]any{"handle": response.Handle, "attested": true}, nil, 409)
	head := func(route string) int {
		t.Helper()
		r := httptest.NewRequest("HEAD", route, nil)
		proxyHeaders(r)
		w := httptest.NewRecorder()
		s.app.ServeHTTP(w, r)
		return w.Code
	}
	if code := head(url + "source"); code != 200 {
		t.Fatalf("wrong artifact consumed handle: %d", code)
	}
	// A cancelled seek request must not consume the handle either.
	cancelled, cancel := context.WithCancel(context.Background())
	cancel()
	seek := httptest.NewRequest("GET", url+"frames?page=1&limit=10", nil).WithContext(cancelled)
	proxyHeaders(seek)
	cancelledW := httptest.NewRecorder()
	s.app.ServeHTTP(cancelledW, seek)
	if cancelledW.Code != 409 || head(url+"result") != 200 {
		t.Fatalf("cancelled seek: %d, handle alive %d", cancelledW.Code, head(url+"result"))
	}
	get := func(method, route, span string, want int) *httptest.ResponseRecorder {
		t.Helper()
		r := httptest.NewRequest(method, route, nil)
		proxyHeaders(r)
		if span != "" {
			r.Header.Set("Range", span)
		}
		w := httptest.NewRecorder()
		s.app.ServeHTTP(w, r)
		if w.Code != want || w.Header().Get("Cache-Control") != "no-store" || w.Header().Get("X-Content-Type-Options") != "nosniff" {
			t.Fatalf("%s %s: %d, headers %v", method, route, w.Code, w.Header())
		}
		return w
	}
	for side, data := range map[string][]byte{"source": before, "result": after} {
		w := get("HEAD", url+side, "", 200)
		if w.Body.Len() != 0 || w.Header().Get("Content-Length") != fmt.Sprint(len(data)) || w.Header().Get("Content-Type") != "video/x-matroska" {
			t.Fatalf("bad HEAD: %v", w.Header())
		}
		w = get("GET", url+side, "bytes=11-47", 206)
		if !bytes.Equal(w.Body.Bytes(), data[11:48]) || w.Header().Get("Content-Range") != fmt.Sprintf("bytes 11-47/%d", len(data)) {
			t.Fatalf("incorrect %s range", side)
		}
		get("GET", url+side, fmt.Sprintf("bytes=%d-", len(data)), 416)
		w = get("GET", url+side+"?download=1", "", 200)
		if !bytes.Equal(w.Body.Bytes(), data) || !strings.HasPrefix(w.Header().Get("Content-Disposition"), "attachment;") {
			t.Fatalf("incorrect %s download", side)
		}
	}
	get("GET", url+"result?path=incoming", "", 400)
	get("GET", url+"backup", "", 404)
	get("GET", url+"frames?limit=0", "", 400)
	var page store.FramePage
	s.request("GET", url+"frames?page=1&limit=10", nil, &page, 200)
	if page.Total != 0 || page.Items == nil || len(page.Items) != 0 {
		t.Fatalf("copied video: %+v", page)
	}
	w := httptest.NewRecorder()
	s.app.ServeHTTP(w, httptest.NewRequest("GET", url+"source", nil))
	if w.Code != 401 {
		t.Fatalf("anonymous playback returned %d", w.Code)
	}
	// Share storage, not sessions, with an independent read-only admin mux.
	app := s.app
	readOnly := &Server{
		cfg: s.cfg, access: app.access, db: app.db, registry: app.registry, ctx: app.ctx,
		media: app.media, stage: app.stage, excluded: app.excluded,
		mediaHealth: app.mediaHealth, stageHealth: app.stageHealth,
	}
	readOnly.cfg.EnableReplacement = false
	readOnly.access.users = map[string]bool{"operator": true, "other": true}
	mux := readOnly.routes()
	request := func(user, method, route, body string, status int) []byte {
		t.Helper()
		r := httptest.NewRequest(method, route, strings.NewReader(body))
		proxyHeaders(r)
		r.Header.Set("X-Conduit-User", user)
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, r)
		if rec.Code != status {
			t.Fatalf("%s: got %d, want %d", route, rec.Code, status)
		}
		return rec.Body.Bytes()
	}
	request("operator", "HEAD", url+"source", "", 409)
	var disabled struct{ Handle, Blocked string }
	checked(t, json.Unmarshal(request("operator", "POST", base+"compare", "{}", 200), &disabled))
	if disabled.Blocked == "" {
		t.Fatal("disabled replacement was not disclosed")
	}
	readURL := base + disabled.Handle + "/source"
	request("other", "GET", readURL, "", 409)
	request("operator", "HEAD", readURL, "", 200)
	request("operator", "POST", base+"preview", fmt.Sprintf(`{"handle":%q,"attested":true}`, disabled.Handle), 403)
	get("GET", url+"source", "bytes=-5", 206)
	// Same inode, size, bytes and mtime: only ctime changes. A request for
	// either side must invalidate the entire pair.
	checked(t, os.Chmod(original, 0600))
	get("GET", url+"result", "", 409)
	checked(t, os.Chmod(original, 0640))
	get("GET", url+"frames", "", 409)
	url = open()
	checked(t, os.Rename(result, result+".saved"))
	checked(t, os.Symlink(result+".saved", result))
	get("GET", url+"source", "", 409)
	s.request("POST", base+"compare", struct{}{}, nil, 409)
	checked(t, os.Remove(result))
	checked(t, os.Rename(result+".saved", result))
	checked(t, os.Link(original, original+".linked"))
	s.request("POST", base+"compare", struct{}{}, nil, 409)
	checked(t, os.Remove(original+".linked"))
	checked(t, s.app.db.SetHold(true))
	url = open()
	if response.Blocked == "" {
		t.Fatal("safety hold not disclosed")
	}
	get("HEAD", url+"result", "", 200)
	live := &s.app.comparisons
	live.mu.Lock()
	live.live[response.Handle].expires = time.Now().Add(-time.Minute)
	live.mu.Unlock()
	get("GET", url+"result", "", 409)
	// Do not issue a new handle for a different output of the same size.
	after[0] ^= 1
	checked(t, os.WriteFile(result, after, 0600))
	s.request("POST", base+"compare", struct{}{}, nil, 409)
}

func TestComparisonExcludesPrivateTrees(t *testing.T) {
	root := t.TempDir()
	cfg := Config{MediaDir: root, StagingDir: filepath.Join(root, "work"), ConfigDir: filepath.Join(root, "config")}
	for _, dir := range []string{cfg.StagingDir, cfg.ConfigDir, filepath.Join(root, ".conduit-backup")} {
		checked(t, os.Mkdir(dir, 0700))
		checked(t, os.WriteFile(filepath.Join(dir, "file"), []byte("data"), 0600))
	}
	excluded, err := privatePaths(cfg)
	checked(t, err)
	media, err := os.OpenRoot(root)
	checked(t, err)
	defer media.Close()
	s := &Server{media: media, excluded: excluded}
	for _, name := range []string{"work/file", "config/file", ".conduit-backup/file"} {
		if f, _, err := s.comparisonFile(media, name, "", 4); err == nil {
			f.Close()
			t.Fatalf("opened %s", name)
		}
	}
}

func comparisonRequestStatus(t *testing.T, s *site, method, route, span string) int {
	t.Helper()
	r := httptest.NewRequest(method, route, nil)
	proxyHeaders(r)
	if span != "" {
		r.Header.Set("Range", span)
	}
	w := httptest.NewRecorder()
	s.app.ServeHTTP(w, r)
	return w.Code
}

func addReplacementArtifact(t *testing.T, s *site) store.Artifact {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(s.cfg.MediaDir, "input.mkv"))
	checked(t, err)
	checked(t, os.WriteFile(filepath.Join(s.cfg.MediaDir, "second.mkv"), data, 0640))
	s.scan()
	var found store.Artifact
	s.waitState(func(v store.State) bool {
		for _, job := range v.Recent {
			if job.Path == "second.mkv" && job.Status == "succeeded" && len(job.Artifacts) == 1 && job.Artifacts[0].Replaceable {
				found = job.Artifacts[0]
				return true
			}
		}
		return false
	})
	return found
}

func reviewAcks(item store.ChangeItem) []int64 {
	acks := []int64{}
	if len(item.Warnings)+len(item.Removed) > 0 {
		acks = append(acks, item.ArtifactID)
	}
	return acks
}

func TestComparisonInstallBlockers(t *testing.T) {
	s, a, _, _ := changeFixture(t)
	b := addReplacementArtifact(t, s)
	sourceB := filepath.Join(s.cfg.MediaDir, "second.mkv")
	beforeB, err := os.ReadFile(sourceB)
	checked(t, err)

	list := func() map[int64]store.Replacement {
		t.Helper()
		var page store.Page[store.Replacement]
		s.request("GET", "/api/replacements?limit=20", nil, &page, 200)
		out := map[int64]store.Replacement{}
		for _, item := range page.Items {
			out[item.ArtifactID] = item
		}
		return out
	}
	compare := func(id int64) (string, string) {
		t.Helper()
		var v struct{ Handle, Blocked string }
		s.request("POST", fmt.Sprintf("/api/replacements/%d/compare", id), struct{}{}, &v, 200)
		if v.Handle == "" {
			t.Fatalf("compare %d: %+v", id, v)
		}
		return v.Handle, v.Blocked
	}
	readable := func(id int64, handle string) {
		t.Helper()
		base := fmt.Sprintf("/api/replacements/%d/%s/", id, handle)
		if code := comparisonRequestStatus(t, s, "HEAD", base+"source", ""); code != 200 {
			t.Fatalf("blocked source %d: %d", id, code)
		}
		if code := comparisonRequestStatus(t, s, "GET", base+"result", "bytes=0-3"); code != 206 {
			t.Fatalf("blocked result %d: %d", id, code)
		}
	}
	policy, err := s.app.db.Safety()
	checked(t, err)
	policy.DailyReplacements = 1
	s.request("PUT", "/api/safety", policy, nil, 200)

	items := list()
	if items[a.ID].Blocked != "" || items[b.ID].Blocked != "" {
		t.Fatalf("unexpected initial blockers: %+v %+v", items[a.ID], items[b.ID])
	}
	handleA, blockedA := compare(a.ID)
	if blockedA != "" {
		t.Fatalf("initial compare blocked: %s", blockedA)
	}
	var review store.Review
	s.request("POST", fmt.Sprintf("/api/replacements/%d/preview", a.ID), map[string]any{"handle": handleA, "attested": true}, &review, 200)
	batch, err := s.app.confirmChanges(s.Context(), "operator", review.ReviewID, reviewAcks(review.Items[0]))
	checked(t, err)
	pending, err := s.app.db.PendingChanges()
	checked(t, err)
	if len(pending) != 1 || pending[0].ArtifactID != a.ID {
		t.Fatalf("reservation not established: %+v", pending)
	}

	items = list()
	if items[a.ID].Blocked == "" || !strings.Contains(items[b.ID].Blocked, "rolling 24-hour installation limit") {
		t.Fatalf("rolling limit not disclosed: %+v %+v", items[a.ID], items[b.ID])
	}
	handleB, blockedB := compare(b.ID)
	if !strings.Contains(blockedB, "rolling 24-hour installation limit") {
		t.Fatalf("compare missed rolling limit: %q", blockedB)
	}
	readable(b.ID, handleB)
	s.request("POST", fmt.Sprintf("/api/replacements/%d/preview", b.ID), map[string]any{"handle": handleB, "attested": true}, nil, 409)
	pending, err = s.app.db.PendingChanges()
	checked(t, err)
	if len(pending) != 1 || pending[0].ArtifactID != a.ID {
		t.Fatal("blocked preview reserved an install")
	}
	if code := comparisonRequestStatus(t, s, "HEAD", fmt.Sprintf("/api/replacements/%d/%s/source", b.ID, handleB), ""); code != 200 {
		t.Fatalf("blocked preview consumed handle: %d", code)
	}

	// Raising the policy restores the same unexpired handle and discloses no
	// blocker; the preview still does not reserve until confirmation.
	policy.DailyReplacements = 2
	s.request("PUT", "/api/safety", policy, nil, 200)
	if items = list(); items[b.ID].Blocked != "" {
		t.Fatalf("restored policy still blocked: %+v", items[b.ID])
	}
	s.request("POST", fmt.Sprintf("/api/replacements/%d/preview", b.ID), map[string]any{"handle": handleB, "attested": true}, &review, 200)
	pending, err = s.app.db.PendingChanges()
	checked(t, err)
	if len(pending) != 1 {
		t.Fatal("successful preview reserved an install")
	}
	reservedBytes := pending[0].ReservedBytes

	// Make the outstanding reservation larger than the media volume can hold.
	db, err := sql.Open("sqlite3", filepath.Join(s.cfg.ConfigDir, "conduit.db"))
	checked(t, err)
	_, err = db.Exec(`UPDATE file_changes SET reserved_bytes=? WHERE artifact_id=? AND action='install' AND phase='reserved'`, int64(1)<<60, a.ID)
	checked(t, err)
	checked(t, db.Close())
	items = list()
	if !strings.Contains(items[b.ID].Blocked, "insufficient media capacity") {
		t.Fatalf("reserved capacity not disclosed: %+v", items[b.ID])
	}
	handleC, blockedC := compare(b.ID)
	if !strings.Contains(blockedC, "insufficient media capacity") {
		t.Fatalf("compare missed reserved capacity: %q", blockedC)
	}
	readable(b.ID, handleC)
	s.request("POST", fmt.Sprintf("/api/replacements/%d/preview", b.ID), map[string]any{"handle": handleC, "attested": true}, nil, 409)
	pending, err = s.app.db.PendingChanges()
	checked(t, err)
	if len(pending) != 1 {
		t.Fatal("capacity-blocked preview reserved an install")
	}
	db, err = sql.Open("sqlite3", filepath.Join(s.cfg.ConfigDir, "conduit.db"))
	checked(t, err)
	_, err = db.Exec(`UPDATE file_changes SET reserved_bytes=? WHERE artifact_id=? AND action='install' AND phase='reserved'`, reservedBytes, a.ID)
	checked(t, err)
	checked(t, db.Close())
	s.request("POST", fmt.Sprintf("/api/replacements/%d/preview", b.ID), map[string]any{"handle": handleC, "attested": true}, &review, 200)
	pending, err = s.app.db.PendingChanges()
	checked(t, err)
	if len(pending) != 1 {
		t.Fatal("restored capacity preview reserved an install")
	}
	gotB, err := os.ReadFile(sourceB)
	checked(t, err)
	if !bytes.Equal(gotB, beforeB) {
		t.Fatal("browsing or blocked preview modified the source")
	}
	checked(t, s.app.db.EndBatch(batch.ID, true))
}

func TestComparisonLateHold(t *testing.T) {
	s, a, path, before := changeFixture(t)
	base := fmt.Sprintf("/api/replacements/%d", a.ID)
	var comparison struct{ Handle, Blocked string }
	s.request("POST", base+"/compare", struct{}{}, &comparison, 200)
	if comparison.Handle == "" || comparison.Blocked != "" {
		t.Fatalf("initial comparison: %+v", comparison)
	}
	var review store.Review
	s.request("POST", base+"/preview", map[string]any{"handle": comparison.Handle, "attested": true}, &review, 200)
	s.request("POST", "/api/safety/hold", map[string]bool{"paused": true}, nil, 200)
	s.request("POST", "/api/changes", map[string]any{"reviewId": review.ReviewID, "acknowledgedArtifactIds": reviewAcks(review.Items[0])}, nil, 409)
	pending, err := s.app.db.PendingChanges()
	checked(t, err)
	if len(pending) != 0 {
		t.Fatal("confirmation during hold reserved an install")
	}
	got, err := os.ReadFile(path)
	checked(t, err)
	if !bytes.Equal(got, before) {
		t.Fatal("hold confirmation modified the source")
	}
	var held struct{ Handle, Blocked string }
	s.request("POST", base+"/compare", struct{}{}, &held, 200)
	if held.Handle == "" || held.Blocked == "" {
		t.Fatalf("late hold not disclosed: %+v", held)
	}
	if code := comparisonRequestStatus(t, s, "HEAD", fmt.Sprintf("/api/replacements/%d/%s/source", a.ID, held.Handle), ""); code != 200 {
		t.Fatalf("held comparison hid media: %d", code)
	}
	s.request("POST", base+"/preview", map[string]any{"handle": held.Handle, "attested": true}, nil, 409)
	s.request("POST", "/api/safety/hold", map[string]bool{"paused": false}, nil, 200)
	// The refused preview must leave the handle live.
	s.request("POST", base+"/preview", map[string]any{"handle": held.Handle, "attested": true}, &review, 200)
	pending, err = s.app.db.PendingChanges()
	checked(t, err)
	if len(pending) != 0 {
		t.Fatal("preview reserved an install")
	}
}

func TestComparisonConcurrentPreview(t *testing.T) {
	s, a, path, before := changeFixture(t)
	base := fmt.Sprintf("/api/replacements/%d", a.ID)
	var comparison struct{ Handle, Blocked string }
	s.request("POST", base+"/compare", struct{}{}, &comparison, 200)
	if comparison.Handle == "" || comparison.Blocked != "" {
		t.Fatalf("initial comparison: %+v", comparison)
	}
	body := fmt.Sprintf(`{"handle":%q,"attested":true}`, comparison.Handle)
	codes := make(chan int, 2)
	var wg sync.WaitGroup
	for range 2 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			r, err := http.NewRequestWithContext(s.Context(), "POST", s.url+base+"/preview", strings.NewReader(body))
			if err != nil {
				codes <- 0
				return
			}
			r.Header.Set("Content-Type", "application/json")
			proxyHeaders(r)
			res, err := http.DefaultClient.Do(r)
			if err != nil {
				codes <- 0
				return
			}
			io.Copy(io.Discard, res.Body)
			res.Body.Close()
			codes <- res.StatusCode
		}()
	}
	wg.Wait()
	close(codes)
	previews, conflicts := 0, 0
	for code := range codes {
		switch code {
		case 200:
			previews++
		case 409:
			conflicts++
		default:
			t.Fatalf("unexpected concurrent preview status %d", code)
		}
	}
	if previews != 1 || conflicts != 1 {
		t.Fatalf("one handle minted %d reviews with %d conflicts", previews, conflicts)
	}
	pending, err := s.app.db.PendingChanges()
	checked(t, err)
	if len(pending) != 0 {
		t.Fatal("concurrent preview reserved an install")
	}
	got, err := os.ReadFile(path)
	checked(t, err)
	if !bytes.Equal(got, before) {
		t.Fatal("concurrent preview modified the source")
	}
	s.request("POST", base+"/preview", map[string]any{"handle": comparison.Handle, "attested": true}, nil, 409)
}

func TestComparisonEqualSizeBlocker(t *testing.T) {
	s, a, _, _ := changeFixture(t)
	staged, err := os.ReadFile(filepath.Join(s.cfg.StagingDir, a.Path))
	checked(t, err)
	s.request("DELETE", "/api/workflows/1", nil, nil, 200)
	source := filepath.Join(s.cfg.MediaDir, "equal.mkv")
	checked(t, os.WriteFile(source, staged, 0640))
	info, err := os.Stat(source)
	checked(t, err)
	wf := engine.Workflow{Name: "Remux", Automatic: true,
		Rules: []engine.Condition{{Field: "file.name", Op: "eq", Value: "equal.mkv"}},
		Steps: []engine.Step{{ID: "copy", Processor: "media.render", Input: "source", Publish: true}}}
	var saved engine.Workflow
	s.request("POST", "/api/workflows", wf, &saved, 200)
	s.scan()
	var files store.Page[store.File]
	s.request("GET", "/api/files?libraryId=1&q=equal&limit=1", nil, &files, 200)
	if len(files.Items) != 1 {
		t.Fatalf("equal source not indexed: %+v", files)
	}
	var queued struct{ ID int64 }
	s.request("POST", "/api/jobs", map[string]int64{"fileId": files.Items[0].ID, "workflowId": saved.ID}, &queued, 200)
	var artifact store.Artifact
	s.waitState(func(v store.State) bool {
		for _, job := range v.Recent {
			if job.Path == "equal.mkv" && job.Status == "succeeded" && len(job.Artifacts) == 1 && job.Artifacts[0].Replaceable {
				artifact = job.Artifacts[0]
				return true
			}
		}
		return false
	})
	if artifact.Size != info.Size() {
		t.Fatalf("fixture sizes differ: source %d result %d", info.Size(), artifact.Size)
	}
	var page store.Page[store.Replacement]
	s.request("GET", "/api/replacements?limit=10", nil, &page, 200)
	listed := false
	for _, item := range page.Items {
		if item.ArtifactID == artifact.ID {
			listed = true
			if item.Blocked != equalSizeBlocker {
				t.Fatalf("inbox equal-size blocker: %+v", item)
			}
		}
	}
	if !listed {
		t.Fatalf("equal-size candidate missing from inbox: %+v", page)
	}
	var comparison struct{ Handle, Blocked string }
	s.request("POST", fmt.Sprintf("/api/replacements/%d/compare", artifact.ID), struct{}{}, &comparison, 200)
	if comparison.Handle == "" || comparison.Blocked != equalSizeBlocker {
		t.Fatalf("equal-size comparison: %+v", comparison)
	}
	base := fmt.Sprintf("/api/replacements/%d/%s/", artifact.ID, comparison.Handle)
	if code := comparisonRequestStatus(t, s, "HEAD", base+"source", ""); code != 200 {
		t.Fatalf("equal-size source hidden: %d", code)
	}
	s.request("POST", fmt.Sprintf("/api/replacements/%d/preview", artifact.ID), map[string]any{"handle": comparison.Handle, "attested": true}, nil, 409)
	pending, err := s.app.db.PendingChanges()
	checked(t, err)
	if len(pending) != 0 {
		t.Fatal("equal-size preview reserved an install")
	}
	if code := comparisonRequestStatus(t, s, "HEAD", base+"result", ""); code != 200 {
		t.Fatalf("refused preview consumed handle: %d", code)
	}
}

func TestInstallBlockerBudgetFailure(t *testing.T) {
	secret := errors.New("sqlite secret path")
	if got := installBlocker(store.InstallBudget{}, secret, 12, 34); got != budgetUnavailableBlocker || strings.Contains(got, secret.Error()) {
		t.Fatalf("budget failure leaked: %q", got)
	}
	if got := installBlocker(store.InstallBudget{}, secret, 12, 12); got != equalSizeBlocker {
		t.Fatalf("equal size hidden: %q", got)
	}
}
