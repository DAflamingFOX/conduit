package processors

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"slices"
	"strings"

	"conduit/internal/engine"
	"conduit/internal/safefile"
)

// Only independently verified, exact managed bytes can suppress a new mix.
// Check the original descriptor, never a derived sample or a worker tag.
func verifyManagedInput(ctx context.Context, in *os.File, meta engine.Metadata) error {
	if meta["media.verifiedMixes"] == "" {
		return nil
	}
	h := sha256.New()
	r := io.NewSectionReader(in, 0, 1<<63-1)
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		_, err := io.CopyN(h, r, 1<<20)
		if err == io.EOF {
			break
		}
		if err != nil {
			return err
		}
	}
	if fmt.Sprintf("%x", h.Sum(nil)) != meta["media.verifiedDigest"] {
		return errors.New("managed source digest changed")
	}
	return nil
}

func inspectTask(ctx context.Context, t engine.Task) (media, error) {
	if !t.Original {
		return media{}, errors.New("render requires the original source")
	}
	in, _, err := safefile.Open(t.Input)
	if err != nil {
		return media{}, err
	}
	defer in.Close()
	if err := verifyManagedInput(ctx, in, t.Metadata); err != nil {
		return media{}, err
	}
	m, err := inspect(ctx, in)
	if err == nil && m.Format.Name == "matroska,webm" {
		// EBML DocType element 0x4282, eight-byte string. Never treat a
		// renamed WebM as a proven Matroska no-op.
		var header [64]byte
		n, _ := in.ReadAt(header[:], 0)
		i := bytes.Index(header[:n], []byte{0x42, 0x82})
		m.matroska = i >= 0 && bytes.HasPrefix(header[i+2:n], []byte("\x88matroska"))
	}
	return m, err
}

func fingerprint(m media) string {
	// JSON preserves stream order and sorts tag keys. Include container native
	// language evidence too: it can affect selection without a stream change.
	h := sha256.New()
	enc := json.NewEncoder(h)
	_ = enc.Encode(m.Streams)
	_ = enc.Encode(m.Format.Tags)
	return fmt.Sprintf("%x", h.Sum(nil))
}

func protections(m media, indices []int, native string) (map[int]bool, string, error) {
	languages := languageSet{}
	if strings.TrimSpace(native) != "" {
		for part := range strings.SplitSeq(native, ",") {
			code := languageCode(part)
			if code == "" {
				return nil, "", errors.New("native languages require comma-separated ISO language codes")
			}
			languages[code] = true
		}
	}
	keep := make(map[int]bool)
	for _, index := range indices {
		if keep[index] || !slices.ContainsFunc(m.Streams, func(s stream) bool {
			return s.Index == index && (s.Type == "audio" || s.Type == "subtitle")
		}) {
			return nil, "", fmt.Errorf("invalid or repeated audio/subtitle index %d", index)
		}
		keep[index] = true
	}
	// Do not merge with native claims: a new match must never make another
	// previously uncertain original eligible for removal.
	for i := range m.Streams {
		s := &m.Streams[i]
		if s.Type == "audio" && languages[languageCode(trackTag(s.Tags, "language"))] {
			keep[s.Index] = true
		}
	}
	return keep, strings.Join(slices.Sorted(maps.Keys(languages)), ","), nil
}

func (render) Review(ctx context.Context, t engine.Task, indices []int, native string) (engine.Metadata, error) {
	c, err := parseRender(t.Config)
	if err != nil {
		return nil, err
	}
	if c.sample.duration > 0 {
		return nil, errors.New("samples cannot carry track corrections")
	}
	m, err := inspectTask(ctx, t)
	if err != nil {
		return nil, err
	}
	_, native, err = protections(m, indices, native)
	if err != nil {
		return nil, err
	}
	meta := make(engine.Metadata, len(t.Metadata)+3)
	maps.Copy(meta, t.Metadata)
	if len(indices) == 0 && native == "" {
		delete(meta, "media.reviewKeep")
		delete(meta, "media.reviewNative")
		delete(meta, "media.reviewFingerprint")
		return meta, nil
	}
	ordered := append([]int{}, indices...)
	slices.Sort(ordered)
	raw, _ := json.Marshal(ordered)
	meta["media.reviewKeep"] = string(raw)
	meta["media.reviewNative"] = native
	meta["media.reviewFingerprint"] = fingerprint(m)
	return meta, nil
}

func (c renderConfig) resolve(m media, meta engine.Metadata) (renderPlan, error) {
	fp, hasFP := meta["media.reviewFingerprint"]
	raw, hasKeep := meta["media.reviewKeep"]
	native, hasNative := meta["media.reviewNative"]
	if hasFP || hasKeep || hasNative {
		var indices []int
		if c.sample.duration > 0 || !hasNative || fp != fingerprint(m) || json.Unmarshal([]byte(raw), &indices) != nil || indices == nil {
			return renderPlan{}, errors.New("track corrections do not match source")
		}
		keep, _, err := protections(m, indices, native)
		if err != nil {
			return renderPlan{}, err
		}
		c.keep = keep
	}
	if c.StereoMix && c.sample.duration == 0 {
		if err := c.resolveMixes(m, meta["media.verifiedMixes"]); err != nil {
			return renderPlan{}, err
		}
	}
	return c.plan(m)
}

// Supplied exclusively by the server for a previously verified managed digest.
// Neither a matching tag nor a plausible track layout constitutes provenance.
type verifiedMix struct {
	Original int    `json:"original"`
	Mix      int    `json:"mix"`
	Codec    string `json:"codec"`
	Bitrate  int    `json:"bitrate"`
}

// A removal that staging permits is not necessarily safe to approve.
func (p renderPlan) protectedDrop(s *stream) bool {
	if uncertainLanguage(s, languageCode(trackTag(s.Tags, "language"))) || s.Disposition.Original != 0 || s.Disposition.Forced != 0 {
		return true
	}
	switch s.Type {
	case "audio":
		// Without native preservation audioDrops did not establish reliable
		// original-language evidence. An acknowledgement cannot supply it.
		return !p.KeepNative || commentary(s)
	case "subtitle":
		return false
	default:
		return true
	}
}

// Only planned mappings whose tags, stream properties and payloads have
// passed validation can be carried to a managed revision. Never infer a
// mapping from arbitrary tags present in the output.
func (p renderPlan) mixProvenance(result media) []verifiedMix {
	if !p.StereoMix || p.Container != "mkv" {
		return nil
	}
	output := make(map[int]int)
	var pairs []verifiedMix
	for tr, dst := range p.tracks.mapped(result) {
		if tr.source.Type != "audio" {
			continue
		}
		if tr.mixBitrate != 0 {
			pairs = append(pairs, verifiedMix{output[tr.source.Index], dst.Index, tr.codec, tr.mixBitrate})
		} else {
			output[tr.source.Index] = dst.Index
		}
	}
	for tr, dst := range p.tracks.mapped(result) {
		if mix, ok := p.verified[tr.source.Index]; ok && tr.mixBitrate == 0 {
			if index, retained := output[mix]; retained {
				pairs = append(pairs, verifiedMix{dst.Index, index, p.MixCodec, p.MixBitrate})
			}
		}
	}
	return pairs
}

func mixIdentity(ordinal int, codec string, bitrate int) string {
	return fmt.Sprintf("%d:%s:%d", ordinal, codec, bitrate)
}

func (c *trackSettings) resolveMixes(m media, raw string) error {
	if raw == "" {
		return nil
	}
	var pairs []verifiedMix
	if err := json.Unmarshal([]byte(raw), &pairs); err != nil {
		return errors.New("invalid verified mixes")
	}
	audio := map[int]*stream{}
	ordinal := map[int]int{}
	for i := range m.Streams {
		s := &m.Streams[i]
		if s.Type == "audio" {
			ordinal[s.Index] = len(audio)
			audio[s.Index] = s
		}
	}
	c.verified = map[int]int{}
	for _, pair := range pairs {
		s, mix := audio[pair.Original], audio[pair.Mix]
		codec := pair.Codec
		if codec == "libopus" {
			codec = "opus"
		}
		if s == nil || mix == nil || ordinal[s.Index] >= ordinal[mix.Index] || stereo(s) || !stereo(mix) || mix.Codec != codec ||
			!sameTrackLanguage(trackTag(s.Tags, "language"), trackTag(mix.Tags, "language")) ||
			trackTag(mix.Tags, "CONDUIT_MIX_OF") != mixIdentity(ordinal[s.Index], pair.Codec, pair.Bitrate) {
			return errors.New("verified mix does not match probed source")
		}
		if pair.Codec == c.MixCodec && pair.Bitrate == c.MixBitrate {
			c.verified[s.Index] = mix.Index
		}
	}
	return nil
}
