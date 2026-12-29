ALTER TABLE reviews ADD COLUMN compared INTEGER NOT NULL DEFAULT 0 CHECK(compared IN (0,1));
CREATE INDEX pending_artifacts ON artifacts(job_id) WHERE replaceable AND NOT retired AND NOT replaced;
CREATE INDEX unfinished_file ON jobs(file_id) WHERE finished=0;

-- Preserve historical server reports. Only regenerated evidence needs a second report.
CREATE TABLE review_evidence (
    artifact_id INTEGER PRIMARY KEY REFERENCES artifact_checks ON DELETE CASCADE,
    digest TEXT NOT NULL CHECK(length(digest)=64),
    invalid INTEGER NOT NULL DEFAULT 0,
    regenerated TEXT CHECK(regenerated IS NULL OR (json_valid(regenerated) AND length(CAST(regenerated AS BLOB))<=262144)),
    page_hashes BLOB NOT NULL CHECK(length(page_hashes)<=65536)
);
CREATE TABLE review_pages (
    artifact_id INTEGER NOT NULL REFERENCES review_evidence ON DELETE CASCADE,
    page INTEGER NOT NULL CHECK(page>=0 AND page<2048),
    frames BLOB NOT NULL CHECK(length(frames) BETWEEN 20 AND 20480),
    PRIMARY KEY(artifact_id,page)
) WITHOUT ROWID;

-- Pages are immutable. Invalidate handles on edits without rereading a
-- movie's entire frame history on every range request.
CREATE TRIGGER review_page_changed AFTER UPDATE ON review_pages BEGIN
    UPDATE review_evidence SET invalid=1 WHERE artifact_id IN (OLD.artifact_id,NEW.artifact_id);
END;
CREATE TRIGGER review_page_missing AFTER DELETE ON review_pages BEGIN
    UPDATE review_evidence SET invalid=1 WHERE artifact_id=OLD.artifact_id;
END;
CREATE TRIGGER review_page_extra AFTER INSERT ON review_pages
WHEN NEW.page >= (SELECT length(page_hashes)/32 FROM review_evidence WHERE artifact_id=NEW.artifact_id)
BEGIN
    UPDATE review_evidence SET invalid=1 WHERE artifact_id=NEW.artifact_id;
END;
