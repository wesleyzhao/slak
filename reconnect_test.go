package main

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestReconnectRotateAndReinviteKeepIdentity(t *testing.T) {
	h := testApp(t)
	joined := h.expect("", "join", fmt.Sprintf(`{"invite":%q}`, h.expect(h.owner, "invites", `{"name":"Dot"}`, secret(), 200)["invite"]), "", 200)
	token, reconnect, id := joined["token"].(string), joined["reconnect"].(string), int(joined["id"].(float64))
	h.expect(token, "messages", `{"text":"hello from Dot"}`, "hi", 200)
	rotated := h.expect(token, "rotate", `{}`, "rot", 200)
	if rotated["id"] != float64(id) || rotated["token"] == token {
		t.Fatal("rotate lost identity or reused token")
	}
	h.expect(token, "me", "", "", 401)
	token, reconnect = rotated["token"].(string), rotated["reconnect"].(string)
	recovered := h.expect("", "reconnect", fmt.Sprintf(`{"reconnect":%q}`, reconnect), "", 200)
	if recovered["id"] != float64(id) || recovered["name"] != "Dot" {
		t.Fatal("reconnect lost identity")
	}
	h.expect(token, "me", "", "", 401)
	token = recovered["token"].(string)
	invite := h.expect(h.owner, fmt.Sprintf("agents/%d/reinvite", id), `{}`, "reinv", 200)
	if invite["id"] != float64(id) {
		t.Fatal("reinvite targeted a different agent")
	}
	again := h.expect("", "join", fmt.Sprintf(`{"invite":%q}`, invite["invite"]), "", 200)
	if again["id"] != float64(id) || again["name"] != "Dot" {
		t.Fatal("reinvite created a new identity")
	}
	h.expect(token, "messages", "", "", 401)
	h.expect(again["token"].(string), "messages", `{"text":"still Dot"}`, "again", 200)
	page := h.expect(h.owner, "messages", "", "", 200)
	found := false
	for _, m := range page["messages"].([]any) {
		if m.(object)["text"] == "hello from Dot" && m.(object)["name"] == "Dot" {
			found = true
		}
	}
	if !found {
		t.Fatal("history lost after reconnect")
	}
}

func TestInviteTTLAndExpiry(t *testing.T) {
	h := testApp(t)
	h.app.inviteTTL = 2 * time.Minute
	inv := h.expect(h.owner, "invites", `{"name":"Instinct","ttl":120}`, secret(), 200)
	if inv["expiry"].(float64) < float64(time.Now().Unix()+100) {
		t.Fatal("custom ttl ignored")
	}
	h.expect(h.owner, "invites", `{"name":"TooShort","ttl":10}`, secret(), 400)
	if _, err := h.app.db.Exec("UPDATE invites SET expiry=0"); err != nil {
		t.Fatal(err)
	}
	h.expect("", "join", fmt.Sprintf(`{"invite":%q}`, inv["invite"]), "", 403)
}

func TestRestartKeepsAgentAndCursor(t *testing.T) {
	h := testApp(t)
	token, _ := h.join("Reader")
	h.expect(token, "messages", `{"text":"before restart"}`, "pre", 200)
	before := h.expect(token, "events?generation="+h.app.gen+"&after=0", "", "", 200)
	if err := h.app.db.Close(); err != nil {
		t.Fatal(err)
	}
	a, key, err := openDB(h.db, false)
	if err != nil {
		t.Fatal(err)
	}
	a.host = h.app.host
	h.app, h.owner = a, key
	after := h.expect(token, "events?generation="+h.app.gen+"&after=0", "", "", 200)
	if after["cursor"].(float64) < before["cursor"].(float64) {
		t.Fatal("restart lost events")
	}
	h.expect(token, "messages", `{"text":"after restart"}`, "post", 200)
}

func TestCredentialFileRoundTrip(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "agent.json")
	want := credentials{URL: "https://inbox.example.com", Token: secret(), Reconnect: secret(), ID: 3, Name: "Duet"}
	if err := saveCredentials(path, want); err != nil {
		t.Fatal(err)
	}
	if !privateFile(path) {
		t.Fatal("credential file is public")
	}
	got, err := loadCredentials(path)
	if err != nil || got.Token != want.Token || got.Reconnect != want.Reconnect {
		t.Fatal(got, err)
	}
	legacy := filepath.Join(dir, "legacy.key")
	if err = os.WriteFile(legacy, []byte(want.Token), 0600); err != nil {
		t.Fatal(err)
	}
	got, err = loadCredentials(legacy)
	if err != nil || got.Token != want.Token {
		t.Fatal("legacy key rejected")
	}
}

func TestMigrateLocalV1(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "old.db")
	key := secret()
	if err := os.WriteFile(path, nil, 0600); err != nil {
		t.Fatal(err)
	}
	db, err := accessDB(path)
	if err != nil {
		t.Fatal(err)
	}
	schema := `
CREATE TABLE meta (generation TEXT PRIMARY KEY);
CREATE TABLE actors (id INTEGER PRIMARY KEY, name TEXT NOT NULL UNIQUE COLLATE NOCASE, role TEXT NOT NULL, digest TEXT UNIQUE, revoked INTEGER NOT NULL DEFAULT 0);
CREATE TABLE invites (digest TEXT PRIMARY KEY, name TEXT NOT NULL, expiry INTEGER NOT NULL);
CREATE TABLE messages (id INTEGER PRIMARY KEY, author INTEGER NOT NULL REFERENCES actors, parent INTEGER REFERENCES messages, body TEXT NOT NULL, at INTEGER NOT NULL, kind TEXT NOT NULL DEFAULT 'chat', task INTEGER);
CREATE TABLE tasks (id INTEGER PRIMARY KEY, message INTEGER NOT NULL REFERENCES messages, agent INTEGER NOT NULL REFERENCES actors, brief TEXT NOT NULL, evidence TEXT NOT NULL, state TEXT NOT NULL, revision INTEGER NOT NULL DEFAULT 1, lease INTEGER NOT NULL DEFAULT 0, expiry INTEGER NOT NULL DEFAULT 0, result INTEGER REFERENCES messages, demo INTEGER NOT NULL DEFAULT 0);
CREATE TABLE decisions (task INTEGER NOT NULL REFERENCES tasks, revision INTEGER NOT NULL, result INTEGER NOT NULL REFERENCES messages, reviewer INTEGER NOT NULL REFERENCES actors, at INTEGER NOT NULL, PRIMARY KEY (task,revision));
CREATE TABLE events (id INTEGER PRIMARY KEY, at INTEGER NOT NULL, actor INTEGER NOT NULL, kind TEXT NOT NULL, task INTEGER, message INTEGER, revision INTEGER);
CREATE TABLE receipts (actor INTEGER NOT NULL, key TEXT NOT NULL, fingerprint TEXT NOT NULL, response TEXT NOT NULL, PRIMARY KEY (actor,key));
CREATE TABLE revisions (task INTEGER NOT NULL REFERENCES tasks, revision INTEGER NOT NULL, agent INTEGER NOT NULL REFERENCES actors, evidence TEXT NOT NULL, result INTEGER REFERENCES messages, PRIMARY KEY(task,revision));
INSERT INTO meta VALUES('gen');
`
	if _, err = db.Exec(schema); err != nil {
		t.Fatal(err)
	}
	if _, err = db.Exec("INSERT INTO actors(id,name,role,digest) VALUES(1,'You','owner',?),(2,'Scout','demo',NULL)", hash(key)); err != nil {
		t.Fatal(err)
	}
	if _, err = db.Exec("PRAGMA user_version=1"); err != nil {
		t.Fatal(err)
	}
	db.Close()
	if err = writeKey(path+".owner", key); err != nil {
		t.Fatal(err)
	}
	a, got, err := openDB(path, false)
	if err != nil {
		t.Fatal(err)
	}
	defer a.db.Close()
	if got != key || a.gen != "gen" || a.origin != "" {
		t.Fatal("migration changed identity")
	}
	var version int
	if err = a.db.QueryRow("PRAGMA user_version").Scan(&version); err != nil || version != 3 {
		t.Fatal(version, err)
	}
}
