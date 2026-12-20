package main

import (
	"path/filepath"
	"testing"
)

func TestRuntime(t *testing.T) {
	a, _, e := openDB(filepath.Join(t.TempDir(), "demo.db"), true)
	if e != nil {
		t.Fatal(e)
	}
	defer a.db.Close()
	var v string
	if e = a.db.QueryRow("SELECT sqlite_version()").Scan(&v); e != nil {
		t.Fatal(e)
	}
	t.Log("SQLite", v)
}
