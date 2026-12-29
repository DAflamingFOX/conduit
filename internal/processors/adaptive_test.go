package processors

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"conduit/internal/engine"
)

func TestAdaptiveBounds(t *testing.T) {
	for _, cfg := range []engine.Config{
		{"adaptive": "true", "smaller": "true"}, {"adaptive": "true", "meanSSIM": "0.5"},
		{"crfMax": "64"}, {"crfStep": "0"}, {"crfRetries": "6"}, {"crfRetries": "1.5"},
		{"p01SSIM": "NaN"}, {"sceneSSIM": "1.1"}, {"p01SSIM": "-0.01"},
	} {
		if _, err := parseRender(cfg); err == nil {
			t.Errorf("accepted invalid trial policy %v", cfg)
		}
	}
	p := renderPlan{renderConfig: renderConfig{adaptive: true, crfStep: 2, crfMax: 60, crfRetries: 5}, profile: videoProfile{Codec: "libx264", CRF: 48}}
	if p.retryCount() != 1 {
		t.Fatal("retry crossed x264 ceiling")
	}
	p.profile.Codec = "libsvtav1"
	if p.retryCount() != 5 {
		t.Fatal("retry count ignored")
	}
	p.crfMax = 47
	if p.retryCount() != 0 {
		t.Fatal("ceiling below initial CRF should disable retries")
	}
}

func TestSSIMCapabilities(t *testing.T) {
	for _, key := range []string{"p01SSIM", "sceneSSIM"} {
		cfg := engine.Config{"videoProfiles": sampleProfile, "adaptive": "true", "smaller": "true", key: "0.8"}
		spec, err := (render{}).Describe(cfg, "")
		if err != nil || !slices.Contains(spec.Requires, "filter:ssim") ||
			slices.Contains(spec.Requires, "filter:scdet") != (key == "sceneSSIM") {
			t.Fatalf("%s capabilities: %v, %v", key, spec.Requires, err)
		}
	}
}

func TestAdaptiveRender(t *testing.T) {
	caps, _ := Discover(t.Context())
	if !slices.Contains(caps, "encoder:libx264") {
		t.Skip("requires libx264")
	}
	input := muxFixture(t, "-f", "lavfi", "-i", "testsrc2=size=256x144:rate=20:duration=1.5", "-c:v", "libx264", "-preset", "ultrafast", "-crf", "29")
	c := engine.Config{"videoProfiles": `[{"field":"always","codec":"libx264","preset":"ultrafast","crf":16,"gop":0,"depth":8}]`, "smaller": "true", "fallback": "fail", "meanSSIM": "0.5", "crfStep": "8", "crfMax": "40", "crfRetries": "3"}
	job := engine.Task{Config: c, Input: input, Original: true, Output: filepath.Join(t.TempDir(), "trial.mkv")}
	p := render{}
	if err := p.Run(t.Context(), job); err == nil || !strings.Contains(err.Error(), "did not shrink") {
		t.Fatalf("expected oversized first trial: %v", err)
	}
	c["adaptive"] = "true"
	c["meanSSIM"] = "1"
	if err := p.Run(t.Context(), job); err == nil || !strings.Contains(err.Error(), "SSIM below") {
		t.Fatalf("quality must stop retries: %v", err)
	}
	c["meanSSIM"] = "0.5"
	var trials []engine.Finding
	job.Record = func(f engine.Finding) {
		if f.Kind == "trial" {
			trials = append(trials, f)
		}
	}
	var progress []float64
	job.Progress = func(f float64) { progress = append(progress, f) }
	if err := p.Run(t.Context(), job); err != nil {
		t.Fatal(err)
	}
	if len(trials) < 2 || trials[0].Reason != "retry" || trials[len(trials)-1].Reason != "accepted" {
		t.Fatalf("expected retry then acceptance: %+v", trials)
	}
	for i, trial := range trials {
		var data struct{ Trial, MaxTrials, CRF, SourceBytes, OutputBytes int }
		if err := json.Unmarshal(trial.Data, &data); err != nil || data.Trial != i+1 || data.MaxTrials != 4 ||
			data.CRF != 16+i*8 || data.OutputBytes <= 0 || (data.OutputBytes < data.SourceBytes) != (i == len(trials)-1) {
			t.Fatalf("unexpected trial: %+v, %v", data, err)
		}
	}
	if err := p.Validate(t.Context(), job); err != nil {
		t.Fatal(err)
	}
	if !slices.IsSorted(progress) || len(progress) == 0 || progress[len(progress)-1] < 0.25 {
		t.Fatalf("unexpected retry progress: %v", progress)
	}
	c["meanSSIM"] = "1"
	if err := p.Validate(t.Context(), job); err == nil {
		t.Fatal("server accepted low-quality trial")
	}
	c["meanSSIM"] = "0"
	for _, key := range []string{"p01SSIM", "sceneSSIM"} {
		c[key] = "1"
		if err := p.Validate(t.Context(), job); err == nil || !strings.Contains(err.Error(), "SSIM below threshold") {
			t.Fatalf("expected %s rejection, got %v", key, err)
		}
		delete(c, key)
	}
	if _, err := os.Stat(input); err != nil {
		t.Fatal(err)
	}
}
