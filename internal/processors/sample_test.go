package processors

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"testing"

	"conduit/internal/engine"
)

func TestRenderSampleBounds(t *testing.T) {
	p := New()["media.render"]
	for key, maximum := range map[string]int{"sampleStart": 86400, "sampleDuration": 3600} {
		for _, value := range []string{"0", "1", strconv.Itoa(maximum)} {
			if _, err := p.Describe(engine.Config{key: value}, ".mkv"); err != nil {
				t.Errorf("%s=%q: %v", key, value, err)
			}
		}
		for _, value := range []string{"-1", "1.5", "1s", strconv.Itoa(maximum + 1)} {
			if _, err := p.Describe(engine.Config{key: value}, ".mkv"); err == nil {
				t.Errorf("accepted %s=%q", key, value)
			}
		}
	}
}

func requireSampleTools(t *testing.T) {
	t.Helper()
	for _, tool := range []string{"ffmpeg", "ffprobe"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skipf("%s not installed", tool)
		}
	}
}

func checkSampleDir(t *testing.T, dir, expected string) {
	t.Helper()
	files, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, file := range files {
		if file.Name() != expected {
			t.Errorf("unexpected leftover file %q", file.Name())
		}
	}
}

func TestRenderSample(t *testing.T) {
	requireSampleTools(t)
	notes := filepath.Join(t.TempDir(), "notes.txt")
	put(t, notes, []byte("Track notes"))
	input := muxFixture(t, "-f", "lavfi", "-i", "testsrc2=size=160x90:rate=10:duration=4",
		"-f", "lavfi", "-i", "sine=duration=4", "-map", "0:v", "-map", "1:a", "-map", "1:a",
		"-c:v", "ffv1", "-g", "10", "-pix_fmt", "yuv420p10le",
		"-vf", "setparams=range=tv:color_primaries=bt2020:color_trc=smpte2084:colorspace=bt2020nc",
		"-c:a", "pcm_s16le", "-metadata:s:a:0", "language=ita", "-metadata:s:a:1", "language=fra",
		"-attach", notes, "-metadata:s:t:0", "mimetype=text/plain")
	dir := t.TempDir()
	job := engine.Task{Input: input, Output: filepath.Join(dir, "sample.mkv"), Original: true,
		Config: engine.Config{"sampleStart": "2", "sampleDuration": "1"}}
	var progress float64
	job.Progress = func(v float64) {
		if v < progress || v > 1 {
			t.Errorf("progress %f after %f", v, progress)
		}
		progress = v
	}
	p := New()["media.render"]
	if err := p.Run(t.Context(), job); err != nil {
		t.Fatal(err)
	}
	if progress == 0 {
		t.Error("no sample progress")
	}
	if err := p.Validate(t.Context(), job); err != nil {
		t.Fatal(err)
	}
	m := probed(t, job.Output)
	if d := m.duration(); d < 0.95 || d > 1.1 {
		t.Fatalf("expected a one-second clip, got %fs", d)
	}
	if v := m.video(); v == nil || v.Codec != "ffv1" || v.PixFmt != "yuv420p10le" || v.ColorTransfer != "smpte2084" || v.Primaries != "bt2020" {
		t.Fatalf("sample changed HDR video: %+v", v)
	}
	if len(m.Streams) != 4 || m.Streams[1].Codec != "pcm_s16le" || trackTag(m.Streams[1].Tags, "language") != "ita" ||
		m.Streams[2].Codec != "pcm_s16le" || trackTag(m.Streams[2].Tags, "language") != "fra" ||
		m.Streams[3].Type != "attachment" || trackTag(m.Streams[3].Tags, "filename") != "notes.txt" {
		t.Fatalf("sample lost tracks: %+v", m.Streams)
	}
	job.Config["sampleStart"] = "1"
	if err := p.Validate(t.Context(), job); err == nil {
		t.Error("accepted a clip from the wrong offset")
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	job.Output = filepath.Join(dir, "cancelled.mkv")
	job.Progress = func(float64) { cancel() }
	if err := p.Run(ctx, job); !errors.Is(err, context.Canceled) {
		t.Fatalf("unexpected cancellation: %v", err)
	}
	checkSampleDir(t, dir, "sample.mkv")
}

func TestSamplePinnedMOVText(t *testing.T) {
	requireSampleTools(t)
	sub := filepath.Join(t.TempDir(), "caption.srt")
	put(t, sub, []byte("1\n00:00:01,200 --> 00:00:01,800\nHello\n"))
	path := muxFixture(t, "-f", "lavfi", "-i", "testsrc2=size=160x90:rate=10:duration=3", "-i", sub,
		"-map", "0:v", "-map", "1:s", "-c:v", "mpeg4", "-g", "10", "-c:s", "mov_text", "-metadata:s:s:0", "language=ita", "-f", "mp4")
	in, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer in.Close()
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	clip, err := (sampleSettings{start: 1, duration: 1}).open(t.Context(), in, dir)
	if err != nil {
		t.Fatal(err)
	}
	defer clip.Close()
	checkSampleDir(t, dir, "")
	if _, err := clip.WriteAt([]byte{0}, 0); err == nil {
		t.Fatal("sample descriptor is writable")
	}
	m, err := inspect(t.Context(), clip)
	if err != nil {
		t.Fatal(err)
	}
	packets, err := measure(t.Context(), clip, true)
	if err != nil {
		t.Fatal(err)
	}
	if len(m.Streams) != 2 || m.Streams[1].Codec != "ass" || trackTag(m.Streams[1].Tags, "language") != "ita" || packets[1] == nil {
		t.Fatalf("missing converted subtitle: %+v", m.Streams)
	}
}

func TestRenderSampleRequiresVideoAtOffset(t *testing.T) {
	requireSampleTools(t)
	short := muxFixture(t, "-f", "lavfi", "-i", "testsrc2=size=160x90:rate=10:duration=2",
		"-f", "lavfi", "-i", "sine=duration=4", "-c:v", "mpeg4", "-c:a", "pcm_s16le")
	audio := muxFixture(t, "-f", "lavfi", "-i", "sine=duration=1", "-c:a", "pcm_s16le")
	dir := t.TempDir()
	for _, tc := range []struct{ input, start string }{{short, "4"}, {short, "3"}, {audio, "0"}} {
		job := engine.Task{Input: tc.input, Output: filepath.Join(dir, "empty.mkv"), Original: true,
			Config: engine.Config{"sampleStart": tc.start, "sampleDuration": "1"}}
		if err := New()["media.render"].Run(t.Context(), job); err == nil {
			t.Errorf("accepted a sample with no video at %ss", tc.start)
		}
		checkSampleDir(t, dir, "")
	}
}
