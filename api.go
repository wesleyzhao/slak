package main

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
	"unicode"
)

type input struct {
	Text, Name, Invite, Brief, Evidence, Step, Reconnect string
	Parent, Message, Agent, Revision, Lease, Task, TTL   int64
}

type problem struct {
	status int
	code   string
}

func require(ok bool, status int, code string) {
	if !ok {
		panic(problem{status, code})
	}
}
func check(err error) {
	if err != nil {
		panic(err)
	}
}
func failure(v any) (object, int) {
	if p, ok := v.(problem); ok {
		return object{"error": p.code}, p.status
	}
	log.Printf("database request failed (%T)", v)
	return object{"error": "internal_error"}, 500
}

// All business transitions run inside one transaction. Failures roll it back,
// including event/receipt writes. No request waits on a client with a tx open.
type ops struct {
	tx        *sql.Tx
	who       int64
	now       int64
	inviteTTL time.Duration
}

func (o *ops) exec(query string, args ...any) sql.Result {
	r, e := o.tx.Exec(query, args...)
	check(e)
	return r
}
func (o *ops) insert(query string, args ...any) int64 {
	id, e := o.exec(query, args...).LastInsertId()
	check(e)
	return id
}
func (o *ops) rows(query string, args ...any) []object {
	rows, e := o.tx.Query(query, args...)
	check(e)
	defer rows.Close()
	keys, e := rows.Columns()
	check(e)
	data := []object{}
	for rows.Next() {
		v := make([]any, len(keys))
		ptr := make([]any, len(keys))
		for i := range v {
			ptr[i] = &v[i]
		}
		check(rows.Scan(ptr...))
		item := object{}
		for i, k := range keys {
			item[k] = v[i]
		}
		data = append(data, item)
	}
	check(rows.Err())
	return data
}
func (o *ops) one(query string, args ...any) object {
	d := o.rows(query, args...)
	require(len(d) == 1, 404, "not_found")
	return d[0]
}
func (o *ops) auth(digest string) {
	e := o.tx.QueryRow("SELECT id FROM actors WHERE digest=? AND revoked=0", digest).Scan(&o.who)
	require(!errors.Is(e, sql.ErrNoRows), 401, "token_invalid")
	check(e)
}
func (o *ops) owner() { require(o.who == 1, 403, "owner_only") }
func (o *ops) event(kind string, task, msg, revision int64) {
	o.exec("INSERT INTO events(at,actor,kind,task,message,revision) VALUES(?,?,?,?,?,?)", o.now, o.who, kind, task, msg, revision)
}
func (a *app) snapshot(digest string, mode string, after int64, q url.Values) (out object, status int, wake <-chan struct{}) {
	a.mu.Lock()
	defer a.mu.Unlock()
	defer func() {
		if v := recover(); v != nil {
			out, status = failure(v)
		}
	}()
	tx, e := a.db.Begin()
	check(e)
	defer tx.Rollback()
	o := ops{tx: tx, now: time.Now().Unix()}
	o.auth(digest)
	last := o.one("SELECT coalesce(max(id),0) AS n FROM events")["n"].(int64)
	require(after <= last, 409, "resync_required")
	out = object{"me": o.who, "generation": a.gen, "cursor": last, "now": o.now}
	o.readPage(out, mode, after, q)
	return out, 200, a.wake
}
func number(s string) (int64, error) {
	if s == "" {
		return 0, nil
	}
	return strconv.ParseInt(s, 10, 64)
}
func (a *app) read(w http.ResponseWriter, r *http.Request, digest string) {
	q := r.URL.Query()
	full := r.URL.Path != "/v1/events"
	after, e := number(q.Get("after"))
	wait, f := number(q.Get("wait"))
	if e != nil || f != nil || after < 0 || wait < 0 || wait > 25 {
		fail(w, 400, "invalid_cursor_or_wait")
		return
	}
	if !full && q.Get("generation") != a.gen {
		fail(w, 409, "resync_required")
		return
	}
	out, status, wake := a.snapshot(digest, r.URL.Path, after, q)
	if status == 200 && !full && wait > 0 && len(out["events"].([]object)) == 0 {
		t := time.NewTimer(time.Duration(wait) * time.Second)
		defer t.Stop()
		select {
		case <-r.Context().Done():
			return
		case <-wake:
		case <-t.C:
		}
		out, status, _ = a.snapshot(digest, r.URL.Path, after, q)
	}
	answer(w, status, out)
}
func (a *app) write(digest, path, key, fp string, in input) (out object, status int) {
	a.mu.Lock()
	defer a.mu.Unlock()
	defer func() {
		if v := recover(); v != nil {
			out, status = failure(v)
		}
	}()
	tx, e := a.db.Begin()
	check(e)
	defer tx.Rollback()
	o := ops{tx: tx, now: time.Now().Unix(), inviteTTL: a.inviteTTL}
	if path == "/v1/join" {
		out = o.join(in.Invite)
	} else if path == "/v1/reconnect" {
		out = o.reconnect(in.Reconnect)
	} else {
		o.auth(digest)
		var saved, body string
		e = tx.QueryRow("SELECT fingerprint,response FROM receipts WHERE actor=? AND key=?", o.who, key).Scan(&saved, &body)
		if e == nil {
			require(saved == fp, 409, "key_reused")
			require(body != "", 409, "secret_already_issued")
			check(json.Unmarshal([]byte(body), &out))
			return out, 200
		}
		if !errors.Is(e, sql.ErrNoRows) {
			check(e)
		}
		out = o.mutate(path, in)
		if path != "/v1/invites" && path != "/v1/rotate" && !strings.HasSuffix(path, "/reinvite") {
			b, e := json.Marshal(out)
			check(e)
			body = string(b)
		}
		o.exec("INSERT INTO receipts VALUES(?,?,?,?)", o.who, key, fp, body)
	}
	check(tx.Commit())
	close(a.wake)
	a.wake = make(chan struct{})
	return out, 200
}
func clean(s string, n int) string {
	s = strings.TrimSpace(s)
	require(len(s) > 0 && len([]rune(s)) <= n, 400, "empty_or_too_long")
	for _, c := range s {
		require((!unicode.IsControl(c) || c == '\n' || c == '\t') && !unicode.Is(unicode.Cf, c), 400, "invalid_character")
	}
	return s
}
func (o *ops) mutate(path string, in input) object {
	switch path {
	case "/v1/invites":
		o.owner()
		name := clean(in.Name, 32)
		for _, ch := range name {
			require(ch >= 'a' && ch <= 'z' || ch >= 'A' && ch <= 'Z' || ch >= '0' && ch <= '9' || strings.ContainsRune("_- ", ch), 400, "invalid_name")
		}
		require(!strings.EqualFold(name, "system"), 400, "invalid_name")
		require(len(o.rows("SELECT 1 FROM actors WHERE name=?", name)) == 0, 409, "name_taken")
		return o.issueInvite(name, 0, in.TTL)
	case "/v1/rotate":
		require(o.who > 2, 403, "agent_only")
		return o.issueSecrets(o.who, false)
	case "/v1/messages":
		id := o.message(in.Parent, clean(in.Text, 3000), "chat", 0)
		o.event("message", 0, id, 0)
		return object{"id": id}
	case "/v1/tasks":
		o.owner()
		return o.assign(in, false)
	case "/v1/demo":
		o.owner()
		return o.demo(in)
	}
	p := strings.Split(path, "/")
	require(len(p) == 5 && p[1] == "v1", 404, "unknown_path")
	id, e := strconv.ParseInt(p[3], 10, 64)
	require(e == nil && id > 0, 404, "invalid_id")
	if p[2] == "agents" && p[4] == "revoke" {
		o.owner()
		require(id > 2, 403, "protected_identity")
		n, e := o.exec("UPDATE actors SET revoked=1,digest=NULL,reconnect_digest=NULL WHERE id=? AND revoked=0", id).RowsAffected()
		check(e)
		require(n == 1, 404, "not_found")
		o.exec("UPDATE tasks SET state='blocked', expiry=0 WHERE agent=? AND state IN ('queued','claimed')", id)
		o.exec("DELETE FROM invites WHERE actor=?", id)
		o.event("revoked", 0, 0, 0)
		return object{"id": id}
	}
	if p[2] == "agents" && p[4] == "reinvite" {
		o.owner()
		require(id > 2, 403, "protected_identity")
		row := o.one("SELECT name,revoked,role FROM actors WHERE id=?", id)
		require(row["role"] == "agent" && row["revoked"] == int64(0), 404, "not_found")
		return o.issueInvite(row["name"].(string), id, in.TTL)
	}
	require(p[2] == "tasks", 404, "unknown_path")
	if p[4] == "revise" {
		require(o.one("SELECT demo FROM tasks WHERE id=?", id)["demo"] == int64(0), 409, "use_demo_step")
	}
	return o.action(id, p[4], in)
}

func (o *ops) ttl(requested int64) int64 {
	sec := int64(o.inviteTTL.Seconds())
	if sec <= 0 {
		sec = int64(defaultInvite.Seconds())
	}
	if requested > 0 {
		sec = requested
	}
	require(sec >= int64(minInviteTTL.Seconds()) && sec <= int64(maxInviteTTL.Seconds()), 400, "invalid_ttl")
	return sec
}

func (o *ops) issueInvite(name string, actor int64, requested int64) object {
	ttl := o.ttl(requested)
	o.exec("DELETE FROM invites WHERE expiry<=? OR name=? COLLATE NOCASE", o.now, name)
	invite := secret()
	if actor == 0 {
		o.exec("INSERT INTO invites(digest,name,expiry,actor) VALUES(?,?,?,NULL)", hash(invite), name, o.now+ttl)
	} else {
		o.exec("INSERT INTO invites(digest,name,expiry,actor) VALUES(?,?,?,?)", hash(invite), name, o.now+ttl, actor)
	}
	o.event("invited", 0, 0, 0)
	out := object{"name": name, "invite": invite, "expiry": o.now + ttl}
	if actor != 0 {
		out["id"] = actor
		out["reconnect"] = true
	}
	return out
}

func (o *ops) issueSecrets(id int64, created bool) object {
	token, reconnect := secret(), secret()
	n, e := o.exec("UPDATE actors SET digest=?,reconnect_digest=? WHERE id=? AND revoked=0 AND role='agent'", hash(token), hash(reconnect), id).RowsAffected()
	check(e)
	require(n == 1, 404, "not_found")
	var name string
	check(o.tx.QueryRow("SELECT name FROM actors WHERE id=?", id).Scan(&name))
	o.who = id
	if created {
		o.event("joined", 0, 0, 0)
	} else {
		o.event("reconnected", 0, 0, 0)
	}
	return object{"token": token, "reconnect": reconnect, "id": id, "name": name}
}

func (o *ops) join(invite string) object {
	require(invite != "", 403, "invalid_or_expired_invite")
	var name string
	var actor sql.NullInt64
	e := o.tx.QueryRow("SELECT name,actor FROM invites WHERE digest=? AND expiry>?", hash(invite), o.now).Scan(&name, &actor)
	require(!errors.Is(e, sql.ErrNoRows), 403, "invalid_or_expired_invite")
	check(e)
	o.exec("DELETE FROM invites WHERE digest=?", hash(invite))
	if actor.Valid && actor.Int64 > 2 {
		require(len(o.rows("SELECT 1 FROM actors WHERE id=? AND role='agent' AND revoked=0 AND name=?", actor.Int64, name)) == 1, 403, "invalid_or_expired_invite")
		return o.issueSecrets(actor.Int64, false)
	}
	require(len(o.rows("SELECT 1 FROM actors WHERE name=?", name)) == 0, 409, "name_taken")
	id := o.insert("INSERT INTO actors(name,role) VALUES(?,'agent')", name)
	return o.issueSecrets(id, true)
}

func (o *ops) reconnect(secretValue string) object {
	require(secretValue != "", 403, "invalid_reconnect")
	var id int64
	e := o.tx.QueryRow("SELECT id FROM actors WHERE reconnect_digest=? AND revoked=0 AND role='agent'", hash(secretValue)).Scan(&id)
	require(!errors.Is(e, sql.ErrNoRows), 401, "token_invalid")
	check(e)
	return o.issueSecrets(id, false)
}

func (o *ops) message(parent int64, body, kind string, task int64) int64 {
	if parent != 0 {
		require(len(o.rows("SELECT 1 FROM messages WHERE id=? AND parent IS NULL", parent)) == 1, 400, "parent_must_be_root")
	}
	return o.insert("INSERT INTO messages(author,parent,body,at,kind,task) VALUES(?,nullif(?,0),?,?,?,nullif(?,0))", o.who, parent, body, o.now, kind, task)
}
func (o *ops) assign(in input, demo bool) object {
	require(len(o.rows("SELECT 1 FROM messages WHERE id=?", in.Message)) == 1, 400, "missing_message")
	if !demo {
		o.agent(in.Agent)
	}
	id := o.insert("INSERT INTO tasks(message,agent,brief,evidence,state,demo) VALUES(?,?,?,?,'queued',?)", in.Message, in.Agent, clean(in.Brief, 240), clean(in.Evidence, 1000), demo)
	o.exec("INSERT INTO revisions(task,revision,agent,evidence) SELECT id,revision,agent,evidence FROM tasks WHERE id=?", id)
	o.event("assigned", id, in.Message, 1)
	return object{"id": id, "revision": int64(1), "state": "queued"}
}
func (o *ops) agent(id int64) {
	require(len(o.rows("SELECT 1 FROM actors WHERE id=? AND role='agent' AND revoked=0", id)) == 1, 400, "agent_not_available")
}
func (o *ops) action(id int64, kind string, in input) object {
	t := o.one("SELECT t.*,coalesce(m.parent,m.id) AS root FROM tasks t JOIN messages m ON m.id=t.message WHERE t.id=?", id)
	rev := t["revision"].(int64)
	lease := t["lease"].(int64)
	expiry := t["expiry"].(int64)
	state := t["state"].(string)
	require(rev == in.Revision, 409, "stale_revision")
	root := t["root"].(int64)
	msg := int64(0)
	res := object{"id": id}
	switch kind {
	case "claim":
		require(t["agent"] == o.who, 403, "not_assigned")
		require(state == "queued" || state == "claimed" && expiry <= o.now, 409, "claim_unavailable")
		lease++
		expiry = o.now + 300
		state = "claimed"
		o.exec("UPDATE tasks SET state=?,lease=?,expiry=? WHERE id=?", state, lease, expiry, id)
		res["lease"] = lease
		res["expiry"] = expiry
	case "block", "result":
		require(t["agent"] == o.who, 403, "not_assigned")
		require(state == "claimed" && in.Lease == lease && expiry > o.now, 409, "lease_invalid")
		msg = o.message(root, clean(in.Text, 3000), kind, id)
		state = "blocked"
		if kind == "result" {
			state = "review"
			o.exec("UPDATE revisions SET result=? WHERE task=? AND revision=?", msg, id, rev)
			res["result"] = msg
		}
		o.exec("UPDATE tasks SET state=?,expiry=0,result=CASE WHEN ?='review' THEN ? END WHERE id=?", state, state, msg, id)
	case "revise":
		o.owner()
		require(state != "accepted", 409, "already_accepted")
		agent := t["agent"].(int64)
		if in.Agent != 0 {
			require(t["demo"] == int64(0), 409, "demo_reviewer_only")
			agent = in.Agent
		}
		if t["demo"] == int64(0) {
			o.agent(agent)
		}
		rev++
		state = "queued"
		evidence := clean(in.Evidence, 1000)
		o.exec("UPDATE tasks SET state=?,evidence=?,revision=?,expiry=0,result=NULL,agent=? WHERE id=?", state, evidence, rev, agent, id)
		o.exec("INSERT INTO revisions(task,revision,agent,evidence) VALUES(?,?,?,?)", id, rev, agent, evidence)
		msg = o.message(root, fmt.Sprintf("Revision %d · %s", rev, evidence), "revision", id)
	case "accept":
		o.owner()
		require(state == "review", 409, "not_in_review")
		state = "accepted"
		msg = t["result"].(int64)
		o.exec("INSERT INTO decisions VALUES(?,?,?,?,?)", id, rev, msg, o.who, o.now)
		o.exec("UPDATE tasks SET state=? WHERE id=?", state, id)
	default:
		panic(problem{404, "unknown_action"})
	}
	o.event(kind, id, msg, rev)
	res["revision"] = rev
	res["state"] = state
	return res
}
