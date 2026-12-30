package protocol

import (
	"bytes"
	"encoding/json"
	"errors"
	"math"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"conduit/internal/engine"
)

const telemetryLimit = 512 << 10

var findingStep = regexp.MustCompile(`^[a-zA-Z][a-zA-Z0-9_-]{0,47}$`)

const truncated = "Worker telemetry truncated"

// Telemetry owns a bounded prefix of the processor's findings. The same wire
// checks apply here and at receipt; a malformed finding cannot strand a lease.
type Telemetry struct {
	findings []engine.Finding
	state    wireState
	full     bool
}

func (t *Telemetry) Add(f engine.Finding) {
	if t.full {
		return
	}
	// Reserve room for one final integrity finding, including its separator.
	if !t.state.accept(f) || t.state.size+256 > telemetryLimit {
		t.full = true
		if !findingStep.MatchString(f.Step) {
			f.Step = "worker"
		}
		f = engine.Finding{Step: f.Step, Kind: "integrity", Status: "warning", Reason: truncated}
	} else {
		f.Data = bytes.Clone(f.Data)
	}
	t.findings = append(t.findings, f)
}

// Findings returns a read-only view after collection.
func (t *Telemetry) Findings() []engine.Finding { return t.findings }

// ValidateReport validates worker claims, never server verification evidence.
func ValidateReport(r Report) error {
	if len(r.Step) > 128 || len(r.Error) > 4096 || math.IsNaN(r.Progress) || r.Progress < 0 || r.Progress > 1 ||
		r.PeakMemoryBytes != nil && *r.PeakMemoryBytes <= 0 {
		return errors.New("invalid worker measurements")
	}
	if r.Usage != nil && (math.IsNaN(r.Usage.CPUPercent) || math.IsInf(r.Usage.CPUPercent, 0) ||
		r.Usage.CPUPercent < 0 || r.Usage.CPUPercent > 100 || r.Usage.MemoryBytes <= 0) {
		return errors.New("invalid worker usage")
	}
	switch r.FailureKind {
	case "":
	case "processor", "storage", "sourceChanged", "oom":
		if r.Error == "" {
			return errors.New("worker failure without error")
		}
	default:
		return errors.New("invalid worker failure kind")
	}
	var state wireState
	for i, f := range r.Telemetry {
		if !state.accept(f) || f.Kind == "integrity" && i != len(r.Telemetry)-1 {
			return errors.New("invalid worker telemetry")
		}
	}
	return nil
}

type trials struct {
	next, limit int64
}

type wireState struct {
	size   int
	byStep map[string]trials
}

func (s *wireState) accept(f engine.Finding) bool {
	if !findingStep.MatchString(f.Step) || len(f.Data) > 8192 || len(f.Reason) > 64 || len(f.Kind) > 16 || len(f.Status) > 16 {
		return false
	}
	if strings.Contains(f.Kind, ":") || strings.Contains(f.Status, ":") {
		return false
	}
	encoded, err := json.Marshal(f)
	if err != nil {
		return false
	}
	s.size += len(encoded) + 1 // comma or opening bracket
	if s.size+1 > telemetryLimit {
		return false
	}
	key := f.Kind + ":" + f.Status + ":" + f.Reason
	switch key {
	case "integrity:warning:" + truncated, "fallback:warning:Copy original video",
		"hdr:warning:multiple main videos", "hdr:warning:protected picture format", "hdr:warning:unsupported HDR metadata",
		"hdr:warning:protected frame properties", "hdr:warning:protected lossless source",
		"quality:fail:mismatch", "quality:fail:unavailable":
		return len(f.Data) == 0
	}
	d := json.NewDecoder(bytes.NewReader(f.Data))
	d.UseNumber()
	data := object(d, true)
	if data == nil {
		return false
	}
	switch key {
	case "plan:pass:Resolved video policy":
		_, ok := data["sample"].(bool)
		return len(data) == 2 && ok && oneOf(data["codec"], "copy", "libsvtav1", "libx264", "libx265")
	case "trial:pass:accepted", "trial:warning:retry", "trial:fail:rejected", "trial:fail:error":
		if !data.validTrial() {
			return false
		}
		n, _ := data["trial"].(json.Number).Int64()
		limit, _ := data["maxTrials"].(json.Number).Int64()
		if s.byStep == nil {
			s.byStep = make(map[string]trials)
		}
		previous, seen := s.byStep[f.Step]
		if !seen && n != 1 || seen && previous != (trials{n, limit}) || n > limit || f.Status == "warning" && n == limit {
			return false
		}
		next := int64(0)
		if f.Status == "warning" {
			next = n + 1
		}
		s.byStep[f.Step] = trials{next, limit}
		return true
	case "quality:pass:met", "quality:fail:below":
		return data.validQuality()
	}
	return false
}

// Parse only the two object levels in the protocol. Unlike decoding into a
// struct, this rejects duplicate, case-folded and null fields.
type fields map[string]any

func object(d *json.Decoder, root bool) fields {
	if tok, err := d.Token(); err != nil || tok != json.Delim('{') {
		return nil
	}
	m := fields{}
	for d.More() {
		tok, err := d.Token()
		k, ok := tok.(string)
		if err != nil || !ok || m[k] != nil {
			return nil
		}
		v, err := d.Token()
		if err != nil || v == nil {
			return nil
		}
		if delim, ok := v.(json.Delim); ok {
			if !root || k != "scenes" || delim != '[' {
				return nil
			}
			count := 0
			for d.More() {
				scene := object(d, false)
				if count == 5 || len(scene) != 4 || !scene.integer("frames", 1, math.MaxInt64) || !scene.score("meanSSIM") {
					return nil
				}
				start, end := scene.number("start"), scene.number("end")
				if !(start >= 0 && end >= start && end <= math.MaxInt64/1e9) {
					return nil
				}
				count++
			}
			if _, err := d.Token(); err != nil || count == 0 {
				return nil
			}
			v = count
		}
		m[k] = v
	}
	if _, err := d.Token(); err != nil {
		return nil
	}
	return m
}

func (m fields) integer(k string, min, max int64) bool {
	n, _ := m[k].(json.Number)
	i, err := n.Int64()
	return err == nil && min <= i && i <= max
}

func (m fields) number(k string) float64 {
	n, _ := m[k].(json.Number)
	v, err := n.Float64()
	if err != nil {
		return math.NaN()
	}
	return v
}

func (m fields) score(k string) bool { return math.Abs(m.number(k)) <= 1 }

func oneOf(v any, options ...string) bool {
	s, ok := v.(string)
	return ok && slices.Contains(options, s)
}

func (m fields) validQuality() bool {
	if !m.integer("frames", 1, math.MaxInt64) || !m.score("meanSSIM") || !m.score("worstSSIM") || !m.score("p01SSIM") {
		return false
	}
	_, scenes := m["scenes"].(int)
	return len(m) == 4 || len(m) == 6 && m.score("sceneSSIM") && scenes
}

func (m fields) validTrial() bool {
	if !m.integer("trial", 1, 6) || !m.integer("maxTrials", 1, 6) || !m.integer("elapsedMs", 0, math.MaxInt64/1000000) ||
		!m.integer("gop", 0, 10000) || !(m.integer("depth", 8, 8) || m.integer("depth", 10, 10)) {
		return false
	}
	required := 8
	for _, k := range []string{"sourceBytes", "outputBytes"} {
		if m[k] != nil {
			if !m.integer(k, 0, math.MaxInt64) {
				return false
			}
			required++
		}
	}
	if m["codec"] == "libsvtav1" {
		preset, _ := m["preset"].(string)
		n, err := strconv.Atoi(preset)
		return len(m) == required+4 && err == nil && n >= 0 && n <= 12 && strconv.Itoa(n) == preset &&
			m.integer("crf", 0, 63) && m.integer("tune", 0, 2) && m.integer("grain", 0, 50) &&
			m.integer("lookahead", -1, 120) && m.integer("parallelism", 0, 6)
	}
	return len(m) == required && oneOf(m["codec"], "libx264", "libx265") && m.integer("crf", 0, 51) &&
		oneOf(m["preset"], "ultrafast", "superfast", "veryfast", "faster", "fast", "medium", "slow", "slower", "veryslow", "placebo")
}
