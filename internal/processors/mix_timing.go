package processors

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"strconv"
	"strings"

	"conduit/internal/engine"
)

// Resample both clocks, not their channel layouts: measuring a downmixed
// reference could hide destructive phase cancellation in the generated mix.
func rmsArgs(index int) []string {
	args := []string{"-nostdin", "-v", "error", "-xerror", "-err_detect", "explode", "-copyts", "-filter_threads", "1"}
	args = append(args, inputArgs()...)
	return append(args, "-map", "0:"+strconv.Itoa(index), "-af",
		"aresample=48000,asetnsamples=n=48000:p=0,ametadata=delete,"+
			"astats=metadata=1:reset=1:measure_perchannel=none:measure_overall=RMS_level+Number_of_samples,"+
			"ametadata=print:file=-", "-f", "null", "-")
}

type rmsWindow struct {
	start, length, level float64
}

func nextWindow(r *bufio.Scanner) (rmsWindow, error) {
	var w rmsWindow
	var started, measured bool
	for r.Scan() {
		line := r.Text()
		if strings.HasPrefix(line, "frame:") {
			_, pts, ok := strings.Cut(line, "pts:")
			fields := strings.Fields(pts)
			if !ok || started || len(fields) == 0 {
				return w, errors.New("invalid audio analysis frame")
			}
			ticks, err := strconv.ParseInt(fields[0], 10, 64)
			if err != nil {
				return w, errors.New("missing audio window timestamp")
			}
			w.start, started = float64(ticks)/48000, true
			continue
		}
		key, value, _ := strings.Cut(line, "=")
		switch key {
		case "lavfi.astats.Overall.RMS_level":
			level, err := strconv.ParseFloat(value, 64)
			// Negative infinity is digital silence, not missing data.
			if err != nil || math.IsNaN(level) || math.IsInf(level, 1) {
				return w, errors.New("invalid RMS level")
			}
			w.level, measured = level, true
		case "lavfi.astats.Overall.Number_of_samples":
			w.length = seconds(value) / 48000
			if w.length <= 0 || w.length > 1 {
				return w, errors.New("invalid RMS sample count")
			}
		}
		if started && measured && w.length > 0 {
			return w, nil
		}
	}
	if err := r.Err(); err != nil {
		return w, err
	}
	if started {
		return w, io.ErrUnexpectedEOF
	}
	return w, io.EOF
}

type mixClock struct {
	windows, longest     int
	startDelta, endDelta float64
	aligned, silent      bool
}

func (m *mixClock) compare(readers [2]*bufio.Scanner, video [2]presentation) error {
	const limit = 0.100000001
	var end [2]float64
	var consecutive int
	var silentDuration, duration float64
	m.aligned = video[0].timed && video[1].timed
	for {
		var pair [2]rmsWindow
		var done [2]bool
		for i, r := range readers {
			w, err := nextWindow(r)
			if err == io.EOF {
				done[i] = true
				continue
			}
			if err != nil {
				return err
			}
			w.start -= video[i].pts
			pair[i] = w
			end[i] = w.start + w.length
		}
		if done[0] && done[1] {
			break
		}
		if done[0] || done[1] {
			// One extra partial window can be encoder priming or padding.
			if m.windows == 0 || max(pair[0].length, pair[1].length) > limit {
				return errors.New("unmatched audio analysis window")
			}
			continue
		}
		a, b := pair[0], pair[1]
		delta := b.start - a.start
		if m.windows == 0 {
			m.startDelta = delta
		}
		if m.aligned && math.Abs(delta) > limit || math.Abs(delta-m.startDelta) > limit {
			return errors.New("generated stereo timing changed relative to video")
		}
		m.windows++
		duration += a.length
		if a.level > -50 && b.level < -80 {
			consecutive++
			silentDuration += a.length
			m.longest = max(m.longest, consecutive)
			m.silent = m.silent || silentDuration >= 3
		} else {
			consecutive, silentDuration = 0, 0
		}
	}
	if m.windows == 0 {
		return errors.New("missing generated stereo analysis")
	}
	m.endDelta = end[1] - end[0]
	if m.aligned && math.Abs(m.endDelta) > limit || math.Abs(m.endDelta-m.startDelta) > limit {
		return errors.New("generated stereo end or duration changed")
	}
	m.silent = m.silent || duration < 3 && consecutive == m.windows
	return nil
}

func (v videoClock) validateMix(ctx context.Context, t engine.Task, track *plannedTrack, dst *stream, in, out *os.File) error {
	indices := [2]int{track.source.Index, dst.Index}
	data := map[string]any{"sourceIndex": indices[0], "outputIndex": indices[1]}
	// trackPlan.validate has already checked the configured codec and count.
	if dst.ChannelLayout != "stereo" {
		t.Find("timing", "warning", "Generated stereo layout not proven; staging only", data)
	}
	var m mixClock
	err := compareTimelines(ctx, "ffmpeg", in, out, func(i int) []string {
		return rmsArgs(indices[i])
	}, func(readers [2]*bufio.Scanner) error {
		return m.compare(readers, v.first)
	})
	if err != nil {
		t.Find("timing", "fail", "Generated stereo timing or RMS analysis failed", data)
		return fmt.Errorf("audio stream %d: %w", dst.Index, err)
	}
	data["windows"], data["silentWindows"] = m.windows, m.longest
	if m.aligned {
		data["startDeltaMs"], data["endDeltaMs"] = m.startDelta*1000, m.endDelta*1000
	}
	switch {
	case !m.aligned:
		t.Find("timing", "warning", "Cannot establish audio offset relative to video; staging only", data)
	case m.silent:
		t.Find("timing", "warning", "Generated stereo silent during active source audio; staging only", data)
	default:
		t.Find("timing", "pass", "Stereo timing and RMS windows match safety limits; lip sync not assessed", data)
	}
	return nil
}
