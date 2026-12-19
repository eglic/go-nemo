// SPDX-License-Identifier: MIT

package web

import (
	"io/fs"
	"path/filepath"
	"testing"
)

func TestHistoryOrderingPinDelete(t *testing.T) {
	h, err := newHistory(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := h.Record("SELECT 2", "main"); err != nil {
		t.Fatal(err)
	}
	if err := h.Record("SELECT 1", "main"); err != nil {
		t.Fatal(err)
	}
	if err := h.Record("SELECT 1", "main"); err != nil {
		t.Fatal(err)
	}
	list := h.List()
	if len(list) != 2 || list[0].SQL != "SELECT 1" || list[0].N != 2 {
		t.Fatalf("ordering = %+v", list)
	}
	id := list[0].ID
	if err := h.Pin(id, true); err != nil {
		t.Fatal(err)
	}
	if err := h.Delete(id); err == nil {
		t.Fatal("deleted pinned entry")
	}
	if err := h.Pin(id, false); err != nil {
		t.Fatal(err)
	}
	if err := h.Delete(id); err != nil {
		t.Fatal(err)
	}
	if len(h.List()) != 1 {
		t.Fatalf("delete result = %+v", h.List())
	}
}

func TestHistoryCDATAAndPersist(t *testing.T) {
	dir := t.TempDir()
	h, err := newHistory(dir)
	if err != nil {
		t.Fatal(err)
	}
	sql := "SELECT ']]>' AS marker"
	if err := h.Record(sql, "main"); err != nil {
		t.Fatal(err)
	}
	re, err := newHistory(dir)
	if err != nil {
		t.Fatal(err)
	}
	if got := re.List(); len(got) != 1 || got[0].SQL != sql {
		t.Fatalf("persisted history = %+v", got)
	}
}

func TestPrefixNormalization(t *testing.T) {
	p, err := normalizePrefix("nss/")
	if err != nil || p != "/nss" {
		t.Fatalf("prefix = %q, %v", p, err)
	}
}

func TestIsQuerySQL(t *testing.T) {
	cases := []struct {
		sql      string
		query    bool
		readOnly bool
	}{
		{"SELECT 1", true, true},
		{"  with x as (select 1) select * from x", true, true},
		{"EXPLAIN SELECT 1", true, true},
		{"INSERT INTO t VALUES (1) RETURNING id", true, false},
		{"UPDATE t SET v = 'RETURNING' WHERE id = 1", false, false},
		{"SELECT 'RETURNING' AS marker", true, true},
		{"-- RETURNING\nINSERT INTO t VALUES (1)", false, false},
		{"INSERT INTO t VALUES ($$RETURNING$$)", false, false},
	}
	for _, tc := range cases {
		if got := IsQuerySQL(tc.sql); got != tc.query {
			t.Errorf("IsQuerySQL(%q) = %v, want %v", tc.sql, got, tc.query)
		}
		if got := IsReadOnlySQL(tc.sql); got != tc.readOnly {
			t.Errorf("IsReadOnlySQL(%q) = %v, want %v", tc.sql, got, tc.readOnly)
		}
	}
}

func TestCleanFolderPath(t *testing.T) {
	got, err := CleanFolderPath("wal/../data.nm")
	if err == nil || got != "" {
		t.Fatalf("traversal = %q, %v", got, err)
	}
	got, err = CleanFolderPath("wal/")
	if err != nil || got != "wal" {
		t.Fatalf("clean = %q, %v", got, err)
	}
}

func TestDevMaterializesFiles(t *testing.T) {
	dev := filepath.Join(t.TempDir(), "web-dev")
	fsys, err := resolveWebSource(dev)
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"head.html", "ui/files.html", "assets/ui-admin.js", "assets/nss-ui.js"} {
		if _, err := fs.Stat(fsys, name); err != nil {
			t.Fatalf("materialize %s: %v", name, err)
		}
	}
}
