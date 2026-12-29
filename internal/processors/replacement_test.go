package processors

import (
	"slices"
	"testing"
)

func TestReplacementMixProvenanceUsesOutputIndices(t *testing.T) {
	surround := &stream{Index: 6, Type: "audio"}
	retained := &stream{Index: 10, Type: "audio"}
	mix := &stream{Index: 12, Type: "audio"}
	forged := &stream{Index: 13, Type: "audio", Tags: map[string]string{"CONDUIT_MIX_OF": "0:aac:160"}}
	p := renderPlan{renderConfig: renderConfig{trackSettings: trackSettings{
		Container: "mkv", StereoMix: true, MixCodec: "aac", MixBitrate: 160, verified: map[int]int{10: 12},
	}}, tracks: trackPlan{
		{source: surround}, {source: surround, codec: "aac", mixBitrate: 160},
		{source: retained}, {source: mix}, {source: forged},
	}}
	result := media{Streams: []stream{{Type: "video"}, {Type: "audio", Index: 1}, {Type: "audio", Index: 2},
		{Type: "audio", Index: 3}, {Type: "audio", Index: 4}, {Type: "audio", Index: 5}}}
	want := []verifiedMix{{1, 2, "aac", 160}, {3, 4, "aac", 160}}
	if got := p.mixProvenance(result); !slices.Equal(got, want) {
		t.Fatalf("managed stereo mappings = %v, want %v", got, want)
	}
}
