package main

import (
	"bytes"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestTaskCLIRequiresExplicitVersion(t *testing.T) {
	var pending pendingSend
	c := adapter{http: &http.Client{Transport: chatTransport(func(*http.Request) (*http.Response, error) {
		t.Fatal("invalid command reached the server")
		return nil, nil
	})}}
	for _, line := range []string{
		"/tasks unknown", "/task", "/task 0", "/task 2 extra",
		"/claim 1", "/claim 2 0", "/claim -2 1", "/claim 1 2 3", "/claim 1 9223372036854775808",
		"/result 1 1 text", "/block 1 2 0 text", "/result 1 1 3  ", "/block 1 0 1 text",
	} {
		cmd, arg, _ := strings.Cut(line, " ")
		if err := c.taskCommand(io.Discard, &pending, cmd, arg); err == nil || pending.body != nil {
			t.Fatalf("accepted incomplete command %q", line)
		}
	}
}

func TestTaskCLIWorkflow(t *testing.T) {
	h := testApp(t)
	token, id := h.join("Reader")
	h.assign(id)
	attempts := 0
	var key string
	transport := chatTransport(func(r *http.Request) (*http.Response, error) {
		rec := httptest.NewRecorder()
		h.app.ServeHTTP(rec, r)
		if r.URL.Path == "/v1/tasks/1/result" && rec.Code == 200 {
			attempts++
			if attempts == 1 {
				// The write committed, but this response lacks a receipt.
				key = r.Header.Get("Idempotency-Key")
				rec.Body.Reset()
				rec.Body.WriteString("{}")
			} else if key == "" || r.Header.Get("Idempotency-Key") != key {
				t.Fatal("result retry changed its key")
			}
		}
		return rec.Result(), nil
	})
	c := adapter{base: "http://" + h.app.host, token: token, http: &http.Client{Transport: transport}}
	var p pendingSend
	var out bytes.Buffer
	run := func(line string, want ...string) {
		t.Helper()
		cmd, arg, _ := strings.Cut(line, " ")
		out.Reset()
		if err := c.taskCommand(&out, &p, cmd, arg); err != nil {
			t.Fatalf("%s: %v", cmd, err)
		}
		for _, fragment := range want {
			if !strings.Contains(out.String(), fragment) {
				t.Fatalf("%s missing %q", cmd, fragment)
			}
		}
	}
	run("/tasks", "My tasks · open", "Task #1 · queued · v1 · #general · /thread 1", "source #2", "Reader", "/claim 1 1")
	run("/task 1", "Brief \"Review\"", "Evidence \"A\"")
	run("/claim 1 1", "claimed · v1 · lease 1 · expires", "/result 1 1 1", "/block 1 1 1")
	run("/tasks claimed", "lease 1")
	run("/block 1 1 1 Need more detail", "blocked · v1")
	h.expect(h.owner, "tasks/1/revise", "{\"revision\":1,\"evidence\":\"B\"}", "revise-b", 200)
	if err := c.taskCommand(&out, &p, "/claim", "1 1"); err == nil || !strings.Contains(err.Error(), "HTTP 409: stale_revision") || p.body != nil {
		t.Fatal("stale revision did not stop the claim")
	}
	run("/claim 1 2", "lease 2")
	if err := c.taskCommand(&out, &p, "/result", "1 2 1 Wrong lease"); err == nil || !strings.Contains(err.Error(), "lease_invalid") || p.body != nil {
		t.Fatal("wrong lease did not stop the result")
	}
	if err := c.taskCommand(&out, &p, "/result", "1 2 2 Reviewed  carefully"); err == nil || p.path != "tasks/1/result" {
		t.Fatal("lost the unconfirmed result")
	}
	if err := p.submit(&c, object{"text": "Another write"}); err == nil {
		t.Fatal("replaced the pending result")
	}
	run("/tasks review", "Reviewed  carefully")
	h.expect(h.owner, "tasks/1/revise", "{\"revision\":2,\"evidence\":\"C\"}", "revise-c", 200)
	out.Reset()
	if err := p.write(&c, &out, "", nil); err != nil || p.body != nil || attempts != 2 || !strings.Contains(out.String(), "Receipt · Task #1 · review · v2 · check /task 1") {
		t.Fatal("retry did not identify the historical receipt")
	}
	run("/task 1", "queued · v3", "Evidence \"C\"", "/claim 1 3")
	var count int
	if err := h.app.db.QueryRow("SELECT count(*) FROM messages WHERE kind='result'").Scan(&count); err != nil || count != 1 {
		t.Fatal("result recorded more than once")
	}
}
