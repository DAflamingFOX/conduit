package processors

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strconv"
	"strings"
)

func dolbyVision(s string) bool {
	if strings.Contains(s, "dolby vision") || strings.Contains(s, "dolbyvision") {
		return true
	}
	// Match the DOVI identifier, not a substring of a person's name in a tag.
	i := strings.Index(s, "dovi")
	return i >= 0 && (i == 0 || s[i-1] < 'a' || s[i-1] > 'z')
}

// Stream-level classification is cheap enough for the library scan. PQ is
// only a candidate for HDR10: dynamic metadata can be in the pictures alone.
func dynamicRange(v *stream) string {
	switch strings.ToLower(v.CodecTag) {
	case "dvhe", "dvh1", "dva1", "dvav", "dav1":
		return "Dolby Vision"
	}
	wide := v.Primaries == "bt2020" || strings.HasPrefix(v.ColorSpace, "bt2020")
	var dynamic bool
	check := func(value string) bool {
		s := strings.ToLower(value)
		if strings.Contains(s, "hdr10") || strings.Contains(s, "hdr_format") {
			wide = true
		}
		if strings.Contains(s, "hdr10+") || strings.Contains(s, "hdr10plus") || strings.Contains(s, "2094-40") ||
			strings.Contains(s, "dynamic hdr") || strings.Contains(s, "hdr dynamic") || strings.Contains(s, "hdr vivid") {
			dynamic = true
		}
		return dolbyVision(s)
	}
	for _, side := range v.SideData {
		if check(side.Type) {
			return "Dolby Vision"
		}
		if side.Type == "Mastering display metadata" || side.Type == "Content light level metadata" {
			wide = true
		}
	}
	for k, value := range v.Tags {
		if check(k) || check(value) {
			return "Dolby Vision"
		}
	}
	switch {
	case dynamic:
		return "HDR"
	case v.ColorTransfer == "arib-std-b67":
		return "HLG"
	case v.ColorTransfer == "smpte2084":
		return "HDR10"
	case wide:
		return "HDR"
	default:
		return "SDR"
	}
}

func hdr10Signals(v *stream) bool {
	return v.PixFmt == "yuv420p10le" && v.ColorTransfer == "smpte2084" && v.Primaries == "bt2020" &&
		v.ColorSpace == "bt2020nc" && v.ColorRange == "tv"
}

type pictureScan struct {
	sdr          bool
	rejectDolby  bool
	rejectUnsafe bool
	rejectHDR    bool
	unsafe       bool
}

func prepareVideo(ctx context.Context, in *os.File, p *renderPlan) error {
	scan := pictureScan{
		sdr:          dynamicRange(p.primary) == "SDR",
		rejectDolby:  p.dolbyVision == "reject",
		rejectUnsafe: p.unsafeVideo == "reject",
		rejectHDR:    p.hdr == "reject",
	}
	h, err := scan.probeHDR(ctx, in, nil)
	if err != nil {
		return err
	}
	if h == nil || (!scan.sdr && !hdr10Signals(p.primary)) {
		p.profile = videoProfile{Codec: "copy"}
		p.guardReason = "unsupported HDR metadata"
		if scan.unsafe {
			p.guardReason = "protected frame properties"
		}
	} else if !scan.sdr {
		p.hdrInfo = h
	}
	return nil
}

// Normalize different container and bitstream denominators to the actual
// AV1 MDCV precision. CLL and FALL are integer cd/m² in both formats.
type hdrMetadata struct {
	display [10]uint32 // G, B, R, white (x,y), max and min luminance
	light   [2]uint16
}

var displayFields = [...]string{"green_x", "green_y", "blue_x", "blue_y", "red_x", "red_y", "white_point_x", "white_point_y", "max_luminance", "min_luminance"}

func (h *hdrMetadata) addSideData(fields map[string]string) bool {
	switch fields["side_data_type"] {
	case "H.26[45] User Data Unregistered SEI message", "CPB properties":
		// Common encoder identification. HDR10+ uses registered ITU-T T.35.
		return true
	case "Content light level metadata":
		cll, err1 := strconv.ParseUint(fields["max_content"], 10, 16)
		fall, err2 := strconv.ParseUint(fields["max_average"], 10, 16)
		if err1 != nil || err2 != nil || cll > 10000 || fall > cll {
			return false
		}
		// A zero MaxCLL/MaxFALL pair signals unspecified levels, just like
		// an absent CLL record. Do not synthesize brightness values.
		light := [2]uint16{uint16(cll), uint16(fall)}
		if h.light != [2]uint16{} && h.light != light {
			return false
		}
		h.light = light
	case "Mastering display metadata":
		var display [10]uint32
		for i, name := range displayFields {
			num, den, _ := strings.Cut(fields[name], "/")
			n, err1 := strconv.ParseUint(num, 10, 32)
			d, err2 := strconv.ParseUint(den, 10, 32)
			if err1 != nil || err2 != nil || d == 0 {
				return false
			}
			scale, limit := uint64(65536), uint64(65535)
			switch name {
			case "max_luminance":
				scale, limit = 256, 10000*256
			case "min_luminance":
				scale, limit = 16384, 10000*16384
			}
			value := (n*scale + d/2) / d
			if value > limit || (value == 0 && name != "min_luminance") {
				return false
			}
			display[i] = uint32(value)
		}
		for i := 0; i < 8; i += 2 {
			if display[i]+display[i+1] > 65536 {
				return false
			}
		}
		if display[9] >= display[8]*64 || (h.display != [10]uint32{} && h.display != display) {
			return false
		}
		h.display = display
	default:
		// Includes Dolby Vision RPU, HDR10+, HDR Vivid and unknown extensions.
		return false
	}
	return true
}

func (h *hdrMetadata) options(video videoProfile) []string {
	args := video.options()
	if h == nil || video.Codec == "copy" {
		return args
	}
	// FFmpeg takes only the last dictionary for a stream. Extend, rather
	// than replace, the profile's tune, grain, lookahead and parallelism.
	for i, arg := range args {
		if arg != "-svtav1-params:v:0" {
			continue
		}
		if d := h.display; d != [10]uint32{} {
			xy := func(j int) float64 { return float64(d[j]) / 65536 }
			args[i+1] += fmt.Sprintf(":mastering-display=G(%.8f,%.8f)B(%.8f,%.8f)R(%.8f,%.8f)WP(%.8f,%.8f)L(%.8f,%.8f)",
				xy(0), xy(1), xy(2), xy(3), xy(4), xy(5), xy(6), xy(7), float64(d[8])/256, float64(d[9])/16384)
		}
		if h.light != [2]uint16{} {
			args[i+1] += fmt.Sprintf(":content-light=%d,%d", h.light[0], h.light[1])
		}
		break
	}
	return append(args, "-color_range:v:0", "tv", "-colorspace:v:0", "bt2020nc", "-color_primaries:v:0", "bt2020", "-color_trc:v:0", "smpte2084")
}

func (h *hdrMetadata) verify(ctx context.Context, out *os.File) (bool, error) {
	got, err := (&pictureScan{}).probeHDR(ctx, out, h)
	return got != nil && *got == *h, err
}

var errUnsupportedHDR = errors.New("unsupported HDR metadata")

// A keyframe sample cannot rule out later dynamic metadata. Stream the
// selected fields for every decoded picture, aborting at the first mismatch.
func (scan *pictureScan) probeHDR(ctx context.Context, f *os.File, want *hdrMetadata) (*hdrMetadata, error) {
	side := "side_data_type,max_content,max_average," + strings.Join(displayFields[:], ",")
	args := []string{"-v", "error", "-select_streams", "V:0", "-show_entries",
		"frame=interlaced_frame,repeat_pict,pix_fmt,color_range,color_space,color_transfer,color_primaries:frame_side_data=" + side + ":stream_side_data=" + side}
	cmd := exec.CommandContext(ctx, "ffprobe", append(args, inputArgs()...)...)
	stderr := boundedLog{limit: 4096}
	cmd.ExtraFiles, cmd.Stderr = []*os.File{f}, &stderr
	pipe, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	h, err := scan.readHDR(pipe, want)
	if err != nil {
		cmd.Process.Kill()
		cmd.Wait()
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if err == errUnsupportedHDR {
			return nil, nil
		}
		return nil, err
	}
	if err := toolError(ctx, "ffprobe", cmd.Wait(), &stderr); err != nil {
		return nil, err
	}
	if stderr.buf.Len() != 0 {
		return nil, fmt.Errorf("reading HDR metadata: %s", strings.TrimSpace(stderr.buf.String()))
	}
	return h, nil
}

func (scan *pictureScan) readHDR(r io.Reader, want *hdrMetadata) (*hdrMetadata, error) {
	var v stream
	var frame, hdr hdrMetadata
	var seen, unsupported bool
	side := make(map[string]string, 11)
	s := bufio.NewScanner(r)
	for s.Scan() {
		key, value, _ := strings.Cut(s.Text(), "=")
		if key == "side_data_type" {
			name := strings.ToLower(value)
			if scan.rejectDolby && dolbyVision(name) {
				return nil, errors.New("Dolby Vision rejected by workflow")
			}
			if protectedSide(name) {
				scan.unsafe = true
			} else if scan.sdr && value != "H.26[45] User Data Unregistered SEI message" && value != "CPB properties" {
				unsupported = true
			}
		}
		switch key {
		case "[FRAME]":
			v, frame = stream{}, hdrMetadata{}
		case "interlaced_frame", "repeat_pict":
			if value != "0" {
				scan.unsafe = true
			}
		case "pix_fmt":
			v.PixFmt = value
			if value != "yuv420p" && value != "yuv420p10le" {
				scan.unsafe = true
			}
		case "color_range":
			v.ColorRange = value
		case "color_space":
			v.ColorSpace = value
		case "color_transfer":
			v.ColorTransfer = value
		case "color_primaries":
			v.Primaries = value
		case "[SIDE_DATA]":
			clear(side)
		case "[/SIDE_DATA]":
			if !scan.sdr && !frame.addSideData(side) {
				unsupported = true
			}
		case "[/FRAME]":
			if scan.sdr {
				unsupported = unsupported || v.PixFmt == "" || dynamicRange(&v) != "SDR"
			} else {
				unsupported = unsupported || !hdr10Signals(&v) || (seen && frame != hdr) || (want != nil && frame != *want)
			}
			hdr, seen = frame, true
		case "[STREAM]":
			// ffprobe emits container metadata after the frames. It may
			// supplement the source but must not contradict the bitstream.
			frame = hdr
		case "[/STREAM]":
			hdr = frame
		default:
			side[key] = value
		}
		if scan.unsafe && scan.rejectUnsafe {
			return nil, errors.New("protected frame properties rejected by workflow")
		}
		if unsupported && scan.rejectHDR {
			return nil, errors.New("unsupported HDR metadata rejected by workflow")
		}
		if (unsupported || scan.unsafe) && !scan.rejectDolby && !scan.rejectUnsafe && !scan.rejectHDR {
			return nil, errUnsupportedHDR
		}
	}
	if err := s.Err(); err != nil {
		return nil, err
	}
	if unsupported || scan.unsafe {
		return nil, errUnsupportedHDR
	}
	if !seen {
		return nil, errors.New("no decoded pictures for video safeguards")
	}
	return &hdr, nil
}
