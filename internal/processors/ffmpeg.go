package processors

import (
	"bufio"
	"context"
	"fmt"
	"os"
	"os/exec"
	"strconv"
	"strings"
)

type stats struct {
	frames  int64
	seconds float64
}

type encode struct {
	output     *os.File
	seek       int // source sample start, seconds
	options    []string
	autorotate bool
	sparse     bool // subtitle tracks and font attachments may have no packets
	duration   float64
	progress   func(float64)
}

// A nil output runs a strict decode to the null muxer for server validation.
// Only descriptors cross the process boundary; a filename cannot be parsed
// as an option, a URL, or a sequence pattern by either FFmpeg tool.
func ffmpeg(ctx context.Context, in *os.File, enc *encode) (stats, error) {
	var result stats
	abortOn := "empty_output+empty_output_stream"
	if enc != nil && enc.sparse {
		abortOn = "empty_output"
	}
	args := []string{"-nostdin", "-v", "error", "-xerror", "-nostats", "-stats_period", "0.25",
		"-abort_on", abortOn, "-progress", "pipe:1", "-filter_threads", "1"}
	if enc == nil {
		args = append(args, "-err_detect", "explode")
	}
	if enc == nil || !enc.autorotate {
		args = append(args, "-noautorotate")
	}
	if enc != nil && enc.seek > 0 {
		args = append(args, "-ss", strconv.Itoa(enc.seek))
	}
	args = append(args, inputArgs()...)
	video := "0:V:0"
	if enc == nil {
		video = "0:V"
	}
	args = append(args, "-map", video, "-threads:v", "2", "-threads:a", "1")
	files := []*os.File{in}
	if enc != nil {
		args = append(args, enc.options...)
		// -y applies only to the already exclusively created descriptor.
		files = append(files, enc.output)
		args = append(args, "-y", outputFD)
	} else {
		// Don't round variable-rate video to a guessed constant frame rate.
		args = append(args, "-map", "0:a?", "-enc_time_base:v", "1:1000", "-fps_mode", "passthrough", "-f", "null", "-")
	}
	cmd := exec.CommandContext(ctx, "ffmpeg", args...)
	stderr := boundedLog{limit: 4096}
	cmd.Stderr, cmd.ExtraFiles = &stderr, files
	pipe, err := cmd.StdoutPipe()
	if err != nil {
		return result, err
	}
	if err := cmd.Start(); err != nil {
		return result, err
	}
	lines := bufio.NewScanner(pipe)
	for lines.Scan() {
		key, value, _ := strings.Cut(lines.Text(), "=")
		switch key {
		case "frame":
			result.frames, _ = strconv.ParseInt(strings.TrimSpace(value), 10, 64)
		case "out_time_us":
			us, err := strconv.ParseInt(value, 10, 64)
			if err == nil && float64(us)/1e6 > result.seconds {
				result.seconds = float64(us) / 1e6
				if enc != nil && enc.progress != nil && enc.duration > 0 {
					enc.progress(min(0.99, result.seconds/enc.duration))
				}
			}
		}
	}
	if err := lines.Err(); err != nil {
		cmd.Process.Kill()
		cmd.Wait()
		return result, err
	}
	if err := toolError(ctx, "ffmpeg", cmd.Wait(), &stderr); err != nil {
		return result, err
	}
	// Some demuxers log premature EOF but still exit successfully.
	if enc == nil && stderr.buf.Len() != 0 {
		return result, fmt.Errorf("decoding output: %s", strings.TrimSpace(stderr.buf.String()))
	}
	return result, nil
}
