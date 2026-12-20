package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"testing"
)

func TestRoomReadReplyAndReplay(t *testing.T) {
	h := testApp(t)
	agent, _ := h.join("Reader")
	h.expect(agent, "messages", `{"text":"An old thread"}`, "old", 200)
	for i := 0; i < 63; i++ {
		h.expect(h.owner, "messages", fmt.Sprintf(`{"text":"Post %d"}`, i), secret(), 200)
	}
	page := h.expect(agent, "messages", "", "", 200)
	if page["more"] != true || len(page["messages"].([]any)) != 60 || page["messages"].([]any)[0].(object)["id"] != float64(5) {
		t.Fatal("unbounded or misordered page")
	}
	h.expect(agent, "messages?limit=61", "", "", 400)
	h.expect(agent, "messages?before=-1", "", "", 400)
	h.expect(h.owner, "messages", `{"text":"New reply","parent":1}`, "one-reply", 200)
	h.expect(h.owner, "messages", `{"text":"New reply","parent":1}`, "one-reply", 200)
	h.expect(agent, "messages", `{"text":"Saw this","parent":1}`, "answer", 200)
	old := h.expect(agent, "messages?before=5", "", "", 200)
	if old["more"] != false || len(old["messages"].([]any)) != 4 || old["messages"].([]any)[0].(object)["reply_count"] != float64(2) {
		t.Fatal("unstable page boundary")
	}
	list := h.expect(h.owner, "threads?limit=1", "", "", 200)
	if list["threads"].([]any)[0].(object)["preview"] != "Saw this" {
		t.Fatal("old thread not discoverable")
	}
	th := h.expect(h.owner, "threads/1?limit=1&before=66", "", "", 200)
	if th["messages"].([]any)[0].(object)["text"] != "New reply" {
		t.Fatal("missing older reply")
	}
	delta := h.expect(agent, fmt.Sprintf("events?generation=%s&after=%.0f&include=messages", h.app.gen, page["cursor"]), "", "", 200)
	msgs := delta["messages"].([]any)
	if len(msgs) != 2 || msgs[0].(object)["parent"] != float64(1) || msgs[1].(object)["name"] != "Reader" {
		t.Fatal("missing or duplicated chat event")
	}
	s := h.expect(h.owner, "state?room=1&thread=1&threads_before=0", "", "", 200)
	if _, extra := s["messages"]; extra || len(s["tasks"].([]any)) != 0 || len(s["detail"].(object)["messages"].([]any)) != 2 {
		t.Fatal("chat required tasks or full history")
	}
}

func TestEligibleWorkAndNumericPaging(t *testing.T) {
	h := testApp(t)
	agent, id := h.join("Worker")
	h.assign(id)
	h.expect(h.owner, "tasks", fmt.Sprintf(`{"message":1,"agent":%d,"brief":"Second","evidence":"B"}`, id), "another", 200)
	claim := h.expect(agent, "tasks/1/claim", `{"revision":1}`, "claim", 200)
	for i := 0; i < 2; i++ {
		d := h.expect(agent, fmt.Sprintf("work?limit=1&after_task=%d", i), "", "", 200)
		if d["tasks"].([]any)[0].(object)["id"] != float64(i+1) || d["more"] != (i == 0) {
			t.Fatal("nonmonotonic work cursor")
		}
	}
	d := h.expect(agent, "work?limit=1&eligible=1", "", "", 200)
	if d["next_expiry"] != claim["expiry"] || d["tasks"].([]any)[0].(object)["id"] != float64(2) {
		t.Fatal("active claim obscures eligible work")
	}
	if _, err := h.app.db.Exec("UPDATE tasks SET expiry=1 WHERE id=1"); err != nil {
		t.Fatal(err)
	}
	d = h.expect(agent, "work?limit=1&eligible=1", "", "", 200)
	if d["next_expiry"] != float64(0) || d["tasks"].([]any)[0].(object)["id"] != float64(1) {
		t.Fatal("expired claim not reclaimed")
	}
}

func TestWorkspaceLockAndRestore(t *testing.T) {
	h := testApp(t)
	prev, gen := h.owner, h.app.gen
	snapshot, dest := h.db+".snapshot", h.db+".restored"
	token, id := h.join("Former reviewer")
	h.assign(id)
	h.expect(token, "tasks/1/claim", `{"revision":1}`, "claim", 200)
	inv := h.expect(prev, "invites", `{"name":"Pending"}`, "new", 200)["invite"]
	if _, _, e := openDB(h.db, false); e == nil {
		t.Fatal("second writer opened workspace")
	}
	if e := backupTo(h.db, snapshot); e == nil {
		t.Fatal("backup of active workspace allowed")
	}
	if e := h.app.db.Close(); e != nil {
		t.Fatal(e)
	}
	if e := backupTo(h.db, snapshot); e != nil {
		t.Fatal(e)
	}
	if e := restoreTo(snapshot, h.db); e == nil {
		t.Fatal("restored over original")
	}
	if e := restoreTo(snapshot, dest); e != nil {
		t.Fatal(e)
	}
	a, owner, e := openDB(dest, false)
	if e != nil {
		t.Fatal(e)
	}
	a.host = h.app.host
	h.app, h.owner = a, owner
	if owner == prev || a.gen == gen {
		t.Fatal("restore reused owner or generation")
	}
	h.expect(owner, "events?after=0&generation="+gen, "", "", 409)
	h.expect(prev, "messages", "", "", 401)
	h.expect(token, "tasks/1/result", `{"revision":1,"lease":1,"text":"Old"}`, "late", 401)
	h.expect("", "join", fmt.Sprintf(`{"invite":%q}`, inv), "", 403)
	s := h.expect(owner, "state", "", "", 200)
	if len(s["messages"].([]any)) != 2 || s["tasks"].([]any)[0].(object)["state"] != "blocked" {
		t.Fatal("restore lost history or resumed work automatically")
	}
	_, fresh := h.join("New reviewer")
	h.expect(owner, "tasks/1/revise", fmt.Sprintf(`{"revision":1,"evidence":"new","agent":%d}`, fresh), "new", 200)
}

func TestCheckpointContainsOnlyCursorAndGeneration(t *testing.T) {
	path := filepath.Join(t.TempDir(), "reviewer.cursor")
	for _, n := range []int64{3, 44} {
		p := checkpoint{"test", n}
		if e := p.save(path); e != nil {
			t.Fatal(e)
		}
		raw, e := os.ReadFile(path)
		var got object
		if e != nil || !privateFile(path) || json.Unmarshal(raw, &got) != nil || len(got) != 2 || got["cursor"] != float64(n) || got["generation"] != "test" {
			t.Fatal("invalid cursor sidecar")
		}
	}
}

func TestIncompleteWorkspaceDoesNotStart(t *testing.T) {
	h := testApp(t)
	if _, err := h.app.db.Exec("DROP TABLE receipts"); err != nil {
		t.Fatal(err)
	}
	if ready(h.app.db.DB) {
		t.Fatal("partial schema passed readiness check")
	}
	if err := h.app.db.Close(); err != nil {
		t.Fatal(err)
	}
	if _, _, e := openDB(h.db, false); e == nil {
		t.Fatal("opened incomplete schema")
	}
}
