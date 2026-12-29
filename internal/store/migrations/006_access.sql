-- Enrollment can precede the first registration, so there is no workers FK.
CREATE TABLE worker_credentials (
    worker_id TEXT PRIMARY KEY,
    digest BLOB NOT NULL UNIQUE CHECK(length(digest)=32),
    generation INTEGER NOT NULL DEFAULT 1 CHECK(generation>0),
    created INTEGER NOT NULL,
    revoked INTEGER
);

-- Sessions minted under the old shared key cannot be resumed.
UPDATE workers SET session='',last_seen=0,measured=0,admission='{}';

CREATE TABLE audit_events (
    id INTEGER PRIMARY KEY,
    created INTEGER NOT NULL,
    actor TEXT NOT NULL,
    method TEXT NOT NULL,
    route TEXT NOT NULL,
    ids TEXT NOT NULL,
    status INTEGER NOT NULL
);
