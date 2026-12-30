// Slak: a private single-room workspace for one owner and named agents.
package main

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"embed"
	"encoding/base64"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"sync"
	"time"

	_ "modernc.org/sqlite"
)

//go:embed schema.sql web/*
var files embed.FS

type object = map[string]any

type app struct {
	db         *heldDB
	gen        string
	origin     string
	host       string
	upstream   string
	path       string
	inviteTTL  time.Duration
	mu         sync.Mutex
	wake       chan struct{}
	limits     *limiter
	handlers   chan struct{}
	eventSlots chan struct{}
}

type roomOpts struct {
	init      bool
	origin    string
	inspect   bool
	anyMode   bool
	inviteTTL time.Duration
}

func secret() string {
	var b [32]byte
	if _, err := rand.Read(b[:]); err != nil {
		panic(err)
	}
	return base64.RawURLEncoding.EncodeToString(b[:])
}
func hash(s string) string { return fmt.Sprintf("%x", sha256.Sum256([]byte(s))) }

func main() {
	dbpath := flag.String("db", "inbox.db", "path to local database")
	initDB := flag.Bool("init", false, "create a new workspace; refuses an existing database")
	listen := flag.String("listen", "127.0.0.1:8787", "loopback IP:port only")
	origin := flag.String("origin", "", "canonical hosted HTTPS origin, e.g. https://inbox.example.com")
	upstream := flag.String("upstream-host", "", "optional extra Host accepted from a reverse proxy that cannot preserve the public Host")
	inviteTTL := flag.Duration("invite-ttl", defaultInvite, "default invite lifetime (1m-24h)")
	ownerCode := flag.Bool("owner-code", false, "issue a one-time hosted owner sign-in code")
	rebind := flag.String("rebind-origin", "", "rebind a stopped hosted database to a new HTTPS origin")
	agentURL := flag.String("agent", "", "run chat, fixture reviewer, or MCP against a local or hosted room instead of starting a server")
	keyPath := flag.String("key", "", "private credential file; default is the well-known Slak state path")
	home := flag.String("home", "", "directory for durable agent credentials and cursor")
	pause := flag.Bool("pause-first", false, "pause the first adapter claim until Enter")
	backup := flag.String("backup", "", "write a new private snapshot from a stopped workspace")
	restore := flag.String("restore", "", "restore a private snapshot into a fresh -db path")
	chat := flag.Bool("chat", false, "headless room chat (requires -agent)")
	mcp := flag.Bool("mcp", false, "MCP stdio server for agents (requires -agent)")
	flag.Parse()

	if *inviteTTL < minInviteTTL || *inviteTTL > maxInviteTTL {
		log.Fatal("invite-ttl must be between 1m and 24h")
	}
	if *backup != "" || *restore != "" {
		if *initDB || *agentURL != "" || *chat || *mcp || *pause || *ownerCode || *rebind != "" || (*backup != "" && *restore != "") {
			log.Fatal("use only -db plus -backup or -restore")
		}
		if *backup != "" {
			if e := backupTo(*dbpath, *backup); e != nil {
				log.Fatal(e)
			}
			fmt.Println("Snapshot saved. Keep the file private.")
			return
		}
		if e := restoreTo(*restore, *dbpath); e != nil {
			log.Fatal(e)
		}
		fmt.Println("Restored to a fresh workspace. Start it without -init. All former tokens, reconnect secrets and outstanding claims are invalid.")
		return
	}
	if *rebind != "" {
		if *initDB || *agentURL != "" || *ownerCode || *origin != "" {
			log.Fatal("use only -db plus -rebind-origin")
		}
		if e := rebindOrigin(*dbpath, *rebind); e != nil {
			log.Fatal(e)
		}
		fmt.Println("Origin rebound. Restart with the new -origin. Owner must sign in again. Agent credentials stay valid.")
		return
	}
	if *ownerCode {
		if *origin == "" || *initDB || *agentURL != "" {
			log.Fatal("-owner-code requires -db and -origin")
		}
		code, e := issueOwnerCode(*dbpath, *origin)
		if e != nil {
			log.Fatal(e)
		}
		printOwnerCode(code)
		return
	}
	if *chat && *mcp {
		log.Fatal("use either -chat or -mcp")
	}
	if (*chat || *mcp) && (*agentURL == "" || *pause) {
		log.Fatal("-chat and -mcp require -agent and cannot use -pause-first")
	}
	if *agentURL != "" {
		if *initDB || *origin != "" {
			log.Fatal("-init and -origin belong to the server, not the adapter")
		}
		if err := runAdapter(*agentURL, *keyPath, *home, *pause, *chat, *mcp); err != nil {
			log.Fatal(err)
		}
		return
	}

	host, _, e := net.SplitHostPort(*listen)
	if e != nil || !net.ParseIP(host).IsLoopback() {
		log.Fatal("only loopback IP addresses are supported")
	}
	opts := roomOpts{init: *initDB, inviteTTL: *inviteTTL}
	if *origin != "" {
		canonical, err := parseOrigin(*origin)
		if err != nil {
			log.Fatal(err)
		}
		opts.origin = canonical
	}
	l, e := net.Listen("tcp", *listen)
	if e != nil {
		log.Fatal(e)
	}
	a, owner, e := openRoom(*dbpath, opts)
	if e != nil {
		log.Fatal(e)
	}
	defer a.db.Close()
	if a.origin != "" {
		a.host = originHost(a.origin)
		a.upstream = strings.TrimSpace(*upstream)
		fmt.Printf("Hosted room ready at %s\n", a.origin)
		fmt.Println("Issue a sign-in code in a private shell with -owner-code. Do not put that command in a unit file.")
	} else {
		a.host = l.Addr().String()
		fmt.Printf("Private owner link (do not share): http://%s/#token=%s\n", a.host, owner)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	srv := http.Server{Handler: a, ReadHeaderTimeout: 4 * time.Second, ReadTimeout: 10 * time.Second, WriteTimeout: 40 * time.Second, IdleTimeout: 40 * time.Second, MaxHeaderBytes: 16 << 10}
	go func() { <-ctx.Done(); srv.Close() }()
	if err := srv.Serve(l); err != nil && !errors.Is(err, http.ErrServerClosed) {
		log.Fatal(err)
	}
}

func openDB(path string, initDB bool) (*app, string, error) {
	return openRoom(path, roomOpts{init: initDB, inviteTTL: defaultInvite})
}

func inspectDB(path string) (*sql.DB, error) {
	abs, err := filepath.Abs(path)
	if err != nil {
		return nil, err
	}
	u := url.URL{Scheme: "file", Path: abs, RawQuery: "mode=ro&_pragma=trusted_schema(0)&_pragma=foreign_keys(1)&_pragma=busy_timeout(3000)"}
	return sql.Open("sqlite", u.String())
}

func openRoom(path string, opts roomOpts) (*app, string, error) {
	abs, err := filepath.Abs(path)
	if err != nil {
		return nil, "", err
	}
	if opts.inspect {
		db, e := inspectDB(abs)
		if e != nil {
			return nil, "", e
		}
		defer db.Close()
		var version int
		if e = db.QueryRow("PRAGMA user_version").Scan(&version); e != nil || version != schemaVersion {
			return nil, "", errors.New("start the server once to upgrade this database before issuing a sign-in code")
		}
		origin, e := storedOrigin(db)
		if e != nil {
			return nil, "", e
		}
		if opts.origin != "" && origin != opts.origin {
			return nil, "", errors.New("hosted origin does not match this database")
		}
		return &app{origin: origin, path: abs}, "", nil
	}
	keyFile := abs + ".owner"
	key := ""
	if opts.init {
		if e := reserve(abs); e != nil {
			return nil, "", e
		}
		key = secret()
	} else {
		if !privateFile(abs) || !privateFile(keyFile) {
			return nil, "", errors.New("expected private database and .owner file (0600); use -init only for a new workspace")
		}
		b, e := os.ReadFile(keyFile)
		if e != nil {
			return nil, "", e
		}
		key = string(b)
	}
	db, e := accessDB(abs)
	if e != nil {
		return nil, "", e
	}
	success := false
	defer func() {
		if !success {
			db.Close()
		}
	}()
	ttl := opts.inviteTTL
	if ttl == 0 {
		ttl = defaultInvite
	}
	a := &app{
		db: db, wake: make(chan struct{}), path: abs, inviteTTL: ttl,
		limits: &limiter{}, handlers: make(chan struct{}, maxHandlers), eventSlots: make(chan struct{}, maxEventReads),
	}
	if opts.init {
		tx, e := db.Begin()
		if e != nil {
			return nil, "", e
		}
		defer tx.Rollback()
		schema, _ := files.ReadFile("schema.sql")
		if _, e = tx.Exec(string(schema)); e != nil {
			return nil, "", e
		}
		if _, e = tx.Exec("INSERT INTO meta(generation,origin) VALUES(?,?)", secret(), opts.origin); e != nil {
			return nil, "", e
		}
		if _, e = tx.Exec("INSERT INTO actors(id,name,role,digest) VALUES(1,'You','owner',?),(2,'Scout','demo',NULL)", hash(key)); e != nil {
			return nil, "", e
		}
		if e = tx.Commit(); e != nil {
			return nil, "", e
		}
	} else if e = migrate(db.DB); e != nil {
		return nil, "", e
	}
	var version, foreign, syncMode int
	var digest, mode, origin string
	if db.QueryRow("PRAGMA user_version").Scan(&version) != nil || version != schemaVersion || db.QueryRow("SELECT generation,origin FROM meta").Scan(&a.gen, &origin) != nil || db.QueryRow("SELECT digest FROM actors WHERE id=1 AND role='owner'").Scan(&digest) != nil || digest != hash(key) {
		return nil, "", errors.New("wrong owner key or unsupported database")
	}
	a.origin = origin
	if !opts.anyMode {
		if opts.origin == "" && origin != "" {
			return nil, "", errors.New("hosted database requires matching -origin")
		}
		if opts.origin != "" && origin == "" {
			return nil, "", errors.New("refusing to publish a local database; initialize a hosted room instead")
		}
		if opts.origin != "" && origin != opts.origin {
			return nil, "", errors.New("hosted origin does not match this database; use -rebind-origin on a stopped workspace")
		}
	}
	if db.QueryRow("SELECT count(*) FROM revisions").Scan(&version) != nil {
		return nil, "", errors.New("missing revision history schema")
	}
	if db.QueryRow("PRAGMA journal_mode").Scan(&mode) != nil || mode != "wal" || db.QueryRow("PRAGMA synchronous").Scan(&syncMode) != nil || syncMode < 2 || db.QueryRow("PRAGMA foreign_keys").Scan(&foreign) != nil || foreign != 1 {
		return nil, "", errors.New("SQLite safety settings unavailable")
	}
	if e = checkSchema(db.DB); e != nil {
		return nil, "", e
	}
	if _, e = db.Exec("CREATE INDEX IF NOT EXISTS message_parent_id ON messages(parent,id); CREATE INDEX IF NOT EXISTS message_replies ON messages(id DESC) WHERE parent IS NOT NULL; CREATE INDEX IF NOT EXISTS task_by_message ON tasks(message,id); CREATE INDEX IF NOT EXISTS result_by_message ON revisions(result); CREATE UNIQUE INDEX IF NOT EXISTS actors_reconnect ON actors(reconnect_digest)"); e != nil {
		return nil, "", e
	}
	if !ready(db.DB) {
		return nil, "", errors.New("workspace is not writable")
	}
	if opts.init {
		if e = writeKey(keyFile, key); e != nil {
			return nil, "", e
		}
	}
	success = true
	return a, key, nil
}

func answer(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}
func fail(w http.ResponseWriter, status int, s string) { answer(w, status, object{"error": s}) }

func (a *app) hosted() bool { return a.origin != "" }

func (a *app) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Referrer-Policy", "no-referrer")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Content-Security-Policy", "default-src 'self'; frame-ancestors 'none'; object-src 'none'; base-uri 'none'; form-action 'self'")
	loopbackHealth := r.URL.Path == "/healthz" && requestFromLoopback(r)
	if a.hosted() {
		if !loopbackHealth && !a.hostedRequestOK(r) {
			fail(w, 403, "wrong_origin")
			return
		}
	} else if r.Host != a.host || (r.Header.Get("Origin") != "" && r.Header.Get("Origin") != "http://"+a.host) {
		fail(w, 403, "wrong_origin")
		return
	}
	eventRead := r.URL.Path == "/v1/events"
	if a.handlers != nil {
		if !a.acquire(eventRead) {
			fail(w, 429, "busy")
			return
		}
		defer a.release(eventRead)
	}
	kind := ""
	if r.URL.Path == "/v1/session" {
		kind = "login"
	} else if r.URL.Path == "/v1/join" || r.URL.Path == "/v1/reconnect" {
		kind = "join"
	}
	if a.hosted() && a.limits != nil && r.URL.Path != "/healthz" && !a.limits.allow(time.Now(), kind) {
		fail(w, 429, "rate_limited")
		return
	}
	path := r.URL.Path
	if path == "/" || path == "/app.js" || path == "/style.css" {
		if r.Method != "GET" && r.Method != "HEAD" {
			fail(w, 405, "method")
			return
		}
		target := map[string]string{"/": "index.html", "/app.js": "app.js", "/style.css": "style.css"}[path]
		b, err := files.ReadFile("web/" + target)
		if err != nil {
			fail(w, 404, "not_found")
			return
		}
		w.Header().Set("Content-Type", map[string]string{"/": "text/html; charset=utf-8", "/app.js": "text/javascript; charset=utf-8", "/style.css": "text/css; charset=utf-8"}[path])
		_, _ = w.Write(b)
		return
	}
	if path == "/healthz" {
		if !ready(a.db.DB) {
			answer(w, 503, object{"ok": false})
			return
		}
		answer(w, 200, object{"ok": true})
		return
	}
	if path == "/v1/mode" {
		if r.Method != "GET" && r.Method != "HEAD" {
			fail(w, 405, "method")
			return
		}
		mode := "local"
		if a.hosted() {
			mode = "hosted"
		}
		answer(w, 200, object{"mode": mode, "invite_ttl": int(a.inviteTTL.Seconds())})
		return
	}
	if !strings.HasPrefix(path, "/v1/") {
		fail(w, 404, "not_found")
		return
	}
	if a.hosted() && path == "/v1/session" {
		if r.Method != "POST" {
			fail(w, 405, "method")
			return
		}
		a.signIn(w, r)
		return
	}
	if a.hosted() && path == "/v1/logout" {
		if r.Method != "POST" {
			fail(w, 405, "method")
			return
		}
		a.signOut(w, r)
		return
	}
	public := path == "/v1/join" || path == "/v1/reconnect"
	digest := ""
	if a.hosted() {
		if !public {
			var status int
			var code string
			digest, status, code = a.hostedDigest(r)
			if status != 0 {
				fail(w, status, code)
				return
			}
		} else if hasCookie(r, cookieName) {
			// Join and reconnect authenticate with a body secret. A leftover
			// owner cookie must not ride along, but a stale agent bearer is
			// ignored so a client can recover after the token is rejected.
			fail(w, 403, "mixed_credentials")
			return
		}
	} else {
		auth := r.Header.Get("Authorization")
		if !public && !strings.HasPrefix(auth, "Bearer ") {
			fail(w, 401, "token_required")
			return
		}
		digest = hash(strings.TrimPrefix(auth, "Bearer "))
	}
	if r.Method == "GET" && (path == "/v1/state" || path == "/v1/work" || path == "/v1/events" || path == "/v1/messages" || path == "/v1/threads" || path == "/v1/me" || strings.HasPrefix(path, "/v1/threads/")) {
		a.read(w, r, digest)
		return
	}
	if r.Method != "POST" {
		fail(w, 405, "method")
		return
	}
	if strings.TrimSpace(strings.Split(r.Header.Get("Content-Type"), ";")[0]) != "application/json" {
		fail(w, 415, "json_required")
		return
	}
	b, e := io.ReadAll(http.MaxBytesReader(w, r.Body, writeBodyLimit))
	if e != nil {
		fail(w, 413, "body_too_large")
		return
	}
	var in input
	if e = json.Unmarshal(b, &in); e != nil || len(b) == 0 || strings.TrimSpace(string(b))[0] != '{' {
		fail(w, 400, "invalid_json")
		return
	}
	key := strings.TrimSpace(r.Header.Get("Idempotency-Key"))
	if !public && (key == "" || len(key) > 120) {
		fail(w, 400, "idempotency_key_required")
		return
	}
	res, status := a.write(digest, path, key, hash(path+"\n"+string(b)), in)
	answer(w, status, res)
}

func hasCookie(r *http.Request, name string) bool {
	_, err := r.Cookie(name)
	return err == nil
}
