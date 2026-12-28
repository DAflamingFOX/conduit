package worker

import (
	"context"
	"errors"
	"log"
	"net/http"
	"strings"
	"sync"
	"time"

	"conduit/internal/protocol"
)

type attempt struct {
	*worker
	lease  *protocol.Lease
	staged bool
	mu     sync.Mutex
	report protocol.Report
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

func (a *attempt) run(ctx context.Context) error {
	active, cancel := context.WithCancelCause(ctx)
	var renewals sync.WaitGroup
	renewals.Go(func() { cancel(a.renew(active)) })

	err := a.process(active)
	if active.Err() == nil {
		err = a.finish(active, err)
	}
	cancel(nil)
	renewals.Wait()
	if a.staged {
		// The server may have renamed the directory into results. Only ever
		// remove its old name, not the contents via a retained descriptor.
		if err := a.incoming.RemoveAll(a.lease.Token); err != nil {
			log.Printf("cleaning incoming job %d: %s", a.lease.JobID, a.diagnostic(err))
		}
	}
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
		heartbeat, cancel := context.WithDeadline(ctx, expires)
		err := a.post(heartbeat, "heartbeat", a.snapshot(), nil)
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
	report := a.snapshot()
	action := "complete"
	if processingErr != nil {
		action = "fail"
		report.Error = a.diagnostic(processingErr)
		log.Printf("job %d failed: %s", a.lease.JobID, report.Error)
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
