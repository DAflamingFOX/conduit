package processors

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"
)

type videoProfile struct {
	Field       string `json:"field"`
	Op          string `json:"op"`
	Value       int    `json:"value"`
	Codec       string `json:"codec"`
	Preset      string `json:"preset"`
	CRF         int    `json:"crf"`
	GOP         int    `json:"gop"`
	Depth       int    `json:"depth"`
	Tune        int    `json:"tune"`
	Grain       int    `json:"grain"`
	Lookahead   int    `json:"lookahead"`
	Parallelism int    `json:"parallelism"`
}

func parseProfiles(raw string) ([]videoProfile, error) {
	if raw == "" {
		return nil, nil
	}
	d := json.NewDecoder(strings.NewReader(raw))
	if tok, err := d.Token(); err != nil || tok != json.Delim('[') {
		return nil, errors.New("videoProfiles must be a JSON array")
	}
	var profiles []videoProfile
	for d.More() {
		if len(profiles) == 24 {
			return nil, errors.New("videoProfiles allows at most 24 rows")
		}
		p, err := readVideoProfile(d)
		if err != nil {
			return nil, fmt.Errorf("video profile %d: %w", len(profiles)+1, err)
		}
		last := !d.More()
		if (p.Field == "always") != last {
			return nil, errors.New("the final video profile must use always, and no other profile may use it")
		}
		profiles = append(profiles, p)
	}
	if tok, err := d.Token(); err != nil || tok != json.Delim(']') {
		return nil, errors.New("invalid videoProfiles array")
	}
	if _, err := d.Token(); err != io.EOF {
		return nil, errors.New("unexpected data after videoProfiles")
	}
	return profiles, nil
}

func readVideoProfile(d *json.Decoder) (videoProfile, error) {
	var p videoProfile
	if tok, err := d.Token(); err != nil || tok != json.Delim('{') {
		return p, errors.New("expected an object")
	}
	// Struct decoding alone accepts duplicate and case-insensitive keys and
	// cannot distinguish missing numeric settings from an explicit zero.
	missing := map[string]any{
		"field": &p.Field, "op": &p.Op, "value": &p.Value, "codec": &p.Codec,
		"preset": &p.Preset, "crf": &p.CRF, "gop": &p.GOP, "depth": &p.Depth,
		"tune": &p.Tune, "grain": &p.Grain, "lookahead": &p.Lookahead, "parallelism": &p.Parallelism,
	}
	for d.More() {
		tok, err := d.Token()
		if err != nil {
			return p, err
		}
		key := tok.(string)
		dst := missing[key]
		if dst == nil {
			return p, fmt.Errorf("unknown or duplicate field %q", key)
		}
		// Decode into the typed pointer, but let JSON null clear dst.
		if err := d.Decode(&dst); err != nil || dst == nil {
			return p, fmt.Errorf("invalid value for %s", key)
		}
		delete(missing, key)
	}
	if _, err := d.Token(); err != nil {
		return p, err
	}
	for _, group := range []struct {
		required bool
		keys     []string
	}{
		{true, []string{"field", "codec"}},
		{p.Field != "always", []string{"op", "value"}},
		{p.Codec != "copy", []string{"preset", "crf", "gop", "depth"}},
		{p.Codec == "libsvtav1", []string{"tune", "grain", "lookahead", "parallelism"}},
	} {
		for _, key := range group.keys {
			if group.required && missing[key] != nil {
				return p, fmt.Errorf("missing %s", key)
			}
			if !group.required && missing[key] == nil {
				return p, fmt.Errorf("unexpected %s", key)
			}
		}
	}
	return p, p.validate()
}

func (p videoProfile) validate() error {
	switch p.Field {
	case "height", "width":
		if p.Op != "gte" && p.Op != "lte" && p.Op != "eq" {
			return errors.New("op must be gte, lte or eq")
		}
		if p.Value < 1 || p.Value > 65535 {
			return errors.New("dimension must be between 1 and 65535")
		}
	case "always":
	default:
		return errors.New("field must be height, width or always")
	}
	maxCRF := 51
	switch p.Codec {
	case "copy":
		return nil
	case "libx264", "libx265":
		switch p.Preset {
		case "ultrafast", "superfast", "veryfast", "faster", "fast", "medium", "slow", "slower", "veryslow", "placebo":
		default:
			return errors.New("unsupported encoding preset")
		}
	case "libsvtav1":
		maxCRF = 63
		preset, err := strconv.Atoi(p.Preset)
		if err != nil || preset < 0 || preset > 12 || strconv.Itoa(preset) != p.Preset {
			return errors.New("SVT-AV1 preset must be between 0 and 12")
		}
		if p.Tune < 0 || p.Tune > 2 || p.Grain < 0 || p.Grain > 50 {
			return errors.New("SVT-AV1 tune must be 0..2 and grain 0..50")
		}
		if p.Lookahead < -1 || p.Lookahead > 120 || p.Parallelism < 0 || p.Parallelism > 6 {
			return errors.New("SVT-AV1 lookahead must be -1..120 and parallelism 0..6")
		}
	default:
		return errors.New("unsupported video codec")
	}
	if p.CRF < 0 || p.CRF > maxCRF {
		return fmt.Errorf("crf must be between 0 and %d", maxCRF)
	}
	if p.GOP < 0 || p.GOP > 10000 {
		return errors.New("gop must be between 0 and 10000")
	}
	if p.Depth != 8 && p.Depth != 10 {
		return errors.New("depth must be 8 or 10")
	}
	return nil
}

func selectProfile(profiles []videoProfile, v *stream) videoProfile {
	for i := range profiles {
		p := &profiles[i]
		if p.Field == "always" {
			return *p
		}
		dimension := v.Height
		if p.Field == "width" {
			dimension = v.Width
		}
		if p.Op == "gte" && dimension >= p.Value ||
			p.Op == "lte" && dimension <= p.Value ||
			p.Op == "eq" && dimension == p.Value {
			return *p
		}
	}
	return videoProfile{Codec: "copy"}
}

func (p videoProfile) options() []string {
	if p.Codec == "copy" {
		return nil
	}
	pix := "yuv420p"
	if p.Depth == 10 {
		pix = "yuv420p10le"
	}
	args := make([]string, 0, 14)
	args = append(args, "-c:v:0", p.Codec, "-preset:v:0", p.Preset, "-crf:v:0", strconv.Itoa(p.CRF),
		"-pix_fmt:v:0", pix, "-fps_mode:v:0", "passthrough")
	if p.GOP != 0 {
		args = append(args, "-g:v:0", strconv.Itoa(p.GOP))
	}
	switch p.Codec {
	case "libx265":
		args = append(args, "-x265-params:v:0", "pools=none:frame-threads=2:log-level=error")
	case "libsvtav1":
		var params strings.Builder
		fmt.Fprintf(&params, "tune=%d:film-grain=%d", p.Tune, p.Grain)
		if p.Lookahead >= 0 {
			fmt.Fprintf(&params, ":lookahead=%d", p.Lookahead)
		}
		if p.Parallelism > 0 {
			fmt.Fprintf(&params, ":lp=%d", p.Parallelism)
		}
		args = append(args, "-svtav1-params:v:0", params.String())
	}
	return args
}

func (p videoProfile) outputCodec() string {
	switch p.Codec {
	case "libsvtav1":
		return "av1"
	case "libx265":
		return "hevc"
	case "libx264":
		return "h264"
	default:
		return "copy"
	}
}
