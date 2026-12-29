package processors

import (
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"conduit/internal/engine"
)

// Rendering combines independent stream operations into one mux. No step
// needs to infer what an earlier, privately cached media file contained.
type render struct{}

type renderConfig struct {
	trackSettings
	profiles                                   []videoProfile
	skip                                       []string
	hdr, dolbyVision, unsafeVideo, fallback    string
	sample                                     sampleSettings
	adaptive                                   bool
	crfStep, crfMax, crfRetries                int
	smaller, attachments, chapters, extraVideo bool
	mean, worst                                float64
}

var codecName = regexp.MustCompile(`^[a-z0-9_]{1,64}$`)

func parseRender(config engine.Config) (renderConfig, error) {
	c, err := parseOptions(config)
	if err == nil && c.adaptive && (!c.smaller || (c.mean == 0 && c.worst == 0)) {
		return c, errors.New("adaptive CRF requires smaller video and at least one positive SSIM minimum")
	}
	return c, err
}

func parseOptions(config engine.Config) (renderConfig, error) {
	c := renderConfig{trackSettings: trackSettings{
		Container: "mkv", AudioMode: "all", SubtitleMode: "all", KeepNative: true, KeepCommentary: true,
		KeepUnknownAudio: true, KeepUnknownSubtitles: true, MixCodec: "aac", MixBitrate: 160,
	}, hdr: "copy", dolbyVision: "copy", unsafeVideo: "copy", fallback: "copy", chapters: true, extraVideo: true,
		crfStep: 2, crfMax: 36, crfRetries: 2}
	flags := map[string]*bool{
		"adaptive":   &c.adaptive,
		"keepNative": &c.KeepNative, "keepCommentary": &c.KeepCommentary, "keepUnknownAudio": &c.KeepUnknownAudio,
		"stereoMix": &c.StereoMix, "keepUnknownSubtitles": &c.KeepUnknownSubtitles, "keepForced": &c.KeepForced,
		"smaller": &c.smaller, "attachments": &c.attachments, "chapters": &c.chapters, "extraVideo": &c.extraVideo,
	}
	for k, v := range config {
		if flag := flags[k]; flag != nil {
			if v != "true" && v != "false" {
				return c, fmt.Errorf("%s must be true or false", k)
			}
			*flag = v == "true"
			continue
		}
		switch k {
		case "container":
			c.Container = v
		case "audioMode":
			c.AudioMode = v
		case "audioLanguages":
			c.AudioLanguages = v
		case "nativeLanguages":
			c.NativeLanguages = v
		case "mixCodec":
			c.MixCodec = v
		case "subtitleMode":
			c.SubtitleMode = v
		case "subtitleLanguages":
			c.SubtitleLanguages = v
		case "mixBitrate":
			bitrate, err := strconv.Atoi(v)
			if err != nil {
				return c, errors.New("mix bitrate must be an integer in kb/s")
			}
			c.MixBitrate = bitrate
		case "videoProfiles":
			profiles, err := parseProfiles(v)
			if err != nil {
				return c, err
			}
			c.profiles = profiles
		case "skipCodecs":
			if strings.TrimSpace(v) == "" {
				continue
			}
			for part := range strings.SplitSeq(v, ",") {
				code := strings.ToLower(strings.TrimSpace(part))
				if !codecName.MatchString(code) {
					return c, errors.New("enter comma-separated video codec names")
				}
				c.skip = append(c.skip, code)
			}
		case "hdr":
			c.hdr = v
		case "dolbyVision":
			c.dolbyVision = v
		case "sampleStart", "sampleDuration", "crfStep", "crfMax", "crfRetries":
			n, err := strconv.Atoi(v)
			if err != nil {
				return c, fmt.Errorf("%s must be an integer", k)
			}
			switch k {
			case "sampleStart":
				c.sample.start = n
			case "sampleDuration":
				c.sample.duration = n
			case "crfStep":
				c.crfStep = n
			case "crfMax":
				c.crfMax = n
			case "crfRetries":
				c.crfRetries = n
			}
		case "unsafeVideo":
			c.unsafeVideo = v
		case "fallback":
			c.fallback = v
		case "meanSSIM", "worstSSIM":
			score, err := strconv.ParseFloat(v, 64)
			if err != nil || !(score >= 0 && score <= 1) {
				return c, fmt.Errorf("%s must be between 0 and 1", k)
			}
			if k == "meanSSIM" {
				c.mean = score
			} else {
				c.worst = score
			}
		default:
			return c, fmt.Errorf("unknown render setting %q", k)
		}
	}
	if c.Container != "mkv" && c.Container != "mp4" {
		return c, errors.New("choose MKV or MP4")
	}
	if _, ok := config["attachments"]; !ok {
		c.attachments = c.Container == "mkv"
	}
	if c.Container == "mp4" && c.attachments {
		return c, errors.New("MP4 cannot store file attachments")
	}
	if c.sample.start < 0 || c.sample.start > 86400 || c.sample.duration < 0 || c.sample.duration > 3600 {
		return c, errors.New("sample start must be 0–86400 seconds and length 0–3600 seconds")
	}
	if c.crfStep < 1 || c.crfStep > 8 || c.crfMax < 1 || c.crfMax > 63 || c.crfRetries < 1 || c.crfRetries > 5 {
		return c, errors.New("adaptive CRF requires a step of 1–8, ceiling of 1–63 and 1–5 retries")
	}
	if (c.hdr != "copy" && c.hdr != "reject" && c.hdr != "hdr10") || (c.dolbyVision != "copy" && c.dolbyVision != "reject") || (c.unsafeVideo != "copy" && c.unsafeVideo != "reject") {
		return c, errors.New("unsupported video must be copied or rejected")
	}
	if c.fallback != "copy" && c.fallback != "fail" {
		return c, errors.New("failed checks must copy the original or fail the job")
	}
	return c, c.trackSettings.validate()
}

func (render) Describe(config engine.Config, _ string) (engine.Spec, error) {
	c, err := parseRender(config)
	if err != nil {
		return engine.Spec{}, err
	}
	spec := engine.Spec{Extension: "." + c.Container, SourceOnly: true}
	for _, p := range c.profiles {
		if p.Codec != "copy" && !slices.Contains(spec.Requires, encoderCapability(p.Codec)) {
			spec.Requires = append(spec.Requires, encoderCapability(p.Codec))
		}
	}
	if len(spec.Requires) > 0 && (c.mean > 0 || c.worst > 0) {
		spec.Requires = append(spec.Requires, "filter:ssim")
	}
	if c.StereoMix {
		spec.Requires = append(spec.Requires, encoderCapability(c.MixCodec))
	}
	if c.SubtitleMode != "none" {
		codec := "ass"
		if c.Container == "mp4" {
			codec = "mov_text"
		}
		spec.Requires = append(spec.Requires, encoderCapability(codec))
	}
	if c.sample.duration > 0 && !slices.Contains(spec.Requires, encoderCapability("ass")) {
		spec.Requires = append(spec.Requires, encoderCapability("ass"))
	}
	for _, key := range []string{"adaptive", "crfStep", "crfMax", "crfRetries", "sampleStart", "sampleDuration", "dolbyVision"} {
		if _, ok := config[key]; ok {
			spec.Requires = append(spec.Requires, "media.render.v2")
			break
		}
	}
	if c.hdr == "hdr10" && !slices.Contains(spec.Requires, "media.render.v2") {
		spec.Requires = append(spec.Requires, "media.render.v2")
	}
	return spec, nil
}

func (c renderConfig) video(v *stream) (videoProfile, error) {
	copyVideo := videoProfile{Codec: "copy"}
	if v == nil {
		return videoProfile{}, errors.New("no video stream found")
	}
	if slices.Contains(c.skip, v.Codec) {
		return copyVideo, nil
	}
	profile := selectProfile(c.profiles, v)
	if profile.Codec == "copy" {
		return profile, nil
	}
	dr := dynamicRange(v)
	if dr == "Dolby Vision" {
		if c.dolbyVision == "reject" {
			return videoProfile{}, errors.New("Dolby Vision rejected by workflow")
		}
		return copyVideo, nil
	}
	hdr := dr != "SDR"
	unsafe := v.Width%2 != 0 || v.Height%2 != 0 || (v.PixFmt != "yuv420p" && v.PixFmt != "yuv420p10le") ||
		(v.FieldOrder != "" && v.FieldOrder != "unknown" && v.FieldOrder != "progressive") ||
		(profile.Codec == "libsvtav1" && (v.Width < 64 || v.Height < 64))
	for _, side := range v.SideData {
		switch side.Type {
		case "Display Matrix", "Stereo 3D":
			unsafe = true
		}
	}
	if hdr && c.hdr == "reject" {
		return videoProfile{}, errors.New("HDR or wide-gamut material rejected by workflow")
	}
	if unsafe && c.unsafeVideo == "reject" {
		return videoProfile{}, errors.New("unsupported picture format rejected by workflow")
	}
	encodeHDR := dr == "HDR10" && c.hdr == "hdr10" && profile.Codec == "libsvtav1" && profile.Depth == 10 && v.PixFmt == "yuv420p10le"
	if (hdr && !encodeHDR) || unsafe {
		return copyVideo, nil
	}
	return profile, nil
}
