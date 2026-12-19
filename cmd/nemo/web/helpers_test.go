// SPDX-License-Identifier: MIT

package web

import (
	"encoding/json"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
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

func TestHistoryJSONPersist(t *testing.T) {
	dir := t.TempDir()
	h, err := newHistory(dir)
	if err != nil {
		t.Fatal(err)
	}
	sql := "SELECT '\"quote\"', 'line\nbreak', '中文', ']]>' AS marker"
	if err := h.Record(sql, "app"); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(filepath.Join(dir, "history.json"))
	if err != nil {
		t.Fatalf("history.json not written: %v", err)
	}
	var doc struct {
		Version int `json:"version"`
		Entries []struct {
			Schema string `json:"schema"`
			SQL    string `json:"sql"`
		} `json:"entries"`
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatalf("history.json invalid: %v\n%s", err, raw)
	}
	if doc.Version != 1 || len(doc.Entries) != 1 || doc.Entries[0].Schema != "app" {
		t.Fatalf("history.json = %s", raw)
	}
	if strings.Contains(string(raw), "<?xml") || strings.Contains(string(raw), "<Query") || strings.Contains(string(raw), "<Notebook") {
		t.Fatalf("history.json still carries XML markup: %s", raw)
	}
	if _, err := os.Stat(filepath.Join(dir, "history.xml")); !os.IsNotExist(err) {
		t.Fatalf("legacy history.xml should not be created: %v", err)
	}
	re, err := newHistory(dir)
	if err != nil {
		t.Fatal(err)
	}
	if got := re.List(); len(got) != 1 || got[0].SQL != sql || got[0].Schema != "app" {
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
	for _, name := range []string{"head.html", "ui/files.html", "assets/js/ui-admin.js", "assets/js/nss-ui.js"} {
		if _, err := fs.Stat(fsys, name); err != nil {
			t.Fatalf("materialize %s: %v", name, err)
		}
	}
}
