package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestMigrateHostedV2KeepsOrigin(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "pilot.db")
	key := secret()
	if err := os.WriteFile(path, nil, 0600); err != nil {
		t.Fatal(err)
	}
	db, err := accessDB(path)
	if err != nil {
		t.Fatal(err)
	}
	schema := `
CREATE TABLE meta (generation TEXT PRIMARY KEY, origin TEXT NOT NULL DEFAULT '');
CREATE TABLE actors (id INTEGER PRIMARY KEY, name TEXT NOT NULL UNIQUE COLLATE NOCASE, role TEXT NOT NULL, digest TEXT UNIQUE, revoked INTEGER NOT NULL DEFAULT 0);
CREATE TABLE invites (digest TEXT PRIMARY KEY, name TEXT NOT NULL, expiry INTEGER NOT NULL);
CREATE TABLE messages (id INTEGER PRIMARY KEY, author INTEGER NOT NULL REFERENCES actors, parent INTEGER REFERENCES messages, body TEXT NOT NULL, at INTEGER NOT NULL, kind TEXT NOT NULL DEFAULT 'chat', task INTEGER);
CREATE TABLE tasks (id INTEGER PRIMARY KEY, message INTEGER NOT NULL REFERENCES messages, agent INTEGER NOT NULL REFERENCES actors, brief TEXT NOT NULL, evidence TEXT NOT NULL, state TEXT NOT NULL, revision INTEGER NOT NULL DEFAULT 1, lease INTEGER NOT NULL DEFAULT 0, expiry INTEGER NOT NULL DEFAULT 0, result INTEGER REFERENCES messages, demo INTEGER NOT NULL DEFAULT 0);
CREATE TABLE decisions (task INTEGER NOT NULL REFERENCES tasks, revision INTEGER NOT NULL, result INTEGER NOT NULL REFERENCES messages, reviewer INTEGER NOT NULL REFERENCES actors, at INTEGER NOT NULL, PRIMARY KEY (task,revision));
CREATE TABLE events (id INTEGER PRIMARY KEY, at INTEGER NOT NULL, actor INTEGER NOT NULL, kind TEXT NOT NULL, task INTEGER, message INTEGER, revision INTEGER);
CREATE TABLE receipts (actor INTEGER NOT NULL, key TEXT NOT NULL, fingerprint TEXT NOT NULL, response TEXT NOT NULL, PRIMARY KEY (actor,key));
CREATE TABLE revisions (task INTEGER NOT NULL REFERENCES tasks, revision INTEGER NOT NULL, agent INTEGER NOT NULL REFERENCES actors, evidence TEXT NOT NULL, result INTEGER REFERENCES messages, PRIMARY KEY(task,revision));
INSERT INTO meta(generation,origin) VALUES('pilot','https://inbox.example.com');
`
	if _, err = db.Exec(schema); err != nil {
		t.Fatal(err)
	}
	if _, err = db.Exec("INSERT INTO actors(id,name,role,digest) VALUES(1,'You','owner',?),(2,'Scout','demo',NULL),(3,'Duet','agent',?)", hash(key), hash("tok")); err != nil {
		t.Fatal(err)
	}
	if _, err = db.Exec("PRAGMA user_version=2"); err != nil {
		t.Fatal(err)
	}
	db.Close()
	if err = writeKey(path+".owner", key); err != nil {
		t.Fatal(err)
	}
	a, _, err := openRoom(path, roomOpts{origin: "https://inbox.example.com", inviteTTL: defaultInvite})
	if err != nil {
		t.Fatal(err)
	}
	defer a.db.Close()
	if a.origin != "https://inbox.example.com" {
		t.Fatal(a.origin)
	}
	var version int
	var name string
	if err = a.db.QueryRow("PRAGMA user_version").Scan(&version); err != nil || version != 3 {
		t.Fatal(version, err)
	}
	if err = a.db.QueryRow("SELECT name FROM actors WHERE id=3").Scan(&name); err != nil || name != "Duet" {
		t.Fatal(name, err)
	}
}

func TestHostedRestoreKeepsOriginAndRevokesAgents(t *testing.T) {
	h := hostedApp(t)
	if err := h.app.db.Close(); err != nil {
		t.Fatal(err)
	}
	snap, dest := h.db+".snapshot", h.db+".restored"
	if err := backupTo(h.db, snap); err != nil {
		t.Fatal(err)
	}
	if err := restoreTo(snap, dest); err != nil {
		t.Fatal(err)
	}
	a, _, err := openRoom(dest, roomOpts{origin: "https://inbox.example.com", inviteTTL: defaultInvite})
	if err != nil {
		t.Fatal(err)
	}
	defer a.db.Close()
	if a.origin != "https://inbox.example.com" {
		t.Fatal("restore dropped origin binding")
	}
}
