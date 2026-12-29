package server

import (
	"fmt"
	"net/http"
	"sync"
	"time"
)

// A slow client needs only the newest invalidation; it never blocks a producer.
type events struct {
	mu      sync.Mutex
	clients map[chan struct{}]struct{}
}

func (e *events) subscribe() (chan struct{}, func()) {
	ch := make(chan struct{}, 1)
	e.mu.Lock()
	if e.clients == nil {
		e.clients = make(map[chan struct{}]struct{})
	}
	e.clients[ch] = struct{}{}
	e.mu.Unlock()
	return ch, func() { e.mu.Lock(); delete(e.clients, ch); e.mu.Unlock() }
}

func (e *events) send() {
	e.mu.Lock()
	defer e.mu.Unlock()
	for ch := range e.clients {
		select {
		case ch <- struct{}{}:
		default:
		}
	}
}

func (s *Server) stream(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-store, no-transform")
	expire := time.NewTimer(5 * time.Minute)
	defer expire.Stop()
	w.Header().Set("X-Accel-Buffering", "no")
	ch, unsubscribe := s.events.subscribe()
	defer unsubscribe()
	control := http.NewResponseController(w)
	for {
		control.SetWriteDeadline(time.Now().Add(15 * time.Second))
		if _, err := fmt.Fprint(w, "data: changed\n\n"); err != nil {
			return
		}
		if err := control.Flush(); err != nil {
			return
		}
		select {
		case <-ch:
		case <-expire.C:
			return
		case <-s.ctx.Done():
			return
		case <-r.Context().Done():
			return
		}
	}
}
