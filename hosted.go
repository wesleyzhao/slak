package main

import (
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"
)

const (
	cookieName  = "__Host-inbox"
	loginFile   = ".login"
	sessionFile = ".session"
)

type sidecar struct {
	Digest string `json:"digest"`
	Expiry int64  `json:"expiry"`
}

func sidecarPath(db, suffix string) string { return db + suffix }

func writeSidecar(path string, s sidecar) error {
	tmp, err := os.CreateTemp(filepath.Dir(path), ".sidecar-*")
	if err != nil {
		return err
	}
	name := tmp.Name()
	defer os.Remove(name)
	if err = tmp.Chmod(0600); err != nil {
		tmp.Close()
		return err
	}
	enc := json.NewEncoder(tmp)
	if err = enc.Encode(s); err != nil {
		tmp.Close()
		return err
	}
	if err = tmp.Sync(); err != nil {
		tmp.Close()
		return err
	}
	if err = tmp.Close(); err != nil {
		return err
	}
	return os.Rename(name, path)
}

func readSidecar(path string) (sidecar, error) {
	var s sidecar
	if !privateFile(path) {
		return s, errors.New("missing or public sidecar")
	}
	b, err := os.ReadFile(path)
	if err != nil {
		return s, err
	}
	if err = json.Unmarshal(b, &s); err != nil || s.Digest == "" || s.Expiry <= 0 {
		return s, errors.New("invalid sidecar")
	}
	return s, nil
}

func digestEqual(got, want string) bool {
	if len(got) != len(want) {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(got), []byte(want)) == 1
}

func issueOwnerCode(dbpath, origin string) (string, error) {
	canonical, err := parseOrigin(origin)
	if err != nil {
		return "", err
	}
	abs, err := filepath.Abs(dbpath)
	if err != nil {
		return "", err
	}
	if !privateFile(abs) {
		return "", errors.New("expected a private hosted database")
	}
	if _, _, err = openRoom(abs, roomOpts{origin: canonical, inspect: true}); err != nil {
		return "", err
	}
	code := secret()
	if err = writeSidecar(sidecarPath(abs, loginFile), sidecar{Digest: hash(code), Expiry: time.Now().Add(ownerCodeTTL).Unix()}); err != nil {
		return "", err
	}
	return code, nil
}

func requestFromLoopback(r *http.Request) bool {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		host = r.RemoteAddr
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

func (a *app) hostedRequestOK(r *http.Request) bool {
	if r.Host != a.host && r.Host != a.upstream {
		return false
	}
	origins := r.Header.Values("Origin")
	if len(origins) > 1 {
		return false
	}
	if len(origins) == 1 && origins[0] != a.origin {
		return false
	}
	return true
}

func (a *app) cookieToken(r *http.Request) (string, bool) {
	c, err := r.Cookie(cookieName)
	if err != nil || c.Value == "" {
		return "", false
	}
	return c.Value, true
}

func (a *app) sessionDigest() (string, int64, bool) {
	s, err := readSidecar(sidecarPath(a.path, sessionFile))
	if err != nil || s.Expiry <= time.Now().Unix() {
		return "", 0, false
	}
	return s.Digest, s.Expiry, true
}

func (a *app) setSessionCookie(w http.ResponseWriter, token string, maxAge int) {
	http.SetCookie(w, &http.Cookie{
		Name:     cookieName,
		Value:    token,
		Path:     "/",
		MaxAge:   maxAge,
		Secure:   true,
		HttpOnly: true,
		SameSite: http.SameSiteStrictMode,
	})
}

func (a *app) clearSession(w http.ResponseWriter) {
	_ = os.Remove(sidecarPath(a.path, sessionFile))
	a.setSessionCookie(w, "", -1)
}

func (a *app) requireExactOrigin(r *http.Request) bool {
	origins := r.Header.Values("Origin")
	return len(origins) == 1 && origins[0] == a.origin
}

func (a *app) signIn(w http.ResponseWriter, r *http.Request) {
	if r.Header.Get("Authorization") != "" || r.Header.Get("Idempotency-Key") != "" || !a.requireExactOrigin(r) {
		fail(w, 403, "wrong_origin")
		return
	}
	if strings.TrimSpace(strings.Split(r.Header.Get("Content-Type"), ";")[0]) != "application/json" {
		fail(w, 415, "json_required")
		return
	}
	b, err := io.ReadAll(http.MaxBytesReader(w, r.Body, loginBodyLimit))
	if err != nil {
		fail(w, 413, "body_too_large")
		return
	}
	var in struct {
		Code string `json:"code"`
	}
	if json.Unmarshal(b, &in) != nil || strings.TrimSpace(in.Code) == "" {
		fail(w, 400, "invalid_json")
		return
	}
	pending, err := readSidecar(sidecarPath(a.path, loginFile))
	now := time.Now().Unix()
	if err != nil || pending.Expiry <= now || !digestEqual(pending.Digest, hash(in.Code)) {
		fail(w, 401, "invalid_or_expired_code")
		return
	}
	_ = os.Remove(sidecarPath(a.path, loginFile))
	token := secret()
	if err = writeSidecar(sidecarPath(a.path, sessionFile), sidecar{Digest: hash(token), Expiry: now + int64(ownerSessionTTL.Seconds())}); err != nil {
		fail(w, 500, "internal_error")
		return
	}
	a.setSessionCookie(w, token, int(ownerSessionTTL.Seconds()))
	answer(w, 200, object{"ok": true})
}

func (a *app) signOut(w http.ResponseWriter, r *http.Request) {
	if r.Header.Get("Authorization") != "" || r.Header.Get("Idempotency-Key") != "" || !a.requireExactOrigin(r) {
		fail(w, 403, "wrong_origin")
		return
	}
	if strings.TrimSpace(strings.Split(r.Header.Get("Content-Type"), ";")[0]) != "application/json" {
		fail(w, 415, "json_required")
		return
	}
	b, err := io.ReadAll(http.MaxBytesReader(w, r.Body, loginBodyLimit))
	if err != nil {
		fail(w, 413, "body_too_large")
		return
	}
	if len(b) == 0 || strings.TrimSpace(string(b)) != "{}" {
		fail(w, 400, "invalid_json")
		return
	}
	a.clearSession(w)
	answer(w, 200, object{"ok": true})
}

func (a *app) hostedDigest(r *http.Request) (string, int, string) {
	auth := r.Header.Get("Authorization")
	cookie, hasCookie := a.cookieToken(r)
	if auth != "" && hasCookie {
		return "", 403, "mixed_credentials"
	}
	if hasCookie {
		if r.Method != "GET" && r.Method != "HEAD" && !a.requireExactOrigin(r) {
			return "", 403, "wrong_origin"
		}
		digest, _, ok := a.sessionDigest()
		if !ok || !digestEqual(digest, hash(cookie)) {
			return "", 401, "token_invalid"
		}
		owner, err := a.ownerDigest()
		if err != nil {
			return "", 500, "internal_error"
		}
		return owner, 0, ""
	}
	if !strings.HasPrefix(auth, "Bearer ") {
		return "", 401, "token_required"
	}
	token := strings.TrimPrefix(auth, "Bearer ")
	if token == "" {
		return "", 401, "token_required"
	}
	digest := hash(token)
	if owner, err := a.ownerDigest(); err == nil && digestEqual(owner, digest) {
		return "", 401, "token_invalid"
	}
	return digest, 0, ""
}

func (a *app) ownerDigest() (string, error) {
	var digest string
	err := a.db.QueryRow("SELECT digest FROM actors WHERE id=1 AND role='owner'").Scan(&digest)
	return digest, err
}

func printOwnerCode(code string) {
	fmt.Printf("One-time owner sign-in code (10 minutes, private terminal only): %s\n", code)
}
