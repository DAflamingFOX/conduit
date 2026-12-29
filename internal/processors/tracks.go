package processors

import (
	"errors"
	"fmt"
	"iter"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"unicode"

	"golang.org/x/text/language"
	"golang.org/x/text/language/display"
)

type trackSettings struct {
	AudioMode, AudioLanguages, NativeLanguages   string
	KeepNative, KeepCommentary, KeepUnknownAudio bool
	StereoMix                                    bool
	MixCodec                                     string
	MixBitrate                                   int
	SubtitleMode, SubtitleLanguages              string
	KeepUnknownSubtitles, KeepForced             bool
	Container                                    string
	keep                                         map[int]bool
	verified                                     map[int]int
	notes                                        map[int]selectionNote
}

// Don't let the BCP 47 parser interpret two languages as one extlang tag.
var singleLanguage = regexp.MustCompile(`^[a-zA-Z]{2,3}([-_][a-zA-Z]{4})?([-_]([a-zA-Z]{2}|[0-9]{3}))?$`)

func languageCode(value string) string {
	value = strings.TrimSpace(value)
	if !singleLanguage.MatchString(value) {
		return ""
	}
	tag, err := language.Parse(value)
	if err != nil {
		return ""
	}
	base, _, _ := tag.Raw() // Base() can infer a language from the region.
	if base.IsPrivateUse() {
		return ""
	}
	code := base.ISO3()
	switch code {
	case "und", "mis", "mul", "zxx":
		return ""
	}
	return code
}

type languageSet map[string]bool

type trackLanguages struct {
	audio, native, subtitles languageSet
}

func (c trackSettings) languages() (trackLanguages, error) {
	var sets trackLanguages
	if c.Container != "mkv" && c.Container != "mp4" {
		return sets, errors.New("container must be mkv or mp4")
	}
	if c.AudioMode != "all" && c.AudioMode != "languages" {
		return sets, errors.New("audioMode must be all or languages")
	}
	if c.SubtitleMode != "all" && c.SubtitleMode != "languages" && c.SubtitleMode != "none" {
		return sets, errors.New("subtitleMode must be all, languages or none")
	}
	if c.MixCodec != "aac" && c.MixCodec != "libopus" {
		return sets, errors.New("mixCodec must be aac or libopus")
	}
	if c.MixBitrate < 64 || c.MixBitrate > 512 {
		return sets, errors.New("mixBitrate must be between 64 and 512 kbps")
	}
	for _, field := range []struct {
		name, value string
		required    bool
		set         *languageSet
	}{
		{"audioLanguages", c.AudioLanguages, c.AudioMode == "languages", &sets.audio},
		{"nativeLanguages", c.NativeLanguages, false, &sets.native},
		{"subtitleLanguages", c.SubtitleLanguages, c.SubtitleMode == "languages", &sets.subtitles},
	} {
		if !field.required && strings.TrimSpace(field.value) == "" {
			continue
		}
		codes := make(languageSet)
		for part := range strings.SplitSeq(field.value, ",") {
			code := languageCode(part)
			if code == "" {
				return sets, fmt.Errorf("%s requires comma-separated ISO language codes", field.name)
			}
			codes[code] = true
		}
		*field.set = codes
	}
	return sets, nil
}

func (c trackSettings) validate() error {
	_, err := c.languages()
	return err
}

func trackTag(tags map[string]string, key string) string {
	var value string
	var found bool
	for k, v := range tags {
		if strings.EqualFold(k, key) {
			if found && value != v {
				return "" // Conflicting spellings must not depend on map iteration order.
			}
			value, found = v, true
		}
	}
	return value
}

func trackTitle(s *stream) string {
	if title := trackTag(s.Tags, "title"); title != "" {
		return title
	}
	// MP4 track labels live in the handler name. Ignore muxer defaults.
	name := trackTag(s.Tags, "handler_name")
	if name == "SoundHandler" || name == "SubtitleHandler" || name == "VideoHandler" {
		return ""
	}
	return name
}

// Titles can call a tag into question, never establish a language. Use CLDR
// names and endonyms rather than limiting this protection to a preset list.
var titleLanguages = sync.OnceValue(func() map[string]string {
	names := make(map[string]string)
	english := display.English.Languages()
	for _, base := range display.Values.BaseLanguages() {
		code := base.ISO3()
		for _, name := range []string{base.String(), code, english.Name(base), display.Self.Name(base)} {
			if name != "" {
				names[strings.ToLower(name)] = code
			}
		}
	}
	return names
})

// Strip presentation and region qualifiers before looking for language
// conflicts. SDH, for example, is both a caption label and an ISO code;
// Latin in a regional adjective is not a claim about the spoken language.
var titleQualifiers = regexp.MustCompile(`\b(?:sdh|cc|hoh|closed captions?|latin[ -]+american?)\b`)

func uncertainLanguage(s *stream, code string) bool {
	if code == "" {
		return true
	}
	for key, title := range s.Tags {
		if !strings.EqualFold(key, "title") && !strings.EqualFold(key, "handler_name") {
			continue
		}
		label := strings.ToLower(title)
		if titleQualifiers.MatchString(label) {
			label = titleQualifiers.ReplaceAllString(label, " ")
		}
		for word := range strings.FieldsFuncSeq(label, func(r rune) bool {
			return !unicode.IsLetter(r) && !unicode.IsMark(r)
		}) {
			switch word {
			case "mixed", "multi", "dual", "multilingual", "bilingual":
				return true
			}
			if other := titleLanguages()[word]; other != "" && other != code {
				return true
			}
		}
	}
	return false
}

var commentaryTitle = regexp.MustCompile(`(?i)\bcommentary\b`)

type selectionNote struct {
	reason, evidence string
	uncertain        bool
}

func (c trackSettings) note(s *stream, reason, evidence string, uncertain bool) {
	if c.notes != nil {
		c.notes[s.Index] = selectionNote{reason, evidence, uncertain}
	}
}

func commentary(s *stream) bool {
	return s.Disposition.Comment != 0 || commentaryTitle.MatchString(trackTitle(s))
}

// A default track or the first audio stream need not be the original. A native
// language must have a credible, non-dubbed track before excluding others.
func audioDrops(m media, c trackSettings, sets trackLanguages) (map[int]bool, error) {
	if c.AudioMode == "all" {
		if c.notes != nil {
			for i := range m.Streams {
				s := &m.Streams[i]
				if s.Type == "audio" {
					c.note(s, "All audio selected", "Audio policy", false)
				}
			}
		}
		return nil, nil
	}
	var original string
	conflict := false
	claim := func(code string) {
		if code == "" || (original != "" && original != code) || (len(sets.native) != 0 && !sets.native[code]) {
			conflict = true
		}
		original = code
	}
	readClaims := func(tags map[string]string) {
		for k, v := range tags {
			if strings.EqualFold(k, "original_language") {
				claim(languageCode(v))
			}
		}
	}
	if c.KeepNative {
		readClaims(m.Format.Tags)
	}
	present := make(languageSet)
	type candidate struct {
		source *stream
		code   string
	}
	var candidates []candidate
	count := 0
	for i := range m.Streams {
		s := &m.Streams[i]
		if c.KeepNative {
			readClaims(s.Tags)
		}
		if s.Type != "audio" {
			continue
		}
		count++
		code := languageCode(trackTag(s.Tags, "language"))
		uncertain := (c.KeepNative || c.KeepUnknownAudio) && uncertainLanguage(s, code)
		if c.KeepNative {
			if s.Disposition.Original != 0 {
				if uncertain || s.Disposition.Dub != 0 {
					conflict = true
				}
				claim(code)
			}
			if !uncertain && s.Disposition.Dub == 0 {
				present[code] = true
			}
		}
		switch {
		case c.keep[s.Index]:
			c.note(s, "Protected by local review", "Index or native language correction", uncertain)
		case c.StereoMix && stereo(s) && c.unprovenMix(m, s):
			c.note(s, "Preserve possible stereo mix", "No matching verified provenance", uncertain)
		case uncertain && (c.KeepUnknownAudio || c.KeepNative):
			c.note(s, "Preserve uncertain language", "Missing or conflicting language evidence", true)
		case sets.audio[code]:
			c.note(s, "Selected audio language", "Language tag: "+code, false)
		case c.KeepCommentary && commentary(s):
			c.note(s, "Preserve commentary", "Commentary disposition or title", false)
		default:
			candidates = append(candidates, candidate{s, code})
		}
	}
	if c.KeepNative && (conflict || (original != "" && !present[original])) {
		for _, t := range candidates {
			c.note(t.source, "Preserve possible original", "Conflicting or unsupported original language claim", true)
		}
		return nil, nil
	}
	matched := original != ""
	for code := range sets.native {
		if present[code] {
			matched = true
			break
		}
	}
	drop := make(map[int]bool)
	for _, t := range candidates {
		if c.KeepNative {
			if !matched && t.source.Disposition.Dub == 0 {
				c.note(t.source, "Preserve possible original", "No reliable native language claim", true)
				continue
			}
			if sets.native[t.code] || (original != "" && original == t.code) {
				evidence := "Configured native language: " + t.code
				if original == t.code {
					evidence = "Original language tag or disposition: " + original
				}
				c.note(t.source, "Preserve native language", evidence, false)
				continue
			}
		}
		c.note(t.source, "Audio outside selection", "Language tag: "+t.code, false)
		drop[t.source.Index] = true
	}
	if count > 0 && len(drop) == count {
		if c.KeepNative && !matched {
			for _, t := range candidates {
				c.note(t.source, "Preserve last audio", "No reliable native language claim", true)
			}
			return nil, nil
		}
		return nil, errors.New("audio language selection would remove every audio track")
	}
	return drop, nil
}

type plannedTrack struct {
	source       *stream
	codec, title string
	mixBitrate   int
	mixTag       string
	mp4, primary bool
}

type trackPlan []plannedTrack

func stereo(s *stream) bool {
	if s.Channels != 2 {
		return false
	}
	// Count-only layouts are common; an explicit FC+LFE pair isn't stereo.
	switch s.ChannelLayout {
	case "", "unknown", "stereo", "downmix":
		return true
	}
	return false
}

func planTracks(m media, c trackSettings) (trackPlan, error) {
	sets, err := c.languages()
	if err != nil {
		return nil, err
	}
	drop, err := audioDrops(m, c, sets)
	if err != nil {
		return nil, err
	}
	var plan trackPlan
	audioOrdinal := 0
	var retainedMixTags map[int]string
	if len(c.verified) > 0 && c.Container == "mkv" {
		retainedMixTags = make(map[int]string, len(c.verified))
	}
	for i := range m.Streams {
		s := &m.Streams[i]
		t := plannedTrack{source: s, codec: "copy", mp4: c.Container == "mp4", primary: s.Disposition.Default != 0}
		switch s.Type {
		case "audio":
			if drop[s.Index] {
				continue
			}
			if s.Channels <= 0 {
				return nil, fmt.Errorf("unknown channel count for audio stream %d", s.Index)
			}
			if t.mp4 {
				switch s.Codec {
				case "aac", "ac3", "eac3", "alac", "mp2", "mp3", "opus", "flac", "dts", "vorbis":
				default:
					return nil, fmt.Errorf("cannot preserve audio stream %d (%s) in MP4", s.Index, s.Codec)
				}
			}
		case "subtitle":
			code := languageCode(trackTag(s.Tags, "language"))
			switch {
			case c.keep[s.Index]:
				c.note(s, "Protected by local review", "Index correction", false)
			case c.SubtitleMode == "none":
				c.note(s, "Subtitles disabled", "Subtitle policy", false)
				continue
			case c.SubtitleMode == "all":
				c.note(s, "All subtitles selected", "Subtitle policy", false)
			case c.KeepForced && s.Disposition.Forced != 0:
				c.note(s, "Preserve forced subtitle", "Forced disposition", false)
			case c.KeepUnknownSubtitles && uncertainLanguage(s, code):
				c.note(s, "Preserve uncertain language", "Missing or conflicting language evidence", true)
			case sets.subtitles[code]:
				c.note(s, "Selected subtitle language", "Language tag: "+code, false)
			default:
				c.note(s, "Subtitle outside selection", "Language tag: "+code, false)
				continue
			}
			if t.mp4 && s.Codec != "mov_text" {
				switch s.Codec {
				case "subrip", "ass", "ssa", "text", "webvtt":
					t.codec = "mov_text"
				default:
					return nil, fmt.Errorf("cannot convert subtitle stream %d (%s) to MP4 text", s.Index, s.Codec)
				}
			} else if !t.mp4 && s.Codec == "mov_text" {
				t.codec = "ass"
			}
		default:
			continue
		}
		// Explicitly map every selected stream. A muxer error is preferable to
		// silently omitting an unsupported format or transcoding an original.
		if s.Codec == "" || s.Codec == "unknown" {
			return nil, fmt.Errorf("unknown codec for %s stream %d", s.Type, s.Index)
		}
		t.title = trackTitle(s)
		t.mixTag = retainedMixTags[s.Index]
		plan = append(plan, t)
		if s.Type != "audio" {
			continue
		}
		ordinal := audioOrdinal
		audioOrdinal++
		if c.StereoMix && !stereo(s) {
			if mix, ok := c.verified[s.Index]; ok && !drop[mix] {
				if retainedMixTags != nil {
					retainedMixTags[mix] = mixIdentity(ordinal, c.MixCodec, c.MixBitrate)
				}
				continue
			}
			t.codec, t.mixBitrate, t.primary = c.MixCodec, c.MixBitrate, false
			if !t.mp4 {
				t.mixTag = mixIdentity(ordinal, t.codec, t.mixBitrate)
			}
			audioOrdinal++
			label := "Stereo AAC"
			if t.codec == "libopus" {
				label = "Stereo Opus"
			}
			if t.title != "" {
				label = t.title + " (" + label + ")"
			}
			t.title = label
			plan = append(plan, t)
		}
	}
	if c.Container == "mp4" {
		// MOV enables the first track of each kind if none was marked default.
		for _, kind := range []string{"audio", "subtitle"} {
			first := -1
			for i, t := range plan {
				if t.source.Type != kind {
					continue
				}
				if t.primary {
					first = -1
					break
				}
				if first < 0 {
					first = i
				}
			}
			if first >= 0 {
				plan[first].primary = true
			}
		}
	}
	return plan, nil
}

func (p trackPlan) options() []string {
	var args []string
	audio, subtitle := 0, 0
	for _, t := range p {
		s := t.source
		var spec string
		if s.Type == "audio" {
			spec = ":a:" + strconv.Itoa(audio)
			audio++
		} else {
			spec = ":s:" + strconv.Itoa(subtitle)
			subtitle++
		}
		args = append(args, "-map", "0:"+strconv.Itoa(s.Index), "-c"+spec, t.codec)
		if t.mixBitrate != 0 {
			args = append(args, "-ac"+spec, "2", "-channel_layout"+spec, "stereo", "-b"+spec, strconv.Itoa(t.mixBitrate)+"k")
		}
		if t.mixTag != "" {
			args = append(args, "-metadata:s"+spec, "CONDUIT_MIX_OF="+t.mixTag)
		}
		// Modify only default; retain inherited accessibility and role flags.
		disposition := "-default"
		if t.primary {
			disposition = "+default"
		}
		args = append(args, "-disposition"+spec, disposition)
		if lang := trackTag(s.Tags, "language"); lang != "" {
			if t.mp4 {
				if code := languageCode(lang); code != "" {
					lang = code
				}
			}
			args = append(args, "-metadata:s"+spec, "language="+lang)
		}
		if t.title != "" {
			args = append(args, "-metadata:s"+spec, "title="+t.title)
			if t.mp4 {
				args = append(args, "-metadata:s"+spec, "handler_name="+t.title)
			}
		}
	}
	return args
}

func sameTrackLanguage(a, b string) bool {
	if a == "" {
		a = "und"
	}
	if b == "" {
		b = "und"
	}
	if strings.EqualFold(a, b) {
		return true
	}
	code := languageCode(a)
	return code != "" && code == languageCode(b)
}

func (p trackPlan) validate(result media) error {
	n := 0
	for i := range result.Streams {
		s := &result.Streams[i]
		if s.Type != "audio" && s.Type != "subtitle" {
			continue
		}
		if n == len(p) {
			return fmt.Errorf("unexpected %s stream %d", s.Type, s.Index)
		}
		t := p[n]
		n++
		in := t.source
		codec := t.codec
		switch codec {
		case "copy":
			codec = in.Codec
		case "libopus":
			codec = "opus"
		}
		if s.Type != in.Type || s.Codec != codec {
			return fmt.Errorf("expected %s stream %d to be %s", in.Type, s.Index, codec)
		}
		if t.mixTag != "" && trackTag(s.Tags, "CONDUIT_MIX_OF") != t.mixTag {
			return fmt.Errorf("incorrect mix mapping on audio stream %d", s.Index)
		}
		if t.mixBitrate != 0 {
			if !stereo(s) {
				return fmt.Errorf("audio stream %d is not stereo", s.Index)
			}
		} else if s.Type == "audio" && (s.Channels != in.Channels || s.ChannelLayout != in.ChannelLayout || s.SampleRate != in.SampleRate) {
			return fmt.Errorf("audio layout or sample rate changed for stream %d", s.Index)
		}
		if !sameTrackLanguage(trackTag(in.Tags, "language"), trackTag(s.Tags, "language")) || trackTitle(s) != t.title {
			return fmt.Errorf("language or title changed for %s stream %d", s.Type, s.Index)
		}
		a, b := in.Disposition, s.Disposition
		if t.primary {
			a.Default = 1
		} else {
			a.Default = 0
		}
		if a != b {
			return fmt.Errorf("unexpected disposition on %s stream %d", s.Type, s.Index)
		}
	}
	if n != len(p) {
		return fmt.Errorf("expected %d audio and subtitle streams, found %d", len(p), n)
	}
	return nil
}

// After validate, the order and count of these streams match the plan.
func (p trackPlan) mapped(result media) iter.Seq2[*plannedTrack, *stream] {
	return func(yield func(*plannedTrack, *stream) bool) {
		n := 0
		for i := range result.Streams {
			s := &result.Streams[i]
			if s.Type == "audio" || s.Type == "subtitle" {
				if !yield(&p[n], s) {
					return
				}
				n++
			}
		}
	}
}

func (t *plannedTrack) exactCopy() bool {
	// MP4 can insert end-of-subtitle packets even when remuxing mov_text.
	return t.codec == "copy" && t.source.Codec != "mov_text"
}

func (p trackPlan) copied(result media) map[int]int {
	copies := make(map[int]int)
	for t, s := range p.mapped(result) {
		if t.exactCopy() {
			copies[s.Index] = t.source.Index
		}
	}
	return copies
}

func (p trackPlan) validatePayloads(result media, before, after map[int]*payload) error {
	nonempty := func(s *stream, data *payload) bool {
		// A mov_text sample containing only the two-byte length is empty.
		return data != nil && data.size > 0 && (s.Codec != "mov_text" || data.size > 2*data.count)
	}
	for t, s := range p.mapped(result) {
		if t.exactCopy() {
			continue
		}
		if (t.mixBitrate != 0 || nonempty(t.source, before[t.source.Index])) && !nonempty(s, after[s.Index]) {
			return fmt.Errorf("empty %s payload for stream %d", s.Type, s.Index)
		}
	}
	return nil
}
