package processors

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"conduit/internal/engine"
)

func previewOf(t *testing.T, task engine.Task, category string) renderPreview {
	t.Helper()
	p, err := (render{}).Preview(t.Context(), task)
	if err != nil || p.Category != category {
		t.Fatalf("want %s, got %s: %v (%v)", category, p.Category, p.Reasons, err)
	}
	var d renderPreview
	if err := json.Unmarshal(p.Details, &d); err != nil {
		t.Fatal(err)
	}
	return d
}

func TestPreviewReviewTracks(t *testing.T) {
	srt := filepath.Join(t.TempDir(), "subs.srt")
	put(t, srt, []byte("1\n00:00:00,050 --> 00:00:00,700\nSigns\n"))
	source := muxFixture(t, "-f", "lavfi", "-i", "color=size=160x90:rate=12:duration=1",
		"-f", "lavfi", "-i", "sine=sample_rate=48000:duration=1", "-i", srt,
		"-map", "0:v", "-map", "1:a", "-map", "1:a", "-map", "1:a", "-map", "1:a", "-map", "2:s", "-map", "2:s",
		"-c:v", "ffv1", "-c:a", "pcm_s16le", "-c:s", "srt", "-ac", "2", "-ac:a:0", "6",
		"-metadata:s:a:0", "language=jpn", "-disposition:a:0", "original", "-metadata:s:a:1", "language=eng", "-disposition:a:1", "default",
		"-metadata:s:a:2", "language=eng", "-metadata:s:a:2", "title=Commentary", "-disposition:a:2", "comment",
		"-metadata:s:a:3", "language=spa", "-disposition:a:3", "dub", "-metadata:s:s:0", "language=und",
		"-metadata:s:s:1", "language=spa", "-disposition:s:1", "forced")
	dir := t.TempDir()
	task := engine.Task{Original: true, Input: source, Output: filepath.Join(dir, "final.mkv"), Metadata: engine.Metadata{"file.ext": ".mkv"},
		Config: engine.Config{"audioMode": "languages", "audioLanguages": "en", "stereoMix": "true", "subtitleMode": "languages", "subtitleLanguages": "eng", "keepForced": "true"}}
	d := previewOf(t, task, "tracks")
	var actions []string
	for _, s := range d.Streams {
		actions = append(actions, s.Action)
		if s.Reason == "" || s.Evidence == "" {
			t.Fatalf("missing evidence: %+v", s)
		}
	}
	if !d.NeedsReview || !slices.Equal(actions, []string{"copy", "copy", "mix", "copy", "copy", "drop", "copy", "copy"}) || !d.Streams[6].Uncertain || !d.Streams[7].Forced {
		t.Fatalf("unsafe projection: %+v", d)
	}
	r := render{}
	for _, bad := range [][]int{{0}, {99}, {4, 4}} {
		if _, err := r.Review(t.Context(), task, bad, ""); err == nil {
			t.Fatalf("accepted indices %v", bad)
		}
	}
	if _, err := r.Review(t.Context(), task, nil, "und"); err == nil {
		t.Fatal("accepted unknown native language")
	}
	task.Config["sampleDuration"] = "1"
	if !previewOf(t, task, "sample").Provisional {
		t.Fatal("sample not provisional")
	}
	if _, err := r.Review(t.Context(), task, []int{4}, ""); err == nil {
		t.Fatal("accepted sample correction")
	}
	if files, err := os.ReadDir(dir); err != nil || len(files) != 0 {
		t.Fatalf("analysis wrote scratch files: %v (%v)", files, err)
	}
	delete(task.Config, "sampleDuration")
	meta, err := r.Review(t.Context(), task, []int{4}, "ja,jpn")
	if err != nil || meta["media.reviewNative"] != "jpn" || meta["media.reviewFingerprint"] != d.Fingerprint || task.Metadata["media.reviewKeep"] != "" {
		t.Fatalf("invalid frozen review: %v (%v)", meta, err)
	}
	task.Metadata = meta
	if s := previewOf(t, task, "tracks").Streams[5]; s.Action != "copy" || s.Language != "spa" {
		t.Fatalf("local correction did not preserve dub: %+v", s)
	}
	if err := r.Run(t.Context(), task); err != nil {
		t.Fatal(err)
	}
	if err := r.Validate(t.Context(), task); err != nil {
		t.Fatal(err)
	}
	out := probed(t, task.Output)
	if len(out.Streams) != 8 || trackTag(out.Streams[2].Tags, "CONDUIT_MIX_OF") != "0:aac:160" || trackTag(out.Streams[5].Tags, "language") != "spa" {
		t.Fatalf("unexpected output %+v", out.Streams)
	}
	bad := task
	bad.Metadata = maps.Clone(meta)
	bad.Metadata["media.reviewFingerprint"] = "stale"
	if err := r.Validate(t.Context(), bad); err == nil {
		t.Fatal("accepted changed track identity")
	}
	task.Input = task.Output
	task.Metadata = nil
	task.Config = engine.Config{"stereoMix": "true"}
	if !previewOf(t, task, "tracks").NeedsReview {
		t.Fatal("trusted an unproven stereo mix")
	}
	task.Metadata = engine.Metadata{"media.verifiedMixes": `[{"original":1,"mix":2,"codec":"aac","bitrate":160}]`}
	if _, err := r.Preview(t.Context(), task); err == nil {
		t.Fatal("accepted mix mapping without verified digest")
	}
	data, err := os.ReadFile(task.Input)
	if err != nil {
		t.Fatal(err)
	}
	task.Metadata["media.verifiedDigest"] = fmt.Sprintf("%x", sha256.Sum256(data))
	previewOf(t, task, "compliant")
	task.Config["mixBitrate"] = "192"
	previewOf(t, task, "tracks")
	task.Metadata["media.verifiedMixes"] = `[{"original":1,"mix":3,"codec":"aac","bitrate":160}]`
	if _, err := r.Preview(t.Context(), task); err == nil {
		t.Fatal("accepted mismatched mix evidence")
	}
}

func TestPreviewNoOpRequiresConcreteMux(t *testing.T) {
	m := media{matroska: true, Streams: []stream{{Type: "video", Codec: "av1", Width: 160, Height: 90, PixFmt: "yuv420p"}}}
	m.Format.Name = "matroska,webm"
	c, err := parseRender(engine.Config{"skipCodecs": "av1", "videoProfiles": sampleProfile})
	if err != nil {
		t.Fatal(err)
	}
	p, err := c.plan(m)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		ext, want string
		mkv       bool
	}{{".mkv", "compliant", true}, {".webm", "remux", true}, {".mkv", "remux", false}} {
		m.matroska = tc.mkv
		if got, err := p.preview(m, tc.ext); err != nil || got.Category != tc.want {
			t.Fatalf("%+v: got %s (%v)", tc, got.Category, err)
		}
	}
}
