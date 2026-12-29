package engine

import "context"

// Frame pairs a decoded source frame with its measured SSIM. Time is in
// seconds relative to the first video presentation, not container start.
type Frame struct {
	Ordinal int     `json:"ordinal"`
	Time    float64 `json:"time"`
	Score   float64 `json:"score"`
}

type Quality struct {
	Mean    float64 `json:"mean"`
	Worst   Frame   `json:"worst"`
	Count   int     `json:"count"`
	Digest  string  `json:"digest"`
	Version int     `json:"version"`
	Copied  bool    `json:"copied"`
}

// FrameCollector receives every score strictly below 0.80 in source order.
// Digest covers this sequence, including the empty sequence for copied video.
type FrameCollector interface {
	Add(Frame) error
	Digest() string
}

type collectorKey struct{}

// WithFrameCollector scopes server-side evidence to one ValidateOutput call.
func WithFrameCollector(ctx context.Context, c FrameCollector) context.Context {
	return context.WithValue(ctx, collectorKey{}, c)
}

func Collector(ctx context.Context) FrameCollector {
	c, _ := ctx.Value(collectorKey{}).(FrameCollector)
	return c
}
