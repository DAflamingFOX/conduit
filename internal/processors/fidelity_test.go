package processors

import (
	"encoding/json"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf8"

	"conduit/internal/engine"
)

func recordStreams(t *testing.T, job *engine.Task) *streamMeasurement {
	t.Helper()
	report := new(streamMeasurement)
	job.Record = func(f engine.Finding) {
		if f.Kind == "streams" && f.Status == "pass" {
			if err := json.Unmarshal(f.Data, report); err != nil {
				t.Fatal(err)
			}
		}
	}
	return report
}

func TestMeasuredStreamLabels(t *testing.T) {
	v := stream{Type: "video", ColorTransfer: "smpte2084", Tags: map[string]string{"title": strings.Repeat("字幕", 500)}}
	v.Disposition.Forced = 1
	label := measuredLabel(&v)
	if len(label.Title) > 160 || !utf8.ValidString(label.Title) || !strings.HasSuffix(label.Title, "…") ||
		label.HDR != "HDR10" || len(label.Flags) != 1 || label.Flags[0] != "forced" {
		t.Fatalf("unexpected measured label: %+v", label)
	}
}

func TestRenderValidationShiftedCueAndAttachment(t *testing.T) {
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		t.Skip("ffmpeg not installed")
	}
	fixture := func(start string, attach bool) string {
		dir := t.TempDir()
		sub := filepath.Join(dir, "track.srt")
		put(t, sub, []byte("1\n00:00:00,100 --> 00:00:00,200\nOne\n\n2\n00:00:00,"+start+" --> 00:00:00,650\nTwo\n\n3\n00:00:00,800 --> 00:00:00,900\nThree\n"))
		args := []string{"-f", "lavfi", "-i", "color=size=128x72:rate=10:duration=1", "-i", sub, "-map", "0:v", "-map", "1:s", "-c:v", "mpeg4", "-c:s", "srt"}
		if attach {
			font := filepath.Join(dir, "test.ttf")
			put(t, font, []byte("sample opaque font payload"))
			args = append(args, "-attach", font, "-metadata:s:t:0", "mimetype=application/x-truetype-font")
		}
		return muxFixture(t, args...)
	}
	job := engine.Task{Input: fixture("300", true), Original: true}
	for _, tc := range []struct {
		start  string
		attach bool
		want   string
	}{
		{"300", true, ""},
		{"400", true, "subtitle cue timing"},
		{"300", false, "missing secondary"},
	} {
		job.Output = fixture(tc.start, tc.attach)
		err := New()["media.render"].Validate(t.Context(), job)
		if tc.want == "" && err != nil || tc.want != "" && (err == nil || !strings.Contains(err.Error(), tc.want)) {
			t.Fatalf("expected %q; got %v", tc.want, err)
		}
	}
}

func TestRenderValidationSubtitleConversion(t *testing.T) {
	src, dst := &stream{Codec: "subrip"}, &stream{Codec: "mov_text"}
	left, right := &payload{timed: true, first: -0.25}, &payload{timed: true, first: 0.1}
	control := subtitleCue{hash: emptyMOVText, duration: math.NaN()}
	check := func(a, b []subtitleCue, expected int) {
		t.Helper()
		from := &payload{count: int64(len(a)), cues: a}
		to := &payload{count: int64(len(b)), cues: b}
		n, err := compareCues(t.Context(), src, dst, from, to, left, right)
		if expected < 0 && err == nil || expected >= 0 && (err != nil || n != expected) {
			t.Fatalf("expected %d; got %d, %v", expected, n, err)
		}
	}
	check(nil, []subtitleCue{control}, 0)
	a := []subtitleCue{{start: 0.25, duration: 0.2}}
	check(a, []subtitleCue{control, {start: 0.65, duration: 0.2}, control}, 1)
	check(a, []subtitleCue{control}, -1)
	check(a, []subtitleCue{{start: 0.6, duration: 0.251}}, -1)
	check(a, []subtitleCue{{start: math.NaN(), duration: 0.2}}, -1)
}

func TestRenderValidationCopiedBitmapSubtitleWithoutDuration(t *testing.T) {
	leftVideo := &payload{timed: true, first: 0}
	rightVideo := &payload{timed: true, first: 0}
	cue := subtitleCue{start: 0.125, duration: math.NaN(), hash: [32]byte{1}}
	check := func(src, dst string, a, b subtitleCue, wantErr bool) {
		t.Helper()
		from := &payload{count: 1, cues: []subtitleCue{a}}
		to := &payload{count: 1, cues: []subtitleCue{b}}
		_, err := compareCues(t.Context(), &stream{Codec: src}, &stream{Codec: dst}, from, to, leftVideo, rightVideo)
		if (err != nil) != wantErr {
			t.Fatalf("%s -> %s: expected error=%v; got %v", src, dst, wantErr, err)
		}
	}
	check("hdmv_pgs_subtitle", "hdmv_pgs_subtitle", cue, cue, false)
	check("hdmv_pgs_subtitle", "hdmv_pgs_subtitle", cue, subtitleCue{start: 0.275, duration: math.NaN(), hash: [32]byte{1}}, true)
	check("hdmv_pgs_subtitle", "hdmv_pgs_subtitle", cue, subtitleCue{start: 0.125, duration: 0.2, hash: [32]byte{1}}, true)
	check("hdmv_pgs_subtitle", "subrip", cue, subtitleCue{start: 0.125, duration: math.NaN(), hash: [32]byte{1}}, true)
	check("hdmv_pgs_subtitle", "hdmv_pgs_subtitle", cue, subtitleCue{start: math.NaN(), duration: math.NaN(), hash: [32]byte{1}}, true)
}

func TestRenderValidationSecondaryDecode(t *testing.T) {
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		t.Skip("ffmpeg not installed")
	}
	good := muxFixture(t, "-f", "lavfi", "-i", "color=size=128x72:rate=10:duration=1", "-f", "lavfi", "-i", "sine=duration=1",
		"-map", "0:v", "-map", "0:v", "-map", "1:a", "-map", "1:a", "-c:v", "mpeg4", "-c:a", "aac")
	for _, spec := range []string{"v:1", "a:1"} {
		damaged := muxFixture(t, "-i", good, "-map", "0", "-c", "copy", "-bsf:"+spec, "noise=amount=1")
		in, err := os.Open(damaged)
		if err != nil {
			t.Fatal(err)
		}
		_, err = ffmpeg(t.Context(), in, nil)
		in.Close()
		if err == nil {
			t.Errorf("accepted damaged secondary stream %s", spec)
		}
	}
}
