package processors

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strconv"
)

type sampleSettings struct {
	start, duration int
}

// open makes the same temporary source for rendering and independent validation.
// Stream copy starts at the preceding keyframe, retaining the original A/V sync.
func (s sampleSettings) open(ctx context.Context, in *os.File, dir string) (*os.File, error) {
	m, err := inspect(ctx, in)
	if err != nil {
		return nil, fmt.Errorf("reading sample source: %w", err)
	}
	if m.video() == nil {
		return nil, errors.New("sample source has no readable video")
	}
	if d := m.duration(); d > 0 && float64(s.start) >= d {
		return nil, fmt.Errorf("sample start %ds is at or beyond the end of the source", s.start)
	}
	// The default MKV plan keeps every track, including attachments, and
	// converts MOV text to ASS. Apply the user's selection only after sampling.
	c, err := parseRender(nil)
	if err != nil {
		return nil, err
	}
	plan, err := c.plan(m)
	if err != nil {
		return nil, err
	}
	out, err := os.CreateTemp(dir, ".sample-*.mkv")
	if err != nil {
		return nil, err
	}
	defer out.Close()
	// Unlink before starting FFmpeg, so even a killed job leaves no clip.
	if err := os.Remove(out.Name()); err != nil {
		return nil, err
	}

	// A seek past the last video frame can still copy an earlier keyframe
	// and trailing audio. Decode one frame at the requested offset to the
	// first (null) output, whose frame count FFmpeg reports in its progress.
	length := strconv.Itoa(s.duration)
	args := []string{"-t", length, "-frames:v", "1", "-f", "null", "-", "-t", length, "-map", "0:V:0"}
	args = append(args, plan.options(videoProfile{Codec: "copy"})...)
	result, err := ffmpeg(ctx, in, &encode{output: out, seek: s.start, options: args, sparse: true})
	if err != nil {
		return nil, fmt.Errorf("reading video sample at %ds: %w", s.start, err)
	}
	if result.frames == 0 {
		return nil, fmt.Errorf("no readable video at sample start %ds", s.start)
	}
	return os.Open(fmt.Sprintf("/proc/self/fd/%d", out.Fd()))
}
