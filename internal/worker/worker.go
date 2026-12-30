// Package worker runs a single outbound Conduit worker.
package worker

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"strings"
	"time"

	"conduit/internal/engine"
	"conduit/internal/processors"
	"conduit/internal/protocol"
	"conduit/internal/safefile"
)

type Config struct {
	ServerURL, Token, ID, Name, MediaDir, CacheDir, StagingDir string
	MediaCheckPath, MediaCheckSHA256, StagingCheckSHA256       string
}

var workerID = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.-]{0,79}$`)

func (c *Config) configure() error {
	if strings.TrimSpace(c.Token) == "" || strings.ContainsAny(c.Token, "\r\n") {
		return errors.New("set WORKER_TOKEN to the shared worker secret")
	}
	c.ServerURL = strings.TrimRight(cmp.Or(c.ServerURL, "http://localhost:8080"), "/")
	u, err := url.Parse(c.ServerURL)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" {
		return errors.New("SERVER_URL must be an HTTP or HTTPS base URL")
	}
	if c.ID == "" {
		c.ID, err = os.Hostname()
		if err != nil {
			return fmt.Errorf("determine WORKER_ID: %w", err)
		}
	}
	if !workerID.MatchString(c.ID) {
		return fmt.Errorf("WORKER_ID must match %s", workerID)
	}
	c.Name = cmp.Or(c.Name, c.ID)
	c.MediaDir = cmp.Or(c.MediaDir, "/media")
	c.CacheDir = cmp.Or(c.CacheDir, "/cache")
	c.StagingDir = cmp.Or(c.StagingDir, "/staging")
	return nil
}

type worker struct {
	config       Config
	registration protocol.Registration
	client       http.Client
	registry     engine.Registry
	media        *os.Root
	incoming     *os.Root
	cache        *os.File
	volumes      volumes
	usage        *usageSampler
}

// Run registers, polls and processes at most one lease at a time. Cancelling ctx
// abandons the current attempt for server-side lease recovery, not job failure.
func Run(ctx context.Context, c Config) error {
	if err := c.configure(); err != nil {
		return err
	}
	media, err := os.OpenRoot(c.MediaDir)
	if err != nil {
		return err
	}
	defer media.Close()
	mediaMarker, stageMarker, err := safefile.Markers(c.MediaCheckPath, c.MediaCheckSHA256, c.StagingCheckSHA256)
	if err != nil {
		return err
	}
	incoming, err := openIncoming(c.StagingDir, stageMarker.Path == "")
	if err != nil {
		return err
	}
	defer incoming.Close()
	cache, err := acquireCache(c.CacheDir)
	if err != nil {
		return err
	}
	defer cache.Close()
	cacheRoot, err := os.OpenRoot(c.CacheDir)
	if err != nil {
		return err
	}
	defer cacheRoot.Close()
	if err := safefile.Distinct(media, incoming, cacheRoot); err != nil {
		return err
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	var v volumes
	if v.media, err = safefile.Watch(ctx, media, mediaMarker); err != nil {
		return err
	}
	if v.incoming, err = safefile.Watch(ctx, incoming, stageMarker); err != nil {
		return err
	}
	if v.cache, err = safefile.Watch(ctx, cacheRoot, safefile.Marker{}); err != nil {
		return err
	}
	if err := cleanCache(cache, cacheRoot); err != nil {
		return err
	}
	capabilities, hardware := processors.Discover(ctx)
	w := worker{
		config: c, registry: processors.New(), media: media, incoming: incoming, cache: cache, volumes: v,
		registration: protocol.Registration{ID: c.ID, Name: c.Name, Capabilities: append(capabilities, protocol.SafetyCapability), Hardware: hardware},
		client:       http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }},
		usage:        newUsageSampler(),
	}
	return w.serve(ctx)
}

func (w *worker) serve(ctx context.Context) error {
	var session protocol.Session
	delay := time.Second
	for ctx.Err() == nil {
		err := w.poll(ctx, &session)
		if err == nil {
			delay = time.Second
			continue
		}
		if ctx.Err() != nil {
			break
		}
		switch status(err) {
		case http.StatusUnauthorized:
			return fmt.Errorf("check WORKER_TOKEN: %w", err)
		case http.StatusForbidden:
			session = protocol.Session{}
		}
		log.Printf("%v; retrying in %s", err, delay)
		wait(ctx, delay)
		delay = min(10*time.Second, 2*delay)
	}
	return nil
}

func (w *worker) poll(ctx context.Context, session *protocol.Session) error {
	if session.Session == "" {
		var s protocol.Session
		if err := w.post(ctx, "register", w.registration, &s); err != nil {
			return err
		}
		if s.WorkerID != w.config.ID || s.Session == "" {
			return errors.New("register: invalid worker session")
		}
		*session = s
		log.Printf("registered worker %s", s.WorkerID)
	}
	var lease *protocol.Lease
	claim := w.volumes.measure(ctx)
	claim.Session = *session
	if err := w.post(ctx, "claim", claim, &lease); err != nil {
		return err
	}
	if lease == nil {
		report := protocol.Report{Session: *session, Usage: w.usage.sample(time.Now())}
		if err := w.post(ctx, "heartbeat", report, nil); err != nil {
			return err
		}
		wait(ctx, time.Second)
		return nil
	}
	if lease.Token == "" {
		return errors.New("claim: missing lease token")
	}
	log.Printf("claimed job %d", lease.JobID)
	a := attempt{worker: w, lease: lease, report: protocol.Report{Session: *session, Token: lease.Token}}
	return a.run(ctx)
}

func wait(ctx context.Context, d time.Duration) bool {
	select {
	case <-ctx.Done():
		return false
	case <-time.After(d):
		return true
	}
}

type apiError struct {
	code int
	msg  string
}

func (e *apiError) Error() string { return e.msg }

func status(err error) int {
	if e, ok := errors.AsType[*apiError](err); ok {
		return e.code
	}
	return 0
}

func transient(err error) bool {
	s := status(err)
	return s == 0 || s >= 500 || s == http.StatusRequestTimeout || s == http.StatusTooManyRequests
}

func (w *worker) post(ctx context.Context, action string, body, reply any) error {
	// Validation can take much longer than a lease. Its request stays alive
	// only while independent heartbeats continue proving ownership.
	if action != "complete" {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, 5*time.Second)
		defer cancel()
	}
	data, err := json.Marshal(body)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, w.config.ServerURL+protocol.WorkerAPI+action, bytes.NewReader(data))
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+w.config.Token)
	req.Header.Set("Content-Type", "application/json")
	res, err := w.client.Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	if res.StatusCode < 200 || res.StatusCode >= 300 {
		var problem struct{ Error string }
		_ = json.NewDecoder(io.LimitReader(res.Body, 8192)).Decode(&problem)
		return &apiError{res.StatusCode, fmt.Sprintf("%s: %s: %s", action, res.Status, problem.Error)}
	}
	if reply != nil && res.StatusCode != http.StatusNoContent {
		if err := json.NewDecoder(io.LimitReader(res.Body, 4<<20)).Decode(reply); err != nil {
			return fmt.Errorf("%s: invalid response: %w", action, err)
		}
	}
	return nil
}
