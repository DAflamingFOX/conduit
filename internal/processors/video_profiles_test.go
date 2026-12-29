package processors

import (
	"slices"
	"strings"
	"testing"
)

func TestVideoProfileSelection(t *testing.T) {
	for _, raw := range []string{"", "[]"} {
		profiles, err := parseProfiles(raw)
		if err != nil {
			t.Fatal(err)
		}
		p := selectProfile(profiles, &stream{Width: 300, Height: 200})
		if p.Codec != "copy" || p.outputCodec() != "copy" || len(p.options()) != 0 {
			t.Errorf("empty profiles changed the video: %+v", p)
		}
	}
	profiles, err := parseProfiles(`[
		{"field":"width","op":"gte","value":400,"codec":"copy"},
		{"field":"height","op":"lte","value":180,"codec":"libx264","preset":"fast","crf":20,"gop":0,"depth":8},
		{"field":"width","op":"eq","value":300,"codec":"libx265","preset":"slow","crf":30,"gop":10,"depth":10},
		{"field":"always","codec":"copy"}
	]`)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ width, height, match int }{
		{400, 180, 0}, {401, 179, 0}, {399, 180, 1}, {300, 179, 1},
		{300, 181, 2}, {299, 181, 3}, {301, 300, 3},
	} {
		got := selectProfile(profiles, &stream{Width: tc.width, Height: tc.height})
		if got != profiles[tc.match] {
			t.Errorf("%dx%d matched %+v, want profile %d", tc.width, tc.height, got, tc.match+1)
		}
	}
}

func TestVideoProfileOptions(t *testing.T) {
	for _, tc := range []struct {
		row, codec string
		want       []string
	}{
		{`{"field":"always","codec":"copy"}`, "copy", nil},
		{`{"field":"always","codec":"libx264","preset":"ultrafast","crf":0,"gop":0,"depth":8}`, "h264",
			[]string{"-c:v:0", "libx264", "-preset:v:0", "ultrafast", "-crf:v:0", "0", "-pix_fmt:v:0", "yuv420p", "-fps_mode:v:0", "passthrough"}},
		{`{"field":"always","codec":"libx265","preset":"placebo","crf":51,"gop":10000,"depth":10}`, "hevc",
			[]string{"-c:v:0", "libx265", "-preset:v:0", "placebo", "-crf:v:0", "51", "-pix_fmt:v:0", "yuv420p10le", "-fps_mode:v:0", "passthrough",
				"-g:v:0", "10000", "-x265-params:v:0", "pools=none:frame-threads=2:log-level=error"}},
		{`{"field":"always","codec":"libsvtav1","preset":"0","crf":0,"gop":0,"depth":8,"tune":0,"grain":0,"lookahead":-1,"parallelism":0}`, "av1",
			[]string{"-c:v:0", "libsvtav1", "-preset:v:0", "0", "-crf:v:0", "0", "-pix_fmt:v:0", "yuv420p", "-fps_mode:v:0", "passthrough",
				"-svtav1-params:v:0", "tune=0:film-grain=0"}},
		{`{"field":"always","codec":"libsvtav1","preset":"2","crf":10,"gop":0,"depth":8,"tune":1,"grain":1,"lookahead":0,"parallelism":0}`, "av1",
			[]string{"-c:v:0", "libsvtav1", "-preset:v:0", "2", "-crf:v:0", "10", "-pix_fmt:v:0", "yuv420p", "-fps_mode:v:0", "passthrough",
				"-svtav1-params:v:0", "tune=1:film-grain=1:lookahead=0"}},
		{`{"field":"always","codec":"libsvtav1","preset":"12","crf":63,"gop":1,"depth":10,"tune":2,"grain":50,"lookahead":120,"parallelism":6}`, "av1",
			[]string{"-c:v:0", "libsvtav1", "-preset:v:0", "12", "-crf:v:0", "63", "-pix_fmt:v:0", "yuv420p10le", "-fps_mode:v:0", "passthrough",
				"-g:v:0", "1", "-svtav1-params:v:0", "tune=2:film-grain=50:lookahead=120:lp=6"}},
	} {
		profiles, err := parseProfiles("[" + tc.row + "]")
		if err != nil {
			t.Fatalf("%s: %v", tc.row, err)
		}
		p := profiles[0]
		if got := p.outputCodec(); got != tc.codec {
			t.Errorf("%s: output codec %s, want %s", tc.row, got, tc.codec)
		}
		if got := p.options(); !slices.Equal(got, tc.want) {
			t.Errorf("%s: options %q, want %q", tc.row, got, tc.want)
		}
	}
}

func TestVideoProfileSchema(t *testing.T) {
	const last = `{"field":"always","codec":"copy"}`
	const first = `{"field":"height","op":"eq","value":1,"codec":"copy"}`
	const next = `{"field":"width","op":"gte","value":65535,"codec":"copy"}`
	rows := "[" + strings.Repeat(first+",", 22) + next + "," + last + "]"
	if _, err := parseProfiles(rows); err != nil {
		t.Fatal(err)
	}
	for _, raw := range []string{
		`null`, `true`, `{}`, `[null]`, `[[]]`, `[{}]`, `[] []`, `[]x`, `[`, `[` + last, `[` + last + `,]`,
		`[` + first + `]`, `[` + last + `,` + last + `]`, `[` + first + `,` + rows[1:],
		`[{"codec":"copy"}]`, `[{"field":"always"}]`, `[{"field":"always","codec":"copy","codec":"copy"}]`,
		`[{"field":"always","Codec":"copy"}]`, `[{"field":"always","codec":"copy","args":"-map 0"}]`,
		`[{"field":"always","codec":"copy","preset":"-i"}]`, `[{"field":"always","codec":"-filter_complex"}]`,
		`[{"field":"always","codec":"libx264","preset":"slow","gop":0,"depth":8}]`,
		`[{"field":"always","codec":"libx264","preset":"slow","crf":0,"gop":0,"depth":8,"grain":0}]`,
	} {
		if _, err := parseProfiles(raw); err == nil {
			t.Errorf("accepted %s", raw)
		}
	}
	for _, condition := range []string{
		`"field":"height","value":1`, `"field":"width","op":"gte"`, `"field":"pixels","op":"eq","value":1`,
		`"field":"width","op":"gt","value":1`, `"field":"height","op":"lte","value":0`, `"field":"width","op":"eq","value":65536`,
	} {
		if _, err := parseProfiles(`[{` + condition + `,"codec":"copy"},` + last + `]`); err == nil {
			t.Errorf("accepted %s", condition)
		}
	}
}

func TestVideoProfileInvalidSettings(t *testing.T) {
	const svt = `[{"field":"always","codec":"libsvtav1","preset":"1","crf":1,"gop":1,"depth":8,"tune":1,"grain":1,"lookahead":1,"parallelism":1}]`
	const x264 = `[{"field":"always","codec":"libx264","preset":"medium","crf":1,"gop":1,"depth":8}]`
	for _, tc := range []struct {
		row, setting string
		invalid      []string
	}{
		{x264, `"preset":"medium"`, []string{`"-i"`, `"fast -f null"`, `"1"`}},
		{x264, `"crf":1`, []string{`52`, `-1`, `0.5`, `"0"`, `null`}},
		{x264, `"gop":1`, []string{`-1`, `10001`}},
		{x264, `"depth":8`, []string{`0`, `9`, `12`}},
		{svt, `"preset":"1"`, []string{`1`, `"13"`, `"-1"`, `"1:lp=9"`}},
		{svt, `"crf":1`, []string{`64`, `-1`}},
		{svt, `"tune":1`, []string{`3`, `-1`}},
		{svt, `"grain":1`, []string{`51`, `-1`}},
		{svt, `"lookahead":1`, []string{`121`, `-2`}},
		{svt, `"parallelism":1`, []string{`7`, `-1`, `"1:film-grain=4"`}},
	} {
		key, _, _ := strings.Cut(tc.setting, ":")
		for _, bad := range tc.invalid {
			raw := strings.Replace(tc.row, tc.setting, key+":"+bad, 1)
			if _, err := parseProfiles(raw); err == nil {
				t.Errorf("accepted %s", raw)
			}
		}
		if _, err := parseProfiles(strings.Replace(tc.row, ","+tc.setting, "", 1)); err == nil {
			t.Errorf("accepted missing %s", key)
		}
	}
}
