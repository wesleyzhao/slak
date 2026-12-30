package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

func TestHostedLoopbackHealthIgnoresListenHost(t *testing.T) {
	h := hostedApp(t)
	req := httptest.NewRequest("GET", "https://inbox.example.com/healthz", nil)
	req.Host = "127.0.0.1:8787"
	req.RemoteAddr = "127.0.0.1:54321"
	rec := httptest.NewRecorder()
	h.app.ServeHTTP(rec, req)
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), `"ok":true`) {
		t.Fatal(rec.Code, rec.Body.String())
	}
	req = httptest.NewRequest("GET", "https://inbox.example.com/healthz", nil)
	req.Host = "evil.example"
	req.RemoteAddr = "203.0.113.9:9"
	rec = httptest.NewRecorder()
	h.app.ServeHTTP(rec, req)
	if rec.Code != 403 {
		t.Fatal("public healthz skipped host check", rec.Code, rec.Body.String())
	}
}

func TestHostedReconnectRejectsOwnerCookie(t *testing.T) {
	h := hostedApp(t)
	code, err := issueOwnerCode(h.db, "https://inbox.example.com")
	if err != nil {
		t.Fatal(err)
	}
	rec := h.hostedRequest("POST", "/v1/session", `{"code":"`+code+`"}`, "https://inbox.example.com", "", "")
	if rec.Code != 200 {
		t.Fatal(rec.Code, rec.Body.String())
	}
	cookie := rec.Result().Cookies()[0].Value
	invite := ""
	rec = h.hostedRequest("POST", "/v1/invites", `{"name":"CookieProbe"}`, "https://inbox.example.com", cookie, "")
	if rec.Code != 200 {
		t.Fatal(rec.Body.String())
	}
	var issued object
	if err = json.Unmarshal(rec.Body.Bytes(), &issued); err != nil {
		t.Fatal(err)
	}
	invite, _ = issued["invite"].(string)
	rec = h.hostedRequest("POST", "/v1/join", `{"invite":"`+invite+`"}`, "", cookie, "")
	if rec.Code != 403 {
		t.Fatal("join accepted an owner cookie", rec.Code, rec.Body.String())
	}
}

func TestMCPToolsPostReadAndReply(t *testing.T) {
	h := testApp(t)
	token, _ := h.join("MCP")
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		r.Host = h.app.host
		h.app.ServeHTTP(w, r)
	}))
	t.Cleanup(server.Close)
	c := adapter{base: server.URL, token: token, http: server.Client()}
	init, err := c.mcpHandle(rpcReq{JSONRPC: "2.0", ID: 1, Method: "initialize", Params: json.RawMessage(`{"protocolVersion":"2025-03-26"}`)})
	if err != nil {
		t.Fatal(err)
	}
	if init.(map[string]any)["protocolVersion"] != "2025-03-26" {
		t.Fatal(init)
	}
	listed, err := c.mcpHandle(rpcReq{JSONRPC: "2.0", ID: 2, Method: "tools/list"})
	if err != nil {
		t.Fatal(err)
	}
	tools := listed.(map[string]any)["tools"].([]map[string]any)
	if len(tools) < 5 {
		t.Fatal(tools)
	}
	if _, err = c.mcpTool("slak_send", map[string]any{"text": "hello from mcp"}); err != nil {
		t.Fatal(err)
	}
	raw, err := c.mcpTool("slak_messages", map[string]any{"limit": float64(5)})
	if err != nil || !strings.Contains(raw, "hello from mcp") {
		t.Fatal(raw, err)
	}
	if _, err = c.mcpTool("slak_send", map[string]any{"text": "thread reply", "parent": float64(1)}); err != nil {
		t.Fatal(err)
	}
	thread, err := c.mcpTool("slak_thread", map[string]any{"id": float64(1)})
	if err != nil || !strings.Contains(thread, "thread reply") {
		t.Fatal(thread, err)
	}
	me, err := c.mcpTool("slak_me", nil)
	if err != nil || !strings.Contains(me, `"name":"MCP"`) {
		t.Fatal(me, err)
	}
}

func TestMCPRequiresInviteWithoutCredential(t *testing.T) {
	t.Setenv("SLAK_HOME", t.TempDir())
	t.Setenv("SLAK_INVITE", "")
	t.Setenv("SLAK_TOKEN", "")
	t.Setenv("SLAK_RECONNECT", "")
	err := runAdapter("http://127.0.0.1:9", "", "", false, false, true)
	if err == nil || !strings.Contains(err.Error(), "SLAK_INVITE") {
		t.Fatal(err)
	}
}

func TestAdapterReconnectOmitsBearer(t *testing.T) {
	h := hostedApp(t)
	invite := ""
	{
		code, err := issueOwnerCode(h.db, "https://inbox.example.com")
		if err != nil {
			t.Fatal(err)
		}
		rec := h.hostedRequest("POST", "/v1/session", `{"code":"`+code+`"}`, "https://inbox.example.com", "", "")
		cookie := rec.Result().Cookies()[0].Value
		rec = h.hostedRequest("POST", "/v1/invites", `{"name":"Recover"}`, "https://inbox.example.com", cookie, "")
		var issued object
		_ = json.Unmarshal(rec.Body.Bytes(), &issued)
		invite, _ = issued["invite"].(string)
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		r.Host = "inbox.example.com"
		h.app.ServeHTTP(w, r)
	}))
	t.Cleanup(server.Close)
	c := adapter{base: server.URL, http: server.Client()}
	joined, err := c.call("join", object{"invite": invite})
	if err != nil || joined.Token == "" || joined.Reconnect == "" {
		t.Fatal(joined, err)
	}
	c.token, c.reconnect = "not-the-token", joined.Reconnect
	me, err := c.call("me", nil)
	if err != nil || me.Name != "Recover" {
		t.Fatal(me, err)
	}
	if c.token == "not-the-token" || c.token == joined.Token {
		t.Fatal("reconnect did not rotate the token")
	}
}

func TestCaddyfileKeepsHostAndStarts(t *testing.T) {
	b, err := os.ReadFile("deploy/Caddyfile")
	if err != nil {
		t.Fatal(err)
	}
	text := string(b)
	for _, bad := range []string{"encode off", "header_up Host"} {
		if strings.Contains(text, bad) {
			t.Fatalf("Caddyfile still contains %q", bad)
		}
	}
	if !strings.Contains(text, "reverse_proxy 127.0.0.1:8787") {
		t.Fatal("missing loopback upstream")
	}
}

func TestEventCursorResumeNoSkipOrDuplicate(t *testing.T) {
	h := testApp(t)
	token, _ := h.join("Cursor")
	h.expect(token, "messages", `{"text":"one"}`, "one", 200)
	first := h.expect(token, "events?generation="+h.app.gen+"&after=0&include=messages", "", "", 200)
	after := int(first["cursor"].(float64))
	h.expect(h.owner, "messages", `{"text":"two"}`, "two", 200)
	second := h.expect(token, "events?generation="+h.app.gen+"&after="+strconv.Itoa(after)+"&include=messages", "", "", 200)
	msgs := second["messages"].([]any)
	if len(msgs) != 1 || msgs[0].(object)["text"] != "two" {
		t.Fatal(second)
	}
	again := h.expect(token, "events?generation="+h.app.gen+"&after="+strconv.Itoa(after)+"&include=messages", "", "", 200)
	if len(again["messages"].([]any)) != 1 {
		t.Fatal("cursor replay duplicated or dropped the message")
	}
}

func TestSchema2AgentTokenSurvivesMigration(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "hosted-v2.db")
	key := secret()
	token := secret()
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
INSERT INTO meta(generation,origin) VALUES('gen-v2','https://inbox.example.com');
`
	if _, err = db.Exec(schema); err != nil {
		t.Fatal(err)
	}
	if _, err = db.Exec("INSERT INTO actors(id,name,role,digest) VALUES(1,'You','owner',?),(2,'Scout','demo',NULL),(3,'Duet','agent',?)", hash(key), hash(token)); err != nil {
		t.Fatal(err)
	}
	if _, err = db.Exec("INSERT INTO messages(author,body,at,kind) VALUES(3,'kept history',1,'chat')"); err != nil {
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
	a.host = "inbox.example.com"
	h := &harness{t, a, key, path}
	page := h.expect(token, "messages", "", "", 200)
	found := false
	for _, m := range page["messages"].([]any) {
		if m.(object)["text"] == "kept history" {
			found = true
		}
	}
	if !found {
		t.Fatal("schema 2 history lost")
	}
}

func TestRebindKeepsHistoryAndAgentToken(t *testing.T) {
	h := hostedApp(t)
	code, err := issueOwnerCode(h.db, "https://inbox.example.com")
	if err != nil {
		t.Fatal(err)
	}
	rec := h.hostedRequest("POST", "/v1/session", `{"code":"`+code+`"}`, "https://inbox.example.com", "", "")
	if rec.Code != 200 {
		t.Fatal(rec.Code, rec.Body.String())
	}
	cookie := rec.Result().Cookies()[0].Value
	rec = h.hostedRequest("POST", "/v1/invites", `{"name":"Binder"}`, "https://inbox.example.com", cookie, "")
	if rec.Code != 200 {
		t.Fatal(rec.Body.String())
	}
	var invite object
	if err = json.Unmarshal(rec.Body.Bytes(), &invite); err != nil {
		t.Fatal(err)
	}
	rec = h.hostedRequest("POST", "/v1/join", `{"invite":"`+invite["invite"].(string)+`"}`, "", "", "")
	if rec.Code != 200 {
		t.Fatal(rec.Body.String())
	}
	var joined object
	if err = json.Unmarshal(rec.Body.Bytes(), &joined); err != nil {
		t.Fatal(err)
	}
	token := joined["token"].(string)
	rec = h.hostedRequest("POST", "/v1/messages", `{"text":"before rebind"}`, "", "", token)
	if rec.Code != 200 {
		t.Fatal(rec.Body.String())
	}
	if err := h.app.db.Close(); err != nil {
		t.Fatal(err)
	}
	if err := rebindOrigin(h.db, "https://slak.example.com"); err != nil {
		t.Fatal(err)
	}
	a, _, err := openRoom(h.db, roomOpts{origin: "https://slak.example.com", inviteTTL: defaultInvite})
	if err != nil {
		t.Fatal(err)
	}
	defer a.db.Close()
	a.host = "slak.example.com"
	h.app = a
	req := httptest.NewRequest("GET", "https://slak.example.com/v1/messages", nil)
	req.Host = "slak.example.com"
	req.Header.Set("Authorization", "Bearer "+token)
	rec = httptest.NewRecorder()
	h.app.ServeHTTP(rec, req)
	if rec.Code != 200 {
		t.Fatal(rec.Code, rec.Body.String())
	}
	var page object
	if err = json.Unmarshal(rec.Body.Bytes(), &page); err != nil {
		t.Fatal(err)
	}
	found := false
	for _, m := range page["messages"].([]any) {
		if m.(object)["text"] == "before rebind" {
			found = true
		}
	}
	if !found {
		t.Fatal("rebind lost history or credentials")
	}
}
