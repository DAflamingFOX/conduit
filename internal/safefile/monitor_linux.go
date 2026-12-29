package safefile

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"sync"
	"time"
)

const (
	probeInterval = 2 * time.Second
	staleAfter    = 15 * time.Second
)

// Monitor owns one probe loop. A stuck filesystem call must never hold the
// snapshot lock, block lease maintenance or cause replacement probes to pile up.
type Monitor struct {
	ctx     context.Context
	refresh chan chan struct{}
	mu      sync.RWMutex
	at      time.Time
	last    Capacity
}

// Watch establishes mount, directory and marker identities before returning.
// Keep root open for the lifetime of ctx. Required directories are relative to
// root, on the same mount; neither they nor the marker are ever created here.
func Watch(ctx context.Context, root *os.Root, marker Marker, required ...string) (*Monitor, error) {
	if marker != (Marker{}) && !marker.valid() {
		return nil, errors.New("invalid volume marker")
	}
	v := volume{root: root, marker: marker, required: make(map[string]identity, len(required))}
	for _, name := range required {
		if !fs.ValidPath(name) || name == "." {
			return nil, errors.New("invalid required storage directory")
		}
		v.required[name] = identity{}
	}
	id, err := pinned(root)
	if err != nil {
		return nil, err
	}
	v.origin = id
	// Device numbers alone collide across hosts. Share a pool between workers
	// on this boot without reporting the host's raw boot identifier.
	boot, err := os.ReadFile("/proc/sys/kernel/random/boot_id")
	if err != nil {
		return nil, err
	}
	v.pool = fmt.Sprintf("%x", sha256.Sum256(fmt.Appendf(boot, ":%d:%d", id.major, id.minor)))
	m := &Monitor{ctx: ctx, refresh: make(chan chan struct{}), at: time.Now()}
	m.last = v.probe(ctx)
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if !m.last.Healthy {
		return nil, errors.New(m.last.Reason)
	}
	go m.run(&v)
	return m, nil
}

func (m *Monitor) run(v *volume) {
	ticker := time.NewTicker(probeInterval)
	defer ticker.Stop()
	for {
		var done chan struct{}
		select {
		case <-m.ctx.Done():
			return
		case <-ticker.C:
		case done = <-m.refresh:
		}
		start := time.Now()
		result := v.probe(m.ctx)
		m.mu.Lock()
		m.at, m.last = start, result
		m.mu.Unlock()
		if done != nil {
			close(done)
		}
	}
}

func (m *Monitor) Snapshot() Capacity {
	m.mu.RLock()
	defer m.mu.RUnlock()
	if m.ctx.Err() != nil || time.Since(m.at) >= staleAfter {
		return Capacity{Reason: "storage probe stale"}
	}
	return m.last
}

// Check requests a fresh observation through the same loop. Only callers
// outside the lease maintenance path should wait for filesystem I/O.
func (m *Monitor) Check(ctx context.Context) Capacity {
	ctx, cancel := context.WithTimeout(ctx, staleAfter)
	defer cancel()
	done := make(chan struct{})
	select {
	case m.refresh <- done:
		select {
		case <-done:
			return m.Snapshot()
		case <-m.ctx.Done():
		case <-ctx.Done():
		}
	case <-m.ctx.Done():
	case <-ctx.Done():
	}
	return Capacity{Reason: "storage probe interrupted or timed out"}
}
