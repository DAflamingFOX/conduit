package worker

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"
)

func writeCgroup(t *testing.T, dir, name, content string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0600); err != nil {
		t.Fatal(err)
	}
}

func TestUsageSamplerCgroupDeltaAndCapacity(t *testing.T) {
	dir := t.TempDir()
	writeCgroup(t, dir, "memory.current", "1048576\n")
	writeCgroup(t, dir, "cpu.stat", "usage_usec 1000000\n")
	writeCgroup(t, dir, "cpu.max", "200000 100000\n")
	sampler := &usageSampler{dir: dir}
	start := time.Unix(1000, 0)
	if got := sampler.sample(start); got != nil {
		t.Fatalf("first sample should only set baseline: %+v", got)
	}
	// Two cores of quota; one second of full quota is 2,000,000 usec.
	writeCgroup(t, dir, "cpu.stat", "usage_usec 3000000\n")
	got := sampler.sample(start.Add(time.Second))
	if got == nil || got.CPUPercent != 100 || got.MemoryBytes != 1048576 {
		t.Fatalf("capped full quota: %+v", got)
	}
	// One core busy over one second is half of the two-core quota.
	writeCgroup(t, dir, "cpu.stat", "usage_usec 4000000\n")
	got = sampler.sample(start.Add(2 * time.Second))
	if got == nil || got.CPUPercent != 50 || got.MemoryBytes != 1048576 {
		t.Fatalf("capped half quota: %+v", got)
	}
	// Excess usage clamps to 100%.
	writeCgroup(t, dir, "cpu.stat", "usage_usec 20000000\n")
	got = sampler.sample(start.Add(3 * time.Second))
	if got == nil || got.CPUPercent != 100 {
		t.Fatalf("clamped usage: %+v", got)
	}
}

func TestUsageSamplerUncappedUsesNumCPU(t *testing.T) {
	dir := t.TempDir()
	writeCgroup(t, dir, "memory.current", "2048\n")
	writeCgroup(t, dir, "cpu.max", "max 100000\n")
	half := uint64(runtime.NumCPU()) * 500000
	writeCgroup(t, dir, "cpu.stat", "usage_usec 1000\n")
	sampler := &usageSampler{dir: dir}
	start := time.Unix(2000, 0)
	if got := sampler.sample(start); got != nil {
		t.Fatalf("first sample should only set baseline: %+v", got)
	}
	writeCgroup(t, dir, "cpu.stat", "usage_usec "+itoa(1000+half)+"\n")
	got := sampler.sample(start.Add(time.Second))
	if got == nil || got.CPUPercent != 50 || got.MemoryBytes != 2048 {
		t.Fatalf("uncapped half: %+v", got)
	}
}

func TestUsageSamplerMissingFiles(t *testing.T) {
	start := time.Unix(3000, 0)
	for _, setup := range []func(dir string){
		func(string) {},
		func(dir string) {
			writeCgroup(t, dir, "memory.current", "4096\n")
			writeCgroup(t, dir, "cpu.stat", "usage_usec 100\n")
		},
		func(dir string) {
			writeCgroup(t, dir, "memory.current", "bad\n")
			writeCgroup(t, dir, "cpu.stat", "usage_usec 100\n")
			writeCgroup(t, dir, "cpu.max", "max 100000\n")
		},
		func(dir string) {
			writeCgroup(t, dir, "memory.current", "4096\n")
			writeCgroup(t, dir, "cpu.stat", "system_usec 100\n")
			writeCgroup(t, dir, "cpu.max", "max 100000\n")
		},
		func(dir string) {
			writeCgroup(t, dir, "memory.current", "4096\n")
			writeCgroup(t, dir, "cpu.stat", "usage_usec 100\n")
			writeCgroup(t, dir, "cpu.max", "not-a-number 100000\n")
		},
	} {
		dir := t.TempDir()
		setup(dir)
		sampler := &usageSampler{dir: dir}
		if got := sampler.sample(start); got != nil {
			t.Fatalf("unavailable sampler returned %+v", got)
		}
	}
	if got := (&usageSampler{}).sample(start); got != nil {
		t.Fatalf("empty sampler dir returned %+v", got)
	}
}

func itoa(n uint64) string {
	const digits = "0123456789"
	if n == 0 {
		return "0"
	}
	var buf [20]byte
	i := len(buf)
	for n > 0 {
		i--
		buf[i] = digits[n%10]
		n /= 10
	}
	return string(buf[i:])
}
