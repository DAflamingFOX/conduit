package store

import (
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"golang.org/x/sys/unix"
)

func legacyDatabase(t *testing.T) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "jobs.db")
	db := must(sql.Open("sqlite3", path))
	initial := must(migrations.ReadFile("migrations/001_initial.sql"))
	_, err := db.Exec(string(initial) + `
		PRAGMA user_version=1;
		INSERT INTO libraries(id,name,path) VALUES(1,'Clips','.');
		INSERT INTO files(id,library_id,path,size,modified,revision,metadata,generation)
		VALUES(1,1,'a.mkv',10,1,'new','{}',1),(2,1,'b.mkv',20,1,'old','{}',1);
		INSERT INTO workflows(id,version) VALUES(1,1);
		INSERT INTO workflow_versions VALUES(1,1,'{}');
		INSERT INTO workers(id,name,capabilities,hardware,session,last_seen) VALUES('legacy','Legacy','[]','','old',1);
		INSERT INTO jobs(id,file_id,revision,metadata,workflow_id,version,status,priority,created)
		SELECT id,id,'old','{}',1,1,'succeeded',0,1 FROM files;
		INSERT INTO artifacts(id,job_id,step,path,size,replaceable,replaced)
		SELECT id,id,'output',path,size,1,id=1 FROM files;
		INSERT INTO promotions SELECT id,id,'new',id=2 FROM files;`)
	ok(t, err)
	ok(t, db.Close())
	return path
}

func assertLegacyHistory(t *testing.T, path string) {
	t.Helper()
	db := must(sql.Open("sqlite3", "file:"+path+"?mode=ro&immutable=1"))
	defer db.Close()
	var version, jobs, pending int
	ok(t, db.QueryRow(`PRAGMA user_version`).Scan(&version))
	ok(t, db.QueryRow(`SELECT count(*),sum(p.pending) FROM jobs j JOIN artifacts a ON a.job_id=j.id
		JOIN promotions p ON p.artifact_id=a.id WHERE j.status='succeeded'`).Scan(&jobs, &pending))
	if version != 1 || jobs != 2 || pending != 1 {
		t.Fatalf("legacy history: version=%d jobs=%d pending=%d", version, jobs, pending)
	}
}

func TestUpgradeLegacyHistoryAndOfflineRecovery(t *testing.T) {
	path := legacyDatabase(t)
	offline := must(os.ReadFile(path))
	s := must(Open(path, nil))
	defer s.Close()
	var committed, fenced int
	ok(t, s.db.QueryRow(`SELECT count(*) FROM managed_revisions WHERE file_id=1 AND kind='legacy' AND revision='new' AND digest=''`).Scan(&committed))
	ok(t, s.db.QueryRow(`SELECT count(*) FROM pending_changes WHERE file_id=2 AND phase='attention'
		AND old_revision='old' AND new_revision='new' AND backup_state='legacy'`).Scan(&fenced))
	if committed != 1 || fenced != 1 {
		t.Fatalf("legacy committed=%d fenced=%d", committed, fenced)
	}
	pattern := filepath.Join(filepath.Dir(path), "backups", "*.db")
	files := must(filepath.Glob(pattern))
	if len(files) != 1 || must(os.Stat(files[0])).Mode().Perm() != 0600 {
		t.Fatalf("expected one private backup, got %v", files)
	}
	assertLegacyHistory(t, files[0])
	if verifyBackup(files[0], 2) == nil {
		t.Fatal("wrong backup version accepted")
	}
	ok(t, s.Close())
	ok(t, must(Open(path, nil)).Close())
	if len(must(filepath.Glob(pattern))) != 1 {
		t.Fatal("current schema backed up again")
	}
	restored := filepath.Join(t.TempDir(), "jobs.db")
	ok(t, os.WriteFile(restored, offline, 0600))
	assertLegacyHistory(t, restored)
}

func TestMigrationRejectsTruncatedBackup(t *testing.T) {
	path := legacyDatabase(t)
	info := must(os.Stat(path))
	ok(t, os.Truncate(path, info.Size()/2))
	if verifyBackup(path, 1) == nil {
		t.Fatal("truncated backup accepted")
	}
}

func TestMigrationBackupFailureStopsUpgrade(t *testing.T) {
	path := legacyDatabase(t)
	dir := filepath.Join(filepath.Dir(path), "backups")
	ok(t, os.WriteFile(dir, nil, 0600))
	if s, err := Open(path, nil); err == nil {
		s.Close()
		t.Fatal("migration succeeded without a backup")
	}
	assertLegacyHistory(t, path)
	ok(t, os.Remove(dir))
	ok(t, must(Open(path, nil)).Close())
}

func TestMigrationLifetimeLockAndNewerSchema(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "jobs.db")
	s := must(Open(path, nil))
	defer s.Close()
	if second, err := Open(path, nil); err == nil {
		second.Close()
		t.Fatal("second coordinator opened a live database")
	} else if !errors.Is(err, unix.EWOULDBLOCK) {
		t.Fatal(err)
	}
	_, err := s.db.Exec(`PRAGMA user_version=99999`)
	ok(t, err)
	ok(t, s.Close())
	if newer, err := Open(path, nil); err == nil {
		newer.Close()
		t.Fatal("newer schema accepted")
	}
	if _, err := os.Stat(filepath.Join(dir, "backups")); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("unexpected backup for initial or newer schema", err)
	}
}
