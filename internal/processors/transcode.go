package processors

import (
	"context"
	"errors"
	"fmt"
	"math"
	"os"
	"strconv"
	"strings"

	"conduit/internal/engine"
	"conduit/internal/safefile"
)

type transcode struct{}

func (transcode) Describe(c engine.Config, _ string) (engine.Spec, error) {
	if len(c) != 4 {
		return engine.Spec{}, errors.New("transcode requires exactly codec, crf, preset and container")
	}
	if c["codec"] != "libx264" && c["codec"] != "libx265" {
		return engine.Spec{}, errors.New("unsupported video encoder")
	}
	crf, err := strconv.ParseUint(c["crf"], 10, 8)
	if err != nil || crf > 51 || len(c["crf"]) > 2 {
		return engine.Spec{}, errors.New("crf must be an integer between 0 and 51")
	}
	switch c["preset"] {
	case "ultrafast", "superfast", "veryfast", "faster", "fast", "medium", "slow", "slower", "veryslow":
	default:
		return engine.Spec{}, errors.New("unsupported encoding preset")
	}
	if c["container"] != "mp4" && c["container"] != "mkv" {
		return engine.Spec{}, errors.New("container must be mp4 or mkv")
	}
	return engine.Spec{
		Extension:   "." + c["container"],
		Requires:    []string{encoderCapability(c["codec"])},
		Replaceable: true,
	}, nil
}

func (p transcode) Run(ctx context.Context, t engine.Task) error {
	c := t.Config
	if _, err := p.Describe(c, ""); err != nil {
		return err
	}
	return transform(ctx, t, func(in, out *os.File, _ int64) error {
		m, err := inspect(ctx, in)
		if err != nil {
			return err
		}
		v := m.video()
		if v == nil {
			return errors.New("no video stream found")
		}
		args := []string{"-map", "0:a?", "-fps_mode", "passthrough",
			"-c:v", c["codec"], "-crf", c["crf"], "-preset", c["preset"], "-c:a", "copy"}
		// Negotiate the input bit depth and chroma format when possible.
		// Odd dimensions require full chroma rather than cropping or padding.
		if v.Width%2 != 0 || v.Height%2 != 0 {
			args = append(args, "-pix_fmt", "yuv444p")
		}
		if c["codec"] == "libx265" {
			args = append(args, "-x265-params", "pools=none:frame-threads=2:log-level=error")
		}
		if c["container"] == "mp4" {
			// Retain all audio tracks. Convert only incompatible ones to AAC.
			i := 0
			for _, s := range m.Streams {
				if s.Type != "audio" {
					continue
				}
				switch s.Codec {
				case "aac", "mp3", "ac3", "eac3", "alac":
				default:
					args = append(args, "-c:a:"+strconv.Itoa(i), "aac")
				}
				i++
			}
			if c["codec"] == "libx265" {
				args = append(args, "-tag:v", "hvc1")
			}
			args = append(args, "-movflags", "+faststart", "-f", "mp4")
		} else {
			args = append(args, "-f", "matroska")
		}
		_, err = ffmpeg(ctx, in, &encode{output: out, options: args, duration: m.duration(), progress: t.Progress})
		return err
	})
}

func audioCount(m media) int {
	n := 0
	for _, s := range m.Streams {
		if s.Type == "audio" {
			n++
		}
	}
	return n
}

// Allow remux time-base rounding and audio padding, not a shorter film.
func durationTolerance(seconds float64) float64 {
	return max(0.1, min(1, seconds*0.02))
}

func (p transcode) Validate(ctx context.Context, t engine.Task) error {
	if _, err := p.Describe(t.Config, ""); err != nil {
		return err
	}
	in, _, err := safefile.Open(t.Input)
	if err != nil {
		return err
	}
	defer in.Close()
	source, err := inspect(ctx, in)
	if err != nil {
		return err
	}
	out, _, err := safefile.Open(t.Output)
	if err != nil {
		return err
	}
	defer out.Close()
	result, err := inspect(ctx, out)
	if err != nil {
		return err
	}
	container, codec := "matroska", "h264"
	if t.Config["container"] == "mp4" {
		container = "mov"
	}
	if t.Config["codec"] == "libx265" {
		codec = "hevc"
	}
	if !strings.HasPrefix(result.Format.Name, container) {
		return errors.New("wrong output container")
	}
	src, dst := source.video(), result.video()
	if src == nil || dst == nil || dst.Codec != codec {
		return fmt.Errorf("expected a %s video stream", codec)
	}
	if src.Width != dst.Width || src.Height != dst.Height {
		return errors.New("output dimensions differ from source")
	}
	if audioCount(source) != audioCount(result) {
		return errors.New("output audio track count differs from source")
	}
	d, actual := source.duration(), result.duration()
	if actual <= 0 || (d > 0 && math.Abs(d-actual) > durationTolerance(d)) {
		return fmt.Errorf("unexpected output duration %.3fs (source %.3fs)", actual, d)
	}
	if a, b := seconds(src.Duration), seconds(dst.Duration); a > 0 && b > 0 && math.Abs(a-b) > durationTolerance(a) {
		return errors.New("output video duration differs from source")
	}
	// Headers can describe a complete stream even when the payload is cut
	// short. Decode to EOF and check the observed frame count and timeline.
	decoded, err := ffmpeg(ctx, out, nil)
	if err != nil {
		return err
	}
	for _, v := range []*stream{src, dst} {
		frames, _ := strconv.ParseInt(v.Frames, 10, 64)
		if decoded.frames == 0 || (frames > 0 && decoded.frames != frames) {
			return fmt.Errorf("unexpected decoded frame count: %d (expected %d)", decoded.frames, frames)
		}
	}
	// FFmpeg may report the timestamp of the last frame, not its end.
	if decoded.seconds+actual/float64(decoded.frames)+durationTolerance(actual) < actual {
		return errors.New("output ended before its declared duration")
	}
	return nil
}
