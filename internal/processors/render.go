package processors

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"conduit/internal/engine"
	"conduit/internal/safefile"
)

type renderPlan struct {
	renderConfig
	profile videoProfile
	tracks  trackPlan
	primary *stream
	hdrInfo *hdrMetadata
	extras  []*stream
}

func (c renderConfig) plan(m media) (renderPlan, error) {
	p := renderPlan{renderConfig: c, primary: m.video()}
	var err error
	p.profile, err = c.video(p.primary)
	if err != nil {
		return p, err
	}
	p.tracks, err = planTracks(m, c.trackSettings)
	if err != nil {
		return p, err
	}
	for i := range m.Streams {
		s := &m.Streams[i]
		if s != p.primary && ((s.Type == "video" && c.extraVideo) || (s.Type == "attachment" && c.attachments)) {
			p.extras = append(p.extras, s)
		}
	}
	return p, nil
}

func (p renderPlan) options(video videoProfile) []string {
	chapters := "-1"
	if p.chapters {
		chapters = "0"
	}
	// ffmpeg maps the primary video first. Append packetless attachments
	// last: Matroska can otherwise misroute Opus discard-padding packets.
	args := []string{"-map_metadata", "0", "-map_chapters", chapters, "-c", "copy"}
	args = append(args, p.tracks.options()...)
	for _, s := range p.extras {
		args = append(args, "-map", "0:"+strconv.Itoa(s.Index))
	}
	args = append(args, p.hdrInfo.options(video)...)
	if p.Container == "mp4" {
		flags := "+faststart"
		// MOV otherwise omits the color atom when only the range is known.
		if p.primary.ColorRange == "tv" || p.primary.ColorRange == "pc" {
			flags += "+write_colr"
		}
		return append(args, "-movflags", flags, "-f", "mp4")
	}
	return append(args, "-f", "matroska")
}

func interval(fn func(float64), start, end float64) func(float64) {
	if fn == nil {
		return nil
	}
	return func(v float64) { fn(start + (end-start)*v) }
}

func (render) Run(ctx context.Context, t engine.Task) error {
	c, err := parseRender(t.Config)
	if err != nil {
		return err
	}
	return transform(ctx, t, func(in, out *os.File, _ int64) error {
		if c.sample.duration > 0 {
			in, err = c.sample.open(ctx, in, filepath.Dir(t.Output))
			if err != nil {
				return err
			}
			defer in.Close()
		}
		m, p, err := c.prepare(ctx, in)
		if err != nil {
			return err
		}
		mux := func(video videoProfile, start, end float64) error {
			if t.Status != nil {
				prefix := ""
				if c.sample.duration > 0 {
					prefix = "Sample · "
				}
				if video.Codec == "copy" {
					label := "Original video"
					if p.profile.Codec != "copy" {
						label = "Original video after fallback"
					}
					t.Status(prefix + label)
				} else {
					t.Status(fmt.Sprintf("%s%s · CRF %d · trial %d", prefix, video.outputCodec(), video.CRF, 1+(video.CRF-p.profile.CRF)/p.crfStep))
				}
			}
			_, err := ffmpeg(ctx, in, &encode{output: out, options: p.options(video), sparse: true, duration: m.duration(), progress: interval(t.Progress, start, end)})
			return err
		}
		if p.profile.Codec == "copy" {
			return mux(p.profile, 0, 1)
		}
		reason, err := p.trials(ctx, in, out, m.duration(), mux, t.Progress)
		if err != nil || reason == "" {
			return err
		}
		if c.fallback == "fail" {
			return errors.New(reason)
		}
		slog.Info("copying original video", "reason", reason)
		if err := out.Truncate(0); err != nil {
			return err
		}
		return mux(videoProfile{Codec: "copy"}, 0.97, 1)
	})
}

func (c renderConfig) prepare(ctx context.Context, in *os.File) (media, renderPlan, error) {
	m, err := inspect(ctx, in)
	if err != nil {
		return m, renderPlan{}, err
	}
	p, err := c.plan(m)
	if err == nil && c.hdr == "hdr10" && p.profile.Codec != "copy" && dynamicRange(p.primary) == "HDR10" {
		err = prepareHDR(ctx, in, &p)
	}
	return m, p, err
}

func pictureMatches(src, dst *stream) bool {
	known := func(a, b string) bool { return a == "" || a == "unknown" || a == "N/A" || a == b }
	return src.Width == dst.Width && src.Height == dst.Height && known(src.Aspect, dst.Aspect) && known(src.ColorRange, dst.ColorRange) &&
		known(src.ColorTransfer, dst.ColorTransfer) && known(src.Primaries, dst.Primaries) && known(src.ColorSpace, dst.ColorSpace)
}

// Only policy rejections allow fallback. I/O failures, cancellation and
// unreadable input must never masquerade as a successful comparison.
func (p renderPlan) assess(ctx context.Context, dst *stream, before, after *payload, in, out *os.File, duration float64, progress func(float64)) (string, error) {
	if before == nil || after == nil || before.size == 0 || after.size == 0 {
		return "", errors.New("missing video payload")
	}
	pix := "yuv420p"
	if p.profile.Depth == 10 {
		pix = "yuv420p10le"
	}
	if !pictureMatches(p.primary, dst) || dst.Codec != p.profile.outputCodec() || dst.PixFmt != pix {
		return "unexpected encoded video properties", nil
	}
	if p.hdrInfo != nil {
		ok, err := p.hdrInfo.verify(ctx, out)
		if err != nil {
			return "", err
		}
		if !ok {
			return "HDR10 metadata changed", nil
		}
	}
	if p.smaller && after.size >= before.size {
		return fmt.Sprintf("video did not shrink (%d to %d bytes)", before.size, after.size), nil
	}
	if !before.timed || !after.timed || math.Abs(before.span()-after.span()) > durationTolerance(before.span()) {
		return "video timeline changed", nil
	}
	if p.mean == 0 && p.worst == 0 {
		return "", nil
	}
	score, err := videoSimilarity(ctx, in, out, duration, progress)
	if errors.Is(err, errFrameMismatch) {
		return err.Error(), nil
	}
	if err != nil {
		return "", err
	}
	slog.Info("video comparison", "source_bytes", before.size, "result_bytes", after.size, "frames", score.Frames, "mean_ssim", score.Mean, "worst_ssim", score.Worst)
	if (p.mean > 0 && score.Mean < p.mean) || (p.worst > 0 && score.Worst < p.worst) {
		return fmt.Sprintf("SSIM below threshold (mean %.6f, worst %.6f)", score.Mean, score.Worst), nil
	}
	return "", nil
}

func (p renderPlan) copiedStreams(result media) (map[int]int, error) {
	if err := p.tracks.validate(result); err != nil {
		return nil, err
	}
	copies := p.tracks.copied(result)
	primary := result.video()
	i := 0
	for j := range result.Streams {
		s := &result.Streams[j]
		if s == primary || s.Type == "audio" || s.Type == "subtitle" || (s.Type == "data" && p.Container == "mp4" && s.Codec == "bin_data") {
			continue
		}
		if i >= len(p.extras) {
			return nil, errors.New("unexpected secondary stream")
		}
		x := p.extras[i]
		if x.Type != s.Type || x.Codec != s.Codec || x.ExtraHash != s.ExtraHash {
			return nil, fmt.Errorf("secondary stream %d changed", x.Index)
		}
		copies[s.Index] = x.Index
		i++
	}
	if i != len(p.extras) {
		return nil, errors.New("missing secondary video or attachment")
	}
	return copies, nil
}

func (c renderConfig) validateChapters(source, result media) error {
	expected := source.Chapters
	if !c.chapters {
		expected = nil
	}
	if len(expected) != len(result.Chapters) {
		return errors.New("unexpected chapter count")
	}
	for i, x := range expected {
		y := result.Chapters[i]
		if math.Abs(seconds(x.Start)-seconds(y.Start)) > 0.1 || math.Abs(seconds(x.End)-seconds(y.End)) > 0.1 {
			return fmt.Errorf("chapter %d boundaries changed", i+1)
		}
	}
	return nil
}

// The server reconstructs the plan from the pinned source. It does not trust
// worker-reported hashes, track choices, byte counts or quality scores.
func (render) Validate(ctx context.Context, t engine.Task) error {
	c, err := parseRender(t.Config)
	if err != nil {
		return err
	}
	in, _, err := safefile.Open(t.Input)
	if err != nil {
		return err
	}
	defer in.Close()
	out, _, err := safefile.Open(t.Output)
	if err != nil {
		return err
	}
	defer out.Close()
	if c.sample.duration > 0 {
		in, err = c.sample.open(ctx, in, filepath.Dir(t.Output))
		if err != nil {
			return err
		}
		defer in.Close()
	}
	source, p, err := c.prepare(ctx, in)
	if err != nil {
		return err
	}
	result, err := inspect(ctx, out)
	if err != nil {
		return err
	}
	container := "matroska"
	if c.Container == "mp4" {
		container = "mov"
	}
	dst := result.video()
	if !strings.HasPrefix(result.Format.Name, container) || dst == nil || !pictureMatches(p.primary, dst) {
		return errors.New("unexpected container or picture properties")
	}
	if err := c.validateChapters(source, result); err != nil {
		return err
	}
	copies, err := p.copiedStreams(result)
	if err != nil {
		return err
	}
	before, err := measure(ctx, in, true)
	if err != nil {
		return err
	}
	after, err := measure(ctx, out, true)
	if err != nil {
		return err
	}
	if err := p.tracks.validatePayloads(result, before, after); err != nil {
		return err
	}
	a, b := before[p.primary.Index], after[dst.Index]
	if a == nil || b == nil || a.size == 0 || b.size == 0 {
		return errors.New("missing video payload")
	}
	// A same-codec transcode is not necessarily a copy. Compare the payload.
	if p.primary.Codec == dst.Codec && samePayload(a, b) && (p.profile.Codec == "copy" || c.fallback == "copy") {
		copies[dst.Index] = p.primary.Index
	} else {
		if p.profile.Codec == "copy" {
			return errors.New("source video was not copied")
		}
		reason, err := p.assess(ctx, dst, a, b, in, out, source.duration(), nil)
		if err != nil {
			return err
		}
		if reason != "" {
			return errors.New(reason)
		}
	}
	for output, input := range copies {
		from, to := before[input], after[output]
		if !samePayload(from, to) {
			return fmt.Errorf("copied stream %d differs from source stream %d", output, input)
		}
		if from != nil && from.timed && to.timed && a.timed && b.timed && (math.Abs(from.span()-to.span()) > 0.01 || math.Abs((from.first-a.first)-(to.first-b.first)) > 0.05) {
			return fmt.Errorf("timing changed for stream %d", output)
		}
	}
	decoded, err := ffmpeg(ctx, out, nil)
	if err != nil {
		return err
	}
	if decoded.frames == 0 {
		return errors.New("no decodable video frames")
	}
	return nil
}
