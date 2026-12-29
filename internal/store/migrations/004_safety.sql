CREATE TABLE safety_settings (
    id INTEGER PRIMARY KEY CHECK(id=1),
    free_percent INTEGER NOT NULL DEFAULT 15 CHECK(free_percent BETWEEN 1 AND 90),
    cache_floor_gb INTEGER NOT NULL DEFAULT 50 CHECK(cache_floor_gb BETWEEN 0 AND 10000),
    failure_limit INTEGER NOT NULL DEFAULT 3 CHECK(failure_limit BETWEEN 1 AND 20),
    rejection_percent INTEGER NOT NULL DEFAULT 30 CHECK(rejection_percent BETWEEN 1 AND 100),
    failed_retention_days INTEGER NOT NULL DEFAULT 7 CHECK(failed_retention_days BETWEEN 1 AND 365),
    daily_replacements INTEGER NOT NULL DEFAULT 10 CHECK(daily_replacements BETWEEN 1 AND 1000),
    backup_days INTEGER NOT NULL DEFAULT 30 CHECK(backup_days BETWEEN 1 AND 3650),
    auto_purge_backups INTEGER NOT NULL DEFAULT 0 CHECK(auto_purge_backups IN (0,1)),
    revision INTEGER NOT NULL DEFAULT 0
);
INSERT INTO safety_settings(id) VALUES(1);

CREATE TABLE safety_counters (
    scope TEXT NOT NULL,
    subject TEXT NOT NULL,
    failures INTEGER NOT NULL DEFAULT 0,
    window TEXT NOT NULL DEFAULT '',
    PRIMARY KEY(scope,subject)
);
CREATE TABLE safety_events (
    id INTEGER PRIMARY KEY,
    created INTEGER NOT NULL,
    scope TEXT NOT NULL,
    subject TEXT NOT NULL,
    kind TEXT NOT NULL,
    reason TEXT NOT NULL,
    cleared INTEGER NOT NULL DEFAULT 0
);
-- The open event is the latch. Clearing it retains the original evidence.
CREATE UNIQUE INDEX active_hold ON safety_events(scope,subject) WHERE cleared=0;
CREATE VIEW safety_holds AS SELECT scope,subject,id AS event_id FROM safety_events WHERE cleared=0;
CREATE TRIGGER hold_created AFTER INSERT ON safety_events BEGIN
    UPDATE safety_settings SET revision=revision+1;
END;
CREATE TRIGGER hold_cleared AFTER UPDATE OF cleared ON safety_events BEGIN
    UPDATE safety_settings SET revision=revision+1;
END;

-- NULL distinguishes pre-upgrade leases from valid zero-byte reservations.
ALTER TABLE attempts ADD COLUMN reserved_stage_bytes INTEGER CHECK(reserved_stage_bytes>=0);
ALTER TABLE attempts ADD COLUMN reserved_cache_bytes INTEGER CHECK(reserved_cache_bytes>=0);
ALTER TABLE attempts ADD COLUMN shared_cache INTEGER NOT NULL DEFAULT 0;
ALTER TABLE attempts ADD COLUMN cache_pool TEXT NOT NULL DEFAULT '';
ALTER TABLE workers ADD COLUMN admission TEXT NOT NULL DEFAULT '{}' CHECK(json_valid(admission));
ALTER TABLE workers ADD COLUMN blocked TEXT NOT NULL DEFAULT '';
ALTER TABLE workers ADD COLUMN measured INTEGER NOT NULL DEFAULT 0;
