package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func hostedApp(t *testing.T) *harness {
	t.Helper()
	db := filepath.Join(t.TempDir(), "hosted.db")
	a, key, err := openRoom(db, roomOpts{init: true, origin: "https://inbox.example.com", inviteTTL: time.Hour})
	if err != nil {
		t.Fatal(err)
	}
	a.host = "inbox.example.com"
	h := &harness{t, a, key, db}
	t.Cleanup(func() { h.app.db.Close() })
	return h
}

func (h *harness) hostedRequest(method, path, body, origin, cookie, bearer string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, "https://inbox.example.com"+path, strings.NewReader(body))
	req.Host = "inbox.example.com"
	if origin != "" {
		req.Header.Set("Origin", origin)
	}
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	if cookie != "" {
		req.AddCookie(&http.Cookie{Name: cookieName, Value: cookie})
	}
	if bearer != "" {
		req.Header.Set("Authorization", "Bearer "+bearer)
	}
	if method == "POST" && path != "/v1/session" && path != "/v1/logout" && path != "/v1/join" && path != "/v1/reconnect" {
		req.Header.Set("Idempotency-Key", secret())
	}
	rec := httptest.NewRecorder()
	h.app.ServeHTTP(rec, req)
	return rec
}

func TestParseOrigin(t *testing.T) {
	ok, err := parseOrigin("https://inbox.example.com")
	if err != nil || ok != "https://inbox.example.com" {
		t.Fatal(ok, err)
	}
	if _, err = parseOrigin("https://inbox.example.com:8443"); err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{"http://inbox.example.com", "https://inbox.example.com/", "https://Inbox.example.com", "https://inbox.example.com:443", "https://user@inbox.example.com", "https://*.example.com"} {
		if _, err = parseOrigin(bad); err == nil {
			t.Fatalf("accepted %s", bad)
		}
	}
}

func TestHostedModeBindingAndOwnerCookie(t *testing.T) {
	h := hostedApp(t)
	if _, _, err := openDB(h.db, false); err == nil {
		t.Fatal("local opener accepted hosted database")
	}
	rec := h.hostedRequest("GET", "/v1/mode", "", "", "", "")
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), `"hosted"`) {
		t.Fatal(rec.Body.String())
	}
	if rec = h.hostedRequest("GET", "/v1/state", "", "https://evil.example", "", h.owner); rec.Code != 403 {
		t.Fatal("accepted foreign origin")
	}
	if rec = h.hostedRequest("GET", "/v1/state", "", "", "", h.owner); rec.Code != 401 {
		t.Fatal("hosted mode accepted owner bearer")
	}
	code, err := issueOwnerCode(h.db, "https://inbox.example.com")
	if err != nil {
		t.Fatal(err)
	}
	if rec = h.hostedRequest("POST", "/v1/session", fmt.Sprintf(`{"code":%q}`, code), "", "", ""); rec.Code != 403 {
		t.Fatal("sign-in without origin")
	}
	rec = h.hostedRequest("POST", "/v1/session", fmt.Sprintf(`{"code":%q}`, code), "https://inbox.example.com", "", "")
	if rec.Code != 200 {
		t.Fatal(rec.Code, rec.Body.String())
	}
	cookie := rec.Result().Cookies()[0]
	if cookie.Name != cookieName || !cookie.HttpOnly || !cookie.Secure || cookie.Path != "/" || cookie.Domain != "" {
		t.Fatalf("cookie flags: %+v", cookie)
	}
	if rec = h.hostedRequest("GET", "/v1/state", "", "", cookie.Value, ""); rec.Code != 200 {
		t.Fatal(rec.Code, rec.Body.String())
	}
	if rec = h.hostedRequest("POST", "/v1/messages", `{"text":"hello"}`, "https://inbox.example.com", cookie.Value, ""); rec.Code != 200 {
		t.Fatal(rec.Code, rec.Body.String())
	}
	if rec = h.hostedRequest("POST", "/v1/messages", `{"text":"mixed"}`, "https://inbox.example.com", cookie.Value, "agent"); rec.Code != 403 {
		t.Fatal("mixed credentials accepted")
	}
	if rec = h.hostedRequest("POST", "/v1/logout", `{}`, "https://inbox.example.com", cookie.Value, ""); rec.Code != 200 {
		t.Fatal(rec.Code, rec.Body.String())
	}
	if rec = h.hostedRequest("GET", "/v1/state", "", "", cookie.Value, ""); rec.Code != 401 {
		t.Fatal("logout left the session alive")
	}
}

func TestHostedAgentJoinReconnectAndRevoke(t *testing.T) {
	h := hostedApp(t)
	code, err := issueOwnerCode(h.db, "https://inbox.example.com")
	if err != nil {
		t.Fatal(err)
	}
	rec := h.hostedRequest("POST", "/v1/session", fmt.Sprintf(`{"code":%q}`, code), "https://inbox.example.com", "", "")
	if rec.Code != 200 {
		t.Fatal(rec.Code, rec.Body.String())
	}
	cookie := rec.Result().Cookies()[0].Value
	rec = h.hostedRequest("POST", "/v1/invites", `{"name":"Duet"}`, "https://inbox.example.com", cookie, "")
	if rec.Code != 200 {
		t.Fatal(rec.Code, rec.Body.String())
	}
	var invite object
	if err = json.Unmarshal(rec.Body.Bytes(), &invite); err != nil {
		t.Fatal(err)
	}
	rec = h.hostedRequest("POST", "/v1/join", fmt.Sprintf(`{"invite":%q}`, invite["invite"]), "", "", "stale-bearer")
	if rec.Code != 200 {
		t.Fatal("join with a leftover bearer", rec.Code, rec.Body.String())
	}
	var joined object
	if err := json.Unmarshal(rec.Body.Bytes(), &joined); err != nil {
		t.Fatal(err)
	}
	token, reconnect := joined["token"].(string), joined["reconnect"].(string)
	id := int(joined["id"].(float64))
	if rec = h.hostedRequest("GET", "/v1/me", "", "", "", token); rec.Code != 200 {
		t.Fatal(rec.Body.String())
	}
	rec = h.hostedRequest("POST", "/v1/reconnect", fmt.Sprintf(`{"reconnect":%q}`, reconnect), "", "", token)
	if rec.Code != 200 {
		t.Fatal("reconnect with a stale bearer", rec.Code, rec.Body.String())
	}
	var again object
	_ = json.Unmarshal(rec.Body.Bytes(), &again)
	if int(again["id"].(float64)) != id || again["name"] != "Duet" {
		t.Fatal("reconnect changed identity")
	}
	if rec = h.hostedRequest("GET", "/v1/me", "", "", "", token); rec.Code != 401 {
		t.Fatal("old token survived reconnect")
	}
	token = again["token"].(string)
	reconnect = again["reconnect"].(string)
	if rec = h.hostedRequest("POST", fmt.Sprintf("/v1/agents/%d/revoke", id), `{}`, "https://inbox.example.com", cookie, ""); rec.Code != 200 {
		t.Fatal(rec.Code, rec.Body.String())
	}
	if rec = h.hostedRequest("GET", "/v1/me", "", "", "", token); rec.Code != 401 {
		t.Fatal("revoked token still worked")
	}
	if rec = h.hostedRequest("POST", "/v1/reconnect", fmt.Sprintf(`{"reconnect":%q}`, reconnect), "", "", ""); rec.Code != 401 {
		t.Fatal("revoked reconnect still worked")
	}
}

func TestHostedOriginMismatchAndRebind(t *testing.T) {
	h := hostedApp(t)
	if err := h.app.db.Close(); err != nil {
		t.Fatal(err)
	}
	if _, _, err := openRoom(h.db, roomOpts{origin: "https://other.example.com"}); err == nil {
		t.Fatal("opened hosted database with the wrong origin")
	}
	if err := rebindOrigin(h.db, "https://slak.example.com"); err != nil {
		t.Fatal(err)
	}
	a, _, err := openRoom(h.db, roomOpts{origin: "https://slak.example.com", inviteTTL: time.Hour})
	if err != nil {
		t.Fatal(err)
	}
	defer a.db.Close()
	if a.origin != "https://slak.example.com" {
		t.Fatal(a.origin)
	}
}

func TestJoinRateLimitHosted(t *testing.T) {
	h := hostedApp(t)
	limited := 0
	for i := 0; i < 12; i++ {
		rec := h.hostedRequest("POST", "/v1/join", `{"invite":"nope"}`, "", "", "")
		if rec.Code == 429 {
			limited++
		}
	}
	if limited == 0 {
		t.Fatal("join attempts were not rate limited")
	}
}

func TestLocalRoomStillOpens(t *testing.T) {
	h := testApp(t)
	if h.app.hosted() {
		t.Fatal("local room marked hosted")
	}
	h.expect(h.owner, "messages", `{"text":"local"}`, "one", 200)
}
