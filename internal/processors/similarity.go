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

var errFrameMismatch = errors.New("incomplete frame match")

type sceneScore struct {
	Start  float64 `json:"start"`
	End    float64 `json:"end"`
	Frames int64   `json:"frames"`
	Mean   float64 `json:"meanSSIM"`
}

type similarity struct {
	Mean   float64      `json:"meanSSIM"`
	Worst  float64      `json:"worstSSIM"`
	P01    float64      `json:"p01SSIM"`
	Frames int64        `json:"frames"`
	Scene  *float64     `json:"sceneSSIM,omitempty"`
	Scenes []sceneScore `json:"scenes,omitempty"`
	review engine.Quality
}

func recordQuality(ctx context.Context, t engine.Task, q engine.Quality) {
	if collector := engine.Collector(ctx); collector != nil {
		q.Version = 1
		q.Digest = collector.Digest()
		t.Find("quality", "pass", "Measured replacement quality", q)
	}
}

func (p renderPlan) assessQuality(ctx context.Context, in, out *os.File, duration float64, progress func(float64)) (string, error) {
	if !p.qualityEnabled() {
		return "", nil
	}
	t := engine.Task{Record: p.record}
	score, err := videoSimilarity(ctx, in, out, duration, progress, p.scene > 0)
	if errors.Is(err, errFrameMismatch) {
		t.Find("quality", "fail", "mismatch", nil)
		return err.Error(), nil
	}
	if err != nil {
		t.Find("quality", "fail", "unavailable", nil)
		return "", err
	}
	if (p.mean > 0 && score.Mean < p.mean) || (p.worst > 0 && score.Worst < p.worst) ||
		(p.p01 > 0 && score.P01 < p.p01) || (p.scene > 0 && *score.Scene < p.scene) {
		t.Find("quality", "fail", "below", score)
		reason := fmt.Sprintf("SSIM below threshold (mean %.6f, worst %.6f, p01 %.4f", score.Mean, score.Worst, score.P01)
		if score.Scene != nil {
			reason += fmt.Sprintf(", scene %.6f", *score.Scene)
		}
		return reason + ")", nil
	}
	t.Find("quality", "pass", "met", score)
	recordQuality(ctx, t, score.review)
	return "", nil
}

func videoSimilarity(ctx context.Context, source, candidate *os.File, duration float64, progress func(float64), scenes bool) (similarity, error) {
	// Count before retiming, so progress uses source timestamps. Give both
	// inputs the same clock and one tick per decoded frame, even for VFR.
	// The split outputs keep both decoders running to EOF independently of
	// SSIM's shortest input. A perfect common prefix isn't a complete match.
	const (
		mark   = `metadata=mode=delete,metadata=mode=add:value=1:key=`
		report = `,metadata=mode=print:direct=1:file='pipe\:1':key=`
		align  = `,format=yuv420p10le,settb=1,setpts=N,split`
	)
	sourceMark := mark + `source` + report + `source`
	if scenes {
		sourceMark = `metadata=mode=delete,scdet=threshold=10` + report + `lavfi.scd.score`
	}
	// Multiplex the three metadata streams directly onto one continuously
	// drained pipe. The single filter thread writes whole records in order.
	// Read integer microseconds: metadata's pts_time loses precision on
	// long movies. Change the time base only after subtracting the origin.
	graph := `[0:V:0]setpts=PTS-STARTPTS,settb=AVTB,` + sourceMark + align + `[source][a];` +
		`[1:V:0]` + mark + `candidate` + report + `candidate` + align + `[candidate][b];` +
		`[a][b]ssim=shortest=1:repeatlast=0` + report + `lavfi.ssim.All[score]`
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
	stats := ssimStats{scenes: scenes, collector: engine.Collector(ctx)}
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
	return stats.result()
}

type sceneFrame struct {
	pts float64
	cut bool
}

type ssimStats struct {
	source, candidate, compared int64
	sum                         float64
	collector                   engine.FrameCollector
	review                      engine.Quality
	histogram                   [20001]int64 // [-1, 1] inclusive
	scenes                      bool
	pending                     [1024]sceneFrame
	current                     sceneScore
	lowest                      []sceneScore
}

func (s *ssimStats) finishScene() {
	scene := s.current
	if scene.Frames == 0 {
		return
	}
	scene.Mean /= float64(scene.Frames)
	i := 0
	for i < len(s.lowest) && s.lowest[i].Mean <= scene.Mean {
		i++
	}
	if i < 5 {
		if len(s.lowest) < 5 {
			s.lowest = append(s.lowest, sceneScore{})
		}
		copy(s.lowest[i+1:], s.lowest[i:])
		s.lowest[i] = scene
	}
}

func (s *ssimStats) add(score float64) error {
	frame := s.pending[s.compared%int64(len(s.pending))]
	measured := engine.Frame{Ordinal: int(s.compared), Time: frame.pts, Score: score}
	if s.compared == 0 || score < s.review.Worst.Score {
		s.review.Worst = measured
	}
	if score < 0.80 && s.collector != nil {
		if err := s.collector.Add(measured); err != nil {
			return err
		}
		s.review.Count++
	}
	if s.scenes {
		if s.compared == 0 || frame.cut {
			s.finishScene()
			s.current = sceneScore{Start: frame.pts}
		}
		s.current.Frames++
		s.current.End = frame.pts
		s.current.Mean += score
	}
	s.compared++
	s.sum += score
	// Correct binary round-off at exact decimal boundaries.
	bin := math.Floor(math.Nextafter(score*10000, math.Inf(1)))
	s.histogram[int(bin)+10000]++
	return nil
}

func (s *ssimStats) result() (similarity, error) {
	if s.compared == 0 || s.compared != s.source || s.compared != s.candidate {
		return similarity{}, fmt.Errorf("%w: SSIM compared %d frames for %d source and %d candidate frames", errFrameMismatch, s.compared, s.source, s.candidate)
	}
	s.review.Mean = s.sum / float64(s.compared)
	result := similarity{Mean: s.review.Mean, Worst: s.review.Worst.Score, Frames: s.compared, review: s.review}
	rank := (s.compared + 99) / 100
	for bin, count := range s.histogram {
		rank -= count
		if rank <= 0 {
			result.P01 = float64(bin-10000) / 10000
			break
		}
	}
	if s.scenes {
		s.finishScene()
		result.Scenes = s.lowest
		result.Scene = &s.lowest[0].Mean
	}
	return result, nil
}

func (s *ssimStats) read(r io.Reader, duration float64, progress func(float64)) error {
	var last, previousPTS float64
	lines := bufio.NewScanner(r)
	for lines.Scan() {
		header, ok := strings.CutPrefix(lines.Text(), "frame:")
		number, _, _ := strings.Cut(header, " ")
		ordinal, err := strconv.ParseInt(number, 10, 64)
		if !ok || err != nil || !lines.Scan() {
			return errors.New("incomplete SSIM metadata")
		}
		key, value, _ := strings.Cut(lines.Text(), "=")
		switch key {
		case "source", "lavfi.scd.score":
			if ordinal != s.source || s.scenes != (key == "lavfi.scd.score") {
				return errors.New("misaligned SSIM source metadata")
			}
			if ordinal-s.compared >= int64(len(s.pending)) {
				return fmt.Errorf("%w: source exceeded SSIM alignment window", errFrameMismatch)
			}
			_, rest, _ := strings.Cut(header, "pts:")
			stamp, _, _ := strings.Cut(strings.TrimSpace(rest), " ")
			micros, err := strconv.ParseInt(stamp, 10, 64)
			pts := float64(micros) / 1e6
			if err != nil || pts < previousPTS || (ordinal == 0 && micros != 0) {
				return errors.New("invalid SSIM source timestamp")
			}
			previousPTS = pts
			frame := sceneFrame{pts: pts}
			if s.scenes {
				change, err := strconv.ParseFloat(value, 64)
				if err != nil || !(change >= 0 && change <= 100) {
					return errors.New("invalid scene score")
				}
				frame.cut = change >= 10
			}
			s.pending[ordinal%int64(len(s.pending))] = frame
			s.source++
			if progress != nil && duration > 0 {
				if fraction := min(0.99, pts/duration); fraction-last >= 0.001 {
					progress(fraction)
					last = fraction
				}
			}
		case "candidate":
			if ordinal != s.candidate {
				return errors.New("misaligned SSIM candidate metadata")
			}
			s.candidate++
		case "lavfi.ssim.All":
			_, rest, _ := strings.Cut(header, "pts:")
			pts, _, _ := strings.Cut(strings.TrimSpace(rest), " ")
			tick, err := strconv.ParseInt(pts, 10, 64)
			if err != nil || tick != ordinal || ordinal != s.compared || ordinal >= min(s.source, s.candidate) {
				return errors.New("misaligned SSIM score")
			}
			score, err := strconv.ParseFloat(value, 64)
			if err != nil || !(score >= -1 && score <= 1) {
				return fmt.Errorf("invalid SSIM score %q", value)
			}
			if err := s.add(score); err != nil {
				return err
			}
		default:
			return fmt.Errorf("unexpected SSIM statistic %q", key)
		}
	}
	return lines.Err()
}
