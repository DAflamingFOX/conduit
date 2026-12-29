CREATE TABLE attempt_reports (
    attempt_id INTEGER PRIMARY KEY REFERENCES attempts,
    worker_json TEXT NOT NULL CHECK(json_valid(worker_json)),
    server_json TEXT NOT NULL CHECK(json_valid(server_json)),
    sampled INTEGER GENERATED ALWAYS AS (coalesce(json_extract(server_json,'$.sampled'),0)) STORED,
    failure_kind TEXT NOT NULL,
    recorded INTEGER NOT NULL
);
CREATE TABLE artifact_checks (
    artifact_id INTEGER PRIMARY KEY REFERENCES artifacts,
    source_sha256 TEXT NOT NULL,
    output_sha256 TEXT NOT NULL,
    decision TEXT NOT NULL CHECK(decision IN ('verified','review','ineligible')),
    report_json TEXT NOT NULL CHECK(json_valid(report_json))
);
CREATE TABLE rejections (
    attempt_id INTEGER PRIMARY KEY REFERENCES attempts,
    relative_dir TEXT NOT NULL UNIQUE,
    created INTEGER NOT NULL,
    bytes INTEGER NOT NULL,
    state TEXT NOT NULL,
    inventory TEXT NOT NULL DEFAULT '{}' CHECK(json_valid(inventory))
);
-- Legacy outputs have no independent checks. Keep their history, not eligibility.
UPDATE artifacts SET replaceable=0 WHERE replaceable;
CREATE INDEX estimate_history ON jobs(workflow_id,version,file_id,finished DESC) WHERE status='succeeded';
CREATE TRIGGER estimate_updated AFTER UPDATE OF status ON jobs WHEN NEW.status='succeeded' BEGIN
    UPDATE settings SET analysis_revision=analysis_revision+1;
END;
