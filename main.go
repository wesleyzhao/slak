// Agent Inbox: a private, single-process loopback workspace.
package main

import (
	"context"
	"crypto/rand"
	"crypto/sha256"

	"embed"
	"encoding/base64"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	_ "modernc.org/sqlite"
	"net"
	"net/http"

	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

//go:embed schema.sql web/*
var files embed.FS

type object = map[string]any
type app struct {
	db   *heldDB
	gen  string
	mu   sync.Mutex
	wake chan struct{}
	host string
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
	agentURL := flag.String("agent", "", "local server URL for -chat or -fixture")
	keyPath := flag.String("key", "reviewer.key", "private file for the adapter's token")
	fixtureMode := flag.Bool("fixture", false, "run the scripted keyword reviewer (requires -agent)")
	pause := flag.Bool("pause-first", false, "pause the first fixture claim until Enter")
	backup := flag.String("backup", "", "write a new private snapshot from a stopped workspace")
	restore := flag.String("restore", "", "restore a private snapshot into a fresh -db path")
	chat := flag.Bool("chat", false, "interactive local chat (requires -agent)")
	channel := flag.String("channel", "", "active chat channel (default general)")
	var checks []string
	flag.Func("preflight", "check a stopped private database or snapshot without opening a server", func(path string) error {
		checks = append(checks, path)
		return nil
	})
	flag.Parse()
	if flag.NArg() != 0 || len(checks) > 1 || len(checks) == 1 && flag.NFlag() != 1 {
		fmt.Fprintln(os.Stderr, "use -preflight FILE alone, or specify valid workspace flags")
		os.Exit(2)
	}
	if len(checks) == 1 {
		report, err := preflight(checks[0])
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		fmt.Println(report)
		return
	}
	if *channel != "" && !*chat {
		log.Fatal("-channel requires -chat")
	}
	if *channel == "" {
		*channel = "general"
	}
	if *agentURL == "" && (*chat || *fixtureMode) || *agentURL != "" && *chat == *fixtureMode {
		log.Fatal("choose exactly one client mode with -agent: -chat or -fixture")
	}
	if *pause && !*fixtureMode {
		log.Fatal("-pause-first requires -fixture")
	}
	if *backup != "" || *restore != "" {
		if *initDB || *agentURL != "" || *chat || *pause || (*backup != "" && *restore != "") {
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
		fmt.Println("Restored to a fresh workspace. Start it without -init. All former tokens and outstanding claims are invalid.")
		return
	}
	if *agentURL != "" {
		if *initDB {
			log.Fatal("-init belongs to the server, not the adapter")
		}
		if err := runAdapter(*agentURL, *keyPath, *pause, *chat, *channel); err != nil {
			log.Fatal(err)
		}
		return
	}
	host, _, e := net.SplitHostPort(*listen)
	if e != nil || !net.ParseIP(host).IsLoopback() {
		log.Fatal("only loopback IP addresses are supported")
	}
	l, e := net.Listen("tcp", *listen)
	if e != nil {
		log.Fatal(e)
	}
	a, owner, e := openDB(*dbpath, *initDB)
	if e != nil {
		log.Fatal(e)
	}
	defer a.db.Close()
	a.host = l.Addr().String()
	fmt.Printf("Private owner link (do not share): http://%s/#token=%s\n", a.host, owner)
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	srv := http.Server{Handler: a, ReadHeaderTimeout: 4 * time.Second, ReadTimeout: 10 * time.Second, WriteTimeout: 40 * time.Second, IdleTimeout: 40 * time.Second, MaxHeaderBytes: 16 << 10}
	go func() { <-ctx.Done(); srv.Close() }()
	if err := srv.Serve(l); err != nil && !errors.Is(err, http.ErrServerClosed) {
		log.Fatal(err)
	}
}
func openDB(path string, initDB bool) (*app, string, error) {
	return openWorkspace(path, initDB, false)
}

func openWorkspace(path string, initDB, snapshot bool) (*app, string, error) {
	abs, err := filepath.Abs(path)
	if err != nil {
		return nil, "", err
	}
	keyFile := abs + ".owner"
	key := ""
	if initDB {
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
	db, e := openStorage(abs, !initDB)
	if e != nil {
		return nil, "", e
	}
	success := false
	defer func() {
		if !success {
			db.Close()
		}
	}()
	a := &app{db: db, wake: make(chan struct{})}
	tx, e := db.Begin()
	if e != nil {
		return nil, "", e
	}
	defer tx.Rollback()
	if initDB {
		schema, e := files.ReadFile("schema.sql")
		if e != nil {
			return nil, "", e
		}
		if _, e = tx.Exec(string(schema)); e != nil {
			return nil, "", e
		}
		if _, e = tx.Exec("INSERT INTO meta VALUES(?)", secret()); e != nil {
			return nil, "", e
		}
		if _, e = tx.Exec("INSERT INTO actors(id,name,role,digest) VALUES(1,'You','owner',?),(2,'Scout','demo',NULL)", hash(key)); e != nil {
			return nil, "", e
		}
	}
	var foreign, syncMode int
	var digest, mode string
	if tx.QueryRow("SELECT generation FROM meta").Scan(&a.gen) != nil || tx.QueryRow("SELECT digest FROM actors WHERE id=1 AND role='owner'").Scan(&digest) != nil || digest != hash(key) {
		return nil, "", errors.New("wrong owner key or unsupported database")
	}
	if tx.QueryRow("PRAGMA journal_mode").Scan(&mode) != nil || mode != "wal" || tx.QueryRow("PRAGMA synchronous").Scan(&syncMode) != nil || syncMode < 2 || tx.QueryRow("PRAGMA foreign_keys").Scan(&foreign) != nil || foreign != 1 {
		return nil, "", errors.New("SQLite safety settings unavailable")
	}
	if e = checkSchema(tx); e != nil {
		return nil, "", e
	}
	if snapshot {
		success = true
		return a, key, nil
	}
	if e = migrateChannels(tx); e != nil {
		return nil, "", e
	}
	if _, e = tx.Exec(startupIndexes); e != nil {
		return nil, "", e
	}
	if e = tx.Commit(); e != nil {
		return nil, "", e
	}
	if !ready(db.DB) {
		return nil, "", errors.New("workspace is not writable")
	}
	if initDB {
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

func (a *app) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Referrer-Policy", "no-referrer")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Content-Security-Policy", "default-src 'self'; frame-ancestors 'none'; object-src 'none'; base-uri 'none'; form-action 'self'")
	if r.Host != a.host || (r.Header.Get("Origin") != "" && r.Header.Get("Origin") != "http://"+a.host) {
		fail(w, 403, "wrong_origin")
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
	if !strings.HasPrefix(path, "/v1/") {
		fail(w, 404, "not_found")
		return
	}
	auth := r.Header.Get("Authorization")
	if path != "/v1/join" && !strings.HasPrefix(auth, "Bearer ") {
		fail(w, 401, "token_required")
		return
	}
	digest := hash(strings.TrimPrefix(auth, "Bearer "))
	if r.Method == "GET" && (path == "/v1/channels" || path == "/v1/inbox" || path == "/v1/state" || path == "/v1/work" || path == "/v1/events" || path == "/v1/messages" || path == "/v1/threads" || strings.HasPrefix(path, "/v1/threads/")) {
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
	b, e := io.ReadAll(http.MaxBytesReader(w, r.Body, 16384))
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
	if path != "/v1/join" && (key == "" || len(key) > 120) {
		fail(w, 400, "idempotency_key_required")
		return
	}
	res, status := a.write(digest, path, key, hash(path+"\n"+string(b)), in)
	answer(w, status, res)
}
