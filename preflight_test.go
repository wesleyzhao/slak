package main

import (
	"crypto/sha256"
	"maps"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// Compare bytes, file times and directory membership, including sidecars.
func assertUnchanged(t *testing.T, path string) func() {
	t.Helper()
	type stamp struct {
		digest [32]byte
		when   time.Time
	}
	snapshot := func() map[string]stamp {
		files := map[string]stamp{}
		dir := filepath.Dir(path)
		entries, err := os.ReadDir(dir)
		if err != nil {
			t.Fatal(err)
		}
		for _, entry := range entries {
			info, err := entry.Info()
			if err != nil {
				t.Fatal(err)
			}
			raw, err := os.ReadFile(filepath.Join(dir, entry.Name()))
			if err != nil {
				t.Fatal(err)
			}
			files[entry.Name()] = stamp{sha256.Sum256(raw), info.ModTime()}
		}
		return files
	}
	before := snapshot()
	return func() {
		if !maps.Equal(before, snapshot()) {
			t.Fatal("offline check or refusal changed files")
		}
	}
}

func editFixture(t *testing.T, path, query string) {
	t.Helper()
	db, err := accessDB(path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err = db.Exec(query); err != nil {
		t.Fatal(err)
	}
}

func TestPreflightPublicReports(t *testing.T) {
	for _, tc := range []struct {
		name, first string
	}{
		{"v1", "schema=public-v1 user_version=1 upgrade=eligible"},
		{"v1-indexes", "schema=public-v1 user_version=1 upgrade=eligible"},
		{"v2", "schema=public-v2 user_version=2 upgrade=current"},
		{"snapshot", "schema=public-v2 user_version=2 upgrade=current"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path, _, _, _ := v1Room(t)
			switch tc.name {
			case "v1-indexes":
				editFixture(t, path, startupIndexes)
			case "v2", "snapshot":
				a, _, err := openDB(path, false)
				if err != nil {
					t.Fatal(err)
				}
				a.db.Close()
			}
			if tc.name == "snapshot" {
				if err := backupTo(path, path+".snapshot"); err != nil {
					t.Fatal(err)
				}
				path += ".snapshot"
			} else if err := os.Remove(path + ".owner"); err != nil {
				t.Fatal(err)
			}
			if err := os.Chmod(path, 0400); err != nil {
				t.Fatal(err)
			}
			defer assertUnchanged(t, path)()
			report, err := preflight(path)
			want := tc.first + "\nintegrity=ok foreign_keys=ok\nmessages=3 tasks=1 revisions=1 decisions=1 events=6 receipts=1"
			if err != nil || report != want {
				t.Fatal("unexpected aggregate report")
			}
		})
	}
}

func expectPreflightRefusal(t *testing.T, path string) {
	t.Helper()
	if report, err := preflight(path); report != "" || (err != errPreflight && err != errUnknownSchema) {
		t.Fatal("expected fixed refusal with no report")
	}
}

func TestUnknownCatalogRefusedBeforeWrites(t *testing.T) {
	for _, tc := range []struct{ name, ddl string }{
		{"table", "CREATE TABLE extra(item TEXT)"},
		{"column", "ALTER TABLE actors ADD COLUMN note TEXT"},
		{"index", "CREATE INDEX extra ON messages(at)"},
		{"lookalike", "CREATE INDEX message_parent_id ON messages(at)"},
		{"missing", "DROP INDEX event_task_kind"},
		{"view", "CREATE VIEW extra AS SELECT 1"},
		{"trigger", "CREATE TRIGGER extra AFTER INSERT ON messages BEGIN SELECT 1; END"},
		{"constraint", "DROP TABLE invites; CREATE TABLE invites(digest TEXT, name TEXT NOT NULL, expiry INTEGER NOT NULL)"},
		{"version", "PRAGMA user_version=2"},
		{"application", "PRAGMA application_id=42"},
		{"v2-extra", "ALTER TABLE channels ADD COLUMN note TEXT"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path, _, _, _ := v1Room(t)
			if tc.name == "v2-extra" {
				a, _, err := openDB(path, false)
				if err != nil {
					t.Fatal(err)
				}
				a.db.Close()
			}
			// A premature WAL pragma would change this rollback-mode source.
			editFixture(t, path, "PRAGMA journal_mode=DELETE; "+tc.ddl)
			snapshot := path + ".snapshot"
			if err := copyPrivateFile(path, snapshot); err != nil {
				t.Fatal(err)
			}
			defer assertUnchanged(t, path)()
			if report, err := preflight(path); report != "" || err != errUnknownSchema {
				t.Fatal("missing specific unknown schema refusal")
			}
			if a, _, err := openDB(path, false); err == nil {
				a.db.Close()
				t.Fatal("opened unfamiliar catalog")
			}
			if backupTo(path, path+".backup") == nil || restoreTo(snapshot, path+".new") == nil {
				t.Fatal("accepted unfamiliar catalog for backup or restore")
			}
		})
	}
}

func TestPreflightRefusals(t *testing.T) {
	for _, name := range []string{"-wal", "-shm", "-journal", "active", "shared", "foreign-key", "unreadable"} {
		t.Run(name, func(t *testing.T) {
			path, _, _, _ := v1Room(t)
			switch name {
			case "active":
				lock, err := acquire(path)
				if err != nil {
					t.Fatal(err)
				}
				defer lock.Close()
			case "shared":
				if err := os.Chmod(path, 0644); err != nil {
					t.Fatal(err)
				}
			case "unreadable":
				if err := os.WriteFile(path, []byte("synthetic fixture"), 0600); err != nil {
					t.Fatal(err)
				}
			case "foreign-key":
				editFixture(t, path, "PRAGMA foreign_keys=OFF; UPDATE messages SET author=999 WHERE id=10")
			default:
				if err := os.WriteFile(path+name, nil, 0600); err != nil {
					t.Fatal(err)
				}
			}
			defer assertUnchanged(t, path)()
			expectPreflightRefusal(t, path)
		})
	}
}

func TestCatalogRecoveryUsesWAL(t *testing.T) {
	for _, name := range []string{"public", "unknown"} {
		t.Run(name, func(t *testing.T) {
			path, _, owner, _ := v1Room(t)
			db, err := accessDB(path)
			if err != nil {
				t.Fatal(err)
			}
			defer db.Close()
			update := "INSERT INTO messages VALUES(40,1,NULL,'Offline',7,'chat',NULL)"
			if name == "unknown" {
				update = "CREATE TABLE extra(item TEXT)"
			}
			if _, err = db.Exec("PRAGMA wal_autocheckpoint=0; " + update); err != nil {
				t.Fatal(err)
			}
			// No writer is running. Preserve this fixture's uncheckpointed
			// frames to simulate an unclean stop without a shared-memory file.
			restart := filepath.Join(t.TempDir(), "restart.db")
			for _, suffix := range []string{"", "-wal"} {
				if err := copyPrivateFile(path+suffix, restart+suffix); err != nil {
					t.Fatal(err)
				}
			}
			if err := writeKey(restart+".owner", owner); err != nil {
				t.Fatal(err)
			}
			if name == "unknown" {
				defer assertUnchanged(t, restart)()
			}
			expectPreflightRefusal(t, restart)
			a, _, err := openDB(restart, false)
			if name == "unknown" {
				if err == nil {
					a.db.Close()
					t.Fatal("ignored unknown WAL schema")
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			defer a.db.Close()
			migrationCount(t, a.db, "SELECT count(*) FROM messages WHERE id=40 AND channel='general'", 1)
		})
	}
}
