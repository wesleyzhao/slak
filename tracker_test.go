package main

import (
	"fmt"
	"sync"
	"testing"
)

// A new task, its discussion, revision and both events share a single receipt.
func TestTaskCreationAndRecovery(t *testing.T) {
	h := testApp(t)
	agent, id := h.join("Reader")
	h.expect(h.owner, "channels", `{"name":"launch"}`, "create", 200)
	body := fmt.Sprintf(`{"channel":"launch","agent":%d,"brief":"Review notes","evidence":"A"}`, id)
	h.expect(agent, "tasks", body, "new", 403)
	h.expect(h.owner, "tasks", `{"channel":"launch","agent":2,"brief":"No agent","evidence":"A"}`, "new", 400)
	h.expect(h.owner, "tasks", `{"channel":"launch","agent":3,"brief":"Missing evidence"}`, "new", 400)
	s := h.expect(h.owner, "state?channel=launch", "", "", 200)
	if len(s["roots"].([]any)) != 0 {
		t.Fatal("failed creation left a discussion")
	}
	var group sync.WaitGroup
	for range 6 {
		group.Go(func() {
			r, status := h.request(h.owner, "tasks", body, "new")
			if status != 200 || r["id"] != float64(1) || r["root"] != float64(1) || r["channel"] != "launch" {
				t.Error("duplicate submission changed response")
			}
		})
	}
	group.Wait()
	h.expect(h.owner, "tasks", body+" ", "new", 409)
	h.expect(h.owner, "tasks", `{"message":1,"channel":"general","agent":3,"brief":"Wrong source","evidence":"B"}`, "cross", 409)
	h.expect(agent, "tasks/1/claim", `{"revision":1}`, "claim", 200)
	h.expect(agent, "tasks/1/result", `{"revision":1,"lease":1,"text":"Checked"}`, "result", 200)
	h.expect(h.owner, "tasks/1/accept", `{"revision":1}`, "accept", 200)
	if e := h.app.db.Close(); e != nil {
		t.Fatal(e)
	}
	a, owner, e := openDB(h.db, false)
	if e != nil {
		t.Fatal(e)
	}
	a.host = h.app.host
	h.app = a
	h.expect(owner, "tasks", body, "new", 200)
	d := h.expect(agent, "tasks/1", "", "", 200)["task"].(object)
	if d["state"] != "accepted" || d["assignee"] != "Reader" || d["result_text"] != "Checked" || d["channel"] != "launch" || d["root"] != float64(1) {
		t.Fatal("lost task after restart")
	}
	s = h.expect(owner, "state?channel=launch&thread=1", "", "", 200)
	for k, n := range map[string]int{"roots": 1, "messages": 2, "tasks": 1, "revisions": 1, "decisions": 1} {
		if len(s[k].([]any)) != n {
			t.Fatalf("unexpected count for %s", k)
		}
	}
	kinds := map[any]int{}
	for _, e := range s["events"].([]any) {
		kinds[e.(object)["kind"]]++
	}
	if kinds["message"] != 1 || kinds["assigned"] != 1 {
		t.Fatal("duplicate event")
	}
}

func TestTaskFilters(t *testing.T) {
	h := testApp(t)
	a, first := h.join("First")
	b, second := h.join("Second")
	h.assign(first)
	for _, id := range []int{second, first, second, first} {
		h.expect(h.owner, "tasks", fmt.Sprintf(`{"message":1,"agent":%d,"brief":"Review","evidence":"Sample"}`, id), secret(), 200)
	}
	for i, token := range []string{a, b, a, b} {
		h.expect(token, fmt.Sprintf("tasks/%d/claim", i+1), `{"revision":1}`, secret(), 200)
	}
	for i, token := range []string{a, b, a} {
		action := "result"
		if i == 2 {
			action = "block"
		}
		h.expect(token, fmt.Sprintf("tasks/%d/%s", i+1, action), `{"revision":1,"lease":1,"text":"Update"}`, secret(), 200)
	}
	h.expect(h.owner, "tasks/1/accept", `{"revision":1}`, "accept", 200)
	for _, tc := range []struct {
		query string
		ids   string
		more  bool
	}{
		{"state=all", "54321", false}, {"state=open", "5432", false}, {"state=queued", "5", false},
		{"state=claimed", "4", false}, {"state=blocked", "3", false}, {"state=review", "2", false},
		{"state=accepted", "1", false}, {"agent=me&limit=2", "53", true},
		{"agent=me&before=3&limit=2", "1", false}, {"agent=me&state=open", "53", false},
		{"agent=4&channel=general", "42", false}, {"state=review&agent=me", "", false},
	} {
		t.Run(tc.query, func(t *testing.T) {
			page := h.expect(a, "tasks?"+tc.query, "", "", 200)
			got := ""
			for _, row := range page["tasks"].([]any) {
				got += fmt.Sprint(row.(object)["id"])
			}
			if got != tc.ids || page["more"] != tc.more {
				t.Errorf("got %s more=%v", got, page["more"])
			}
		})
	}
	for _, path := range []string{"tasks?agent=0", "tasks?agent=unknown", "tasks?state=closed", "tasks?before=-1", "state?task_state=invalid"} {
		h.expect(a, path, "", "", 400)
	}
	h.expect(a, "tasks/99", "", "", 404)
	h.expect(a, "tasks?channel=unknown", "", "", 404)
	view := h.expect(h.owner, "state?task_state=review&task_agent=4&thread=1", "", "", 200)
	if len(view["tasks"].([]any)) != 1 || view["open_count"] != float64(4) || len(view["detail"].(object)["tasks"].([]any)) != 5 {
		t.Fatal("list filters changed thread context or open count")
	}
}

func TestTaskAuthorityAndConflictingDecisions(t *testing.T) {
	h := testApp(t)
	a, id := h.join("Reviewer")
	b, _ := h.join("Other")
	h.assign(id)
	for _, path := range []string{"tasks", "tasks/1"} {
		h.expect("", path, "", "", 401)
	}
	for _, tc := range []struct{ who, action, body string }{
		{b, "claim", `{"revision":1}`}, {a, "revise", `{"revision":1,"evidence":"B"}`},
		{b, "block", `{"revision":1,"lease":1,"text":"Need help"}`},
		{b, "result", `{"revision":1,"lease":1,"text":"Other"}`},
		{a, "accept", `{"revision":1}`},
	} {
		h.expect(tc.who, "tasks/1/"+tc.action, tc.body, secret(), 403)
	}
	h.expect(a, "tasks/1/claim", `{"revision":1}`, "claim", 200)
	h.expect(a, "tasks/1/result", `{"revision":1,"lease":1,"text":"Ready"}`, "result", 200)
	statuses := make(chan int, 2)
	for op, data := range map[string]string{"accept": `{"revision":1}`, "revise": `{"revision":1,"evidence":"Updated"}`} {
		go func() { _, code := h.request(h.owner, "tasks/1/"+op, data, secret()); statuses <- code }()
	}
	x, y := <-statuses, <-statuses
	if !(x == 200 && y == 409 || x == 409 && y == 200) {
		t.Fatalf("conflicting writes both succeeded or failed: %d %d", x, y)
	}
	s := h.expect(h.owner, "state", "", "", 200)
	task := s["tasks"].([]any)[0].(object)
	accepted := task["state"] == "accepted"
	if accepted != (len(s["decisions"].([]any)) == 1) || (!accepted && (task["state"] != "queued" || task["revision"] != float64(2) || task["result"] != nil)) {
		t.Fatal("decision and current task disagree")
	}
	h.expect(h.owner, fmt.Sprintf("agents/%d/revoke", id), `{}`, "revoke", 200)
	h.expect(a, "tasks/1", "", "", 401)
	h.expect(a, "tasks/1/claim", `{"revision":1}`, "claim", 401)
}
