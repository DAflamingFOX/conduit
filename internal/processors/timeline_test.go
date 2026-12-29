package processors

import (
	"bufio"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"testing"

	"conduit/internal/engine"
)

func TestRenderTimelineVFR(t *testing.T) {
	frames := func(values ...string) *bufio.Scanner {
		var s strings.Builder
		for _, value := range values {
			fmt.Fprintf(&s, "[FRAME]\npts_time=%s\nduration_time=0.040\n[/FRAME]\n", value)
		}
		return bufio.NewScanner(strings.NewReader(s.String()))
	}
	for _, tc := range []struct {
		name                string
		pts                 []string
		mismatch, uncertain bool
	}{
		{"shifted origin", []string{"1", "1.04", "1.16"}, false, false},
		{"millisecond rounding", []string{"1", "1.042", "1.16"}, false, false},
		{"internal shift", []string{"1", "1.06", "1.16"}, true, false},
		{"dropped frame", []string{"1", "1.04"}, true, false},
		{"missing stamp", []string{"1", "N/A", "1.16"}, false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var v videoClock
			err := v.compare([2]*bufio.Scanner{frames("-0.08", "-0.04", "0.08"), frames(tc.pts...)}, .002)
			if (err != nil) != tc.mismatch || v.uncertain != tc.uncertain {
				t.Fatalf("timeline %+v: %v", v, err)
			}
		})
	}
}

func TestRenderTimelineShortMix(t *testing.T) {
	windows := func(last string) *bufio.Scanner {
		return bufio.NewScanner(strings.NewReader("frame:0 pts:-12000 pts_time:-0.25\n" +
			"lavfi.astats.Overall.RMS_level=" + last + "\nlavfi.astats.Overall.Number_of_samples=24000\n"))
	}
	for _, tc := range []struct {
		source, result string
		silent         bool
	}{
		{"-49", "-inf", true},
		{"-50", "-inf", false},
		{"-49", "-80", false},
	} {
		var m mixClock
		video := [2]presentation{{timed: true}, {timed: true}}
		err := m.compare([2]*bufio.Scanner{windows(tc.source), windows(tc.result)}, video)
		if err != nil || m.silent != tc.silent {
			t.Fatalf("RMS %s → %s: %+v, %v", tc.source, tc.result, m, err)
		}
	}
}

func TestRenderTimelineStereo(t *testing.T) {
	for _, tool := range []string{"ffmpeg", "ffprobe"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skipf("%s unavailable", tool)
		}
	}
	fixture := func(audio, delay string) (*os.File, media) {
		name := muxFixture(t, "-f", "lavfi", "-i", "color=s=64x48:r=5:d=4", "-itsoffset", delay,
			"-f", "lavfi", "-i", audio, "-c:v", "ffv1", "-c:a", "flac", "-ac", "2")
		f, err := os.Open(name)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { f.Close() })
		m, err := inspect(t.Context(), f)
		if err != nil {
			t.Fatal(err)
		}
		return f, m
	}
	const tone = "sine=sample_rate=48000:duration=4"
	active, a := fixture(tone, "0")
	silent, b := fixture("anullsrc=cl=stereo:r=48000:d=4", "0")
	late, c := fixture(tone, "0.25")
	for _, tc := range []struct {
		name           string
		in, out        *os.File
		source, result media
		status         string
	}{
		{"silent mix", active, silent, a, b, "warning"},
		{"silent original", silent, silent, b, b, "pass"},
		{"offset", active, late, a, c, "fail"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var last engine.Finding
			task := engine.Task{Record: func(f engine.Finding) { last = f }}
			p := renderPlan{tracks: trackPlan{{source: &tc.source.Streams[1], mixBitrate: 128, codec: "flac"}}}
			err := p.validateTimeline(t.Context(), task, tc.source, tc.result, tc.in, tc.out)
			if (err != nil) != (tc.status == "fail") || last.Status != tc.status || !strings.Contains(last.Reason, "stereo") && !strings.Contains(last.Reason, "Stereo") {
				t.Fatalf("last finding %+v; error %v", last, err)
			}
		})
	}
}
