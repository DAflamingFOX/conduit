package server

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"conduit/internal/engine"
	"conduit/internal/store"
)

func TestAnalysisRenderCorrections(t *testing.T) {
	s := newSite(t, false)
	sub := filepath.Join(t.TempDir(), "text.srt")
	checked(t, os.WriteFile(sub, []byte("1\n00:00:00,100 --> 00:00:00,900\nCaption\n"), 0600))
	path := filepath.Join(s.cfg.MediaDir, "input.mkv")
	cmd := exec.CommandContext(t.Context(), "ffmpeg", "-nostdin", "-v", "error", "-f", "lavfi", "-i", "testsrc2=s=160x96:r=12:d=1", "-f", "lavfi", "-i", "sine=d=1", "-i", sub,
		"-map", "0:v", "-map", "1:a", "-map", "1:a", "-map", "1:a", "-map", "1:a", "-map", "1:a", "-map", "2:s", "-map", "2:s",
		"-c:v", "libx264", "-c:a", "pcm_s16le", "-ac:a:0", "6", "-ac:a:1", "6", "-ac:a:2", "2", "-ac:a:3", "2", "-ac:a:4", "2", "-c:s", "srt",
		"-metadata:s:a:0", "language=jpn", "-disposition:a:0", "original", "-metadata:s:a:1", "language=eng", "-disposition:a:1", "default", "-metadata:s:a:2", "language=eng", "-metadata:s:a:2", "title=Commentary", "-disposition:a:2", "comment", "-metadata:s:a:3", "language=spa", "-disposition:a:3", "dub", "-metadata:s:s:0", "language=spa", "-disposition:s:0", "forced", path)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("fixture: %s %v", out, err)
	}
	s.library(engine.Workflow{Name: "Local review", Steps: []engine.Step{
		{ID: "languages", Processor: "media.audio", Config: engine.Config{"audioMode": "languages", "audioLanguages": "eng"}},
		{ID: "subs", Processor: "media.subtitles", Config: engine.Config{"subtitleMode": "languages", "subtitleLanguages": "eng", "keepForced": "true"}},
		{ID: "hdr", Processor: "flow.branch", When: []engine.Condition{{Field: "media.dynamicRange", Op: "eq", Value: "HDR10"}}, Else: []engine.Step{{ID: "mix", Processor: "media.stereo", Config: engine.Config{"stereoMix": "true"}}}},
		{ID: "publish", Processor: "media.render", Input: "source", Publish: true},
	}})
	s.reportItems(1)
	const endpoint = "/api/analyses/1/items/1"
	var row store.AnalysisItem
	s.request("GET", endpoint, nil, &row, 200)
	check := func(drop bool) {
		t.Helper()
		var ops []struct {
			Preview struct {
				Details struct {
					Streams []struct {
						Index  int
						Action string
					}
				}
			}
		}
		checked(t, json.Unmarshal(row.Details.Operations, &ops))
		if len(ops) != 1 {
			t.Fatalf("projection: %+v", row)
		}
		mixes, copies := 0, 0
		for _, stream := range ops[0].Preview.Details.Streams {
			switch stream.Action {
			case "mix":
				mixes++
			case "copy":
				copies++
			case "drop":
				if !drop || stream.Index != 4 {
					t.Fatalf("unexpected removal: %+v", stream)
				}
			}
		}
		want := 8
		if drop {
			want--
		}
		if mixes != 2 || copies != want {
			t.Fatalf("projection: %+v", ops)
		}
	}
	check(true)
	review := map[string]any{"excluded": false, "reviewed": true, "keepIndices": []int{0}}
	s.request("PUT", endpoint, review, nil, 400)
	review["keepIndices"] = []int{4}
	s.request("PUT", endpoint, review, &row, 200)
	check(false)
	if row.Reviewed {
		t.Fatal("changed decisions were acknowledged without review")
	}
	s.request("PUT", endpoint, review, &row, 200)
	s.request("POST", "/api/analyses/1/queue", map[string]any{"fileIds": []int{1}}, nil, 200)
	s.startWorker()
	job := s.waitState(func(v store.State) bool { return len(v.Recent) > 0 }).Recent[0]
	if job.Status != "succeeded" || len(job.Artifacts) != 1 {
		t.Fatalf("corrected render failed: %+v", job)
	}
	out, err := exec.CommandContext(t.Context(), "ffprobe", "-v", "error", "-show_entries", "stream=index,codec_type:stream_tags=language", "-of", "json", filepath.Join(s.cfg.StagingDir, job.Artifacts[0].Path)).Output()
	checked(t, err)
	var actual struct {
		Streams []struct {
			Type string `json:"codec_type"`
			Tags map[string]string
		}
	}
	checked(t, json.Unmarshal(out, &actual))
	spanish := false
	for _, stream := range actual.Streams {
		if stream.Type == "audio" && stream.Tags["language"] == "spa" {
			spanish = true
		}
	}
	if !spanish || len(actual.Streams) != 10 {
		t.Fatalf("render disagrees with review: %s", out)
	}
}
