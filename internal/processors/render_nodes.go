package processors

import (
	"fmt"

	"conduit/internal/engine"
)

// A node owns a complete, independently resettable part of the mux policy.
// Keeping their keys disjoint makes the order of unrelated edits immaterial.
var renderGroups = map[string][]string{
	"media.video":     {"videoProfiles"},
	"media.guard":     {"skipCodecs", "hdr", "dolbyVision", "unsafeVideo", "protectLossless"},
	"media.size":      {"smaller"},
	"media.quality":   {"meanSSIM", "worstSSIM", "p01SSIM", "sceneSSIM"},
	"media.adaptive":  {"adaptive", "crfStep", "crfMax", "crfRetries"},
	"media.fallback":  {"fallback"},
	"media.sample":    {"sampleStart", "sampleDuration"},
	"media.audio":     {"audioMode", "audioLanguages", "keepNative", "nativeLanguages", "keepCommentary", "keepUnknownAudio"},
	"media.stereo":    {"stereoMix", "mixCodec", "mixBitrate"},
	"media.subtitles": {"subtitleMode", "subtitleLanguages", "keepUnknownSubtitles", "keepForced"},
}

func (render) OptionKeys(kind string) []string { return renderGroups[kind] }

func (render) ValidateOutputKeys(c engine.Config) error {
	for k := range c {
		switch k {
		case "container", "attachments", "chapters", "extraVideo":
		default:
			return fmt.Errorf("move %q to its media settings node", k)
		}
	}
	return nil
}

func (render) ValidateOption(_ string, c engine.Config) error {
	_, err := parseOptions(c)
	return err
}
