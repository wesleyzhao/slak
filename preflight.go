package main

import (
	"database/sql"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/url"
	"os"
	"path/filepath"
	"sync"
)

// These optional indexes are also present in older workspaces opened by
// the public launcher. Compare their actual definitions, not just names.
const startupIndexes = `CREATE INDEX IF NOT EXISTS message_parent_id ON messages(parent,id);
CREATE INDEX IF NOT EXISTS message_replies ON messages(id DESC) WHERE parent IS NOT NULL;
CREATE INDEX IF NOT EXISTS task_by_message ON tasks(message,id);
CREATE INDEX IF NOT EXISTS result_by_message ON revisions(result)`

var errUnknownSchema = errors.New("unrecognized workspace schema: stop and verify the source build and schema before upgrading")
var errPreflight = errors.New("preflight refused: use a stopped, private, intact public workspace or snapshot without sidecars")

// Retain exact SQL, including constraints and implicit indexes. Root page
// numbers and catalog order may change when SQLite makes a snapshot.
type catalogEntry struct{ kind, name, table, ddl string }
type catalog map[catalogEntry]bool

func readCatalog(db schemaReader) (catalog, error) {
	rows, err := db.Query("SELECT type,name,tbl_name,coalesce(sql,'') FROM main.sqlite_schema")
	if err != nil {
		return nil, errUnknownSchema
	}
	defer rows.Close()
	items := make(catalog)
	for rows.Next() {
		var item catalogEntry
		if rows.Scan(&item.kind, &item.name, &item.table, &item.ddl) != nil || items[item] {
			return nil, errUnknownSchema
		}
		items[item] = true
	}
	return items, rows.Err()
}

// Build references once, entirely in memory, using the same embedded DDL
// and SQLite engine as a new workspace. Slot zero holds optional indexes.
var publicCatalogs = sync.OnceValues(func() ([3]catalog, error) {
	var known [3]catalog
	db, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		return known, err
	}
	defer db.Close()
	tx, err := db.Begin()
	if err != nil {
		return known, err
	}
	defer tx.Rollback()
	schema, err := files.ReadFile("schema.sql")
	if err != nil {
		return known, err
	}
	if _, err = tx.Exec(string(schema)); err != nil {
		return known, err
	}
	if known[1], err = readCatalog(tx); err != nil {
		return known, err
	}
	if err = migrateChannels(tx); err != nil {
		return known, err
	}
	if known[2], err = readCatalog(tx); err != nil {
		return known, err
	}
	if _, err = tx.Exec(startupIndexes); err != nil {
		return known, err
	}
	if known[0], err = readCatalog(tx); err != nil {
		return known, err
	}
	for entry := range known[2] {
		delete(known[0], entry)
	}
	return known, nil
})

func publicVersion(db schemaReader) (int, error) {
	var version, appID int
	if db.QueryRow("PRAGMA application_id").Scan(&appID) != nil || appID != 0 {
		return 0, errUnknownSchema
	}
	if db.QueryRow("PRAGMA user_version").Scan(&version) != nil || (version != 1 && version != 2) {
		return 0, errUnknownSchema
	}
	known, err := publicCatalogs()
	if err != nil {
		return 0, errUnknownSchema
	}
	actual, err := readCatalog(db)
	if err != nil {
		return 0, errUnknownSchema
	}
	for index := range known[0] {
		delete(actual, index)
	}
	if !maps.Equal(actual, known[version]) {
		return 0, errUnknownSchema
	}
	return version, nil
}

func offlineDB(path string) (*sql.DB, error) {
	u := url.URL{Scheme: "file", Path: path, RawQuery: "mode=ro&immutable=1&_pragma=trusted_schema(0)"}
	return sql.Open("sqlite", u.String())
}

func preflight(path string) (string, error) {
	abs, err := filepath.Abs(path)
	if err != nil || !privateFile(abs) {
		return "", errPreflight
	}
	lock, err := acquire(abs)
	if err != nil {
		return "", errPreflight
	}
	defer lock.Close()
	for _, suffix := range []string{"-wal", "-shm", "-journal"} {
		if _, err := os.Lstat(abs + suffix); !os.IsNotExist(err) {
			return "", errPreflight
		}
	}
	db, err := offlineDB(abs)
	if err != nil {
		return "", errPreflight
	}
	defer db.Close()
	version, err := publicVersion(db)
	if err != nil {
		return "", errUnknownSchema
	}
	if checkSchema(db) != nil {
		return "", errPreflight
	}
	var integrity string
	if db.QueryRow("PRAGMA integrity_check").Scan(&integrity) != nil || integrity != "ok" {
		return "", errPreflight
	}
	var messages, tasks, revisions, decisions, events, receipts int64
	err = db.QueryRow(`SELECT (SELECT count(*) FROM messages), (SELECT count(*) FROM tasks),
 (SELECT count(*) FROM revisions), (SELECT count(*) FROM decisions),
 (SELECT count(*) FROM events), (SELECT count(*) FROM receipts)
 WHERE (SELECT count(*) FROM meta)=1 AND EXISTS(SELECT 1 FROM actors WHERE id=1 AND role='owner')`).
		Scan(&messages, &tasks, &revisions, &decisions, &events, &receipts)
	if err != nil {
		return "", errPreflight
	}
	status := "current"
	if version == 1 {
		status = "eligible"
	}
	return fmt.Sprintf("schema=public-v%d user_version=%d upgrade=%s\nintegrity=ok foreign_keys=ok\nmessages=%d tasks=%d revisions=%d decisions=%d events=%d receipts=%d",
		version, version, status, messages, tasks, revisions, decisions, events, receipts), nil
}

// Called with the workspace lock held, before opening the writable connection.
// Immutable reads ignore WAL frames. On a crash restart, recover a private
// scratch copy first so an unknown catalog cannot cause a source checkpoint.
func checkBeforeOpen(path string) error {
	if _, err := os.Lstat(path + "-journal"); !os.IsNotExist(err) {
		return errUnknownSchema
	}
	var db *sql.DB
	var err error
	wal, statErr := os.Lstat(path + "-wal")
	switch {
	case os.IsNotExist(statErr):
		db, err = offlineDB(path)
	case statErr != nil || !wal.Mode().IsRegular() || !privateFile(path+"-wal"):
		return errUnknownSchema
	default:
		dir, e := os.MkdirTemp(filepath.Dir(path), ".slak-recovery-*")
		if e != nil {
			return errUnknownSchema
		}
		defer os.RemoveAll(dir)
		copyPath := filepath.Join(dir, "room.db")
		for _, suffix := range []string{"", "-wal"} {
			if copyPrivateFile(path+suffix, copyPath+suffix) != nil {
				return errUnknownSchema
			}
		}
		u := url.URL{Scheme: "file", Path: copyPath, RawQuery: "mode=rw&_pragma=trusted_schema(0)"}
		db, err = sql.Open("sqlite", u.String())
	}
	if err != nil {
		return errUnknownSchema
	}
	defer db.Close()
	_, err = publicVersion(db)
	return err
}

func copyPrivateFile(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return err
	}
	_, err = io.Copy(out, in)
	return errors.Join(err, out.Close())
}
