package main

import (
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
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
	c := adapter{base: "http://" + h.app.host, token: token, http: &http.Client{Transport: transport}}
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
