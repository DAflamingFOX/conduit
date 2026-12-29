package processors

import (
	"errors"
	"strings"
	"testing"

	"conduit/internal/engine"
)

func TestRenderProtectedPictures(t *testing.T) {
	c, err := parseRender(engine.Config{"videoProfiles": sampleProfile, "protectLossless": "true"})
	if err != nil {
		t.Fatal(err)
	}
	base := stream{Type: "video", Codec: "h264", Width: 160, Height: 90, PixFmt: "yuv420p"}
	for _, change := range []func(*stream){
		func(v *stream) { v.Codec = "ffv1" },
		func(v *stream) { v.Profile = "High 4:4:4 Predictive Lossless" },
		func(v *stream) { v.Profile = "Multiview High" },
		func(v *stream) { v.BitsRaw = "12" },
		func(v *stream) { v.PixFmt = "yuv422p10le" },
		func(v *stream) { v.Tags = map[string]string{"ALPHA_MODE": "1"} },
		func(v *stream) { v.Tags = map[string]string{"stereo_mode": "left_right"} },
		func(v *stream) { v.SideData = []streamSideData{{Type: "Display Matrix"}} },
	} {
		v := base
		change(&v)
		if profile, err := c.video(&v); err != nil || profile.Codec != "copy" {
			t.Fatalf("protected source encoded: %+v (%v)", v, err)
		}
		strict := c
		strict.unsafeVideo = "reject"
		if _, err := strict.video(&v); err == nil {
			t.Fatalf("protected source not rejected: %+v", v)
		}
	}
	m := media{Streams: []stream{base, base}}
	m.Streams[1].Index = 1
	if p, err := c.plan(m); err != nil || p.profile.Codec != "copy" || len(p.extras) != 1 {
		t.Fatalf("secondary picture not preserved: %+v, %v", p, err)
	}
	c.unsafeVideo = "reject"
	if _, err := c.plan(m); err == nil {
		t.Fatal("multiple main videos not rejected")
	}
	m.Streams[1].Disposition.Attached = 1
	if p, err := c.plan(m); err != nil || p.profile.Codec == "copy" {
		t.Fatalf("cover mistaken for main video: %+v, %v", p, err)
	}
}

func TestRenderProtectedLateFrame(t *testing.T) {
	const first = "[FRAME]\npix_fmt=yuv420p\nrepeat_pict=0\ninterlaced_frame=0\n[/FRAME]\n"
	for _, field := range []string{"repeat_pict=1", "interlaced_frame=1", "side_data_type=Stereo 3D", "pix_fmt=yuva420p"} {
		frames := first + "[FRAME]\n" + field + "\n[/FRAME]\n"
		scan := pictureScan{sdr: true}
		if _, err := scan.readHDR(strings.NewReader(frames), nil); !errors.Is(err, errUnsupportedHDR) || !scan.unsafe {
			t.Fatalf("missed %s: %v", field, err)
		}
		strict := pictureScan{sdr: true, rejectUnsafe: true}
		if _, err := strict.readHDR(strings.NewReader(frames), nil); err == nil || !strings.Contains(err.Error(), "rejected") {
			t.Fatalf("accepted %s under strict guard: %v", field, err)
		}
	}
	late := first + "[FRAME]\nside_data_type=HDR Dynamic Metadata SMPTE2094-40 (HDR10+)\n[/FRAME]\n"
	if _, err := (&pictureScan{sdr: true}).readHDR(strings.NewReader(late), nil); !errors.Is(err, errUnsupportedHDR) {
		t.Fatalf("missed unadvertised HDR10+: %v", err)
	}
}

func TestHDRCopySignaling(t *testing.T) {
	a := stream{SideData: []streamSideData{{Type: "DOVI configuration record", Hash: [32]byte{1}}}}
	b := stream{SideData: []streamSideData{{Type: "DOVI configuration record", Hash: [32]byte{2}}}}
	if sameVideoSignals(&a, &b) {
		t.Fatal("changed dynamic metadata accepted with identical side data type")
	}
}
