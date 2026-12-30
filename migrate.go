package main

import (
	"database/sql"
	"errors"
	"fmt"
)

const schemaVersion = 3

func tableColumns(db *sql.DB, table string) (map[string]bool, error) {
	rows, err := db.Query("PRAGMA table_info(" + table + ")")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	cols := map[string]bool{}
	for rows.Next() {
		var cid int
		var name, ctype string
		var notnull, pk int
		var dflt sql.NullString
		if err = rows.Scan(&cid, &name, &ctype, &notnull, &dflt, &pk); err != nil {
			return nil, err
		}
		cols[name] = true
	}
	return cols, rows.Err()
}

func addColumn(db *sql.DB, table, column, decl string) error {
	cols, err := tableColumns(db, table)
	if err != nil {
		return err
	}
	if cols[column] {
		return nil
	}
	_, err = db.Exec("ALTER TABLE " + table + " ADD COLUMN " + column + " " + decl)
	return err
}

// migrate upgrades a recognized local v1 or hosted v2 database to schema 3.
// Unknown versions are refused without modification.
func migrate(db *sql.DB) error {
	var version int
	if err := db.QueryRow("PRAGMA user_version").Scan(&version); err != nil {
		return err
	}
	if version == schemaVersion {
		return nil
	}
	if version != 1 && version != 2 {
		return fmt.Errorf("unsupported schema version %d", version)
	}
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err = addColumnTx(tx, "meta", "origin", "TEXT NOT NULL DEFAULT ''"); err != nil {
		return err
	}
	if err = addColumnTx(tx, "actors", "reconnect_digest", "TEXT"); err != nil {
		return err
	}
	if err = addColumnTx(tx, "invites", "actor", "INTEGER"); err != nil {
		return err
	}
	if _, err = tx.Exec("CREATE UNIQUE INDEX IF NOT EXISTS actors_reconnect ON actors(reconnect_digest)"); err != nil {
		return err
	}
	if _, err = tx.Exec("PRAGMA user_version=3"); err != nil {
		return err
	}
	return tx.Commit()
}

func addColumnTx(tx *sql.Tx, table, column, decl string) error {
	rows, err := tx.Query("PRAGMA table_info(" + table + ")")
	if err != nil {
		return err
	}
	found := false
	for rows.Next() {
		var cid int
		var name, ctype string
		var notnull, pk int
		var dflt sql.NullString
		if err = rows.Scan(&cid, &name, &ctype, &notnull, &dflt, &pk); err != nil {
			rows.Close()
			return err
		}
		if name == column {
			found = true
		}
	}
	if err = rows.Err(); err != nil {
		rows.Close()
		return err
	}
	rows.Close()
	if found {
		return nil
	}
	_, err = tx.Exec("ALTER TABLE " + table + " ADD COLUMN " + column + " " + decl)
	return err
}

func storedOrigin(db *sql.DB) (string, error) {
	var origin string
	err := db.QueryRow("SELECT origin FROM meta").Scan(&origin)
	if errors.Is(err, sql.ErrNoRows) {
		return "", errors.New("missing workspace metadata")
	}
	return origin, err
}
