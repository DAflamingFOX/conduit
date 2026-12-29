package processors

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"os/exec"
	"strconv"
	"strings"

	"conduit/internal/engine"
)

// Consume the two decoders in lockstep. Neither pipe needs to buffer a movie;
// on any discrepancy kill both processes before waiting on either one.
func compareTimelines(ctx context.Context, tool string, in, out *os.File, args func(int) []string, compare func([2]*bufio.Scanner) error) error {
	ctx, cancel := context.WithCancel(ctx)
	var cmds [2]*exec.Cmd
	var logs [2]boundedLog
	var readers [2]*bufio.Scanner
	defer func() {
		cancel()
		for _, cmd := range cmds {
			if cmd != nil && cmd.ProcessState == nil {
				_ = cmd.Wait()
			}
		}
	}()
	for i, file := range []*os.File{in, out} {
		cmd := exec.CommandContext(ctx, tool, args(i)...)
		logs[i].limit = 4096
		cmd.ExtraFiles, cmd.Stderr = []*os.File{file}, &logs[i]
		pipe, err := cmd.StdoutPipe()
		if err != nil {
			return err
		}
		if err := cmd.Start(); err != nil {
			return err
		}
		cmds[i], readers[i] = cmd, bufio.NewScanner(pipe)
	}
	if err := compare(readers); err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return err
	}
	for i, cmd := range cmds {
		if err := toolError(ctx, tool, cmd.Wait(), &logs[i]); err != nil {
			return err
		}
		if logs[i].buf.Len() != 0 {
			return fmt.Errorf("%s reported timeline decode errors", tool)
		}
	}
	return nil
}

func timelineTick(base string) float64 {
	n, d, ok := strings.Cut(base, "/")
	if !ok || seconds(d) == 0 {
		return 0
	}
	return seconds(n) / seconds(d)
}

type presentation struct {
	pts, duration float64
	timed         bool
}

// Keep section delimiters: a frame missing every timestamp is still a frame.
func nextPresentation(r *bufio.Scanner) (presentation, error) {
	var f presentation
	started := false
	for r.Scan() {
		line := r.Text()
		switch line {
		case "[FRAME]":
			started = true
		case "[/FRAME]":
			return f, nil
		default:
			key, value, _ := strings.Cut(line, "=")
			switch key {
			case "pts_time":
				pts, err := strconv.ParseFloat(value, 64)
				if err == nil && !math.IsNaN(pts) && !math.IsInf(pts, 0) {
					f.pts, f.timed = pts, true
				}
			case "duration_time", "pkt_duration_time":
				f.duration = seconds(value)
			}
		}
	}
	if err := r.Err(); err != nil {
		return f, err
	}
	if started {
		return f, io.ErrUnexpectedEOF
	}
	return f, io.EOF
}

type videoClock struct {
	first     [2]presentation
	frames    int
	maxDelta  float64
	uncertain bool
}

func (v *videoClock) compare(readers [2]*bufio.Scanner, tolerance float64) error {
	var last [2]presentation
	for {
		a, ea := nextPresentation(readers[0])
		b, eb := nextPresentation(readers[1])
		if ea == io.EOF && eb == io.EOF {
			break
		}
		if ea == io.EOF || eb == io.EOF {
			return fmt.Errorf("decoded video frame count differs after %d frames", v.frames)
		}
		if ea != nil || eb != nil {
			return errors.Join(ea, eb)
		}
		pair := [2]presentation{a, b}
		if v.frames == 0 {
			v.first = pair
		}
		v.frames++
		for i, f := range pair {
			if !f.timed {
				v.uncertain = true
			} else if last[i].timed && last[i].pts > f.pts {
				return errors.New("non-monotonic decoded video presentation")
			}
		}
		last = pair
		if a.timed && b.timed && v.first[0].timed && v.first[1].timed {
			delta := math.Abs((a.pts - v.first[0].pts) - (b.pts - v.first[1].pts))
			v.maxDelta = max(v.maxDelta, delta)
			if delta > tolerance+1e-9 {
				return fmt.Errorf("video presentation changed at decoded frame %d", v.frames)
			}
		}
	}
	if v.frames == 0 {
		return errors.New("missing decoded video frames")
	}
	a, b := last[0], last[1]
	if a.duration == 0 || b.duration == 0 {
		v.uncertain = true
	} else if a.timed && b.timed && v.first[0].timed && v.first[1].timed {
		delta := math.Abs((a.pts - v.first[0].pts + a.duration) - (b.pts - v.first[1].pts + b.duration))
		v.maxDelta = max(v.maxDelta, delta)
		if delta > tolerance+1e-9 {
			return errors.New("decoded video end changed")
		}
	}
	return nil
}

// Browser playback begins on the file clock; the first video frame may
// follow an audio preroll. Container start can itself be negative.
func videoOffset(first presentation, start string) float64 {
	origin, err := strconv.ParseFloat(start, 64)
	if err != nil || math.IsNaN(origin) || math.IsInf(origin, 0) {
		origin = 0
	}
	return max(0, first.pts-origin)
}

func (p renderPlan) validateTimeline(ctx context.Context, t engine.Task, source, result media, in, out *os.File) error {
	a, b := source.video(), result.video()
	x, y := timelineTick(a.TimeBase), timelineTick(b.TimeBase)
	tolerance := min(0.010, max(0.002, x, y))
	clock := videoClock{uncertain: x == 0 || y == 0}
	err := compareTimelines(ctx, "ffprobe", in, out, func(int) []string {
		args := []string{"-v", "error", "-select_streams", "V:0", "-show_frames", "-show_entries", "frame=pts_time,duration_time,pkt_duration_time:frame_side_data="}
		return append(args, inputArgs()...)
	}, func(readers [2]*bufio.Scanner) error {
		return clock.compare(readers, tolerance)
	})
	data := map[string]any{"sourceIndex": a.Index, "outputIndex": b.Index, "toleranceMs": tolerance * 1000}
	if clock.frames > 0 {
		data["frames"] = clock.frames
		if !clock.uncertain {
			data["maxDeltaMs"] = clock.maxDelta * 1000
			data["sourceOffset"] = videoOffset(clock.first[0], source.Format.Start)
			data["resultOffset"] = videoOffset(clock.first[1], result.Format.Start)
		}
	}
	if err != nil {
		t.Find("timing", "fail", "Decoded video timeline validation failed", data)
		return err
	}
	if clock.uncertain {
		t.Find("timing", "warning", "Incomplete video presentation timing; staging only", data)
	} else {
		t.Find("timing", "pass", "Decoded video presentations and end match", data)
	}
	for track, dst := range p.tracks.mapped(result) {
		if track.mixBitrate != 0 {
			if err := clock.validateMix(ctx, t, track, dst, in, out); err != nil {
				return err
			}
		}
	}
	return nil
}
