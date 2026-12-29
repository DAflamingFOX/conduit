CREATE TABLE analyses (
    id INTEGER PRIMARY KEY,
    library_id INTEGER NOT NULL REFERENCES libraries,
    generation INTEGER NOT NULL,
    workflow_id INTEGER NOT NULL,
    version INTEGER NOT NULL,
    status TEXT NOT NULL CHECK(status IN ('running','completed','cancelled','failed','interrupted')),
    created INTEGER NOT NULL,
    finished INTEGER NOT NULL DEFAULT 0,
    error TEXT NOT NULL DEFAULT '',
    FOREIGN KEY(workflow_id, version) REFERENCES workflow_versions
);
CREATE UNIQUE INDEX running_analysis ON analyses(status) WHERE status='running';
CREATE TABLE analysis_items (
    analysis_id INTEGER NOT NULL REFERENCES analyses,
    file_id INTEGER NOT NULL REFERENCES files,
    revision TEXT NOT NULL,
    path TEXT NOT NULL,
    size INTEGER NOT NULL,
    category TEXT NOT NULL DEFAULT '' CHECK(category IN ('','skipped','compliant','encode','tracks','remux','sample','other','blocked')),
    details TEXT NOT NULL DEFAULT '{}' CHECK(json_valid(details)),
    excluded INTEGER NOT NULL DEFAULT 0,
    reviewed INTEGER NOT NULL DEFAULT 0,
    overrides TEXT NOT NULL DEFAULT '{"keepIndices":[],"nativeLanguages":""}' CHECK(json_valid(overrides)),
    job_id INTEGER UNIQUE REFERENCES jobs,
    protected INTEGER GENERATED ALWAYS AS (coalesce(json_extract(details,'$.protected'),0)) STORED,
    needs_review INTEGER GENERATED ALWAYS AS (coalesce(json_extract(details,'$.needsReview'),0)) STORED,
    provisional INTEGER GENERATED ALWAYS AS (coalesce(json_extract(details,'$.provisional'),0)) STORED,
    PRIMARY KEY(analysis_id,file_id)
);
CREATE INDEX analysis_categories ON analysis_items(analysis_id,category,path);
CREATE INDEX analysis_paths ON analysis_items(analysis_id,path);

-- Only this counter, not report details, travels in the event snapshot.
ALTER TABLE settings ADD COLUMN analysis_revision INTEGER NOT NULL DEFAULT 0;
CREATE TRIGGER analysis_started AFTER INSERT ON analyses BEGIN
    UPDATE settings SET analysis_revision=analysis_revision+1;
END;
CREATE TRIGGER analysis_finished AFTER UPDATE ON analyses BEGIN
    UPDATE settings SET analysis_revision=analysis_revision+1;
END;
CREATE TRIGGER analysis_updated AFTER UPDATE ON analysis_items BEGIN
    UPDATE settings SET analysis_revision=analysis_revision+1;
END;
CREATE TRIGGER analysis_duplicate AFTER INSERT ON jobs BEGIN
    UPDATE settings SET analysis_revision=analysis_revision+1;
END;
CREATE TRIGGER analysis_library AFTER UPDATE OF generation,archived ON libraries BEGIN
    UPDATE settings SET analysis_revision=analysis_revision+1;
END;
CREATE TRIGGER analysis_workflow AFTER UPDATE ON workflows BEGIN
    UPDATE settings SET analysis_revision=analysis_revision+1;
END;
