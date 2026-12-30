package worker

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// Resolve the worker's own cgroup, including in a private cgroup namespace.
// Never fall back to a parent group's (possibly host-wide) accounting.
func cgroupDir() string {
	data, err := os.ReadFile("/proc/self/cgroup")
	if err != nil {
		return ""
	}
	for entry := range strings.Lines(string(data)) {
		if group, ok := strings.CutPrefix(strings.TrimSuffix(entry, "\n"), "0::/"); ok && (group == "" || filepath.IsLocal(group)) {
			return filepath.Join("/sys/fs/cgroup", group)
		}
	}
	return ""
}

func memoryPath() string {
	dir := cgroupDir()
	if dir == "" {
		return ""
	}
	return filepath.Join(dir, "memory.current")
}

func oomKills(memory string) (uint64, bool) {
	if memory == "" {
		return 0, false
	}
	data, err := os.ReadFile(filepath.Join(filepath.Dir(memory), "memory.events"))
	if err != nil {
		return 0, false
	}
	for line := range strings.Lines(string(data)) {
		if value, ok := strings.CutPrefix(line, "oom_kill "); ok {
			n, err := strconv.ParseUint(strings.TrimSpace(value), 10, 64)
			return n, err == nil
		}
	}
	return 0, false
}

func (a *attempt) sampleMemory() {
	if a.memory == "" {
		return
	}
	data, err := os.ReadFile(a.memory)
	if err != nil {
		return
	}
	bytes, err := strconv.ParseInt(strings.TrimSpace(string(data)), 10, 64)
	if err == nil && bytes > 0 {
		a.mu.Lock()
		a.peak = max(a.peak, bytes)
		a.mu.Unlock()
	}
}
