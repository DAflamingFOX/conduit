package processors

import (
	"context"
	"errors"
	"log/slog"
	"os"
	"time"

	"conduit/internal/engine"
)

func (p renderPlan) retryCount() int {
	if !p.adaptive {
		return 0
	}
	limit := p.crfMax
	if p.profile.Codec != "libsvtav1" {
		limit = min(limit, 51)
	}
	return min(p.crfRetries, max(0, limit-p.profile.CRF)/p.crfStep)
}

// Retries belong to a single lease. Each candidate is encoded from the same
// source, never from the previous lossy encode. Only size can trigger another
// trial: once quality or picture properties fail we take the configured exit.
func (p renderPlan) trials(ctx context.Context, in, out *os.File, duration float64, mux func(videoProfile, float64, float64) error, progress func(float64)) (string, error) {
	retries := p.retryCount()
	width := 0.97 / float64(1+retries)
	var before *payload
	for trial := 0; ; trial++ {
		if err := ctx.Err(); err != nil {
			return "", err
		}
		if trial > 0 {
			p.profile.CRF += p.crfStep
			if err := out.Truncate(0); err != nil {
				return "", err
			}
		}
		start := float64(trial) * width
		middle := start + 0.8*width
		slog.Info("encoding video", "trial", trial+1, "codec", p.profile.Codec, "crf", p.profile.CRF)
		started := time.Now()
		var after *payload
		record := func(status, disposition string) {
			if p.record == nil {
				return
			}
			v := p.profile
			data := map[string]any{
				"trial": trial + 1, "maxTrials": retries + 1, "elapsedMs": time.Since(started).Milliseconds(),
				"codec": v.Codec, "preset": v.Preset, "crf": v.CRF, "gop": v.GOP, "depth": v.Depth,
			}
			if v.Codec == "libsvtav1" {
				data["tune"], data["grain"] = v.Tune, v.Grain
				data["lookahead"], data["parallelism"] = v.Lookahead, v.Parallelism
			}
			if before != nil && before.size > 0 {
				data["sourceBytes"] = before.size
			}
			if after != nil && after.size > 0 {
				data["outputBytes"] = after.size
			}
			t := engine.Task{Record: p.record}
			t.Find("trial", status, disposition, data)
		}
		if err := mux(p.profile, start, middle); err != nil {
			record("fail", "error")
			return "", err
		}
		candidate, err := inspect(ctx, out)
		if err != nil {
			record("fail", "error")
			return "", err
		}
		v := candidate.video()
		if v == nil {
			record("fail", "error")
			return "", errors.New("no video in encoded candidate")
		}
		if trial == 0 {
			data, err := measure(ctx, in, false)
			if err != nil {
				record("fail", "error")
				return "", err
			}
			before = data[p.primary.Index]
		}
		data, err := measure(ctx, out, false)
		if err != nil {
			record("fail", "error")
			return "", err
		}
		after = data[v.Index]
		oversized := trial < retries && before != nil && after != nil && after.size >= before.size
		check := p
		if oversized {
			check.smaller = false
		} // check quality before spending another encode
		reason, err := check.assess(ctx, v, before, after, in, out, duration, interval(progress, middle, start+width))
		switch {
		case err != nil:
			record("fail", "error")
		case reason != "":
			record("fail", "rejected")
		case oversized:
			record("warning", "retry")
		default:
			record("pass", "accepted")
		}
		if err != nil || reason != "" || !oversized {
			return reason, err
		}
		slog.Info("retrying oversized video", "source_bytes", before.size, "candidate_bytes", after.size, "next_crf", p.profile.CRF+p.crfStep)
	}
}
