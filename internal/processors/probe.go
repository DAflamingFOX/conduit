package processors

import (
	"bytes"
	"context"
	"crypto/sha256"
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
	return inputArgsFor(inputFD)
}

func inputArgsFor(fd string) []string {
	return []string{"-max_alloc", "268435456", "-max_pixels", "35651584", "-threads", "2",
		"-max_streams", "64", "-protocol_whitelist", "file", "-format_whitelist", demuxers,
		"-i", fd}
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

type streamSideData struct {
	Type          string `json:"side_data_type"`
	Rotation      int
	DisplayMatrix string `json:"displaymatrix"`
	StereoType    string `json:"type"`
	Inverted      int
	Hash          [sha256.Size]byte
}

func (s *streamSideData) UnmarshalJSON(raw []byte) error {
	type fields streamSideData
	if err := json.Unmarshal(raw, (*fields)(s)); err != nil {
		return err
	}
	var compact bytes.Buffer
	if err := json.Compact(&compact, raw); err != nil {
		return err
	}
	s.Hash = sha256.Sum256(compact.Bytes())
	return nil
}

type stream struct {
	Index         int
	Type          string `json:"codec_type"`
	Codec         string `json:"codec_name"`
	CodecTag      string `json:"codec_tag_string"`
	Width         int
	Height        int
	Duration      string
	Frames        string `json:"nb_frames"`
	PixFmt        string `json:"pix_fmt"`
	BitRate       string `json:"bit_rate"`
	FieldOrder    string `json:"field_order"`
	Profile       string
	BitsRaw       string `json:"bits_per_raw_sample"`
	TimeBase      string `json:"time_base"`
	FrameRate     string `json:"r_frame_rate"`
	AvgFrameRate  string `json:"avg_frame_rate"`
	SampleRate    string `json:"sample_rate"`
	StartTime     string `json:"start_time"`
	ExtraSize     int64  `json:"extradata_size"`
	Aspect        string `json:"sample_aspect_ratio"`
	ColorRange    string `json:"color_range"`
	ColorSpace    string `json:"color_space"`
	ColorTransfer string `json:"color_transfer"`
	Primaries     string `json:"color_primaries"`
	Channels      int
	ChannelLayout string `json:"channel_layout"`
	Tags          map[string]string
	ExtraHash     string           `json:"extradata_hash"`
	SideData      []streamSideData `json:"side_data_list"`
	Disposition   struct {
		Default         int
		Original        int
		Dub             int
		Comment         int
		Forced          int
		HearingImpaired int `json:"hearing_impaired"`
		VisualImpaired  int `json:"visual_impaired"`
		Attached        int `json:"attached_pic"`
		Lyrics          int
		Karaoke         int
		CleanEffects    int `json:"clean_effects"`
		TimedThumbnails int `json:"timed_thumbnails"`
		Captions        int
		Descriptions    int
		Metadata        int
		Dependent       int
		StillImage      int `json:"still_image"`
		NonDiegetic     int `json:"non_diegetic"`
		Multilayer      int
	}
}

type media struct {
	matroska bool // concrete EBML DocType for previews; FFprobe groups MKV with WebM
	Format   struct {
		Name     string `json:"format_name"`
		Start    string `json:"start_time"`
		Duration string
		Tags     map[string]string
	}
	Streams  []stream
	Chapters []struct {
		Start string `json:"start_time"`
		End   string `json:"end_time"`
		Tags  map[string]string
	}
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
	args := []string{"-v", "error", "-of", "json", "-show_data_hash", "sha256", "-show_entries",
		"format=format_name,start_time,duration:format_tags:chapter=start_time,end_time:chapter_tags=title:stream_tags:" +
			"stream_side_data:" +
			"stream=index,codec_type,codec_name,codec_tag_string,width,height,duration,nb_frames,bit_rate,pix_fmt,field_order,sample_aspect_ratio," +
			"color_range,color_space,color_transfer,color_primaries,channels,channel_layout,extradata_hash," +
			"profile,bits_per_raw_sample,time_base,r_frame_rate,avg_frame_rate,start_time,sample_rate,extradata_size:stream_disposition"}
	cmd := exec.CommandContext(ctx, "ffprobe", append(args, inputArgs()...)...)
	out, stderr := boundedLog{limit: 512 << 10}, boundedLog{limit: 4096}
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
		// Scans pass a pinned descriptor. Use its name only to distinguish
		// damaged media from ordinary non-media in a mixed library.
		name, _ := os.Readlink(safefile.Path(in))
		switch strings.ToLower(filepath.Ext(strings.TrimSuffix(name, " (deleted)"))) {
		case ".mkv", ".mk3d", ".mka", ".webm", ".mp4", ".mov", ".m4v", ".m4a", ".3gp", ".3g2",
			".mpeg", ".mpg", ".vob", ".m2ts", ".mts", ".ts", ".avi", ".asf", ".wmv", ".flv",
			".ogg", ".ogv", ".mxf", ".h264", ".h265", ".hevc", ".av1", ".ivf", ".mp3", ".aac",
			".flac", ".wav", ".aiff", ".ac3", ".eac3", ".opus":
			return nil, errors.New("media probe failed: damaged or unsupported input")
		}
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
		meta["dynamicRange"] = dynamicRange(v)
		bitrate := v.BitRate
		if bitrate == "" {
			bitrate = trackTag(v.Tags, "BPS")
		}
		if n, err := strconv.ParseUint(bitrate, 10, 64); err == nil && n > 0 {
			meta["videoBitrate"] = bitrate
		}
		meta["width"] = strconv.Itoa(v.Width)
		meta["height"] = strconv.Itoa(v.Height)
	}
	var audio, subs []string
	for i := range m.Streams {
		s := &m.Streams[i]
		if s.Type != "audio" && s.Type != "subtitle" {
			continue
		}
		lang := languageCode(trackTag(s.Tags, "language"))
		if lang == "" {
			lang = "und"
		}
		if s.Type == "audio" {
			if meta["audioCodec"] == "" {
				meta["audioCodec"] = s.Codec
			}
			audio = append(audio, fmt.Sprintf("%s %s (%d ch)", lang, s.Codec, s.Channels))
		} else {
			subs = append(subs, lang+" "+s.Codec)
		}
	}
	if len(audio) > 0 {
		meta["audioTracks"] = strings.Join(audio, ", ")
	}
	if len(subs) > 0 {
		meta["subtitleTracks"] = strings.Join(subs, ", ")
	}
	return meta, nil
}

func encoderCapability(codec string) string { return "encoder:" + codec }

// Discover reports installed encoders, not every codec the binary can decode.
func Discover(ctx context.Context) (capabilities []string, hardware string) {
	capabilities = []string{"file.copy", "file.gzip", "flow.graph"}
	hardware = fmt.Sprintf("%s/%s, %d logical CPUs", runtime.GOOS, runtime.GOARCH, runtime.NumCPU())
	// Container quotas may be smaller than the host CPU count.
	if raw, err := os.ReadFile("/sys/fs/cgroup/cpu.max"); err == nil {
		var quota, period int64
		if _, err := fmt.Sscan(string(raw), &quota, &period); err == nil && period > 0 {
			hardware += fmt.Sprintf(", %g CPU quota", float64(quota)/float64(period))
		}
	}
	if raw, err := os.ReadFile("/sys/fs/cgroup/memory.max"); err == nil {
		if limit, err := strconv.ParseUint(strings.TrimSpace(string(raw)), 10, 64); err == nil {
			hardware += fmt.Sprintf(", %.1f GB memory limit", float64(limit)/1e9)
		}
	}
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
	}
	capabilities = append(capabilities, "media.render", "media.render.v2", "media.render.v3")
	for _, codec := range []string{"libx264", "libx265", "libsvtav1", "aac", "libopus", "ass", "mov_text"} {
		if encoders[codec] {
			capabilities = append(capabilities, encoderCapability(codec))
		}
	}
	filters := boundedLog{limit: 256 << 10}
	cmd = exec.CommandContext(ctx, "ffmpeg", "-hide_banner", "-filters")
	cmd.Stdout = &filters
	if cmd.Run() == nil && bytes.Contains(filters.buf.Bytes(), []byte(" ssim ")) && bytes.Contains(filters.buf.Bytes(), []byte(" metadata ")) {
		capabilities = append(capabilities, "filter:ssim")
		if bytes.Contains(filters.buf.Bytes(), []byte(" scdet ")) {
			capabilities = append(capabilities, "filter:scdet")
		}
	}
	return capabilities, hardware
}
