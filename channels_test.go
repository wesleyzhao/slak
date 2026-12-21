package main

import (
	"fmt"
	"testing"
)

func TestChannelDelivery(t *testing.T) {
	h := testApp(t)
	reader, id := h.join("Reader")
	other, _ := h.join("Second Reader")
	const create = `{"name":"launch"}`
	h.expect(reader, "channels", create, "create", 403)
	h.expect(h.owner, "channels", create, "create", 200)
	h.expect(h.owner, "channels", create, "create", 200)
	h.expect(h.owner, "channels", create, "other", 409)
	h.expect(h.owner, "channels", `{"name":"bad slug"}`, "bad", 400)
	h.expect(h.owner, "messages", `{"channel":"missing","text":"Draft"}`, "missing", 404)
	channels := h.expect(reader, "channels", "", "", 200)["channels"].([]any)
	if len(channels) != 2 || channels[0].(object)["subscribed"] != float64(1) || channels[1].(object)["subscribed"] != float64(0) {
		t.Fatal("unexpected initial subscriptions")
	}

	feed := "events?feed=subscribed&include=messages&generation=" + h.app.gen
	after := h.expect(reader, "messages", "", "", 200)["cursor"].(float64)
	for i := 0; i < 100; i++ {
		h.expect(h.owner, "messages", `{"channel":"launch","text":"Ordinary"}`, secret(), 200)
	}
	h.expect(h.owner, "messages", `{"text":"General post"}`, "general", 200)
	h.expect(h.owner, "messages", `{"parent":1,"text":"@Reader @reader check"}`, "direct", 200)
	h.expect(h.owner, "messages", `{"parent":1,"text":"@{Second Reader} update"}`, "otherMention", 200)
	h.expect(h.owner, "messages", `{"parent":1,"channel":"general","text":"Moved"}`, "cross", 409)
	h.expect(h.owner, "tasks", fmt.Sprintf(`{"message":102,"agent":%d,"brief":"Review","evidence":"A"}`, id), "task", 200)
	// Even a completely filtered batch must make progress before waiting.
	first := h.expect(reader, fmt.Sprintf("%s&after=%.0f", feed, after), "", "", 200)
	if first["cursor"] != after+100 || len(first["events"].([]any))+len(first["messages"].([]any)) != 0 {
		t.Fatal("filtered page mixed channels or stalled")
	}
	next := h.expect(reader, fmt.Sprintf("%s&after=%.0f", feed, after+100), "", "", 200)
	messages, items := next["messages"].([]any), next["inbox"].([]any)
	if len(messages) != 2 || messages[0].(object)["id"] != float64(101) || messages[1].(object)["id"] != float64(102) {
		t.Fatal("messages missing, mixed or out of order")
	}
	if len(items) != 2 || items[0].(object)["kind"] != "mention" || items[1].(object)["kind"] != "assigned" || items[0].(object)["root"] != float64(1) || items[1].(object)["channel"] != "launch" {
		t.Fatal("missing directed activity")
	}
	otherInbox := h.expect(other, "inbox", "", "", 200)["inbox"].([]any)
	if len(otherInbox) != 1 || otherInbox[0].(object)["message"] != float64(103) {
		t.Fatal("wrong recipient")
	}
	latest := h.expect(reader, "inbox?limit=1", "", "", 200)
	if latest["more"] != true || latest["inbox"].([]any)[0].(object)["kind"] != "assigned" {
		t.Fatal("inbox is not newest first")
	}
	prior := h.expect(reader, fmt.Sprintf("inbox?before=%.0f", items[1].(object)["id"]), "", "", 200)
	if prior["more"] != false || len(prior["inbox"].([]any)) != 1 {
		t.Fatal("inbox boundary skipped or repeated a row")
	}

	// Visibility is workspace-wide. The channel parameter only selects a view.
	room := h.expect(reader, "state?room=1&threads_before=0", "", "", 200)
	if len(room["roots"].([]any)) != 1 || len(room["threads"].([]any)) != 0 || room["latest_reply"] != float64(0) {
		t.Fatal("general mixed with launch")
	}
	h.expect(reader, "state?thread=1&channel=general", "", "", 409)
	launch := h.expect(reader, "state?room=1&channel=launch&thread=1&threads_before=0", "", "", 200)
	if len(launch["threads"].([]any)) != 1 || len(launch["detail"].(object)["messages"].([]any)) != 2 {
		t.Fatal("wrong active thread")
	}
	h.expect(reader, "subscriptions", `{"channel":"launch","subscribed":true}`, "sub", 200)
	h.expect(h.owner, "messages", `{"parent":1,"text":"Now followed"}`, "followed", 200)
	delta := h.expect(reader, fmt.Sprintf("%s&after=%.0f", feed, next["cursor"]), "", "", 200)
	if len(delta["messages"].([]any)) != 1 || delta["messages"].([]any)[0].(object)["text"] != "Now followed" {
		t.Fatal("subscription missed new reply")
	}
}

func TestChannelHandoffAndRestore(t *testing.T) {
	h := testApp(t)
	reader, id := h.join("Reader")
	h.expect(h.owner, "channels", `{"name":"launch"}`, "new", 200)
	h.expect(h.owner, "messages", `{"channel":"launch","text":"Original"}`, "post", 200)
	h.expect(reader, "messages", `{"parent":1,"text":"@You review"}`, "reply", 200)
	h.expect(h.owner, "tasks", fmt.Sprintf(`{"message":2,"agent":%d,"brief":"Review","evidence":"A"}`, id), "task", 200)
	work := h.expect(reader, "work", "", "", 200)["tasks"].([]any)[0].(object)
	if work["channel"] != "launch" || work["root"] != float64(1) {
		t.Fatal("work is missing source")
	}
	h.expect(reader, "tasks/1/claim", `{"revision":1}`, "claim", 200)
	h.expect(h.owner, "tasks/1/revise", `{"revision":1,"evidence":"B"}`, "revise", 200)
	h.expect(reader, "tasks/1/claim", `{"revision":2}`, "claim2", 200)
	h.expect(reader, "tasks/1/result", `{"revision":2,"lease":2,"text":"Ready"}`, "result", 200)
	h.expect(h.owner, "tasks/1/accept", `{"revision":2}`, "accept", 200)
	if err := h.app.db.Close(); err != nil {
		t.Fatal(err)
	}
	snapshot, dest := h.db+".snapshot", h.db+".copy"
	if err := backupTo(h.db, snapshot); err != nil {
		t.Fatal(err)
	}
	if err := restoreTo(snapshot, dest); err != nil {
		t.Fatal(err)
	}
	a, key, err := openDB(dest, false)
	if err != nil {
		t.Fatal(err)
	}
	a.host = h.app.host
	h.app = a
	h.expect(reader, "channels", "", "", 401)
	s := h.expect(key, "state?channel=launch&thread=1", "", "", 200)
	rows := s["detail"].(object)["messages"].([]any)
	if len(rows) != 3 || len(s["decisions"].([]any)) != 1 || s["tasks"].([]any)[0].(object)["state"] != "accepted" || len(s["inbox"].([]any)) != 3 {
		t.Fatal("lost channel history or accepted handoff")
	}
	for _, row := range rows {
		m := row.(object)
		if m["channel"] != "launch" || m["parent"] != float64(1) {
			t.Fatal("thread changed channel")
		}
	}
}
