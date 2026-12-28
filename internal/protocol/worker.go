// Package protocol is the JSON contract between independent server and worker binaries.
package protocol

import "conduit/internal/engine"

const WorkerAPI = "/api/worker/"

type Registration struct {
	ID           string   `json:"id"`
	Name         string   `json:"name"`
	Capabilities []string `json:"capabilities"`
	Hardware     string   `json:"hardware"`
}

type Session struct {
	WorkerID string `json:"workerId"`
	Session  string `json:"session"`
}

type Lease struct {
	JobID      int64           `json:"jobId"`
	Token      string          `json:"token"`
	Path       string          `json:"path"` // relative to media root
	LibraryID  int64           `json:"libraryId"`
	Metadata   engine.Metadata `json:"metadata"`
	Workflow   engine.Workflow `json:"workflow"`
	TTLSeconds int             `json:"ttlSeconds"`
}

// A heartbeat with no token is an idle worker check-in. A lease heartbeat also
// renews ownership and reports fractional progress. Stale leases return HTTP 409.
type Report struct {
	Session
	Token    string  `json:"token"`
	Step     string  `json:"step"`
	Progress float64 `json:"progress"`
	Error    string  `json:"error"`
}
