package processors

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"testing"

	"conduit/internal/engine"
)

func config(codec, container string) engine.Config {
	return engine.Config{"codec": codec, "crf": "23", "preset": "ultrafast", "container": container}
}

func TestMediaAllowlist(t *testing.T) {
	p := New()["media.transcode"]
	for k, bad := range map[string]string{
		"codec": "copy", "crf": "52", "preset": "-filter_complex", "container": "../mp4", "extra": "-y",
	} {
		c := config("libx264", "mp4")
		c[k] = bad
		if _, err := p.Describe(c, ".avi"); err == nil {
			t.Errorf("accepted %s = %q", k, bad)
		}
	}
	if _, err := p.Describe(nil, ""); err == nil {
		t.Fatal("accepted missing config")
	}
}

func video(t *testing.T) string {
	t.Helper()
	for _, tool := range []string{"ffmpeg", "ffprobe"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skipf("%s not installed", tool)
		}
	}
	path := filepath.Join(t.TempDir(), "-test %d #.mp4")
	cmd := exec.CommandContext(t.Context(), "ffmpeg", "-v", "error", "-nostdin",
		"-f", "lavfi", "-i", "testsrc2=size=160x90:rate=12:duration=1.5",
		"-f", "lavfi", "-i", "sine=duration=1.5", "-threads", "1", "-c:v", "mpeg4", "-c:a", "aac", path)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("generating video: %v: %s", err, out)
	}
	return path
}

func TestMediaPipeline(t *testing.T) {
	path := video(t)
	ctx := t.Context()
	metadata := engine.Metadata{"file.ext": ".mp4"}
	engine.Analyze(ctx, path, metadata, Probe{})
	for k, v := range (engine.Metadata{"media.videoCodec": "mpeg4", "media.width": "160", "media.height": "90", "media.audioCodec": "aac"}) {
		if metadata[k] != v {
			t.Fatalf("expected %s = %s; got %v", k, v, metadata)
		}
	}
	if metadata["media.format"] == "" || seconds(metadata["media.duration"]) < 1.4 {
		t.Fatalf("missing media information: %v", metadata)
	}
	registry := New()
	caps, _ := Discover(ctx)
	for _, tc := range []struct{ encoder, container, codec string }{
		{"libx264", "mp4", "h264"}, {"libx265", "mkv", "hevc"},
	} {
		t.Run(tc.encoder, func(t *testing.T) {
			if !slices.Contains(caps, encoderCapability(tc.encoder)) {
				t.Skipf("%s not available: %v", tc.encoder, caps)
			}
			c := config(tc.encoder, tc.container)
			w := engine.Workflow{Name: "video", Steps: []engine.Step{
				{ID: "encode", Input: "source", Processor: "media.transcode", Config: c, Publish: true},
				{ID: "preview", Input: "encode", Processor: "media.thumbnail", Publish: true},
			}}
			plan, err := registry.Plan(w, 0, metadata)
			if err != nil {
				t.Fatal(err)
			}
			if !plan.Compatible(caps) || plan.Compatible([]string{"media.transcode", "media.thumbnail"}) {
				t.Fatalf("incorrect encoder selection: %v for %v", plan, caps)
			}
			work := t.TempDir()
			var live bool
			err = registry.Execute(ctx, plan, path, work, metadata, func(step string, fraction float64) {
				if step == "encode" && fraction > 0 && fraction < 0.5 {
					live = true
				}
			}, nil)
			if err != nil {
				t.Fatal(err)
			}
			if !live {
				t.Error("no FFmpeg progress before step completion")
			}
			for _, op := range plan {
				out := filepath.Join(work, op.Filename())
				if err := registry.ValidateOutput(ctx, plan, op, path, out, metadata, nil); err != nil {
					t.Fatalf("validating %s: %v", op.ID, err)
				}
				if op.ID == "encode" {
					m, err := (Probe{}).Analyze(ctx, out)
					if err != nil || m["videoCodec"] != tc.codec || m["audioCodec"] != "aac" {
						t.Fatalf("unexpected streams: %v (%v)", m, err)
					}
					wrong := op
					wrong.Config = maps.Clone(op.Config)
					wrong.Config["codec"] = "libx264"
					if tc.encoder == "libx264" {
						wrong.Config["codec"] = "libx265"
					}
					if err := registry.ValidateOutput(ctx, plan, wrong, path, out, metadata, nil); err == nil {
						t.Error("accepted wrong video codec")
					}
				}
				truncate(t, out, 1000)
				if err := registry.ValidateOutput(ctx, plan, op, path, out, metadata, nil); err == nil {
					t.Errorf("accepted truncated %s", op.ID)
				}
			}
		})
	}
}

func TestSilentVideoValidationAndCancellation(t *testing.T) {
	caps, _ := Discover(t.Context())
	if !slices.Contains(caps, encoderCapability("libx264")) {
		t.Skip("libx264 not installed")
	}
	silent := func(size, duration string) string {
		t.Helper()
		path := filepath.Join(t.TempDir(), "video.mkv")
		cmd := exec.CommandContext(t.Context(), "ffmpeg", "-v", "error", "-nostdin",
			"-f", "lavfi", "-i", "testsrc2=size="+size+":rate=8:duration="+duration,
			"-threads", "1", "-c:v", "mpeg4", path)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("generating silent video: %v: %s", err, out)
		}
		return path
	}
	p := New()["media.transcode"]
	task := engine.Task{
		Input: silent("160x90", "2"), Output: filepath.Join(t.TempDir(), "encoded.mp4"),
		Original: true, Config: config("libx264", "mp4"),
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	task.Progress = func(float64) { cancel() }
	if err := p.Run(ctx, task); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled encode returned %v", err)
	}
	task.Progress = nil
	if err := p.Run(t.Context(), task); err != nil {
		t.Fatal(err)
	}
	if err := p.Validate(t.Context(), task); err != nil {
		t.Fatal(err)
	}
	task.Input = silent("160x90", "3")
	if err := p.Validate(t.Context(), task); err == nil {
		t.Fatal("accepted short video")
	}
	task.Input = silent("128x72", "2")
	if err := p.Validate(t.Context(), task); err == nil {
		t.Fatal("accepted wrong dimensions")
	}
}

func TestProbeRejectsIndirectInputs(t *testing.T) {
	path := video(t)
	for _, data := range []string{"hello, conduit", fmt.Sprintf("ffconcat version 1.0\nfile '%s'\n", path)} {
		input := filepath.Join(t.TempDir(), "playlist")
		put(t, input, []byte(data))
		meta, err := (Probe{}).Analyze(t.Context(), input)
		if err != nil || len(meta) != 0 {
			t.Errorf("unexpected analysis: %v (%v)", meta, err)
		}
	}
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	meta, err := (Probe{}).Analyze(t.Context(), fmt.Sprintf("/proc/self/fd/%d", f.Fd()))
	if err != nil || meta["videoCodec"] != "mpeg4" {
		t.Errorf("cannot inspect pinned source: %v (%v)", meta, err)
	}
}
