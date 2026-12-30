package worker

import (
	"context"
	"errors"
	"log"
	"net/http"
	"strings"
	"sync"
	"syscall"
	"time"

	"conduit/internal/engine"
	"conduit/internal/protocol"
)

type attempt struct {
	*worker
	lease     *protocol.Lease
	mu        sync.Mutex
	report    protocol.Report
	telemetry protocol.Telemetry
	memory    string
	peak      int64
}

func (a *attempt) progress(step string, fraction float64) {
	a.mu.Lock()
	a.report.Step, a.report.Progress = step, fraction
	a.mu.Unlock()
}

func (a *attempt) snapshot() protocol.Report {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.report
}

func (a *attempt) record(f engine.Finding) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.telemetry.Add(f)
}

func (a *attempt) terminalReport() protocol.Report {
	a.mu.Lock()
	defer a.mu.Unlock()
	r := a.report
	r.Telemetry = a.telemetry.Findings()
	// A storage trip can report while the cancelled processor winds down.
	// Transfer this buffer to the terminal report before releasing the lock.
	a.telemetry = protocol.Telemetry{}
	if peak := a.peak; peak > 0 {
		r.PeakMemoryBytes = &peak
	}
	return r
}

func (a *attempt) run(ctx context.Context) error {
	active, cancel := context.WithCancelCause(ctx)
	a.memory = memoryPath()
	a.sampleMemory()
	var renewals sync.WaitGroup
	renewals.Go(func() { cancel(a.renew(active)) })

	err := a.supervise(active)
	cancel(nil)
	renewals.Wait()
	if cause := context.Cause(active); !errors.Is(cause, context.Canceled) {
		return cause
	}
	return err
}

func (a *attempt) renew(ctx context.Context) error {
	ttl := time.Duration(a.lease.TTLSeconds) * time.Second
	if ttl <= 0 {
		ttl = 20 * time.Second
	}
	expires := time.Now().Add(ttl)
	interval := min(500*time.Millisecond, ttl/3)
	delay := interval
	for wait(ctx, min(delay, time.Until(expires))) {
		start := time.Now()
		if !start.Before(expires) {
			return errors.New("worker lease expired without renewal")
		}
		a.sampleMemory()
		report := a.snapshot()
		report.Usage = a.usage.sample(time.Now())
		heartbeat, cancel := context.WithDeadline(ctx, expires)
		err := a.post(heartbeat, "heartbeat", report, nil)
		cancel()
		if err != nil {
			if !transient(err) {
				return err
			}
			delay = min(2*delay, 2*time.Second, ttl/3)
			continue
		}
		// Count from request start, not response receipt, so a slow network
		// cannot extend local ownership past the last confirmed renewal.
		expires = start.Add(ttl)
		delay = interval
	}
	return ctx.Err()
}

func (a *attempt) diagnostic(err error) string {
	// Filesystem errors can include the token as a path component. Job
	// diagnostics are visible in history, whereas the lease is private.
	return strings.ReplaceAll(err.Error(), a.lease.Token, "<lease>")
}

func (a *attempt) finish(ctx context.Context, processingErr error) error {
	a.sampleMemory()
	report := a.terminalReport()
	action := "complete"
	if processingErr != nil {
		action = "fail"
		report.FailureKind = "processor"
		report.Error = "worker processing failed"
		switch {
		case errors.Is(processingErr, errOOM):
			report.FailureKind = "oom"
			report.Error = errOOM.Error()
		case errors.Is(processingErr, errSourceChanged):
			report.FailureKind = "sourceChanged"
			report.Error = errSourceChanged.Error()
		case errors.Is(processingErr, errStorage), errors.Is(processingErr, syscall.ENOSPC),
			errors.Is(processingErr, syscall.EDQUOT), errors.Is(processingErr, syscall.EIO),
			errors.Is(processingErr, syscall.ESTALE), errors.Is(processingErr, syscall.EROFS):
			report.FailureKind = "storage"
			report.Error = "worker storage failure"
		}
		log.Printf("job %d failed: %s", a.lease.JobID, a.diagnostic(processingErr))
	}
	delay := time.Second
	for {
		err := a.post(ctx, action, report, nil)
		if err == nil {
			return nil
		}
		if action == "complete" && status(err) == http.StatusUnprocessableEntity {
			// Validation rejection has already closed the attempt.
			log.Printf("job %d rejected: %v", a.lease.JobID, err)
			return nil
		}
		if !transient(err) || ctx.Err() != nil {
			return err
		}
		log.Printf("job %d: %v; retrying in %s", a.lease.JobID, err, delay)
		if !wait(ctx, delay) {
			return ctx.Err()
		}
		delay = min(5*time.Second, delay*2)
	}
}
