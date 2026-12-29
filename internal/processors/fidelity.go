package processors

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"math"
	"os"
	"slices"
	"strconv"
	"unicode/utf8"

	"conduit/internal/engine"
)

type subtitleCue struct {
	start, duration float64
	hash            [sha256.Size]byte
}

var emptyMOVText = sha256.Sum256([]byte{0, 0})

func nextCue(cues *[]subtitleCue, codec string) (subtitleCue, bool) {
	for len(*cues) > 0 {
		cue := (*cues)[0]
		*cues = (*cues)[1:]
		if codec != "mov_text" || cue.hash != emptyMOVText {
			return cue, true
		}
	}
	return subtitleCue{}, false
}

// Compare each cue to the video origin in its own container. Remuxes can
// shift every stream together and MOV inserts empty end-of-cue samples.
func compareCues(ctx context.Context, src, dst *stream, a, b, videoA, videoB *payload) (int, error) {
	var left, right []subtitleCue
	if a != nil {
		left = a.cues
		if int64(len(left)) != a.count {
			return 0, errors.New("missing source subtitle measurements")
		}
	}
	if b != nil {
		right = b.cues
		if int64(len(right)) != b.count {
			return 0, errors.New("missing output subtitle measurements")
		}
	}
	for n := 0; ; n++ {
		if err := ctx.Err(); err != nil {
			return n, err
		}
		x, hasX := nextCue(&left, src.Codec)
		y, hasY := nextCue(&right, dst.Codec)
		if hasX != hasY {
			return n, errors.New("subtitle cue count changed")
		}
		if !hasX {
			return n, nil
		}
		if src.Codec == dst.Codec && x.hash != y.hash {
			return n, errors.New("copied subtitle payload changed")
		}
		if videoA == nil || videoB == nil || !videoA.timed || !videoB.timed || math.IsNaN(x.start) || math.IsNaN(y.start) {
			return n, errors.New("missing subtitle or video timing")
		}
		// Bitmap subtitles such as PGS have no packet duration in FFprobe.
		// A same-codec copy already matched the packet payload hash, so compare
		// the known start offset and accept only when both durations are absent.
		// Conversions still require positive durations on both sides.
		hasDuration := x.duration > 0 && y.duration > 0
		if !hasDuration && !(src.Codec == dst.Codec && math.IsNaN(x.duration) && math.IsNaN(y.duration)) {
			return n, errors.New("missing subtitle or video timing")
		}
		start := (x.start - videoA.first) - (y.start - videoB.first)
		// FFprobe outputs times to six decimal places. Round off only the
		// floating point noise at the inclusive 50 ms boundary.
		if !(math.Abs(start) <= 0.050000001) ||
			hasDuration && !(math.Abs(start+x.duration-y.duration) <= 0.050000001) {
			return n, errors.New("subtitle cue timing changed or unavailable")
		}
	}
}

func displayData(s *stream) []streamSideData {
	var data []streamSideData
	for _, d := range s.SideData {
		switch d.Type {
		case "Display Matrix", "Stereo 3D", "Spherical Mapping":
			data = append(data, d)
		}
	}
	return data
}

func validateVisual(t engine.Task, src, dst *stream, copied, mp4Default bool) error {
	flags := src.Disposition
	if mp4Default {
		flags.Default = 1
	}
	if flags != dst.Disposition || trackTitle(src) != trackTitle(dst) || !sameTrackLanguage(trackTag(src.Tags, "language"), trackTag(dst.Tags, "language")) {
		return fmt.Errorf("label, language or disposition changed for stream %d", dst.Index)
	}
	if src.Type == "attachment" || src.Disposition.Attached != 0 {
		for _, key := range []string{"filename", "mimetype", "comment"} {
			if trackTag(src.Tags, key) != trackTag(dst.Tags, key) {
				return fmt.Errorf("attachment metadata changed for stream %d", dst.Index)
			}
		}
		if src.Type == "attachment" {
			if src.ExtraSize <= 0 || src.ExtraSize != dst.ExtraSize || src.ExtraHash == "" || src.ExtraHash != dst.ExtraHash {
				return fmt.Errorf("unverified attachment payload for stream %d", dst.Index)
			}
			return nil
		}
	}
	if copied && src.FieldOrder != dst.FieldOrder {
		if (src.FieldOrder == "" || src.FieldOrder == "progressive") && (dst.FieldOrder == "" || dst.FieldOrder == "progressive") {
			t.Find("picture", "warning", "Container does not signal field order; staging only", map[string]int{"index": dst.Index})
		} else {
			return fmt.Errorf("field order changed for stream %d", dst.Index)
		}
	}
	if !pictureMatches(src, dst) || copied && src.PixFmt != dst.PixFmt {
		return fmt.Errorf("picture properties changed for stream %d", dst.Index)
	}
	for _, key := range []string{"rotate", "stereo_mode", "alpha_mode"} {
		if trackTag(src.Tags, key) != trackTag(dst.Tags, key) {
			return fmt.Errorf("display metadata changed for stream %d", dst.Index)
		}
	}
	if !slices.Equal(displayData(src), displayData(dst)) {
		return fmt.Errorf("display side data changed for stream %d", dst.Index)
	}
	return nil
}

// Only copy bounded display values from the probes. Policy and validation
// always operate on the unabridged metadata.
func displayLabel(value string, limit int) string {
	if len(value) <= limit {
		return value
	}
	end := limit - len("…")
	for !utf8.RuneStart(value[end]) {
		end--
	}
	return value[:end] + "…"
}

type streamLabel struct {
	Index       int      `json:"index"`
	Codec       string   `json:"codec"`
	Language    string   `json:"language,omitempty"`
	Title       string   `json:"title,omitempty"`
	Channels    int      `json:"channels,omitempty"`
	Layout      string   `json:"layout,omitempty"`
	Flags       []string `json:"flags,omitempty"`
	Width       int      `json:"width,omitempty"`
	Height      int      `json:"height,omitempty"`
	PixelFormat string   `json:"pixelFormat,omitempty"`
	HDR         string   `json:"hdr,omitempty"`
}

func measuredLabel(s *stream) streamLabel {
	label := streamLabel{
		Index: s.Index, Codec: displayLabel(s.Codec, 48),
		Language: displayLabel(trackTag(s.Tags, "language"), 32), Title: displayLabel(trackTitle(s), 160),
		Channels: s.Channels, Layout: displayLabel(s.ChannelLayout, 64),
	}
	if s.Type == "video" {
		label.Width, label.Height = s.Width, s.Height
		label.PixelFormat, label.HDR = displayLabel(s.PixFmt, 48), dynamicRange(s)
	}
	d := s.Disposition
	for _, flag := range [...]struct {
		set  int
		name string
	}{
		{d.Default, "default"}, {d.Forced, "forced"}, {d.Original, "original"}, {d.Dub, "dub"},
		{d.Comment, "commentary"}, {d.HearingImpaired, "hearing impaired"}, {d.VisualImpaired, "visually impaired"},
		{d.Attached, "attached picture"}, {d.Lyrics, "lyrics"}, {d.Karaoke, "karaoke"}, {d.CleanEffects, "clean effects"},
		{d.TimedThumbnails, "timed thumbnails"}, {d.Captions, "captions"}, {d.Descriptions, "descriptions"},
		{d.Metadata, "metadata"}, {d.Dependent, "dependent"}, {d.StillImage, "still image"},
		{d.NonDiegetic, "non-diegetic"}, {d.Multilayer, "multilayer"},
	} {
		if flag.set != 0 {
			label.Flags = append(label.Flags, flag.name)
		}
	}
	return label
}

type streamMeasurement struct {
	BeforeBytes    int64              `json:"beforeBytes"`
	AfterBytes     int64              `json:"afterBytes"`
	BeforeChapters int                `json:"beforeChapters"`
	AfterChapters  int                `json:"afterChapters"`
	Tracks         []trackMeasurement `json:"tracks"`
}

type trackMeasurement struct {
	Index       int          `json:"index"`
	OutputIndex *int         `json:"outputIndex,omitempty"`
	Kind        string       `json:"kind"`
	Action      string       `json:"action"`
	Reason      string       `json:"reason"`
	Before      streamLabel  `json:"before"`
	After       *streamLabel `json:"after,omitempty"`
	BeforeBytes *int64       `json:"beforeBytes,omitempty"`
	AfterBytes  *int64       `json:"afterBytes,omitempty"`
	Cues        *int         `json:"cues,omitempty"`
}

func streamBytes(s *stream, packets *payload) *int64 {
	if packets != nil {
		return &packets.size
	}
	if s.Type == "attachment" && s.ExtraSize > 0 {
		return &s.ExtraSize
	}
	return nil
}

// Called after copiedStreams has checked the mapping and track metadata.
// Packet data comes only from the pinned descriptors measured by Validate.
func (p renderPlan) validateFidelity(ctx context.Context, t engine.Task, source, result media, in, out *os.File, before, after map[int]*payload) (err error) {
	var report streamMeasurement
	if t.Record != nil {
		src, err := in.Stat()
		if err != nil {
			return err
		}
		dst, err := out.Stat()
		if err != nil {
			return err
		}
		report.BeforeBytes, report.AfterBytes = src.Size(), dst.Size()
		report.BeforeChapters, report.AfterChapters = len(source.Chapters), len(result.Chapters)
		report.Tracks = make([]trackMeasurement, 0, max(len(source.Streams), len(result.Streams)))
	}
	defer func() {
		status, reason := "pass", "Stream selection and metadata"
		if err != nil {
			status, reason = "fail", err.Error()
		}
		t.Find("streams", status, reason, report)
	}()
	kept := make(map[int]bool)
	add := func(src, dst *stream, action, reason string) *trackMeasurement {
		if dst != nil {
			kept[src.Index] = true
		}
		if t.Record == nil {
			return nil
		}
		x := trackMeasurement{Index: src.Index, Kind: src.Type, Action: action, Reason: reason,
			Before: measuredLabel(src), BeforeBytes: streamBytes(src, before[src.Index])}
		if dst != nil {
			label := measuredLabel(dst)
			x.After, x.OutputIndex, x.AfterBytes = &label, &dst.Index, streamBytes(dst, after[dst.Index])
		}
		report.Tracks = append(report.Tracks, x)
		return &report.Tracks[len(report.Tracks)-1]
	}
	primary := result.video()
	a, b := before[p.primary.Index], after[primary.Index]
	if a == nil || b == nil || a.size == 0 || b.size == 0 {
		return errors.New("missing primary video payload")
	}
	copied := p.primary.Codec == primary.Codec && samePayload(a, b)
	action := "encode"
	if copied {
		action = "copy"
	}
	add(p.primary, primary, action, "Primary video")
	mp4Default := p.Container == "mp4"
	for _, x := range p.extras {
		if x.Type == "video" && x.Disposition.Default != 0 {
			mp4Default = false
		}
	}
	if err := validateVisual(t, p.primary, primary, copied, mp4Default); err != nil {
		return err
	}
	for tr, dst := range p.tracks.mapped(result) {
		src := tr.source
		from, to := before[src.Index], after[dst.Index]
		action, reason := "copy", p.notes[src.Index].reason
		if tr.mixBitrate != 0 {
			action, reason = "mix", "Add stereo copy"
		} else if tr.codec != "copy" {
			action, reason = "convert", "Subtitle container compatibility"
			t.Find("streams", "warning", "Subtitle conversion is not proven lossless", map[string]int{"index": src.Index})
		}
		row := add(src, dst, action, reason)
		if src.Type == "subtitle" {
			n, err := compareCues(ctx, src, dst, from, to, a, b)
			if err != nil {
				return fmt.Errorf("stream %d after %d cues: %w", dst.Index, n, err)
			}
			if row != nil {
				row.Cues = &n
			}
			if tr.codec == "copy" && src.ExtraHash != dst.ExtraHash {
				return fmt.Errorf("subtitle header changed for stream %d", dst.Index)
			}
			continue
		}
		if from == nil || to == nil || from.size == 0 || to.size == 0 || !from.timed || !to.timed {
			return fmt.Errorf("missing audio payload or timing for stream %d", dst.Index)
		}
		rate, err := strconv.Atoi(dst.SampleRate)
		if err != nil || rate <= 0 || (tr.mixBitrate != 0 && dst.ChannelLayout != "stereo") {
			return fmt.Errorf("unverified audio properties for stream %d", dst.Index)
		}
	}
	extra, chapterData := 0, false
	for i := range result.Streams {
		dst := &result.Streams[i]
		if dst == primary || dst.Type == "audio" || dst.Type == "subtitle" {
			continue
		}
		if dst.Type == "data" {
			if chapterData || len(result.Chapters) == 0 || dst.CodecTag != "text" {
				return errors.New("unexpected output data stream")
			}
			chapterData = true
			continue
		}
		src := p.extras[extra]
		extra++
		add(src, dst, "copy", "Preserve extra stream")
		if err := validateVisual(t, src, dst, true, false); err != nil {
			return err
		}
		if src.Type == "video" {
			x, y := before[src.Index], after[dst.Index]
			if x == nil || y == nil || x.size == 0 || y.size == 0 || (src.Disposition.Attached == 0 && (!x.timed || !y.timed)) {
				return fmt.Errorf("missing secondary video payload or timing for stream %d", dst.Index)
			}
		}
	}
	if !p.chapters && len(source.Chapters) > 0 {
		t.Find("streams", "warning", "Source chapters omitted", nil)
	}
	var removed bool
	for i := range source.Streams {
		s := &source.Streams[i]
		if kept[s.Index] {
			continue
		}
		reason := p.notes[s.Index].reason
		if reason == "" {
			reason = "Extra stream not mapped"
			t.Find("streams", "warning", "Unmapped source stream", map[string]int{"index": s.Index})
		} else if p.protectedDrop(s) {
			t.Find("streams", "warning", "Protected language or disposition omitted", map[string]int{"index": s.Index})
		}
		add(s, nil, "drop", reason)
		removed = true
	}
	if removed {
		t.Find("streams", "warning", "Reviewed track removal", nil)
	}
	return nil
}
