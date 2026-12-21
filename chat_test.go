package main

import (
	"bytes"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
)

type chatTransport func(*http.Request) (*http.Response, error)

func (f chatTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	return f(r)
}

// Use the real HTTP handler with a disposable database. The first send
// commits but all three automatic attempts lose their responses.
func TestChatRetryAndResume(t *testing.T) {
	h := testApp(t)
	token, _ := h.join("Reader")
	attempts, snapshots := 0, 0
	var firstKey, firstBody string
	transport := chatTransport(func(r *http.Request) (*http.Response, error) {
		if r.Method == "POST" {
			attempts++
			key := r.Header.Get("Idempotency-Key")
			copyBody, err := r.GetBody()
			if err != nil {
				t.Fatal(err)
			}
			b, err := io.ReadAll(copyBody)
			copyBody.Close()
			if err != nil {
				t.Fatal(err)
			}
			if attempts == 1 {
				firstKey, firstBody = key, string(b)
			}
			if key == "" || key != firstKey || string(b) != firstBody {
				t.Fatal("changed message request on retry")
			}
		} else {
			snapshots++
		}
		rec := httptest.NewRecorder()
		h.app.ServeHTTP(rec, r)
		if rec.Code != 200 {
			t.Fatalf("unexpected status %d", rec.Code)
		}
		if r.Method == "POST" && attempts <= 3 {
			return nil, io.ErrUnexpectedEOF
		}
		return rec.Result(), nil
	})
	c := adapter{channel: "general", base: "http://" + h.app.host, token: token, http: &http.Client{Transport: transport}}
	pending := pendingSend{}
	if err := pending.submit(&c, object{"text": "First post"}); err == nil || attempts != 3 || pending.body == nil {
		t.Fatal("lost the unresolved send")
	}
	if err := pending.submit(&c, object{"text": "Other post"}); err == nil || attempts != 3 {
		t.Fatal("replaced the unresolved send")
	}
	if err := pending.submit(&c, nil); err != nil || pending.body != nil || attempts != 4 {
		t.Fatal("manual retry failed")
	}
	if err := pending.submit(&c, nil); err == nil || attempts != 4 {
		t.Fatal("nothing left to retry")
	}
	state := h.expect(token, "messages", "", "", 200)
	if len(state["messages"].([]any)) != 1 {
		t.Fatal("duplicate posts")
	}
	h.expect(h.owner, "messages", `{"text":"Earlier reply","parent":1}`, "first-reply", 200)
	path := filepath.Join(t.TempDir(), "reader.cursor")
	p, err := c.resume(path)
	if err != nil || snapshots != 1 || p.Cursor != int64(state["cursor"].(float64))+1 {
		t.Fatal("initial roots and previews must share one snapshot")
	}
	h.expect(h.owner, "messages", `{"text":"Later reply","parent":1}`, "next-reply", 200)
	got, err := c.resume(path)
	if err != nil || got != p {
		t.Fatal("reconnect skipped a later reply")
	}
}

func TestLeaseWait(t *testing.T) {
	for expiry, want := range map[int64]int64{0: 20, 101: 1, 125: 20, 100: 0, 99: 0} {
		if got := leaseWait(100, expiry); got != want {
			t.Fatalf("expiry %d got %d seconds, want %d", expiry, got, want)
		}
	}
}

func TestChatBatchOrder(t *testing.T) {
	b := response{
		Events: []chatEvent{
			{ID: 1, Kind: "message", Message: 2},
			{ID: 2, Kind: "assigned", Message: 2},
			{ID: 3, Kind: "message", Message: 3},
			{ID: 4, Kind: "revise", Message: 4},
			{ID: 5, Kind: "accept", Message: 4},
		},
		Messages: []lineMessage{
			{ID: 2, Channel: "general", Text: "First post"},
			{ID: 3, Channel: "launch", Text: "Directed reply"},
			{ID: 4, Channel: "launch", Text: "Revised task"},
		},
		Inbox: []chatNotice{
			{ID: 4, Kind: "assigned", Task: 7, Channel: "launch", Root: 9, Text: "Check scope"},
			{ID: 3, Kind: "mention", Channel: "launch", Root: 9, Message: 3, Text: "Directed reply"},
			{ID: 2, Kind: "assigned", Channel: "general", Root: 2, Task: 6, Text: "Review"},
		},
	}
	var out bytes.Buffer
	if err := writeBatch(&out, b); err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(out.String()), "\n")
	if len(lines) != 4 {
		t.Fatalf("expected exactly four display lines, got %d", len(lines))
	}
	for i, want := range []string{"#general · #2", "assigned task #6 · /thread 2", "#launch · mention #3 · /thread 9", "assigned task #7 · /thread 9"} {
		if !strings.Contains(lines[i], want) {
			t.Fatalf("incorrect notification at position %d", i)
		}
	}
	if err := writeBatch(io.Discard, response{}); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(lines[3], "Check scope · Revised task") {
		t.Fatal("assignment hid the revision evidence")
	}
	if err := writeBatch(closedOutput{}, b); err == nil {
		t.Fatal("lost output must not be checkpointed")
	}
	b.Messages = b.Messages[:2]
	if err := writeBatch(io.Discard, b); err == nil {
		t.Fatal("incomplete batch must not be checkpointed")
	}
}

type closedOutput struct{}

func (closedOutput) Write([]byte) (int, error) { return 0, io.ErrClosedPipe }
