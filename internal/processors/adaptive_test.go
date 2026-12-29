package processors

import (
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
	var progress []float64
	job.Progress = func(f float64) { progress = append(progress, f) }
	if err := p.Run(t.Context(), job); err != nil {
		t.Fatal(err)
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
	if _, err := os.Stat(input); err != nil {
		t.Fatal(err)
	}
}
