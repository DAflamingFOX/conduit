package worker

import (
	"math"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"

	"conduit/internal/protocol"
)

// usageSampler reads the worker's own cgroup v2 usage. It keeps one baseline
// across idle and active phases so the first heartbeat never invents a spike.
type usageSampler struct {
	dir      string
	last     time.Time
	lastUsec uint64
	primed   bool
}

func newUsageSampler() *usageSampler {
	return &usageSampler{dir: cgroupDir()}
}

func (s *usageSampler) sample(now time.Time) *protocol.Usage {
	if s == nil || s.dir == "" {
		return nil
	}
	memoryRaw, err := os.ReadFile(filepath.Join(s.dir, "memory.current"))
	if err != nil {
		return nil
	}
	memoryBytes, err := strconv.ParseInt(strings.TrimSpace(string(memoryRaw)), 10, 64)
	if err != nil || memoryBytes <= 0 {
		return nil
	}
	statRaw, err := os.ReadFile(filepath.Join(s.dir, "cpu.stat"))
	if err != nil {
		return nil
	}
	var usec uint64
	found := false
	for line := range strings.Lines(string(statRaw)) {
		fields := strings.Fields(line)
		if len(fields) == 2 && fields[0] == "usage_usec" {
			value, err := strconv.ParseUint(fields[1], 10, 64)
			if err != nil {
				return nil
			}
			usec, found = value, true
			break
		}
	}
	if !found {
		return nil
	}
	maxRaw, err := os.ReadFile(filepath.Join(s.dir, "cpu.max"))
	if err != nil {
		return nil
	}
	fields := strings.Fields(string(maxRaw))
	if len(fields) != 2 {
		return nil
	}
	capacity := float64(runtime.NumCPU())
	if fields[0] != "max" {
		quota, err := strconv.ParseInt(fields[0], 10, 64)
		if err != nil || quota <= 0 {
			return nil
		}
		period, err := strconv.ParseInt(fields[1], 10, 64)
		if err != nil || period <= 0 {
			return nil
		}
		capacity = float64(quota) / float64(period)
	}
	if capacity <= 0 {
		return nil
	}
	if !s.primed {
		s.primed = true
		s.last = now
		s.lastUsec = usec
		return nil
	}
	elapsed := now.Sub(s.last).Microseconds()
	if elapsed <= 0 {
		return nil
	}
	delta := usec
	if usec >= s.lastUsec {
		delta = usec - s.lastUsec
	} else {
		delta = 0
	}
	s.last = now
	s.lastUsec = usec
	percent := float64(delta) / float64(elapsed) / capacity * 100
	if math.IsNaN(percent) || percent < 0 {
		percent = 0
	} else if percent > 100 {
		percent = 100
	}
	return &protocol.Usage{CPUPercent: percent, MemoryBytes: memoryBytes}
}
