package processors

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"conduit/internal/engine"
)

const sampleProfile = `[{"field":"always","codec":"libsvtav1","preset":"10","crf":31,"gop":60,"depth":10,"tune":1,"grain":0,"lookahead":-1,"parallelism":2}]`

func TestRenderPlan(t *testing.T) {
	r := New()
	w := engine.Workflow{Name: "Delivery", Steps: []engine.Step{{ID: "movie", Processor: "media.render", Publish: true, Input: "source", Config: engine.Config{"videoProfiles": sampleProfile, "stereoMix": "true", "mixCodec": "libopus", "meanSSIM": "0.85"}}}}
	plan, err := r.Plan(w, 1, nil)
	caps := []string{"media.render", "media.render.v3", "encoder:libsvtav1", "encoder:libopus", "filter:ssim", "encoder:ass"}
	if err != nil || len(plan) != 1 || plan[0].Filename() != "movie.mkv" || !plan[0].Replaceable || !plan.Compatible(caps) {
		t.Fatalf("unexpected plan %v (%v)", plan, err)
	}
	w.Steps[0].Config["sampleDuration"] = "1"
	if sample, err := r.Plan(w, 1, nil); err != nil || sample[0].Replaceable {
		t.Fatalf("sample must remain staging-only: %v (%v)", sample, err)
	}
	for i, c := range caps {
		if plan.Compatible(slices.Delete(slices.Clone(caps), i, i+1)) {
			t.Errorf("agreed to render without %s", c)
		}
	}
	for _, bad := range []engine.Config{{"args": "-y"}, {"meanSSIM": "NaN"}, {"worstSSIM": "1.1"}, {"smaller": "1"}, {"hdr": "erase"}, {"unsafeVideo": "encode"}, {"fallback": "ignore"}, {"container": "mp4", "attachments": "true"}, {"skipCodecs": "h264,-map"}, {"mixBitrate": "99.5"}} {
		w.Steps[0].Config = bad
		if err := r.ValidateWorkflow(w); err == nil {
			t.Errorf("accepted %v", bad)
		}
	}
	w.Steps[0].Config = nil
	w.Steps[0].Input = "first"
	w.Steps = append([]engine.Step{{ID: "first", Input: "source", Processor: "file.copy"}}, w.Steps...)
	if r.ValidateWorkflow(w) == nil {
		t.Fatal("editor accepted unverifiable input")
	}
	if _, err := r.Plan(w, 1, nil); err == nil {
		t.Fatal("worker accepted unverifiable input")
	}
}

func TestRenderVideoGuards(t *testing.T) {
	c, err := parseRender(engine.Config{"videoProfiles": sampleProfile, "skipCodecs": "h264, vp9"})
	if err != nil {
		t.Fatal(err)
	}
	for _, v := range []stream{{Codec: "vp9", Width: 160, Height: 90, PixFmt: "yuv420p"}, {Width: 159, Height: 90, PixFmt: "yuv420p"}, {Width: 160, Height: 90, PixFmt: "yuv420p", ColorTransfer: "smpte2084"}, {Width: 160, Height: 90, PixFmt: "yuv420p", FieldOrder: "tt"}, {Width: 160, Height: 90, PixFmt: "yuva420p"}} {
		if p, err := c.video(&v); err != nil || p.Codec != "copy" {
			t.Fatalf("unexpected conversion of %+v: %v", v, err)
		}
		strict := c
		strict.hdr, strict.unsafeVideo = "reject", "reject"
		if _, err := strict.video(&v); v.Codec != "vp9" && err == nil {
			t.Fatalf("should reject %+v", v)
		}
	}
}

func requireAV1(t *testing.T) {
	t.Helper()
	if _, err := exec.LookPath("ffprobe"); err != nil {
		t.Skip("ffprobe not installed")
	}
	encoders, err := exec.CommandContext(t.Context(), "ffmpeg", "-hide_banner", "-encoders").Output()
	if err != nil || !strings.Contains(string(encoders), "libsvtav1") {
		t.Skip("SVT-AV1 not installed")
	}
	caps, _ := Discover(t.Context())
	if !slices.Contains(caps, "media.render") || !slices.Contains(caps, "encoder:libsvtav1") {
		t.Fatalf("missing capability: %v", caps)
	}
}

func muxFixture(t *testing.T, args ...string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "input.mkv")
	command := append([]string{"-nostdin", "-v", "error", "-filter_threads", "1"}, args...)
	command = append(command, "-threads", "1", path)
	if out, err := exec.CommandContext(t.Context(), "ffmpeg", command...).CombinedOutput(); err != nil {
		t.Fatalf("generating fixture: %v: %s", err, out)
	}
	return path
}

func probed(t *testing.T, path string) media {
	t.Helper()
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	m, err := inspect(t.Context(), f)
	if err != nil {
		t.Fatal(err)
	}
	return m
}

func TestRenderRealTracksAndVideo(t *testing.T) {
	requireAV1(t)
	srt := filepath.Join(t.TempDir(), "subs.srt")
	put(t, srt, []byte("1\n00:00:00,050 --> 00:00:01,700\nSigns\n"))
	source := muxFixture(t, "-f", "lavfi", "-i", "color=blue:size=256x144:rate=12:duration=1.5",
		"-f", "lavfi", "-i", "sine=frequency=480:sample_rate=48000:duration=1.5", "-i", srt,
		"-map", "0:v", "-map", "1:a", "-map", "1:a", "-map", "1:a", "-map", "1:a", "-map", "1:a",
		"-map", "2:s", "-map", "2:s", "-map", "2:s", "-c:v", "ffv1", "-c:a", "pcm_s16le", "-c:s", "srt",
		"-ac:a:0", "6", "-metadata:s:a:0", "language=fra", "-disposition:a:0", "default",
		"-ac:a:1", "1", "-metadata:s:a:1", "language=fra", "-metadata:s:a:1", "title=Commentary", "-disposition:a:1", "comment",
		"-ac:a:2", "2", "-metadata:s:a:2", "language=kor", "-disposition:a:2", "original",
		"-c:a:3", "aac", "-b:a:3", "32k", "-metadata:s:a:3", "language=spa", "-ac:a:4", "2", "-metadata:s:a:4", "language=und",
		"-metadata:s:s:0", "language=fra", "-disposition:s:0", "forced", "-metadata:s:s:1", "language=spa", "-metadata:s:s:2", "language=und")
	job := engine.Task{Config: engine.Config{"videoProfiles": sampleProfile, "audioMode": "languages", "audioLanguages": "fra", "stereoMix": "true", "subtitleMode": "languages", "subtitleLanguages": "fra", "meanSSIM": "0.85", "smaller": "true", "fallback": "fail"}, Input: source, Output: filepath.Join(t.TempDir(), "final.mkv"), Original: true}
	var progress float64
	job.Progress = func(f float64) {
		if f < progress || f > 1 {
			t.Errorf("invalid progress %.3f after %.3f", f, progress)
		}
		progress = f
	}
	p := New()["media.render"]
	if err := p.Run(t.Context(), job); err != nil {
		t.Fatal(err)
	}
	report := recordStreams(t, &job)
	if err := p.Validate(t.Context(), job); err != nil {
		t.Fatal(err)
	}
	m := probed(t, job.Output)
	if m.video().Codec != "av1" || m.video().PixFmt != "yuv420p10le" || progress == 0 {
		t.Fatalf("expected a smaller AV1 video with progress, got %+v at %f", m.video(), progress)
	}
	var got []string
	for _, s := range m.Streams {
		if s.Type == "audio" || s.Type == "subtitle" {
			got = append(got, fmt.Sprintf("%s/%s/%d", trackTag(s.Tags, "language"), s.Codec, s.Channels))
		}
	}
	want := []string{"fra/pcm_s16le/6", "fra/aac/2", "fra/pcm_s16le/1", "fra/aac/2", "kor/pcm_s16le/2", "/pcm_s16le/2", "fra/subrip/0", "/subrip/0"}
	if !slices.Equal(got, want) || m.Streams[3].Disposition.Comment != 1 || m.Streams[7].Disposition.Forced != 1 {
		t.Fatalf("unexpected tracks %v", got)
	}
	a, _ := os.Stat(source)
	b, _ := os.Stat(job.Output)
	if b.Size() <= a.Size() {
		t.Fatalf("fixture must grow overall with stereo additions despite a smaller video: %d -> %d", a.Size(), b.Size())
	}
	if report.BeforeBytes != a.Size() || report.AfterBytes != b.Size() {
		t.Fatalf("missing whole-file growth: %+v", report)
	}
	var encoded, surround, mix, audioDrop, subtitleDrop bool
	for _, row := range report.Tracks {
		src, dst := row.Before, row.After
		switch {
		case row.Action == "encode" && dst != nil && row.BeforeBytes != nil && row.AfterBytes != nil:
			encoded = src.Codec == "ffv1" && dst.Codec == "av1" && dst.Width == 256 && dst.Height == 144 &&
				dst.PixelFormat == "yuv420p10le" && *row.BeforeBytes > *row.AfterBytes
		case src.Index == 1 && row.Action == "copy" && dst != nil:
			surround = src.Channels == 6 && dst.Channels == 6 && dst.Index == 1 && dst.Language == "fra"
		case src.Index == 1 && row.Action == "mix" && dst != nil:
			mix = src.Channels == 6 && dst.Channels == 2 && dst.Layout == "stereo" && dst.Index == 2 && dst.Codec == "aac"
		case row.Action == "drop" && src.Language == "spa" && dst == nil && row.Reason != "":
			audioDrop = audioDrop || row.Kind == "audio"
			subtitleDrop = subtitleDrop || row.Kind == "subtitle"
		}
	}
	if !encoded || !surround || !mix || !audioDrop || !subtitleDrop {
		t.Fatalf("incomplete measured stream changes: %+v", report.Tracks)
	}
	truncate(t, job.Output, 16000)
	if p.Validate(t.Context(), job) == nil {
		t.Fatal("accepted a truncated output")
	}
}

func TestRenderPreservesAV1AndSmallerOriginal(t *testing.T) {
	requireAV1(t)
	p := New()["media.render"]
	for _, tc := range []struct {
		codec string
		args  []string
	}{
		{"av1", []string{"-c:v", "libsvtav1", "-preset", "10", "-svtav1-params", "lp=2"}},
		{"hevc", []string{"-c:v", "libx265", "-preset", "ultrafast", "-crf", "51", "-x265-params", "repeat-headers=0:pools=none:frame-threads=1:log-level=error"}},
	} {
		t.Run(tc.codec, func(t *testing.T) {
			args := append([]string{"-f", "lavfi", "-i", "color=black:size=128x72:rate=12:duration=0.08"}, tc.args...)
			input := muxFixture(t, args...)
			job := engine.Task{Config: engine.Config{"videoProfiles": sampleProfile, "skipCodecs": "av1", "smaller": "true"}, Input: input, Output: filepath.Join(t.TempDir(), "copy.mkv"), Original: true}
			if err := p.Run(t.Context(), job); err != nil {
				t.Fatal(err)
			}
			if m := probed(t, job.Output); m.video().Codec != tc.codec {
				t.Fatalf("expected original %s, got %s", tc.codec, m.video().Codec)
			}
			if err := p.Validate(t.Context(), job); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestRenderOpusWithAttachments(t *testing.T) {
	requireAV1(t)
	notes := filepath.Join(t.TempDir(), "notes.txt")
	put(t, notes, []byte("Language and chapter notes."))
	input := muxFixture(t, "-f", "lavfi", "-i", "color=blue:size=128x72:rate=12:duration=1",
		"-f", "lavfi", "-i", "sine=sample_rate=48000:duration=0.97",
		"-map", "0:v", "-map", "1:a", "-map", "1:a",
		"-c:v", "libsvtav1", "-preset", "10", "-svtav1-params", "lp=2",
		"-c:a", "libopus", "-ac:a:0", "2", "-ac:a:1", "6",
		"-metadata:s:a:0", "language=kor", "-metadata:s:a:1", "language=fra",
		"-attach", notes, "-metadata:s:t:0", "mimetype=text/plain")
	job := engine.Task{Config: engine.Config{"stereoMix": "true"}, Input: input, Output: filepath.Join(t.TempDir(), "dual.mkv"), Original: true}
	p := New()["media.render"]
	if err := p.Run(t.Context(), job); err != nil {
		t.Fatal(err)
	}
	if err := p.Validate(t.Context(), job); err != nil {
		t.Fatal(err)
	}
	m := probed(t, job.Output)
	if len(m.Streams) != 5 || m.Streams[2].Channels != 6 || m.Streams[3].Channels != 2 ||
		m.Streams[4].Type != "attachment" || trackTag(m.Streams[4].Tags, "filename") != "notes.txt" {
		t.Fatalf("lost audio or attachment: %+v", m.Streams)
	}
}

func TestRenderRejectsSubstitutedVideoAndCancels(t *testing.T) {
	requireAV1(t)
	input := muxFixture(t, "-f", "lavfi", "-i", "testsrc2=size=256x144:rate=12:duration=1", "-c:v", "ffv1")
	bad := muxFixture(t, "-f", "lavfi", "-i", "color=black:size=256x144:rate=12:duration=1", "-c:v", "libsvtav1", "-preset", "10",
		"-pix_fmt", "yuv420p10le", "-svtav1-params", "lp=2")
	p := New()["media.render"]
	job := engine.Task{Config: engine.Config{"videoProfiles": sampleProfile, "worstSSIM": "0.88"}, Input: input, Output: bad, Original: true}
	if err := p.Validate(t.Context(), job); err == nil || !strings.Contains(err.Error(), "SSIM below threshold") {
		t.Fatalf("expected rejection for loss of fidelity, got %v", err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	job.Output = filepath.Join(t.TempDir(), "partial.mkv")
	job.Progress = func(float64) { cancel() }
	if err := p.Run(ctx, job); !errors.Is(err, context.Canceled) {
		t.Fatalf("unexpected cancellation: %v", err)
	}
	if _, err := os.Stat(job.Output); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("cancelled job left an output")
	}
}

func TestRenderPackaging(t *testing.T) {
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		t.Skip("ffmpeg not installed")
	}
	meta := filepath.Join(t.TempDir(), "chapters.txt")
	put(t, meta, []byte(";FFMETADATA1\n[CHAPTER]\nTIMEBASE=1/1000\nSTART=0\nEND=1000\ntitle=Opening\n"))
	sub := filepath.Join(t.TempDir(), "caption.srt")
	put(t, sub, []byte("1\n00:00:00,100 --> 00:00:00,900\nOpening\n"))
	source := muxFixture(t, "-f", "lavfi", "-i", "color=size=160x90:rate=10:duration=1", "-i", meta, "-i", sub,
		"-map", "0:v", "-map", "0:v", "-map", "2:s", "-map_chapters", "1", "-c:v", "mpeg4", "-c:s", "srt", "-metadata:s:s:0", "language=ita")
	p := New()["media.render"]
	for _, tc := range []struct {
		name             string
		config           engine.Config
		videos, chapters int
		subtitle         string
	}{
		{"default.mkv", nil, 2, 1, "subrip"},
		{"minimal.mkv", engine.Config{"subtitleMode": "none", "chapters": "false", "extraVideo": "false"}, 1, 0, ""},
		{"converted.mp4", engine.Config{"container": "mp4", "extraVideo": "false", "chapters": "false"}, 1, 0, "mov_text"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			job := engine.Task{Input: source, Output: filepath.Join(t.TempDir(), tc.name), Config: tc.config, Original: true}
			if err := p.Run(t.Context(), job); err != nil {
				t.Fatal(err)
			}
			report := recordStreams(t, &job)
			if err := p.Validate(t.Context(), job); err != nil {
				t.Fatal(err)
			}
			if report.BeforeChapters != 1 || report.AfterChapters != tc.chapters {
				t.Fatalf("wrong measured chapter counts: %+v", report)
			}
			if tc.subtitle == "mov_text" && !slices.ContainsFunc(report.Tracks, func(row trackMeasurement) bool {
				return row.Action == "convert" && row.Before.Codec == "subrip" && row.After != nil && row.After.Codec == "mov_text"
			}) {
				t.Fatalf("missing measured subtitle conversion: %+v", report.Tracks)
			}
			m := probed(t, job.Output)
			var videos int
			var subtitle string
			for _, s := range m.Streams {
				switch s.Type {
				case "video":
					videos++
				case "subtitle":
					subtitle = s.Codec
				}
			}
			if videos != tc.videos || len(m.Chapters) != tc.chapters || subtitle != tc.subtitle {
				t.Fatalf("got %d videos, %d chapters, subtitle %q", videos, len(m.Chapters), subtitle)
			}
		})
	}
}

func TestRenderMP4AndFallback(t *testing.T) {
	input := video(t)
	p := New()["media.render"]
	job := engine.Task{Input: input, Output: filepath.Join(t.TempDir(), "remux.mp4"), Config: engine.Config{"container": "mp4"}, Original: true}
	if err := p.Run(t.Context(), job); err != nil {
		t.Fatal(err)
	}
	var copied engine.Quality
	var dips frameLog
	job.Record = func(f engine.Finding) {
		if f.Kind == "quality" && f.Status == "pass" {
			if err := json.Unmarshal(f.Data, &copied); err != nil {
				t.Fatal(err)
			}
		}
	}
	if err := p.Validate(engine.WithFrameCollector(t.Context(), &dips), job); err != nil {
		t.Fatal(err)
	}
	if len(dips) != 0 || copied != (engine.Quality{Copied: true, Version: 1, Digest: dips.Digest()}) {
		t.Fatalf("copied video must not claim measured similarity: %+v, %v", copied, dips)
	}
	job.Record = nil
	requireAV1(t)
	job.Output = filepath.Join(t.TempDir(), "rejection.mkv")
	job.Config = engine.Config{"videoProfiles": sampleProfile, "meanSSIM": "1", "fallback": "fail"}
	if err := p.Run(t.Context(), job); err == nil || !strings.Contains(err.Error(), "SSIM below threshold") {
		t.Fatalf("expected visual rejection, got %v", err)
	}
	if _, err := os.Stat(job.Output); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("rejected output left in cache")
	}
	job.Config["fallback"] = "copy"
	if err := p.Run(t.Context(), job); err != nil {
		t.Fatal(err)
	}
	if err := p.Validate(t.Context(), job); err != nil {
		t.Fatal(err)
	}
	m := probed(t, job.Output)
	if m.video().Codec != "mpeg4" {
		t.Fatal("original video lost on quality fallback")
	}
}
