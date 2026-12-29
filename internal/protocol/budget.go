package protocol

import (
	"errors"
	"math"
	"strconv"

	"conduit/internal/engine"
	"conduit/internal/safefile"
)

const overhead = 64 << 20

var errOverflow = errors.New("storage budget exceeds supported byte count")

// Budget follows the resolved plan in execution order. Scratch retains every
// intermediate; staging receives only published outputs. Both sides sample
// serially, so each needs at most one additional sample at a time.
func Budget(plan engine.Plan, size int64) (cache, stage int64, err error) {
	if size < 0 || len(plan) == 0 {
		return 0, 0, errors.New("storage budget requires a known source size and plan")
	}
	outputs := make(map[string]int64, len(plan))
	var sampled bool
	for _, op := range plan {
		input := size
		if op.Input != "source" {
			var ok bool
			input, ok = outputs[op.Input]
			if !ok {
				return 0, 0, errors.New("storage budget requires a resolved input")
			}
		}
		output := input
		if op.Processor != "file.copy" {
			if input > (math.MaxInt64-overhead)/2 {
				return 0, 0, errOverflow
			}
			output = input*2 + overhead
		}
		if cache > math.MaxInt64-output {
			return 0, 0, errOverflow
		}
		outputs[op.ID] = output
		cache += output
		if op.Publish {
			stage += output // a subset of cache
		}
		if duration := op.Config["sampleDuration"]; duration != "" {
			n, err := strconv.Atoi(duration)
			if err != nil || n < 0 {
				return 0, 0, errors.New("invalid sample duration for storage budget")
			}
			sampled = sampled || n > 0
		}
	}
	if sampled {
		if cache > math.MaxInt64-overhead-size {
			return 0, 0, errOverflow
		}
		cache += size + overhead
		stage += size + overhead
	}
	return cache, stage, nil
}

// Fits leaves the larger of the percentage floor and the decimal GB floor
// free after all reservations. Pass zero GB for a staging-only pool.
func Fits(c safefile.Capacity, reserved int64, freePercent, cacheFloorGB int) bool {
	if !c.Healthy || c.Pool == "" || c.Total == 0 || c.Available > c.Total || reserved < 0 ||
		freePercent < 1 || freePercent > 90 || cacheFloorGB < 0 || cacheFloorGB > 10000 {
		return false
	}
	// Round up fractional bytes without multiplying a full uint64 by 100.
	p := uint64(freePercent)
	floor := max(c.Total/100*p+(c.Total%100*p+99)/100, uint64(cacheFloorGB)*1_000_000_000)
	return c.Available >= floor && c.Available-floor >= uint64(reserved)
}
