package store

import "conduit/internal/engine"

type ChangeItem struct {
	ID             int64    `json:"id"`
	BatchID        int64    `json:"batchId"`
	ArtifactID     int64    `json:"artifactId"`
	FileID         int64    `json:"fileId"`
	WorkflowID     int64    `json:"workflowId"`
	Version        int      `json:"version"`
	AnalysisID     int64    `json:"analysisId"`
	Path           string   `json:"path"`
	Action         string   `json:"action"`
	Phase          string   `json:"phase"`
	OldRevision    string   `json:"oldRevision"`
	NewRevision    string   `json:"newRevision"`
	OldHash        string   `json:"oldHash"`
	NewHash        string   `json:"newHash"`
	OldIdentity    string   `json:"oldIdentity"`
	NewIdentity    string   `json:"newIdentity"`
	MetadataJSON   string   `json:"metadataJson"`
	RelativeBackup string   `json:"relativeBackup"`
	BeforeBytes    int64    `json:"beforeBytes"`
	AfterBytes     int64    `json:"afterBytes"`
	ReservedBytes  int64    `json:"reservedBytes"`
	Created        int64    `json:"created"`
	Finished       int64    `json:"finished"`
	BackupExpires  int64    `json:"backupExpires"`
	BackupState    string   `json:"backupState"`
	Error          string   `json:"error"`
	Warnings       []string `json:"warnings"`
	Removed        []int    `json:"removed"`
	Blocked        string   `json:"blocked"`
	ReportHash     string   `json:"reportHash"`
}

type Review struct {
	ReviewID string       `json:"reviewId"`
	Expires  int64        `json:"expires"`
	Items    []ChangeItem `json:"items"`
}
type ChangeBatch struct {
	ID     int64        `json:"id"`
	Action string       `json:"action"`
	Actor  string       `json:"actor"`
	State  string       `json:"state"`
	Items  []ChangeItem `json:"items"`
}
type ChangeFilter struct {
	WorkflowID, AnalysisID int64
	Version                int
	State                  string
	Statuses               []string
}
type ChangeSource struct {
	Execution
	Artifact Artifact
	Check    ArtifactCheck
	Install  *ChangeItem
	Current  File
}

type ChangeCommit struct {
	File     *File
	Mixes    string
	Findings []engine.Finding
}
