package processors

import (
	"context"
	"encoding/json"
	"fmt"
	"path/filepath"
	"slices"
	"strings"

	"conduit/internal/engine"
)

type streamDecision struct {
	Index         int    `json:"index"`
	Kind          string `json:"kind"`
	Codec         string `json:"codec"`
	Language      string `json:"language"`
	Tag           string `json:"tag"`
	Label         string `json:"label"`
	Layout        string `json:"layout"`
	Channels      int    `json:"channels"`
	Default       bool   `json:"default"`
	Forced        bool   `json:"forced"`
	Original      bool   `json:"original"`
	Dub           bool   `json:"dub"`
	Commentary    bool   `json:"commentary"`
	Action        string `json:"action"`
	Evidence      string `json:"evidence"`
	Reason        string `json:"reason"`
	OutputCodec   string `json:"outputCodec"`
	OutputLabel   string `json:"outputLabel"`
	OutputDefault bool   `json:"outputDefault"`
	Uncertain     bool   `json:"uncertain"`
}

type renderPreview struct {
	Fingerprint string           `json:"fingerprint"`
	Protected   bool             `json:"protected"`
	NeedsReview bool             `json:"needsReview"`
	Provisional bool             `json:"provisional"`
	VideoAction string           `json:"videoAction"`
	Profile     string           `json:"profile"`
	Container   string           `json:"container"`
	Chapters    string           `json:"chapters"`
	Streams     []streamDecision `json:"streams"`
}

func (render) Preview(ctx context.Context, t engine.Task) (engine.Preview, error) {
	c, err := parseRender(t.Config)
	if err != nil {
		return engine.Preview{}, err
	}
	m, err := inspectTask(ctx, t)
	if err != nil {
		return engine.Preview{}, err
	}
	c.notes = make(map[int]selectionNote)
	p, err := c.resolve(m, t.Metadata)
	if err != nil {
		return engine.Preview{}, err
	}
	ext := t.Metadata["file.ext"]
	if ext == "" {
		ext = filepath.Ext(t.Input)
	}
	return p.preview(m, ext)
}

func (p renderPlan) sameMux(m media, ext string) bool {
	if !strings.EqualFold(ext, "."+p.Container) {
		return false
	}
	if p.Container == "mkv" {
		return m.Format.Name == "matroska" || m.Format.Name == "matroska,webm" && m.matroska
	}
	if !strings.HasPrefix(m.Format.Name, "mov,mp4,") {
		return false
	}
	switch trackTag(m.Format.Tags, "major_brand") {
	case "isom", "iso2", "iso4", "iso5", "iso6", "mp41", "mp42", "avc1":
		return true
	}
	return false
}

func (p renderPlan) preview(m media, ext string) (engine.Preview, error) {
	d := renderPreview{Container: p.Container, VideoAction: "copy", Profile: p.profile.Codec, Chapters: "none", Fingerprint: fingerprint(m)}
	reasons := []string{}
	warn := func(reason string) {
		d.NeedsReview = true
		reasons = append(reasons, reason)
	}
	if p.profile.Codec != "copy" {
		d.VideoAction = "encode"
		d.Profile = fmt.Sprintf("%s %s CRF %d %d-bit", p.profile.Codec, p.profile.Preset, p.profile.CRF, p.profile.Depth)
		if dynamicRange(p.primary) == "HDR10" {
			d.Provisional = true
			warn("HDR10 encode pending full-frame verification")
		}
	} else if slices.Contains(p.skip, p.primary.Codec) || selectProfile(p.profiles, p.primary).Codec != "copy" || dynamicRange(p.primary) != "SDR" {
		d.Protected = true
		reasons = append(reasons, "Preserve original video: "+p.primary.Codec+" / "+dynamicRange(p.primary))
	}
	changed := false
	if len(m.Chapters) > 0 {
		d.Chapters = fmt.Sprintf("copy %d", len(m.Chapters))
		if !p.chapters {
			d.Chapters = fmt.Sprintf("drop %d", len(m.Chapters))
			warn("Remove chapters")
			changed = true
		}
	}
	// The mux maps primary video, selected tracks and then extras. Compare
	// order as well as membership before declaring the operation a no-op.
	ordered := p.primary == &m.Streams[0]
	for i, s := range p.extras {
		ordered = ordered && s == &m.Streams[len(m.Streams)-len(p.extras)+i]
	}
	tracks := p.tracks
	for i := range m.Streams {
		s := &m.Streams[i]
		note := p.notes[s.Index]
		tag, title := trackTag(s.Tags, "language"), trackTitle(s)
		x := streamDecision{Index: s.Index, Kind: s.Type, Codec: s.Codec, Tag: tag, Language: languageCode(tag), Label: title,
			Layout: s.ChannelLayout, Channels: s.Channels, Default: s.Disposition.Default != 0, Forced: s.Disposition.Forced != 0,
			Original: s.Disposition.Original != 0, Dub: s.Disposition.Dub != 0, Commentary: commentary(s),
			Action: "copy", Reason: note.reason, Evidence: note.evidence, Uncertain: note.uncertain,
			OutputCodec: s.Codec, OutputLabel: title, OutputDefault: s.Disposition.Default != 0}
		switch {
		case s == p.primary:
			x.Reason, x.Evidence = "Primary video", d.Profile
			if d.VideoAction == "encode" {
				x.Action, x.OutputCodec = "convert", p.profile.outputCodec()
			}
		case s.Type == "audio" || s.Type == "subtitle":
			if len(tracks) == 0 || tracks[0].source != s {
				x.Action = "drop"
				break
			}
			t := tracks[0]
			tracks = tracks[1:]
			x.OutputDefault, x.OutputLabel = t.primary, t.title
			if t.codec != "copy" {
				x.Action, x.OutputCodec = "convert", t.codec
				warn(fmt.Sprintf("Convert subtitle %d to %s", s.Index, t.codec))
			}
			if (t.mp4 && x.Language != "" && tag != x.Language) || t.primary != x.Default || title != t.title ||
				(t.mixTag != "" && t.mixTag != trackTag(s.Tags, "CONDUIT_MIX_OF")) {
				changed = true
			}
			if note.uncertain {
				warn(fmt.Sprintf("Stream %d: %s", s.Index, note.evidence))
			}
			if p.StereoMix && s.Type == "audio" && p.unprovenMix(m, s) {
				warn(fmt.Sprintf("Stream %d resembles a stereo mix without matching verified provenance", s.Index))
			}
		case slices.Contains(p.extras, s):
			x.Reason, x.Evidence = "Preserve extra stream", "Mux policy"
		default:
			x.Action, x.Reason, x.Evidence = "drop", "Extra stream not mapped", "Mux policy"
		}
		if x.Action == "drop" {
			x.OutputCodec, x.OutputLabel, x.OutputDefault = "", "", false
			warn(fmt.Sprintf("Remove %s %d: %s", s.Type, s.Index, x.Reason))
		}
		changed = changed || x.Action != "copy" || s.Codec == "" || s.Codec == "unknown"
		d.Streams = append(d.Streams, x)
		if len(tracks) > 0 && tracks[0].source == s && tracks[0].mixBitrate != 0 {
			t := tracks[0]
			tracks = tracks[1:]
			x.Action, x.OutputCodec, x.OutputLabel, x.OutputDefault = "mix", t.codec, t.title, t.primary
			x.Reason, x.Evidence = "Add stereo copy", fmt.Sprintf("Non-stereo source, %d kb/s", t.mixBitrate)
			d.Streams = append(d.Streams, x)
			changed = true
		}
	}
	category := "remux"
	switch {
	case p.sample.duration > 0:
		category, d.Provisional = "sample", true
		reasons = append(reasons, "Projected from full source; sample stream decisions may differ")
	case d.VideoAction == "encode":
		category = "encode"
	case changed:
		category = "tracks"
	case ordered && p.sameMux(m, ext):
		category = "compliant"
	}
	raw, err := json.Marshal(d)
	return engine.Preview{Category: category, Reasons: reasons, Details: raw}, err
}

func (p trackSettings) unprovenMix(m media, s *stream) bool {
	for _, index := range p.verified {
		if index == s.Index {
			return false
		}
	}
	if trackTag(s.Tags, "CONDUIT_MIX_OF") != "" {
		return true
	}
	if !stereo(s) {
		return false
	}
	for i := range m.Streams {
		other := &m.Streams[i]
		if other.Type == "audio" && !stereo(other) && sameTrackLanguage(trackTag(s.Tags, "language"), trackTag(other.Tags, "language")) {
			return true
		}
	}
	return false
}
