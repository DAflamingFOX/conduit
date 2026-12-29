package processors

import (
	"maps"
	"slices"
	"strings"
	"testing"
)

func selectionSettings() trackSettings {
	return trackSettings{Container: "mkv", AudioMode: "all", SubtitleMode: "all", MixCodec: "aac", MixBitrate: 128}
}

func selectionAudio(index, channels int, lang, title string) stream {
	return stream{Type: "audio", Index: index, Codec: "ac3", Channels: channels, Tags: map[string]string{"LANGUAGE": lang, "Title": title}}
}

func selectionSubtitle(index int, codec, lang, title string) stream {
	return stream{Type: "subtitle", Index: index, Codec: codec, Tags: map[string]string{"language": lang, "title": title}}
}

func selectedTracks(t *testing.T, m media, c trackSettings, want ...string) trackPlan {
	t.Helper()
	p, err := planTracks(m, c)
	if err != nil {
		t.Fatal(err)
	}
	var mapped []string
	args := p.options()
	for i := 0; i < len(args); i += 2 {
		if args[i] == "-map" {
			mapped = append(mapped, args[i+1])
		}
	}
	if !slices.Equal(mapped, want) {
		t.Fatalf("mapped %v, want %v", mapped, want)
	}
	return p
}

func TestTrackSettingValidation(t *testing.T) {
	for _, value := range []string{"", "pt,", ",fi", "sv,,fr", "pt/es", "fra-deu", "zxx", "und-CA", "mul", "mis", "qaa", "zz", "fin,-map"} {
		c := selectionSettings()
		c.AudioMode, c.AudioLanguages = "languages", value
		if c.validate() == nil {
			t.Errorf("accepted ambiguous audioLanguages %q", value)
		}
	}
	for _, bad := range []func(*trackSettings){
		func(c *trackSettings) { c.AudioMode = "none" },
		func(c *trackSettings) { c.NativeLanguages = "und" },
		func(c *trackSettings) { c.SubtitleMode = "languages" },
		func(c *trackSettings) { c.SubtitleMode = "forced" },
		func(c *trackSettings) { c.SubtitleLanguages = "fr,-i" },
		func(c *trackSettings) { c.MixCodec = "-filter_complex" },
		func(c *trackSettings) { c.MixBitrate = 63 },
		func(c *trackSettings) { c.MixBitrate = 513 },
	} {
		c := selectionSettings()
		bad(&c)
		if c.validate() == nil {
			t.Errorf("accepted invalid configuration %+v", c)
		}
	}
}

func TestNativeEvidenceAndConflicts(t *testing.T) {
	c := selectionSettings()
	c.AudioMode, c.AudioLanguages, c.KeepNative = "languages", "pt-BR", true
	m := media{Streams: []stream{
		selectionAudio(1, 6, "deu", ""), selectionAudio(2, 2, "por", ""), selectionAudio(5, 1, "fre", ""),
	}}
	m.Streams[0].Disposition.Default = 1
	all := []string{"0:1", "0:2", "0:5"}
	selectedTracks(t, m, c, all...) // first/default is not native evidence
	c.NativeLanguages = "it"
	selectedTracks(t, m, c, all...)
	c.NativeLanguages = " it, fr-CA "
	selectedTracks(t, m, c, "0:2", "0:5")
	c.NativeLanguages = ""
	m.Streams[0].Disposition.Dub = 1
	selectedTracks(t, m, c, "0:2", "0:5")
	m.Streams[0].Disposition.Dub = 0
	m.Streams[2].Disposition.Original = 1
	selectedTracks(t, m, c, "0:2", "0:5")
	m.Format.Tags = map[string]string{"ORIGINAL_LANGUAGE": "ger"}
	selectedTracks(t, m, c, all...)
	m.Streams[2].Disposition.Original = 0
	selectedTracks(t, m, c, "0:1", "0:2")
	m.Streams[1].Tags["original_language"] = "und"
	selectedTracks(t, m, c, all...)
	m.Format.Tags, m.Streams[1].Tags["original_language"] = nil, "de"
	m.Streams[0].Tags["Title"] = "Italian"
	selectedTracks(t, m, c, all...) // a doubtful track can't establish a native
	c.KeepNative = false
	selectedTracks(t, m, c, "0:2")
	c.AudioLanguages = "nl"
	if _, err := planTracks(m, c); err == nil {
		t.Fatal("accepted removal of every audio stream")
	}
}

func TestIndependentLanguageFilters(t *testing.T) {
	m := media{Streams: []stream{
		selectionAudio(1, 2, "it", ""), selectionAudio(2, 2, "pt", "Commentary"),
		selectionAudio(3, 2, "sv", ""), selectionAudio(4, 2, "fi", ""),
		selectionAudio(5, 2, "sv", "Finnish"), selectionAudio(6, 1, "und", ""),
		selectionSubtitle(7, "ass", "fi", ""), selectionSubtitle(8, "hdmv_pgs_subtitle", "it", ""),
		selectionSubtitle(9, "subrip", "pt", ""), selectionSubtitle(10, "ass", "it", "Portuguese / Italian"),
		selectionSubtitle(11, "subrip", "it", "Dual"), selectionSubtitle(12, "ass", "fr,sv", ""),
		selectionSubtitle(13, "ass", "fr", ""), selectionSubtitle(14, "ass", "it", "Français"),
	}}
	m.Streams[2].Disposition.Comment = 1
	m.Streams[7].Disposition.Forced = 1
	m.Streams[12].Tags["LANGUAGE"] = "it"
	c := selectionSettings()
	c.AudioMode, c.AudioLanguages = "languages", "ita"
	c.KeepCommentary, c.KeepUnknownAudio = true, true
	c.SubtitleMode, c.SubtitleLanguages = "languages", "por"
	c.KeepUnknownSubtitles, c.KeepForced = true, true
	selectedTracks(t, m, c, "0:1", "0:2", "0:3", "0:5", "0:6", "0:8", "0:9", "0:10", "0:11", "0:12", "0:13", "0:14")
	c.KeepCommentary, c.KeepUnknownSubtitles = false, false
	selectedTracks(t, m, c, "0:1", "0:5", "0:6", "0:8", "0:9")
	c.KeepForced, c.KeepUnknownAudio = false, false
	selectedTracks(t, m, c, "0:1", "0:9")
	c.AudioMode, c.SubtitleMode = "all", "none"
	c.KeepForced = true
	selectedTracks(t, m, c, "0:1", "0:2", "0:3", "0:4", "0:5", "0:6")
}

func TestSubtitleLanguageVersusQualifiers(t *testing.T) {
	c := selectionSettings()
	c.SubtitleMode, c.SubtitleLanguages, c.KeepUnknownSubtitles = "languages", "nl", true
	m := media{Streams: []stream{
		selectionSubtitle(1, "ass", "es", "Latin American"),
		selectionSubtitle(2, "ass", "pt", "Português [SDH]"),
		selectionSubtitle(3, "ass", "es", "Español - Latin America (SDH)"),
		selectionSubtitle(4, "ass", "fr", "CC"),
		selectionSubtitle(5, "ass", "es", "Dutch (SDH)"),
		selectionSubtitle(6, "ass", "und", "Latin-American"),
		selectionSubtitle(7, "ass", "pt", "Latin"),
		selectionSubtitle(8, "ass", "nl", "SDH"),
	}}
	selectedTracks(t, m, c, "0:5", "0:6", "0:7", "0:8")
}

func TestMixEveryNonStereoOriginal(t *testing.T) {
	m := media{Streams: []stream{
		selectionAudio(1, 6, "fr", "Main"), selectionSubtitle(2, "mov_text", "fr", "Captions"),
		selectionAudio(3, 1, "es", "Cast"), selectionAudio(4, 2, "es", ""),
		selectionAudio(5, 2, "fr", ""), selectionAudio(6, 2, "fi", ""),
	}}
	m.Streams[0].Disposition.Default = 1
	m.Streams[4].ChannelLayout = "stereo"
	m.Streams[5].ChannelLayout = "2 channels (FC+LFE)"
	c := selectionSettings()
	selectedTracks(t, m, c, "0:1", "0:2", "0:3", "0:4", "0:5", "0:6")
	c.StereoMix = true
	p := selectedTracks(t, m, c, "0:1", "0:1", "0:2", "0:3", "0:3", "0:4", "0:5", "0:6", "0:6")
	args := p.options()
	opts := make(map[string]string)
	for i := 0; i < len(args); i += 2 {
		opts[args[i]] = args[i+1]
	}
	for _, index := range []string{"0", "2", "4", "5", "6"} {
		if opts["-c:a:"+index] != "copy" {
			t.Errorf("original audio %s not preserved", index)
		}
	}
	for _, index := range []string{"1", "3", "7"} {
		if opts["-c:a:"+index] != "aac" || opts["-ac:a:"+index] != "2" || opts["-b:a:"+index] != "128k" ||
			opts["-disposition:a:"+index] != "-default" || !strings.Contains(opts["-metadata:s:a:"+index], "Stereo AAC") {
			t.Errorf("incorrect stereo output %s: %v", index, args)
		}
	}
	if opts["-c:s:0"] != "ass" || opts["-disposition:a:0"] != "+default" {
		t.Errorf("expected converted text and preserved audio default: %v", args)
	}
}

func TestMP4SelectionRejectsIncompatibleOriginals(t *testing.T) {
	c := selectionSettings()
	c.Container, c.StereoMix = "mp4", true
	m := media{Streams: []stream{selectionAudio(1, 6, "it", ""), selectionSubtitle(2, "dvd_subtitle", "fr", "")}}
	if _, err := planTracks(m, c); err == nil {
		t.Fatal("accepted bitmap to text conversion")
	}
	c.SubtitleMode = "none"
	selectedTracks(t, m, c, "0:1", "0:1")
	m.Streams[0].Codec = "truehd"
	if _, err := planTracks(m, c); err == nil {
		t.Fatal("stereo mix substituted for incompatible original")
	}
}

func TestTrackResultValidation(t *testing.T) {
	c := selectionSettings()
	c.Container, c.StereoMix, c.MixCodec = "mp4", true, "libopus"
	m := media{Streams: []stream{
		selectionAudio(3, 6, "fr-CA", "Main"), selectionSubtitle(4, "ass", "fra", "Captions"),
		selectionSubtitle(5, "mov_text", "und", ""), selectionAudio(7, 2, "ger", ""),
	}}
	m.Streams[3].Disposition.Default = 1
	p := selectedTracks(t, m, c, "0:3", "0:3", "0:4", "0:5", "0:7")
	out := media{Streams: []stream{
		{Type: "video"}, selectionAudio(1, 6, "fra", ""), selectionAudio(2, 2, "fra", ""),
		selectionSubtitle(3, "mov_text", "fra", ""), selectionSubtitle(4, "mov_text", "", ""),
		selectionAudio(5, 2, "deu", ""),
	}}
	out.Streams[1].Tags["handler_name"] = "Main"
	out.Streams[2].Codec = "opus"
	out.Streams[2].Tags["handler_name"] = "Main (Stereo Opus)"
	out.Streams[3].Tags["handler_name"] = "Captions"
	out.Streams[3].Disposition.Default = 1
	out.Streams[5].Disposition.Default = 1
	if err := p.validate(out); err != nil {
		t.Fatal(err)
	}
	if copies := p.copied(out); !maps.Equal(copies, map[int]int{1: 3, 5: 7}) {
		t.Fatalf("incorrect byte-exact output to source mapping: %v", copies)
	}
	before := map[int]*payload{4: {size: 16, count: 1}}
	after := map[int]*payload{2: {size: 200, count: 8}, 3: {size: 10, count: 2}}
	if err := p.validatePayloads(out, before, after); err != nil {
		t.Fatal(err)
	}
	after[3].size = 4
	if p.validatePayloads(out, before, after) == nil {
		t.Fatal("accepted only empty subtitle packets")
	}
	delete(after, 2)
	if p.validatePayloads(out, nil, after) == nil {
		t.Fatal("accepted missing stereo payload")
	}
	for name, change := range map[string]func(*media){
		"missing":     func(m *media) { m.Streams = m.Streams[:5] },
		"extra":       func(m *media) { m.Streams = append(m.Streams, selectionAudio(6, 2, "de", "")) },
		"original":    func(m *media) { m.Streams[1].Channels = 2 },
		"language":    func(m *media) { m.Streams[2].Tags["LANGUAGE"] = "spa" },
		"title":       func(m *media) { m.Streams[2].Tags["handler_name"] = "Main" },
		"mix layout":  func(m *media) { m.Streams[2].ChannelLayout = "2 channels (FC+LFE)" },
		"mix default": func(m *media) { m.Streams[2].Disposition.Default = 1 },
		"subtitle":    func(m *media) { m.Streams[3].Codec = "ass" },
		"disposition": func(m *media) { m.Streams[3].Disposition.Forced = 1 },
		"codec":       func(m *media) { m.Streams[5].Codec = "aac" },
	} {
		bad := out
		bad.Streams = slices.Clone(out.Streams)
		for i := range bad.Streams {
			bad.Streams[i].Tags = maps.Clone(bad.Streams[i].Tags)
		}
		change(&bad)
		if p.validate(bad) == nil {
			t.Errorf("accepted incorrect %s", name)
		}
	}
}
