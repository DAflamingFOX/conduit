// Package protocol is the JSON contract between independent server and worker binaries.
package protocol

import (
	"conduit/internal/engine"
	"conduit/internal/safefile"
)

const WorkerAPI = "/api/worker/"
const SafetyCapability = "conduit.safety.v1"

type Registration struct {
	ID           string   `json:"id"`
	Name         string   `json:"name"`
	Capabilities []string `json:"capabilities"`
	Hardware     string   `json:"hardware"`
}

type Session struct {
	WorkerID   string `json:"workerId"`
	Session    string `json:"session"`
	Generation int64  `json:"-"` // populated only by the authenticating server
}

type ClaimRequest struct {
	Session
	Cache        safefile.Capacity `json:"cache"`
	Incoming     safefile.Capacity `json:"incoming"`
	MediaHealthy bool              `json:"mediaHealthy"`
}

type Lease struct {
	JobID            int64           `json:"jobId"`
	Token            string          `json:"token"`
	Path             string          `json:"path"` // relative to media root
	LibraryID        int64           `json:"libraryId"`
	Metadata         engine.Metadata `json:"metadata"`
	Workflow         engine.Workflow `json:"workflow"`
	TTLSeconds       int             `json:"ttlSeconds"`
	CacheBudgetBytes int64           `json:"cacheBudgetBytes"`
	StageBudgetBytes int64           `json:"stageBudgetBytes"`
	FreePercent      int             `json:"freePercent"`
	CacheFloorGB     int             `json:"cacheFloorGB"`
}

// A heartbeat with no token is an idle worker check-in. A lease heartbeat also
// renews ownership and reports fractional progress. Stale leases return HTTP 409.
type Report struct {
	Session
	Token           string           `json:"token"`
	Step            string           `json:"step"`
	Progress        float64          `json:"progress"`
	Error           string           `json:"error"`
	Telemetry       []engine.Finding `json:"telemetry,omitempty"`
	PeakMemoryBytes *int64           `json:"peakMemoryBytes,omitempty"`
	FailureKind     string           `json:"failureKind,omitempty"`
	Usage           *Usage           `json:"usage,omitempty"`
}

type Usage struct {
	CPUPercent  float64 `json:"cpuPercent"`
	MemoryBytes int64   `json:"memoryBytes"`
}
