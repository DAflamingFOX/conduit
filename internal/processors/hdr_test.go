package processors

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"conduit/internal/engine"
)

func TestHDRStreamClassification(t *testing.T) {
	for _, tc := range []struct {
		v    stream
		side string
		want string
	}{
		{stream{PixFmt: "yuv420p10le"}, "", "SDR"},
		{stream{ColorTransfer: "smpte2084", Primaries: "bt2020"}, "Mastering display metadata", "HDR10"},
		{stream{ColorTransfer: "arib-std-b67", Primaries: "bt2020"}, "", "HLG"},
		{stream{Primaries: "bt2020"}, "", "HDR"},
		{stream{Tags: map[string]string{"HDR_FORMAT": "HDR10"}}, "", "HDR"},
		{stream{}, "Content light level metadata", "HDR"},
		{stream{ColorTransfer: "smpte2084"}, "HDR Dynamic Metadata SMPTE2094-40 (HDR10+)", "HDR"},
		{stream{ColorTransfer: "smpte2084"}, "DOVI configuration record", "Dolby Vision"},
		{stream{ColorTransfer: "smpte2084", CodecTag: "dvh1"}, "", "Dolby Vision"},
		{stream{Tags: map[string]string{"HDR_FORMAT": "Dolby Vision, HDR10 compatible"}}, "", "Dolby Vision"},
	} {
		if tc.side != "" {
			tc.v.SideData = append(tc.v.SideData, streamSideData{Type: tc.side})
		}
		if got := dynamicRange(&tc.v); got != tc.want {
			t.Errorf("%+v: got %s, want %s", tc.v, got, tc.want)
		}
	}
}

func TestHDR10RejectsLateOrIncompleteMetadata(t *testing.T) {
	readHDR := func(r *strings.Reader, want *hdrMetadata, rejectDolby bool) (*hdrMetadata, error) {
		return (&pictureScan{rejectDolby: rejectDolby}).readHDR(r, want)
	}
	const frame = `[FRAME]
pix_fmt=yuv420p10le
color_range=tv
color_space=bt2020nc
color_primaries=bt2020
color_transfer=smpte2084
[SIDE_DATA]
side_data_type=Content light level metadata
max_content=1000
max_average=400
[/SIDE_DATA]
[/FRAME]
`
	if h, err := readHDR(strings.NewReader(frame+frame), nil, false); err != nil || h == nil || h.light != [2]uint16{1000, 400} {
		t.Fatalf("lost static content light: %+v, %v", h, err)
	}
	unknown := strings.NewReplacer("max_content=1000", "max_content=0", "max_average=400", "max_average=0").Replace(frame)
	if h, err := readHDR(strings.NewReader(unknown+unknown), &hdrMetadata{}, false); err != nil || h == nil || *h != (hdrMetadata{}) {
		t.Fatalf("unspecified content light must stay unspecified: %+v, %v", h, err)
	}
	if _, err := readHDR(strings.NewReader(unknown+frame), nil, false); !errors.Is(err, errUnsupportedHDR) {
		t.Errorf("unexpected change from unspecified to known levels: %v", err)
	}
	for _, change := range []struct{ from, to string }{
		{"Content light level metadata", "HDR Dynamic Metadata SMPTE2094-40 (HDR10+)"},
		{"Content light level metadata", "Dolby Vision RPU Data"},
		{"Content light level metadata", "Mastering display metadata"},
		{"max_content=1000", "max_content=2000"},
		{"max_average=400", "max_average=401"},
		{"max_average=400", ""},
		{"max_content=1000", "max_content=0"},
		{"color_range=tv", "color_range=pc"},
		{"color_transfer=smpte2084", "color_transfer=arib-std-b67"},
	} {
		second := strings.Replace(frame, change.from, change.to, 1)
		if _, err := readHDR(strings.NewReader(frame+second), nil, false); !errors.Is(err, errUnsupportedHDR) {
			t.Errorf("expected copy for %q, got %v", change.to, err)
		}
	}
	dolby := strings.Replace(frame, "Content light level metadata", "Dolby Vision RPU Data", 1)
	if _, err := readHDR(strings.NewReader(frame+dolby), nil, true); err == nil || !strings.Contains(err.Error(), "Dolby Vision") {
		t.Fatalf("expected rejection for a late Dolby Vision RPU, got %v", err)
	}
}

func TestRenderStaticHDR10(t *testing.T) {
	requireAV1(t)
	const picture = "testsrc2=size=192x108:rate=12:duration=1,format=yuv420p10le,setparams=colorspace=bt2020nc:color_primaries=bt2020:color_trc=smpte2084:range=tv"
	source := muxFixture(t, "-f", "lavfi", "-i", picture, "-c:v", "libx265", "-preset", "ultrafast", "-x265-params",
		"repeat-headers=0:pools=none:frame-threads=1:log-level=error:master-display=G(13250,34500)B(7500,3000)R(34000,16000)WP(15635,16450)L(10000000,50):max-cll=1000,400")
	job := engine.Task{Input: source, Original: true, Output: filepath.Join(t.TempDir(), "hdr.mkv"),
		Config: engine.Config{"videoProfiles": sampleProfile, "hdr": "hdr10", "fallback": "fail"}}
	p := New()["media.render"]
	if err := p.Run(t.Context(), job); err != nil {
		t.Fatal(err)
	}
	if err := p.Validate(t.Context(), job); err != nil {
		t.Fatal(err)
	}
	result := probed(t, job.Output)
	if v := result.video(); v == nil || v.Codec != "av1" || !hdr10Signals(v) {
		t.Fatalf("expected 10-bit PQ AV1, got %+v", v)
	}
	out, err := os.Open(job.Output)
	if err != nil {
		t.Fatal(err)
	}
	defer out.Close()
	want := hdrMetadata{
		display: [10]uint32{17367, 45220, 9830, 3932, 44564, 20972, 20493, 21561, 256000, 82},
		light:   [2]uint16{1000, 400},
	}
	if ok, err := want.verify(t.Context(), out); err != nil || !ok {
		t.Fatalf("lost mastering display or content light metadata: %v", err)
	}

	t.Run("unspecified light levels", func(t *testing.T) {
		task := job
		task.Input = muxFixture(t, "-f", "lavfi", "-i", picture, "-c:v", "libx265", "-preset", "ultrafast", "-x265-params",
			"repeat-headers=0:pools=none:frame-threads=1:log-level=error:master-display=G(8500,39850)B(6550,2300)R(35400,14600)WP(15635,16450)L(10000000,0):max-cll=0,0")
		task.Output = filepath.Join(t.TempDir(), "unspecified.mkv")
		if err := p.Run(t.Context(), task); err != nil {
			t.Fatal(err)
		}
		if err := p.Validate(t.Context(), task); err != nil {
			t.Fatal(err)
		}
		encoded := probed(t, task.Output)
		if v := encoded.video(); v == nil || v.Codec != "av1" || !hdr10Signals(v) {
			t.Fatalf("expected HDR10 AV1 with unknown content light, got %+v", v)
		}
	})

	// A replacement can have the right color tags but no mastering or light data.
	job.Output = muxFixture(t, "-f", "lavfi", "-i", picture, "-c:v", "libsvtav1", "-preset", "10", "-svtav1-params", "lp=2")
	if err := p.Validate(t.Context(), job); err == nil || !strings.Contains(err.Error(), "HDR") {
		t.Fatalf("expected rejection for missing HDR metadata, got %v", err)
	}

	// Explicit dynamic signaling overrides the PQ transfer and selected encoder.
	job.Input = muxFixture(t, "-i", source, "-c", "copy", "-metadata:s:v:0", "HDR_FORMAT=HDR10+")
	job.Output = filepath.Join(t.TempDir(), "dynamic.mkv")
	if err := p.Run(t.Context(), job); err != nil {
		t.Fatal(err)
	}
	result = probed(t, job.Output)
	if v := result.video(); v == nil || v.Codec != "hevc" {
		t.Fatalf("expected original dynamic video, got %+v", v)
	}
	if err := p.Validate(t.Context(), job); err != nil {
		t.Fatal(err)
	}
}
