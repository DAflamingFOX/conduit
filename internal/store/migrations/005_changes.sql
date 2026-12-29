ALTER TABLE settings ADD COLUMN change_revision INTEGER NOT NULL DEFAULT 0;
ALTER TABLE files ADD COLUMN managed_conflict INTEGER NOT NULL DEFAULT 0;
ALTER TABLE artifacts ADD COLUMN retired INTEGER NOT NULL DEFAULT 0;

CREATE TABLE reviews (
    id TEXT PRIMARY KEY,
    actor TEXT NOT NULL,
    expires INTEGER NOT NULL,
    items_json TEXT NOT NULL CHECK(json_valid(items_json)),
    used INTEGER NOT NULL DEFAULT 0
);
CREATE INDEX review_expiry ON reviews(expires);
CREATE TABLE change_batches (
    id INTEGER PRIMARY KEY,
    actor TEXT NOT NULL,
    action TEXT NOT NULL CHECK(action IN ('install','restore','purge','retire')),
    state TEXT NOT NULL DEFAULT 'running',
    created INTEGER NOT NULL
);
CREATE TABLE file_changes (
    id INTEGER PRIMARY KEY,
    batch_id INTEGER NOT NULL REFERENCES change_batches,
    file_id INTEGER NOT NULL REFERENCES files,
    artifact_id INTEGER NOT NULL REFERENCES artifacts,
    workflow_id INTEGER NOT NULL DEFAULT 0,
    version INTEGER NOT NULL DEFAULT 0,
    analysis_id INTEGER NOT NULL DEFAULT 0,
    path TEXT NOT NULL DEFAULT '',
    action TEXT NOT NULL CHECK(action IN ('install','restore','purge','retire')),
    phase TEXT NOT NULL CHECK(phase IN ('reserved','prepared','exchanged','verified','committed','skipped','failed','reverted','attention')),
    pre_attention TEXT NOT NULL DEFAULT '',
    started INTEGER NOT NULL DEFAULT 0,
    old_revision TEXT NOT NULL DEFAULT '',
    new_revision TEXT NOT NULL DEFAULT '',
    old_hash TEXT NOT NULL DEFAULT '',
    new_hash TEXT NOT NULL DEFAULT '',
    old_identity TEXT NOT NULL DEFAULT '',
    new_identity TEXT NOT NULL DEFAULT '',
    metadata_json TEXT NOT NULL DEFAULT '',
    relative_backup TEXT NOT NULL DEFAULT '',
    before_bytes INTEGER NOT NULL DEFAULT 0,
    after_bytes INTEGER NOT NULL DEFAULT 0,
    reserved_bytes INTEGER NOT NULL DEFAULT 0 CHECK(reserved_bytes>=0),
    created INTEGER NOT NULL,
    finished INTEGER NOT NULL DEFAULT 0,
    backup_expires INTEGER NOT NULL DEFAULT 0,
    backup_state TEXT NOT NULL DEFAULT '',
    error TEXT NOT NULL DEFAULT '',
    warnings TEXT NOT NULL DEFAULT '[]' CHECK(json_valid(warnings)),
    removed TEXT NOT NULL DEFAULT '[]' CHECK(json_valid(removed)),
    blocked TEXT NOT NULL DEFAULT '',
    report_hash TEXT NOT NULL DEFAULT '',
    findings TEXT NOT NULL DEFAULT '[]' CHECK(json_valid(findings)),
    UNIQUE(batch_id,file_id)
);
CREATE INDEX artifact_changes ON file_changes(artifact_id,action,phase);
CREATE INDEX install_history ON file_changes(action,phase,finished);
CREATE UNIQUE INDEX unsettled_file ON file_changes(file_id)
    WHERE phase IN ('reserved','prepared','exchanged','verified','attention');
CREATE VIEW pending_changes AS SELECT * FROM file_changes
    WHERE phase IN ('reserved','prepared','exchanged','verified','attention');
CREATE VIEW fenced_files AS SELECT file_id FROM pending_changes UNION ALL SELECT id FROM files WHERE managed_conflict=1;
CREATE TABLE managed_revisions (
    file_id INTEGER NOT NULL REFERENCES files,
    revision TEXT NOT NULL,
    digest TEXT NOT NULL,
    artifact_id INTEGER NOT NULL REFERENCES artifacts,
    kind TEXT NOT NULL,
    mixes TEXT NOT NULL DEFAULT '[]' CHECK(json_valid(mixes)),
    PRIMARY KEY(file_id,revision,digest)
);
CREATE TRIGGER change_insert AFTER INSERT ON file_changes BEGIN
    UPDATE settings SET change_revision=change_revision+1;
END;
CREATE TRIGGER change_update AFTER UPDATE ON file_changes BEGIN
    UPDATE settings SET change_revision=change_revision+1;
END;
-- A crash after the last commit must not leave an orphan running batch.
CREATE TRIGGER batch_settled AFTER UPDATE OF phase ON file_changes
WHEN NEW.phase IN ('committed','failed','reverted','skipped') AND
    NOT EXISTS(SELECT 1 FROM pending_changes WHERE batch_id=NEW.batch_id)
BEGIN
    UPDATE change_batches SET state=CASE
        WHEN EXISTS(SELECT 1 FROM file_changes WHERE batch_id=NEW.batch_id AND phase<>'committed') THEN 'failed'
        ELSE 'completed' END WHERE id=NEW.batch_id;
END;

-- Old intents did not record hashes or inode evidence. Never manufacture them.
INSERT INTO change_batches(id,actor,action,state,created)
    SELECT artifact_id,'legacy','install',CASE pending WHEN 1 THEN 'attention' ELSE 'completed' END,0 FROM promotions;
WITH RECURSIVE dirs(id,tail) AS (
    SELECT p.artifact_id,f.path FROM promotions p JOIN files f ON f.id=p.file_id
    UNION ALL SELECT id,substr(tail,instr(tail,'/')+1) FROM dirs WHERE instr(tail,'/')>0
)
INSERT INTO file_changes(batch_id,file_id,artifact_id,workflow_id,version,path,action,phase,started,
    old_revision,new_revision,relative_backup,after_bytes,created,backup_state,error)
    SELECT p.artifact_id,p.file_id,p.artifact_id,j.workflow_id,j.version,f.path,'install',
        CASE pending WHEN 1 THEN 'attention' ELSE 'committed' END,1,j.revision,p.revision,
        substr(f.path,1,length(f.path)-length(d.tail))||'.conduit-backup-'||p.artifact_id,a.size,0,'legacy',
        CASE pending WHEN 1 THEN 'Unverified legacy replacement intent' ELSE '' END
    FROM promotions p JOIN files f ON f.id=p.file_id JOIN artifacts a ON a.id=p.artifact_id
    JOIN jobs j ON j.id=a.job_id JOIN dirs d ON d.id=p.artifact_id AND instr(d.tail,'/')=0;
INSERT OR IGNORE INTO managed_revisions(file_id,revision,digest,artifact_id,kind)
    SELECT file_id,revision,'',artifact_id,'legacy' FROM promotions WHERE NOT pending;
DROP TABLE promotions;
