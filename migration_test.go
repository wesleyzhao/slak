package main

import (
	"path/filepath"
	"testing"
)

const v1RootBody = `{"text":"Notes for @Reader"}`

// Build the previous on-disk format from its unchanged schema, including
// noncontiguous IDs, a handoff from a reply and a committed send receipt.
func v1Room(t *testing.T) (path, generation, owner, reader string) {
	t.Helper()
	path = filepath.Join(t.TempDir(), "prior.db")
	generation, owner, reader = secret(), secret(), secret()
	if err := reserve(path); err != nil {
		t.Fatal(err)
	}
	db, err := accessDB(path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	schema, err := files.ReadFile("schema.sql")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = db.Exec(string(schema)); err != nil {
		t.Fatal(err)
	}
	if _, err = db.Exec(`
INSERT INTO meta VALUES(?1);
INSERT INTO actors VALUES(1,'You','owner',?2,0),(2,'Scout','demo',NULL,0),
    (3,'Reader','agent',?3,0),(4,'Retired','agent',NULL,1);
INSERT INTO messages VALUES(10,1,NULL,'Notes for @Reader',1,'chat',NULL),
    (20,1,10,'Please check',2,'chat',NULL),(30,3,10,'Reviewed',5,'result',7);
INSERT INTO tasks VALUES(7,20,3,'Review','Notes','accepted',1,1,0,30,0);
INSERT INTO revisions VALUES(7,1,3,'Notes',30);
INSERT INTO decisions VALUES(7,1,30,1,6);
INSERT INTO events VALUES(11,1,1,'message',0,10,0),(12,2,1,'message',0,20,0),
    (13,3,1,'assigned',7,20,1),(14,4,3,'claim',7,0,1),
    (15,5,3,'result',7,30,1),(16,6,1,'accept',7,30,1);
INSERT INTO receipts VALUES(1,'send',?4,'{"id":10}');`,
		generation, hash(owner), hash(reader), hash("/v1/messages\n"+v1RootBody)); err != nil {
		t.Fatal(err)
	}
	if err = writeKey(path+".owner", owner); err != nil {
		t.Fatal(err)
	}
	return
}

func migrationCount(t *testing.T, db schemaReader, query string, want int) {
	t.Helper()
	var n int
	if err := db.QueryRow(query).Scan(&n); err != nil || n != want {
		t.Fatalf("%s: got %d, want %d (%v)", query, n, want, err)
	}
}

func TestChannelMigration(t *testing.T) {
	path, gen, owner, reader := v1Room(t)
	for i := 0; i < 2; i++ {
		a, key, err := openDB(path, false)
		if err != nil {
			t.Fatal(err)
		}
		if a.gen != gen || key != owner {
			t.Fatal("upgrade rotated identity")
		}
		a.host = "127.0.0.1"
		h := harness{t: t, app: a, owner: owner, db: path}
		migrationCount(t, a.db, "PRAGMA user_version", 2)
		migrationCount(t, a.db, "SELECT count(*) FROM messages WHERE channel='general'", 3)
		migrationCount(t, a.db, "SELECT count(*) FROM mentions", 0)
		migrationCount(t, a.db, "SELECT count(*) FROM subscriptions WHERE channel='general' AND actor IN (1,2,3)", 3)
		migrationCount(t, a.db, "SELECT count(*) FROM subscriptions WHERE actor=4", 0)
		migrationCount(t, a.db, `SELECT count(*) FROM tasks t JOIN revisions r ON r.task=t.id
JOIN decisions d ON d.task=t.id WHERE t.id=7 AND t.message=20 AND t.state='accepted'
AND r.evidence='Notes' AND d.result=r.result AND d.result=30 AND d.reviewer=1`, 1)
		if got := h.expect(owner, "messages", v1RootBody, "send", 200); got["id"] != float64(10) {
			t.Fatal("original receipt changed")
		}
		batch := h.expect(reader, "events?generation="+gen+"&after=11&include=messages", "", "", 200)
		msgs := batch["messages"].([]any)
		if batch["cursor"] != float64(16) || len(msgs) != 2 || msgs[0].(object)["id"] != float64(20) ||
			msgs[1].(object)["id"] != float64(30) || msgs[1].(object)["parent"] != float64(10) {
			t.Fatal("replay lost history, ordering or thread identity")
		}
		if err = a.db.Close(); err != nil {
			t.Fatal(err)
		}
	}
}

func TestPreUpgradeBackup(t *testing.T) {
	path, gen, owner, _ := v1Room(t)
	snapshot, dest := path+".snapshot", path+".restored"
	if err := backupTo(path, snapshot); err != nil {
		t.Fatal(err)
	}
	source, err := accessDB(path)
	if err != nil {
		t.Fatal(err)
	}
	defer source.Close()
	migrationCount(t, source, "PRAGMA user_version", 1)
	if err = restoreTo(snapshot, dest); err != nil {
		t.Fatal(err)
	}
	a, key, err := openDB(dest, false)
	if err != nil {
		t.Fatal(err)
	}
	defer a.db.Close()
	if key == owner || a.gen == gen {
		t.Fatal("restore did not rotate identity")
	}
	migrationCount(t, a.db, "SELECT count(*) FROM actors WHERE role='agent' AND revoked=0", 0)
	migrationCount(t, a.db, "SELECT count(*) FROM receipts", 0)
	migrationCount(t, a.db, "SELECT count(*) FROM decisions WHERE task=7 AND result=30", 1)
	migrationCount(t, a.db, "SELECT count(*) FROM messages WHERE channel='general'", 3)
}

func TestChannelMigrationRollback(t *testing.T) {
	path, _, _, _ := v1Room(t)
	// Force a late index creation error, after the backfill has run.
	db, err := accessDB(path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = db.Exec("CREATE INDEX event_by_kind ON events(kind)"); err != nil {
		t.Fatal(err)
	}
	db.Close()
	if a, _, err := openDB(path, false); err == nil {
		a.db.Close()
		t.Fatal("accepted a partial migration")
	}
	db, err = accessDB(path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	migrationCount(t, db, "PRAGMA user_version", 1)
	migrationCount(t, db, "SELECT count(*) FROM sqlite_schema WHERE name='channels'", 0)
	migrationCount(t, db, "SELECT count(*) FROM pragma_table_info('messages') WHERE name='channel'", 0)
	migrationCount(t, db, "SELECT count(*) FROM messages", 3)
}

func TestUnsupportedSchema(t *testing.T) {
	path, _, _, _ := v1Room(t)
	db, err := accessDB(path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = db.Exec("PRAGMA user_version=99"); err != nil {
		t.Fatal(err)
	}
	db.Close()
	if a, _, err := openDB(path, false); err == nil {
		a.db.Close()
		t.Fatal("accepted unknown schema")
	}
	db, err = accessDB(path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	migrationCount(t, db, "PRAGMA user_version", 99)
	migrationCount(t, db, "SELECT count(*) FROM sqlite_schema WHERE name='channels'", 0)
}
