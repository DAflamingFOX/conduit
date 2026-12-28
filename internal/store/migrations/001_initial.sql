CREATE TABLE settings (
    id INTEGER PRIMARY KEY CHECK(id=1),
    scan_interval INTEGER NOT NULL DEFAULT 0 CHECK(scan_interval BETWEEN 0 AND 10080),
    max_attempts INTEGER NOT NULL DEFAULT 3 CHECK(max_attempts BETWEEN 1 AND 10)
);
INSERT INTO settings(id) VALUES(1);

CREATE TABLE libraries (
    id INTEGER PRIMARY KEY,
    name TEXT NOT NULL,
    path TEXT NOT NULL,
    last_scan INTEGER NOT NULL DEFAULT 0,
    generation INTEGER NOT NULL DEFAULT 0,
    scanning INTEGER NOT NULL DEFAULT 0,
    error TEXT NOT NULL DEFAULT '',
    archived INTEGER NOT NULL DEFAULT 0
);
CREATE UNIQUE INDEX library_path ON libraries(path) WHERE NOT archived;
CREATE TABLE files (
    id INTEGER PRIMARY KEY,
    library_id INTEGER NOT NULL REFERENCES libraries,
    path TEXT NOT NULL,
    size INTEGER NOT NULL,
    modified INTEGER NOT NULL,
    revision TEXT NOT NULL,
    metadata TEXT NOT NULL CHECK(json_valid(metadata)),
    generation INTEGER NOT NULL,
    present INTEGER NOT NULL DEFAULT 1,
    UNIQUE(library_id, path)
);
CREATE INDEX visible_files ON files(library_id, present, path);

CREATE TABLE workflows (
    id INTEGER PRIMARY KEY,
    version INTEGER NOT NULL,
    archived INTEGER NOT NULL DEFAULT 0
);
CREATE TABLE workflow_versions (
    workflow_id INTEGER NOT NULL REFERENCES workflows,
    version INTEGER NOT NULL,
    definition TEXT NOT NULL CHECK(json_valid(definition)),
    PRIMARY KEY(workflow_id, version)
);
CREATE TABLE workers (
    id TEXT PRIMARY KEY,
    name TEXT NOT NULL,
    capabilities TEXT NOT NULL CHECK(json_valid(capabilities)),
    hardware TEXT NOT NULL,
    session TEXT NOT NULL,
    last_seen INTEGER NOT NULL,
    paused INTEGER NOT NULL DEFAULT 0
);

CREATE TABLE jobs (
    id INTEGER PRIMARY KEY,
    file_id INTEGER NOT NULL REFERENCES files,
    revision TEXT NOT NULL,
    metadata TEXT NOT NULL CHECK(json_valid(metadata)),
    workflow_id INTEGER NOT NULL,
    version INTEGER NOT NULL,
    status TEXT NOT NULL CHECK(status IN ('queued','running','succeeded','failed','cancelled')),
    priority INTEGER NOT NULL,
    worker_id TEXT NOT NULL DEFAULT '',
    progress REAL NOT NULL DEFAULT 0 CHECK(progress BETWEEN 0 AND 1),
    step TEXT NOT NULL DEFAULT '',
    error TEXT NOT NULL DEFAULT '',
    created INTEGER NOT NULL,
    finished INTEGER NOT NULL DEFAULT 0,
    expirations INTEGER NOT NULL DEFAULT 0,
    FOREIGN KEY(workflow_id, version) REFERENCES workflow_versions,
    UNIQUE(file_id, revision, workflow_id, version)
);
CREATE INDEX queue ON jobs(status, priority);
CREATE INDEX history ON jobs(finished DESC, id DESC);
CREATE TABLE attempts (
    id INTEGER PRIMARY KEY,
    job_id INTEGER NOT NULL REFERENCES jobs,
    worker_id TEXT NOT NULL REFERENCES workers,
    token TEXT NOT NULL UNIQUE,
    status TEXT NOT NULL CHECK(status IN ('running','succeeded','failed','cancelled','expired')),
    started INTEGER NOT NULL,
    expires INTEGER NOT NULL,
    finished INTEGER NOT NULL DEFAULT 0,
    error TEXT NOT NULL DEFAULT ''
);
CREATE UNIQUE INDEX active_job ON attempts(job_id) WHERE status='running';
CREATE UNIQUE INDEX active_worker ON attempts(worker_id) WHERE status='running';
CREATE INDEX attempt_history ON attempts(job_id, id);
CREATE INDEX leases ON attempts(expires) WHERE status='running';
CREATE TABLE artifacts (
    id INTEGER PRIMARY KEY,
    job_id INTEGER NOT NULL REFERENCES jobs,
    step TEXT NOT NULL,
    path TEXT NOT NULL UNIQUE,
    size INTEGER NOT NULL,
    replaceable INTEGER NOT NULL,
    replaced INTEGER NOT NULL DEFAULT 0,
    UNIQUE(job_id, step)
);
-- Persist intent before the atomic rename; also suppress automatic loops on rescan.
CREATE TABLE promotions (
    artifact_id INTEGER PRIMARY KEY REFERENCES artifacts,
    file_id INTEGER NOT NULL REFERENCES files,
    revision TEXT NOT NULL,
    pending INTEGER NOT NULL DEFAULT 1
);
CREATE INDEX managed_revision ON promotions(file_id, revision);
