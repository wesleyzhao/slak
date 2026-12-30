package main

import (
	"database/sql"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"syscall"
)

type heldDB struct {
	*sql.DB
	file *os.File
}

func (d *heldDB) Close() error {
	err := d.DB.Close()
	e := d.file.Close()
	return errors.Join(err, e)
}

// One process per local workspace. The kernel drops this lock on exit,
// including SIGKILL. It intentionally does not depend on deleting a PID file.
func acquire(path string) (*os.File, error) {
	f, err := os.OpenFile(path, os.O_RDWR, 0)
	if err != nil {
		return nil, err
	}
	if err = syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		f.Close()
		return nil, errors.New("workspace already open or lock unavailable; stop the other server first")
	}
	return f, nil
}
func reserve(path string) error {
	for _, suffix := range []string{"-wal", "-shm", "-journal", ".owner", ".login", ".session"} {
		if _, e := os.Lstat(path + suffix); !os.IsNotExist(e) {
			return errors.New("choose a fresh path without existing sidecars or owner key")
		}
	}
	f, e := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if e != nil {
		return e
	}
	return f.Close()
}
func privateFile(path string) bool {
	info, e := os.Lstat(path)
	return e == nil && info.Mode().IsRegular() && info.Mode().Perm()&0077 == 0
}
func writeKey(path, key string) error {
	f, e := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if e != nil {
		return e
	}
	_, we := f.WriteString(key)
	return errors.Join(we, f.Sync(), f.Close())
}
func accessDB(path string) (*heldDB, error) {
	lock, err := acquire(path)
	if err != nil {
		return nil, err
	}
	u := url.URL{Scheme: "file", Path: path, RawQuery: "mode=rw&_pragma=trusted_schema(0)&_pragma=foreign_keys(1)&_pragma=busy_timeout(3000)&_pragma=journal_mode(WAL)&_pragma=synchronous(FULL)"}
	db, e := sql.Open("sqlite", u.String())
	if e != nil {
		lock.Close()
		return nil, e
	}
	db.SetMaxOpenConns(1)
	return &heldDB{db, lock}, nil
}

// Validate required columns, integrity and write readiness instead of treating
// a successful driver Ping as proof that we can commit a message.
func checkSchema(db *sql.DB) error {
	var result string
	if e := db.QueryRow("PRAGMA quick_check").Scan(&result); e != nil || result != "ok" {
		return errors.New("SQLite integrity check failed")
	}
	var version int
	if e := db.QueryRow("PRAGMA user_version").Scan(&version); e != nil || version != schemaVersion {
		return errors.New("unknown schema version")
	}
	for _, query := range []string{
		"SELECT generation,origin FROM meta",
		"SELECT id,name,role,revoked,digest,reconnect_digest FROM actors",
		"SELECT digest,name,expiry,actor FROM invites",
		"SELECT id,author,parent,body,at,kind,task FROM messages",
		"SELECT id,message,agent,brief,evidence,state,revision,lease,expiry,result,demo FROM tasks",
		"SELECT task,revision,result,reviewer,at FROM decisions",
		"SELECT id,at,actor,kind,task,message,revision FROM events",
		"SELECT actor,key,fingerprint,response FROM receipts",
		"SELECT task,revision,agent,evidence,result FROM revisions",
	} {
		rows, e := db.Query(query + " LIMIT 0")
		if e != nil {
			return fmt.Errorf("schema incomplete: %w", e)
		}
		if e = rows.Close(); e != nil {
			return e
		}
	}
	if e := db.QueryRow("PRAGMA foreign_key_check").Scan(); !errors.Is(e, sql.ErrNoRows) {
		return errors.New("invalid foreign key or unreadable database")
	}
	return nil
}
func ready(db *sql.DB) bool {
	tx, e := db.Begin()
	if e != nil {
		return false
	}
	defer tx.Rollback()
	// No commit or state mutation. Acquires a write transaction and touches
	// the same tables that a message and a receipt would need.
	for _, q := range []string{"UPDATE receipts SET response=response WHERE 0", "UPDATE messages SET body=body WHERE 0", "UPDATE events SET id=id WHERE 0"} {
		if _, e = tx.Exec(q); e != nil {
			return false
		}
	}
	return true
}
func backupTo(source, dest string) error {
	a, _, e := openRoom(source, roomOpts{anyMode: true, inviteTTL: defaultInvite})
	if e != nil {
		return e
	}
	defer a.db.Close()
	dest, e = filepath.Abs(dest)
	if e != nil {
		return e
	}
	if e = reserve(dest); e != nil {
		return e
	}
	if _, e = a.db.Exec("VACUUM INTO ?", dest); e != nil {
		os.Remove(dest)
		return e
	}
	return nil
}

// Restore never rolls an existing database back in place. Build a new file,
// revoke every old credential and grant, then create the new owner's key last.
func restoreTo(source, dest string) error {
	src, e := filepath.Abs(source)
	if e != nil {
		return e
	}
	dest, e = filepath.Abs(dest)
	if e != nil {
		return e
	}
	if !privateFile(src) {
		return errors.New("expected a private SQLite backup (0600)")
	}
	for _, suffix := range []string{".owner", ".login", ".session", "-wal", "-journal", "-shm"} {
		if _, e := os.Lstat(src + suffix); !os.IsNotExist(e) {
			return errors.New("use an offline snapshot produced by -backup, not a live database")
		}
	}
	u := url.URL{Scheme: "file", Path: src, RawQuery: "mode=ro&immutable=1&_pragma=trusted_schema(0)"}
	input, e := sql.Open("sqlite", u.String())
	if e != nil {
		return e
	}
	defer input.Close()
	var version int
	if e = input.QueryRow("PRAGMA user_version").Scan(&version); e != nil || (version != 1 && version != 2 && version != schemaVersion) {
		return errors.New("unsupported snapshot schema")
	}
	if e = reserve(dest); e != nil {
		return e
	}
	if _, e = input.Exec("VACUUM INTO ?", dest); e != nil {
		os.Remove(dest)
		return e
	}
	db, e := accessDB(dest)
	if e != nil {
		return e
	}
	defer db.Close()
	if e = migrate(db.DB); e != nil {
		return e
	}
	tx, e := db.Begin()
	if e != nil {
		return e
	}
	defer tx.Rollback()
	key := secret()
	if _, e = tx.Exec("UPDATE meta SET generation=?", secret()); e != nil {
		return e
	}
	if _, e = tx.Exec("UPDATE actors SET digest=? WHERE id=1 AND role='owner'", hash(key)); e != nil {
		return e
	}
	for _, q := range []string{
		"DELETE FROM invites", "DELETE FROM receipts",
		"UPDATE actors SET revoked=1,digest=NULL,reconnect_digest=NULL WHERE role='agent'",
		"UPDATE tasks SET demo=0,state='blocked',lease=lease+1,expiry=0,result=NULL WHERE state!='accepted'",
		"INSERT INTO events(at,actor,kind,task,message,revision) VALUES(unixepoch(),1,'restored',0,0,0)",
	} {
		if _, e = tx.Exec(q); e != nil {
			return e
		}
	}
	if e = tx.Commit(); e != nil {
		return e
	}
	if e = checkSchema(db.DB); e != nil {
		return e
	}
	_ = os.Remove(dest + ".login")
	_ = os.Remove(dest + ".session")
	return writeKey(dest+".owner", key)
}

func rebindOrigin(path, origin string) error {
	canonical, err := parseOrigin(origin)
	if err != nil {
		return err
	}
	a, _, err := openRoom(path, roomOpts{anyMode: true, inviteTTL: defaultInvite})
	if err != nil {
		return err
	}
	defer a.db.Close()
	if a.origin == "" {
		return errors.New("local databases have no hosted origin to rebind")
	}
	if a.origin == canonical {
		return errors.New("database is already bound to that origin")
	}
	if _, err = a.db.Exec("UPDATE meta SET origin=?", canonical); err != nil {
		return err
	}
	_ = os.Remove(a.path + ".session")
	_ = os.Remove(a.path + ".login")
	return nil
}
