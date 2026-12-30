package main

import (
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

type harness struct {
	t         *testing.T
	app       *app
	owner, db string
}

func testApp(t *testing.T) *harness {
	t.Helper()
	db := filepath.Join(t.TempDir(), "state with spaces.db")
	a, key, e := openDB(db, true)
	if e != nil {
		t.Fatal(e)
	}
	a.host = "127.0.0.1:8787"
	h := &harness{t, a, key, db}
	t.Cleanup(func() { h.app.db.Close() })
	return h
}
func (h *harness) request(token, path, body, key string) (object, int) {
	method := "GET"
	if body != "" {
		method = "POST"
	}
	scheme := "http"
	if h.app.hosted() {
		scheme = "https"
	}
	req := httptest.NewRequest(method, scheme+"://"+h.app.host+"/v1/"+path, strings.NewReader(body))
	req.Host = h.app.host
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Idempotency-Key", key)
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	if h.app.hosted() && body != "" {
		req.Header.Set("Origin", h.app.origin)
	}
	rec := httptest.NewRecorder()
	h.app.ServeHTTP(rec, req)
	var result object
	if e := json.Unmarshal(rec.Body.Bytes(), &result); e != nil {
		h.t.Errorf("%s: %v", path, e)
	}
	return result, rec.Code
}
func (h *harness) expect(token, path, body, key string, want int) object {
	h.t.Helper()
	r, status := h.request(token, path, body, key)
	if status != want {
		h.t.Fatalf("%s: got %d (%v), expected %d", path, status, r["error"], want)
	}
	return r
}
func (h *harness) join(name string) (string, int) {
	code := h.expect(h.owner, "invites", fmt.Sprintf(`{"name":%q}`, name), secret(), 200)["invite"].(string)
	payload := fmt.Sprintf(`{"invite":%q}`, code)
	r := h.expect("", "join", payload, "", 200)
	h.expect("", "join", payload, "", 403)
	return r["token"].(string), int(r["id"].(float64))
}
func (h *harness) assign(agent int) {
	h.t.Helper()
	h.expect(h.owner, "messages", `{"text":"Room root"}`, "root", 200)
	h.expect(h.owner, "messages", `{"text":"Source reply","parent":1}`, "reply", 200)
	h.expect(h.owner, "tasks", fmt.Sprintf(`{"message":2,"agent":%d,"brief":"Review","evidence":"A"}`, agent), "assign", 200)
}
func TestHandoffAndDurableReplay(t *testing.T) {
	h := testApp(t)
	token, id := h.join("Reviewer")
	h.assign(id)
	claim := h.expect(token, "tasks/1/claim", `{"revision":1}`, "claimA", 200)
	if claim["lease"] != float64(1) {
		t.Fatal("wrong lease")
	}
	h.expect(h.owner, "tasks/1/revise", `{"revision":1,"evidence":"B"}`, "B", 200)
	h.expect(token, "tasks/1/result", `{"revision":1,"lease":1,"text":"OLD"}`, "old", 409)
	h.expect(token, "tasks/1/claim", `{"revision":2}`, "claimB", 200)
	payload := `{"revision":2,"lease":2,"text":"B: OK"}`
	stored := h.expect(token, "tasks/1/result", payload, "current", 200)
	h.app.db.Close()
	a, key, e := openDB(h.db, false)
	if e != nil {
		t.Fatal(e)
	}
	a.host = h.app.host
	h.app = a
	if key != h.owner {
		t.Fatal("restart changed key")
	}
	replay := h.expect(token, "tasks/1/result", payload, "current", 200)
	if replay["result"] != stored["result"] {
		t.Fatal("replay lost the receipt")
	}
	h.expect(token, "tasks/1/result", payload, "duplicate", 409)
	h.expect(token, "tasks/1/result", `{"text":"other"}`, "current", 409)
	h.expect(token, "tasks/1/accept", `{"revision":2}`, "accept", 403)
	h.expect(h.owner, "tasks/1/accept", `{"revision":1}`, "stale", 409)
	h.expect(h.owner, "tasks/1/accept", `{"revision":2}`, "accept", 200)
	h.expect(h.owner, "tasks/1/accept", `{"revision":2}`, "acceptAgain", 409)
	h.expect(h.owner, "tasks/1/revise", `{"revision":2,"evidence":"C"}`, "late", 409)
	s := h.expect(h.owner, "state", "", "", 200)
	if len(s["decisions"].([]any)) != 1 || len(s["revisions"].([]any)) != 2 {
		t.Fatal("invalid history")
	}
	msgs := s["messages"].([]any)
	if len(msgs) != 4 || msgs[3].(object)["parent"] != float64(1) || msgs[3].(object)["text"] != "B: OK" {
		t.Fatal("not exactly one B result on original thread")
	}
}
func TestAtomicClaimRaceAndExpiry(t *testing.T) {
	h := testApp(t)
	token, id := h.join("Reviewer")
	h.assign(id)
	var wg sync.WaitGroup
	ch := make(chan int, 8)
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, code := h.request(token, "tasks/1/claim", `{"revision":1}`, secret())
			ch <- code
		}()
	}
	wg.Wait()
	close(ch)
	won := 0
	for code := range ch {
		if code == 200 {
			won++
		} else if code != 409 {
			t.Fatalf("unexpected %d", code)
		}
	}
	if won != 1 {
		t.Fatalf("%d claims won", won)
	}
	if _, e := h.app.db.Exec("UPDATE tasks SET expiry=0"); e != nil {
		t.Fatal(e)
	}
	h.expect(token, "tasks/1/result", `{"revision":1,"lease":1,"text":"too late"}`, "old", 409)
	h.expect(token, "tasks/1/claim", `{"revision":1}`, "takeover", 200)
	h.expect(token, "tasks/1/result", `{"revision":1,"lease":1,"text":"late"}`, "late", 409)
	h.expect(token, "tasks/1/block", `{"revision":1,"lease":2,"text":"need new evidence"}`, "block", 200)
	h.expect(token, "tasks/1/claim", `{"revision":1}`, "blocked", 409)
}
func TestRevocationInterruptsWaitAndReassignment(t *testing.T) {
	h := testApp(t)
	token, id := h.join("Reviewer")
	second, newID := h.join("Backup")
	h.assign(id)
	h.expect(second, "tasks/1/claim", `{"revision":1}`, "wrong", 403)
	h.expect(token, "tasks/1/claim", `{"revision":1}`, "claim", 200)
	s := h.expect(token, "state", "", "", 200)
	events := fmt.Sprintf("events?generation=%s&after=%.0f&wait=10", s["generation"], s["cursor"])
	done := make(chan int, 1)
	go func() { _, status := h.request(token, events, "", ""); done <- status }()
	time.Sleep(20 * time.Millisecond)
	h.expect(h.owner, fmt.Sprintf("agents/%d/revoke", id), "{}", "remove", 200)
	select {
	case code := <-done:
		if code != 401 {
			t.Fatalf("revoked waiter returned %d", code)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("revocation did not wake waiter")
	}
	h.expect(token, "tasks/1/claim", `{"revision":1}`, "claim", 401)
	h.expect(h.owner, "tasks/1/revise", fmt.Sprintf(`{"revision":1,"evidence":"B","agent":%d}`, newID), "new", 200)
	h.expect(second, "tasks/1/claim", `{"revision":2}`, "newClaim", 200)
}
func TestReplayWindowAndCursor(t *testing.T) {
	h := testApp(t)
	for i := 0; i < 103; i++ {
		h.expect(h.owner, "messages", `{"text":"sample"}`, secret(), 200)
	}
	h.expect(h.owner, "events?generation=wrong&after=0", "", "", 409)
	page := h.expect(h.owner, "events?generation="+h.app.gen+"&after=0", "", "", 200)
	if len(page["events"].([]any)) != 100 || page["cursor"] != float64(100) {
		t.Fatal("incorrect first page")
	}
	page = h.expect(h.owner, "events?generation="+h.app.gen+"&after=100", "", "", 200)
	if len(page["events"].([]any)) != 3 || page["cursor"] != float64(103) {
		t.Fatal("incorrect second page")
	}
	h.expect(h.owner, "events?generation="+h.app.gen+"&after=104", "", "", 409)
}
func TestRestoreGuardAndSecretHandling(t *testing.T) {
	h := testApp(t)
	if _, _, err := openDB(h.db, true); err == nil {
		t.Fatal("reinitialized existing database")
	}
	if _, _, err := openDB(h.db+".missing", false); err == nil {
		t.Fatal("created missing database")
	}
	invite := h.expect(h.owner, "invites", `{"name":"Scout 2"}`, "invite", 200)["invite"].(string)
	h.expect(h.owner, "invites", `{"name":"Scout 2"}`, "invite", 409)
	raw, _ := json.Marshal(h.expect(h.owner, "state", "", "", 200))
	for _, s := range []string{h.owner, invite} {
		if strings.Contains(string(raw), s) {
			t.Fatal("state leaks a secret")
		}
	}
	var body string
	if e := h.app.db.QueryRow("SELECT response FROM receipts WHERE key='invite'").Scan(&body); e != nil || body != "" {
		t.Fatal("invite stored in receipt")
	}
	if _, e := h.app.db.Exec("UPDATE invites SET expiry=0"); e != nil {
		t.Fatal(e)
	}
	h.expect("", "join", fmt.Sprintf(`{"invite":%q}`, invite), "", 403)
	if e := os.Chmod(h.db+".owner", 0644); e != nil {
		t.Fatal(e)
	}
	if _, _, err := openDB(h.db, false); err == nil {
		t.Fatal("accepted public credential file")
	}
}
func TestOriginAndInput(t *testing.T) {
	h := testApp(t)
	h.expect("", "state", "", "", 401)
	h.expect(h.owner, "messages", `{"text":"a"}`, "", 400)
	h.expect(h.owner, "messages", `{"text":" "}`, "blank", 400)
	h.expect(h.owner, "messages", `{"text":"orphan","parent":25}`, "unknown", 400)
	r := httptest.NewRequest("GET", "http://"+h.app.host+"/v1/state", nil)
	r.Header.Set("Authorization", "Bearer "+h.owner)
	r.Header.Set("Origin", "http://untrusted.invalid")
	rec := httptest.NewRecorder()
	h.app.ServeHTTP(rec, r)
	if rec.Code != 403 {
		t.Fatal("accepted different origin")
	}
	for _, s := range []string{"http://192.0.2.1:8000", "http://localhost:8000", "http://user@127.0.0.1:8888", "https://example.org/path"} {
		if agentURL(s) {
			t.Fatal("invalid adapter address accepted")
		}
	}
	if !agentURL("https://inbox.example.com") || !agentURL("http://127.0.0.1:8787") {
		t.Fatal("valid adapter address rejected")
	}
}
func TestGuidedStory(t *testing.T) {
	h := testApp(t)
	h.expect(h.owner, "demo", `{"step":"start"}`, "start", 200)
	h.expect(h.owner, "tasks/1/revise", `{"revision":1,"evidence":"wrong"}`, "bad", 409)
	h.expect(h.owner, "demo", `{"step":"revise","task":1}`, "replace", 200)
	h.expect(h.owner, "demo", `{"step":"reconnect","task":1}`, "resume", 200)
	h.expect(h.owner, "demo", `{"step":"reconnect","task":1}`, "again", 409)
	h.expect(h.owner, "tasks/1/accept", `{"revision":2}`, "accept", 200)
	s := h.expect(h.owner, "state", "", "", 200)
	if s["tasks"].([]any)[0].(object)["stale_rejected"] != float64(1) {
		t.Fatal("missing rejected event")
	}
	if len(s["messages"].([]any)) != 3 {
		t.Fatal("expected original, revision and one result")
	}
	h.expect(h.owner, "demo", `{"step":"start"}`, "next", 200)
}
func TestThinAgentSnapshot(t *testing.T) {
	h := testApp(t)
	token, id := h.join("Reviewer")
	other, _ := h.join("Other")
	h.assign(id)
	for _, tc := range []struct {
		k string
		n int
	}{{token, 1}, {other, 0}} {
		r := h.expect(tc.k, "work", "", "", 200)
		if _, ok := r["messages"]; ok || len(r["tasks"].([]any)) != tc.n {
			t.Fatal("wrong work projection")
		}
	}
	h.expect(token, "tasks/1/claim", `{"revision":1}`, "claim", 200)
	h.expect(token, "tasks/1/result", `{"revision":1,"lease":1,"text":"done"}`, "result", 200)
	if len(h.expect(token, "work", "", "", 200)["tasks"].([]any)) != 0 {
		t.Fatal("completed work still in queue")
	}
}
