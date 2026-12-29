package processors

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strconv"
	"strings"
)

var errFrameMismatch = errors.New("incomplete frame match")

type similarity struct {
	Mean, Worst float64
	Frames      int64
}

func videoSimilarity(ctx context.Context, source, candidate *os.File, duration float64, progress func(float64)) (similarity, error) {
	// Count before retiming, so progress uses source timestamps. Give both
	// inputs the same clock and one tick per decoded frame, even for VFR.
	// The split outputs keep both decoders running to EOF independently of
	// SSIM's shortest input. A perfect common prefix isn't a complete match.
	const (
		mark   = `metadata=mode=delete,metadata=mode=add:value=1:key=`
		report = `,metadata=mode=print:direct=1:file='pipe\:1':key=`
		align  = `,format=yuv420p10le,settb=1,setpts=N,split`
		graph  = `[0:V:0]setpts=PTS-STARTPTS,` + mark + `source` + report + `source` + align + `[source][a];` +
			`[1:V:0]` + mark + `candidate` + report + `candidate` + align + `[candidate][b];` +
			`[a][b]ssim=shortest=1:repeatlast=0` + report + `lavfi.ssim.All[score]`
	)
	args := []string{"-nostdin", "-v", "error", "-xerror", "-nostats", "-abort_on", "empty_output+empty_output_stream",
		"-filter_complex_threads", "1"}
	for _, fd := range []string{inputFD, outputFD} {
		args = append(args, "-noautorotate", "-err_detect", "explode")
		args = append(args, inputArgsFor(fd)...)
	}
	args = append(args, "-filter_complex", graph, "-map", "[source]", "-map", "[candidate]", "-map", "[score]",
		"-threads:v", "1", "-enc_time_base:v", "1:1", "-fps_mode", "passthrough", "-f", "null", "-")
	cmd := exec.CommandContext(ctx, "ffmpeg", args...)
	stderr := boundedLog{limit: 4096}
	cmd.Stderr, cmd.ExtraFiles = &stderr, []*os.File{source, candidate}
	pipe, err := cmd.StdoutPipe()
	if err != nil {
		return similarity{}, err
	}
	if err := cmd.Start(); err != nil {
		return similarity{}, err
	}
	var stats ssimStats
	if err := stats.read(pipe, duration, progress); err != nil {
		cmd.Process.Kill()
		cmd.Wait()
		return similarity{}, toolError(ctx, "reading FFmpeg SSIM statistics", err, &stderr)
	}
	if err := toolError(ctx, "ffmpeg", cmd.Wait(), &stderr); err != nil {
		return similarity{}, err
	}
	if stderr.buf.Len() != 0 {
		return similarity{}, fmt.Errorf("comparing video: %s", strings.TrimSpace(stderr.buf.String()))
	}
	if stats.compared == 0 || stats.compared != stats.source || stats.compared != stats.candidate {
		return similarity{}, fmt.Errorf("%w: SSIM compared %d frames for %d source and %d candidate frames", errFrameMismatch, stats.compared, stats.source, stats.candidate)
	}
	return similarity{Mean: stats.sum / float64(stats.compared), Worst: stats.worst, Frames: stats.compared}, nil
}

type ssimStats struct {
	source, candidate, compared int64
	sum, worst                  float64
}

// Each metadata filter writes a frame header and one key=value line directly
// to stdout. Only the source header's time is meaningful for progress.
func (s *ssimStats) read(r io.Reader, duration float64, progress func(float64)) error {
	s.worst = 1
	var pts, last float64
	lines := bufio.NewScanner(r)
	for lines.Scan() {
		line := lines.Bytes()
		if bytes.HasPrefix(line, []byte("frame:")) {
			if progress != nil && duration > 0 {
				_, stamp, _ := bytes.Cut(line, []byte("pts_time:"))
				pts = seconds(string(bytes.TrimSpace(stamp)))
			}
			continue
		}
		key, value, _ := bytes.Cut(line, []byte("="))
		switch string(key) {
		case "source":
			s.source++
			if progress != nil && duration > 0 {
				if fraction := min(0.99, pts/duration); fraction-last >= 0.001 {
					progress(fraction)
					last = fraction
				}
			}
		case "candidate":
			s.candidate++
		case "lavfi.ssim.All":
			score, err := strconv.ParseFloat(string(value), 64)
			if err != nil || !(score >= -1 && score <= 1) {
				return fmt.Errorf("invalid SSIM score %q", value)
			}
			s.compared++
			s.sum += score
			s.worst = min(s.worst, score)
		default:
			return fmt.Errorf("unexpected SSIM statistic %q", line)
		}
	}
	return lines.Err()
}
