package processors

import (
	"context"
	"errors"
	"os"
	"strconv"
	"strings"

	"conduit/internal/engine"
)

func protectedSide(name string) bool {
	for _, flag := range []string{"display matrix", "stereo", "3d", "multiview", "multi-view", "spherical", "alpha", "view id", "field order", "telecine"} {
		if strings.Contains(name, flag) {
			return true
		}
	}
	return false
}

func protectedPicture(v *stream) bool {
	depth, _ := strconv.Atoi(v.BitsRaw)
	if depth > 10 || v.Width%2 != 0 || v.Height%2 != 0 || (v.PixFmt != "yuv420p" && v.PixFmt != "yuv420p10le") ||
		(v.FieldOrder != "" && v.FieldOrder != "unknown" && v.FieldOrder != "progressive") || protectedSide(strings.ToLower(v.Profile)) {
		return true
	}
	for _, key := range []string{"alpha_mode", "stereo_mode", "rotate", "multiview_mode"} {
		value := strings.ToLower(trackTag(v.Tags, key))
		if value != "" && value != "0" && value != "mono" {
			return true
		}
	}
	for _, side := range v.SideData {
		if protectedSide(strings.ToLower(side.Type)) {
			return true
		}
	}
	return false
}

// Only ordinary delivery formats with no lossless indicators are candidates
// for production encoding. Unrecognized editing/archive formats stay intact.
func losslessRisk(v *stream) bool {
	profile := strings.ToLower(v.Profile)
	if strings.Contains(profile, "lossless") || strings.Contains(profile, "444") || strings.Contains(profile, "4:4:4") {
		return true
	}
	for _, key := range []string{"encoder", "encoding_settings", "compression_mode"} {
		value := strings.ToLower(trackTag(v.Tags, key))
		if strings.Contains(value, "lossless") || strings.Contains(value, "qp=0") || strings.Contains(value, "crf=0") {
			return true
		}
	}
	switch v.Codec {
	case "h264", "hevc", "av1", "vp8", "vp9", "mpeg1video", "mpeg2video", "mpeg4", "vc1", "wmv3":
		return false
	}
	return true
}

func (p *renderPlan) guardVideos(m media) error {
	switch {
	case protectedPicture(p.primary):
		p.guardReason = "protected picture format"
	case p.protectLossless && losslessRisk(p.primary):
		p.guardReason = "protected lossless source"
	}
	for i := range m.Streams {
		v := &m.Streams[i]
		if v.Type == "video" && v != p.primary && v.Disposition.Attached == 0 {
			p.guardReason = "multiple main videos"
			// Explicit stream selection in a packaging-only workflow remains
			// staging-only. Never let an encoder guard silently drop a view.
			if !p.extraVideo && p.profile.Codec != "copy" {
				return errors.New("cannot discard secondary main video")
			}
		}
	}
	if p.guardReason != "" {
		if p.unsafeVideo == "reject" {
			return errors.New(p.guardReason + " rejected by workflow")
		}
		p.profile = videoProfile{Codec: "copy"}
	}
	return nil
}

func sameVideoSignals(a, b *stream) bool {
	if dynamicRange(a) != dynamicRange(b) || a.PixFmt != b.PixFmt || !pictureMatches(a, b) {
		return false
	}
	for _, key := range []string{"hdr_format", "stereo_mode", "alpha_mode", "multiview_mode", "rotate"} {
		if trackTag(a.Tags, key) != trackTag(b.Tags, key) {
			return false
		}
	}
	// Compare complete side records, not just their names. CPB properties
	// describe mux buffering rather than the display signal.
	i, j := 0, 0
	for {
		for i < len(a.SideData) && a.SideData[i].Type == "CPB properties" {
			i++
		}
		for j < len(b.SideData) && b.SideData[j].Type == "CPB properties" {
			j++
		}
		if i == len(a.SideData) || j == len(b.SideData) {
			return i == len(a.SideData) && j == len(b.SideData)
		}
		if a.SideData[i].Type != b.SideData[j].Type || a.SideData[i].Hash != b.SideData[j].Hash {
			return false
		}
		i++
		j++
	}
}

func (p renderPlan) verifyProtection(ctx context.Context, in *os.File, t engine.Task, source, result media, copies map[int]int) error {
	primary := result.video()
	_, copied := copies[primary.Index]
	for i := range result.Streams {
		v := &result.Streams[i]
		if idx, ok := copies[v.Index]; ok && v.Type == "video" && v.Disposition.Attached == 0 {
			for j := range source.Streams {
				if s := &source.Streams[j]; s.Index == idx && !sameVideoSignals(s, v) {
					t.Find("hdr", "fail", "copied video signaling changed", nil)
					return errors.New("copied video signaling changed")
				}
			}
		}
	}
	for i := range source.Streams {
		s := &source.Streams[i]
		if (s.Type == "video" && s != p.primary && s.Disposition.Attached == 0) ||
			(s.Type != "video" && s.Type != "audio" && s.Type != "subtitle" && s.Type != "attachment") {
			t.Find("hdr", "warning", "secondary video or unsupported stream requires staging", nil)
			return nil
		}
	}
	dr := dynamicRange(p.primary)
	data := map[string]any{"range": dr, "copied": copied}
	switch {
	case !copied && losslessRisk(p.primary):
		t.Find("hdr", "warning", "possible lossless source re-encoded", data)
	case dr == "Dolby Vision" || dr == "HDR" || dr == "HLG" || p.guardReason == "unsupported HDR metadata":
		t.Find("hdr", "warning", "dynamic or ambiguous HDR metadata not independently verified", data)
	case p.guardReason == "protected frame properties":
		t.Find("hdr", "warning", "protected frame metadata not independently verified", data)
	case copied && p.profile.Codec == "copy":
		// An explicit copy bypasses encoder preparation. Late frame metadata
		// may still make it unsuitable for automatic verification.
		scan := pictureScan{sdr: dr == "SDR"}
		h, err := scan.probeHDR(ctx, in, nil)
		if err != nil {
			return err
		}
		if h == nil {
			t.Find("hdr", "warning", "protected frame metadata not independently verified", data)
		} else {
			t.Find("hdr", "pass", "copied video signaling preserved", data)
		}
	default:
		t.Find("hdr", "pass", "video signaling verified", data)
	}
	return nil
}
