package processors

import (
	"context"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"conduit/internal/engine"
)

func similarityClip(t *testing.T, filter string) *os.File {
	t.Helper()
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		t.Skip("ffmpeg not installed")
	}
	path := filepath.Join(t.TempDir(), "clip.mkv")
	cmd := exec.CommandContext(t.Context(), "ffmpeg", "-nostdin", "-v", "error", "-filter_threads", "1",
		"-f", "lavfi", "-i", "testsrc2=size=128x72:rate=12:duration=1", "-vf", filter,
		"-fps_mode", "passthrough", "-threads", "1", "-c:v", "ffv1", path)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("generating lossless video: %v: %s", err, out)
	}
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { f.Close() })
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if _, err := f.Seek(7, io.SeekStart); err != nil {
		t.Fatal(err)
	}
	return f
}

func TestVideoSimilarity(t *testing.T) {
	// The same samples have a gap in the source timestamps and a different
	// bit depth in the candidate. Neither should change frame alignment.
	source := similarityClip(t, `setpts=N+3*gte(N\,6)`)
	identical := similarityClip(t, "format=yuv420p10le")
	var clean frameLog
	same, err := videoSimilarity(engine.WithFrameCollector(t.Context(), &clean), source, identical, 1.25, nil, false)
	if len(clean) != 0 || same.review.Count != 0 || same.review.Worst != (engine.Frame{Score: 1}) {
		t.Fatalf("unexpected perfect-match evidence: %+v, %v", same.review, clean)
	}
	if err != nil || same.Mean != 1 || same.Worst != 1 || same.P01 != 1 || same.Frames != 12 || same.Scene != nil {
		t.Fatalf("identical video: %+v, %v", same, err)
	}
	for _, f := range []*os.File{source, identical} {
		if pos, err := f.Seek(0, io.SeekCurrent); err != nil || pos != 7 {
			t.Fatalf("comparison changed input descriptor: offset %d, %v", pos, err)
		}
	}

	// A damaged final frame should affect the worst score and exactly one
	// term of the average, even when the entire prefix is identical.
	damaged := similarityClip(t, `negate=enable=eq(n\,11),format=yuv420p10le`)
	for _, scenes := range []bool{false, true} {
		var dips frameLog
		different, err := videoSimilarity(engine.WithFrameCollector(t.Context(), &dips), source, damaged, 1.25, nil, scenes)
		if err != nil || different.Frames != 12 || different.Worst >= 0.7 || math.Abs(different.Mean-(11+different.Worst)/12) > 1e-6 {
			t.Fatalf("damaged final frame: %+v, %v", different, err)
		}
		if len(dips) != 1 || dips[0] != different.review.Worst || dips[0].Ordinal != 11 || math.Abs(dips[0].Time-14.0/12) > .001 {
			t.Fatalf("scenes=%v: wrong VFR evidence %+v, %+v", scenes, dips, different.review)
		}
	}
}

type frameLog []engine.Frame

func (l *frameLog) Add(f engine.Frame) error {
	*l = append(*l, f)
	return nil
}

func (l *frameLog) Digest() string { return "test" }

func TestSSIMTimedEvidence(t *testing.T) {
	var input strings.Builder
	for i, stamp := range []int64{0, 150000, 6000123456, 6000123600} {
		fmt.Fprintf(&input, "frame:%d pts:%d pts_time:%g\nsource=1\n", i, stamp, float64(stamp)/1e6)
	}
	for i, score := range []string{"0.7999999", "0.80", "0.7999999", "0.79999999"} {
		fmt.Fprintf(&input, "frame:%d pts:%d pts_time:%d\ncandidate=1\nframe:%d pts:%d pts_time:%d\nlavfi.ssim.All=%s\n", i, i, i, i, i, i, score)
	}
	var dips frameLog
	stats := ssimStats{collector: &dips}
	if err := stats.read(strings.NewReader(input.String()), 0, nil); err != nil {
		t.Fatal(err)
	}
	got, err := stats.result()
	if err != nil || got.review.Count != 3 || len(dips) != 3 ||
		got.review.Worst != (engine.Frame{Score: .7999999}) || dips[0] != got.review.Worst ||
		dips[1] != (engine.Frame{Ordinal: 2, Time: 6000.123456, Score: .7999999}) ||
		dips[2] != (engine.Frame{Ordinal: 3, Time: 6000.123600, Score: .79999999}) {
		t.Fatalf("evidence %+v, %+v: %v", got.review, dips, err)
	}
}

func TestSSIMAlignmentWindowWithoutScenes(t *testing.T) {
	var stats ssimStats
	var input strings.Builder
	for i := range len(stats.pending) + 1 {
		fmt.Fprintf(&input, "frame:%d pts:%d pts_time:0\nsource=1\n", i, i)
	}
	if err := stats.read(strings.NewReader(input.String()), 1, nil); !errors.Is(err, errFrameMismatch) {
		t.Fatalf("overwrote unmatched source timestamps: %v", err)
	}
}

func TestVideoPlaybackOffset(t *testing.T) {
	first := presentation{pts: 5.25, timed: true}
	if videoOffset(first, "5") != .25 || videoOffset(first, "-0.25") != 5.5 {
		t.Fatal("expected offsets relative to individual file origins")
	}
}

func TestVideoSimilarityRejectsPartialMatch(t *testing.T) {
	full := similarityClip(t, "format=yuv420p")
	prefix := similarityClip(t, "trim=end_frame=11")
	if _, err := videoSimilarity(t.Context(), full, prefix, 1, nil, true); !errors.Is(err, errFrameMismatch) {
		t.Errorf("expected a shorter candidate to trigger fallback, got %v", err)
	}
	if _, err := videoSimilarity(t.Context(), prefix, full, 1, nil, false); !errors.Is(err, errFrameMismatch) {
		t.Errorf("expected a longer candidate to trigger fallback, got %v", err)
	}
}

func TestSSIMNearestRank(t *testing.T) {
	stats := ssimStats{source: 100, candidate: 100}
	stats.add(-0.12341)
	stats.add(0.91239)
	for range 98 {
		stats.add(1)
	}
	if got, err := stats.result(); err != nil || got.P01 != -0.1235 {
		t.Fatalf("rank one: %+v %v", got, err)
	}
	stats.source++
	stats.candidate++
	stats.add(1)
	if got, err := stats.result(); err != nil || got.P01 != 0.9123 {
		t.Fatalf("rank two: %+v %v", got, err)
	}
}

func TestSSIMMetadataMismatch(t *testing.T) {
	const header = "frame:0 pts:0 pts_time:0\n"
	const inputs = header + "source=1\n" + header + "candidate=1\n"
	for _, tail := range []string{"", header, "frame:0 pts:1 pts_time:1\nlavfi.ssim.All=1\n", header + "lavfi.ssim.All=NaN\n"} {
		var stats ssimStats
		if err := stats.read(strings.NewReader(inputs+tail), 1, nil); err == nil {
			if _, err := stats.result(); err == nil {
				t.Errorf("accepted malformed scores %q", tail)
			}
		}
	}
}

func TestSSIMSourceScenes(t *testing.T) {
	source := similarityClip(t, `drawbox=color=black:t=fill,drawbox=color=white:t=fill:enable=gte(n\,8)`)
	candidate := similarityClip(t, `drawbox=color=black:t=fill`)
	got, err := videoSimilarity(t.Context(), source, candidate, 1, nil, true)
	if err != nil || len(got.Scenes) != 2 || got.Scene == nil || *got.Scene >= got.Mean ||
		got.Scenes[0].Frames != 4 || got.Scenes[1].Frames != 8 || math.Abs(got.Scenes[0].Start-2.0/3) > .001 {
		t.Fatalf("expected final white scene ranked worst: %+v, %v", got, err)
	}
}

func TestVideoSimilarityCancellation(t *testing.T) {
	clip := similarityClip(t, "format=yuv420p")
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	_, err := videoSimilarity(ctx, clip, clip, 1, func(float64) { cancel() }, false)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled comparison returned %v", err)
	}
}
