package worker

import (
	"context"
	"errors"
	"io/fs"
	"math"
	"os"
	"sync"
	"time"

	"conduit/internal/engine"
	"conduit/internal/protocol"
	"conduit/internal/safefile"
)

var (
	errStorage       = errors.New("worker storage unavailable or budget exceeded")
	errSourceChanged = errors.New("source changed since indexing")
	errOOM           = errors.New("worker cgroup recorded an OOM kill")
)

type volumes struct {
	media, cache, incoming *safefile.Monitor
}

func (v volumes) measure(ctx context.Context) protocol.ClaimRequest {
	var c protocol.ClaimRequest
	var wg sync.WaitGroup
	wg.Go(func() { c.MediaHealthy = v.media.Check(ctx).Healthy })
	wg.Go(func() { c.Incoming = v.incoming.Check(ctx) })
	c.Cache = v.cache.Check(ctx)
	wg.Wait()
	return c
}

func (a *attempt) checkSpace(ctx context.Context, cache, stage int64) error {
	return a.fits(a.volumes.measure(ctx), cache, stage)
}

func (a *attempt) fits(c protocol.ClaimRequest, cache, stage int64) error {
	if !c.MediaHealthy || cache < 0 || stage < 0 {
		return errStorage
	}
	if c.Cache.Pool == c.Incoming.Pool {
		if cache > math.MaxInt64-stage {
			return errStorage
		}
		cache += stage
		stage = cache
	}
	l := a.lease
	if !protocol.Fits(c.Cache, cache, l.FreePercent, l.CacheFloorGB) || !protocol.Fits(c.Incoming, stage, l.FreePercent, 0) {
		return errStorage
	}
	return nil
}

// A stuck remote read/write must not keep renewing an unsafe attempt. Report
// failure independently, then wait for cleanup before polling for another job.
func (a *attempt) supervise(active context.Context) error {
	ctx, cancel := context.WithCancel(active)
	defer cancel()
	initial, known := oomKills(a.memory)
	done := make(chan error, 1)
	go func() { done <- a.process(ctx) }()
	ticker := time.NewTicker(2 * time.Second)
	defer ticker.Stop()
	for {
		var err error
		var finished bool
		select {
		case err = <-done:
			finished = true
		case <-ticker.C:
		case <-active.Done():
			<-done
			return active.Err()
		}
		if n, ok := oomKills(a.memory); known && ok && n > initial {
			err = errOOM
		} else if finished {
			if e := a.checkSpace(ctx, 0, 0); e != nil {
				err = e
			}
		} else {
			err = a.fits(protocol.ClaimRequest{
				MediaHealthy: a.volumes.media.Snapshot().Healthy,
				Cache:        a.volumes.cache.Snapshot(),
				Incoming:     a.volumes.incoming.Snapshot(),
			}, 0, 0)
		}
		if !finished && err == nil {
			continue
		}
		cancel()
		if active.Err() == nil {
			err = a.finish(active, err)
		}
		if !finished {
			<-done
		}
		return err
	}
}

func (a *attempt) execute(ctx context.Context, plan engine.Plan, source, cache string) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	done := make(chan error, 1)
	go func() {
		done <- a.registry.Execute(ctx, plan, source, cache, a.lease.Metadata, a.progress, a.record)
	}()
	ticker := time.NewTicker(2 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case err := <-done:
			if err != nil {
				return err
			}
			return scratchUsage(cache, a.lease.CacheBudgetBytes)
		case <-ticker.C:
			if err := scratchUsage(cache, a.lease.CacheBudgetBytes); err != nil {
				cancel()
				<-done
				return err
			}
		}
	}
}

// Processors share one flat private directory, including ephemeral samples.
func scratchUsage(dir string, remaining int64) error {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return errors.Join(errStorage, err)
	}
	for _, e := range entries {
		info, err := e.Info()
		if errors.Is(err, fs.ErrNotExist) {
			continue // sample or retry removed since ReadDir
		}
		if err != nil || !info.Mode().IsRegular() || info.Size() > remaining {
			return errStorage
		}
		remaining -= info.Size()
	}
	return nil
}
