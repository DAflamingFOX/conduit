package processors

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"

	"conduit/internal/engine"
	"conduit/internal/safefile"
)

const (
	inputFD  = "/proc/self/fd/3"
	outputFD = "/proc/self/fd/4"
	// Allow self-contained media only. In particular, file-only protocols
	// alone would still let playlists, concat and image sequences read peers.
	demuxers = "mov,mp4,m4a,3gp,3g2,mj2,matroska,webm,mpeg,mpegts,mpegvideo,avi,asf,flv,ogg,mxf,h264,hevc,av1,ivf,mp3,aac,flac,wav,aiff,ac3,eac3,opus"
)

func inputArgs() []string {
	return []string{"-max_alloc", "268435456", "-max_pixels", "35651584", "-threads", "2",
		"-max_streams", "64", "-protocol_whitelist", "file", "-format_whitelist", demuxers,
		"-i", inputFD}
}

// Keep draining stderr even after reaching the diagnostic limit. Neither
// malformed media nor a verbose encoder should grow a worker's memory usage.
type boundedLog struct {
	buf   bytes.Buffer
	limit int
}

func (b *boundedLog) Write(p []byte) (int, error) {
	b.buf.Write(p[:min(len(p), b.limit-b.buf.Len())])
	return len(p), nil
}

func toolError(ctx context.Context, tool string, err error, stderr *boundedLog) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if err != nil {
		if msg := strings.TrimSpace(stderr.buf.String()); msg != "" {
			return fmt.Errorf("%s: %w: %s", tool, err, msg)
		}
		return fmt.Errorf("%s: %w", tool, err)
	}
	return nil
}

type stream struct {
	Type        string `json:"codec_type"`
	Codec       string `json:"codec_name"`
	Width       int
	Height      int
	Duration    string
	Frames      string `json:"nb_frames"`
	Disposition struct {
		Attached int `json:"attached_pic"`
	}
}

type media struct {
	Format struct {
		Name     string `json:"format_name"`
		Duration string
	}
	Streams []stream
}

func (m *media) video() *stream {
	for i := range m.Streams {
		s := &m.Streams[i]
		if s.Type == "video" && s.Disposition.Attached == 0 && s.Width > 0 && s.Height > 0 && s.Codec != "" {
			return s
		}
	}
	return nil
}

func seconds(value string) float64 {
	d, err := strconv.ParseFloat(value, 64)
	if err != nil || d <= 0 || math.IsNaN(d) || math.IsInf(d, 0) {
		return 0
	}
	return d
}

func (m *media) duration() float64 {
	if d := seconds(m.Format.Duration); d > 0 {
		return d
	}
	if v := m.video(); v != nil {
		return seconds(v.Duration)
	}
	return 0
}

func inspect(ctx context.Context, in *os.File) (media, error) {
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	args := []string{"-v", "error", "-of", "json", "-show_entries",
		"format=format_name,duration:stream=codec_type,codec_name,width,height,duration,nb_frames:stream_disposition=attached_pic"}
	cmd := exec.CommandContext(ctx, "ffprobe", append(args, inputArgs()...)...)
	out, stderr := boundedLog{limit: 128 << 10}, boundedLog{limit: 4096}
	cmd.Stdout, cmd.Stderr, cmd.ExtraFiles = &out, &stderr, []*os.File{in}
	var m media
	if err := toolError(ctx, "ffprobe", cmd.Run(), &stderr); err != nil {
		return m, err
	}
	err := json.Unmarshal(out.buf.Bytes(), &m)
	return m, err
}

type Probe struct{}

func (Probe) Namespace() string { return "media" }

func (Probe) Analyze(ctx context.Context, path string) (engine.Metadata, error) {
	in, _, err := safefile.Open(path)
	if err != nil {
		return nil, err
	}
	defer in.Close()
	m, err := inspect(ctx, in)
	var exit *exec.ExitError
	if errors.As(err, &exit) {
		// Unrecognized files are normal in a mixed library.
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	meta := engine.Metadata{}
	if m.Format.Name != "" {
		meta["format"] = m.Format.Name
	}
	if d := m.duration(); d > 0 {
		meta["duration"] = strconv.FormatFloat(d, 'f', -1, 64)
	}
	if v := m.video(); v != nil {
		meta["videoCodec"] = v.Codec
		meta["width"] = strconv.Itoa(v.Width)
		meta["height"] = strconv.Itoa(v.Height)
	}
	for _, s := range m.Streams {
		if s.Type == "audio" && s.Codec != "" {
			meta["audioCodec"] = s.Codec
			break
		}
	}
	return meta, nil
}

func encoderCapability(codec string) string { return "encoder:" + codec }

// Discover reports installed encoders, not every codec the binary can decode.
func Discover(ctx context.Context) (capabilities []string, hardware string) {
	capabilities = []string{"file.copy", "file.gzip"}
	hardware = fmt.Sprintf("%s/%s, %d logical CPUs", runtime.GOOS, runtime.GOARCH, runtime.NumCPU())
	for _, pattern := range []string{"/dev/dri/renderD*", "/dev/nvidia[0-9]*"} {
		devices, _ := filepath.Glob(pattern)
		for _, path := range devices {
			hardware += ", " + filepath.Base(path)
		}
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	if exec.CommandContext(ctx, "ffprobe", "-version").Run() != nil {
		return capabilities, hardware
	}
	cmd := exec.CommandContext(ctx, "ffmpeg", "-hide_banner", "-encoders")
	out := boundedLog{limit: 256 << 10}
	cmd.Stdout = &out
	if cmd.Run() != nil {
		return capabilities, hardware
	}
	encoders := make(map[string]bool)
	for line := range strings.Lines(out.buf.String()) {
		fields := strings.Fields(line)
		if len(fields) >= 2 && len(fields[0]) == 6 {
			encoders[fields[1]] = true
		}
	}
	if encoders["mjpeg"] {
		capabilities = append(capabilities, "media.thumbnail")
	}
	if encoders["aac"] && (encoders["libx264"] || encoders["libx265"]) {
		capabilities = append(capabilities, "media.transcode")
		for _, codec := range []string{"libx264", "libx265"} {
			if encoders[codec] {
				capabilities = append(capabilities, encoderCapability(codec))
			}
		}
	}
	return capabilities, hardware
}
