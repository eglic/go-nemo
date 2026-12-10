// SPDX-License-Identifier: MIT

package engine

import (
	"context"
	"fmt"
	"path/filepath"
	"testing"
)

func TestBTreeBuildLookupRange(t *testing.T) {
	dir := t.TempDir()
	pf, err := createPagedFile(dir + "/main.nm")
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	defer pf.close()

	var inputs []btreeBuildInput
	// Enough keys to force several leaf pages and at least one internal level.
	for i := 0; i < 900; i++ {
		inputs = append(inputs, btreeBuildInput{
			key:   indexValueKey(StringValue(fmt.Sprintf("key-%04d", i))),
			rowID: uint64(i + 1),
		})
	}
	root, _, err := pf.btreeBuild(inputs)
	if err != nil {
		t.Fatalf("build: %v", err)
	}

	// Verify exact lookups across leaf boundaries.
	for _, id := range []int{0, 1, 127, 128, 255, 256, 399} {
		got, err := pf.btreeLookup(root, indexValueKey(StringValue(fmt.Sprintf("key-%04d", id))))
		if err != nil {
			t.Fatalf("lookup %d: %v", id, err)
		}
		if len(got) != 1 || got[0] != uint64(id+1) {
			t.Fatalf("lookup %d = %v", id, got)
		}
	}

	p := &indexProbe{
		column: "v", op: "BETWEEN",
		lo: StringValue("key-0100"), hi: StringValue("key-0109"),
	}
	got, err := pf.btreeRange(root, p)
	if err != nil {
		t.Fatalf("range: %v", err)
	}
	if len(got) != 10 {
		t.Fatalf("range returned %d ids: %v", len(got), got)
	}
	for i, id := range got {
		if id != uint64(101+i) {
			t.Fatalf("range[%d] = %d, want %d", i, id, 101+i)
		}
	}

	// The root must be an internal node after this many keys.
	rp, err := pf.readPage(root)
	if err != nil {
		t.Fatalf("read root: %v", err)
	}
	rn, err := btreeNodeFromPage(rp)
	if err != nil {
		t.Fatalf("root node: %v", err)
	}
	if rn.kind != btreeInternal || !rn.root {
		t.Fatalf("root kind=%d root=%v", rn.kind, rn.root)
	}
}

func TestBTreeDuplicateKeysAndEmpty(t *testing.T) {
	pf, err := createPagedFile(t.TempDir() + "/main.nm")
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	defer pf.close()

	key := indexValueKey(Int32Value(7))
	inputs := []btreeBuildInput{
		{key: key, rowID: 3},
		{key: key, rowID: 1},
		{key: key, rowID: 2},
		{key: key, rowID: 2}, // duplicate row id must be ignored
	}
	root, _, err := pf.btreeBuild(inputs)
	if err != nil {
		t.Fatalf("build: %v", err)
	}
	got, err := pf.btreeLookup(root, key)
	if err != nil {
		t.Fatalf("lookup: %v", err)
	}
	if len(got) != 3 || got[0] != 1 || got[1] != 2 || got[2] != 3 {
		t.Fatalf("duplicate keys = %v", got)
	}

	emptyRoot, _, err := pf.btreeBuild(nil)
	if err != nil {
		t.Fatalf("empty build: %v", err)
	}
	ep, err := pf.readPage(emptyRoot)
	if err != nil {
		t.Fatalf("read empty root: %v", err)
	}
	en, err := btreeNodeFromPage(ep)
	if err != nil {
		t.Fatalf("empty node: %v", err)
	}
	if en.kind != btreeLeaf || len(en.entries) != 0 {
		t.Fatalf("empty tree = %+v", en)
	}
}

func TestBTreeSurvivesReopen(t *testing.T) {
	path := t.TempDir() + "/main.nm"
	pf, err := createPagedFile(path)
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	var inputs []btreeBuildInput
	for i := 0; i < 200; i++ {
		inputs = append(inputs, btreeBuildInput{
			key:   indexValueKey(Int32Value(int32(i))),
			rowID: uint64(i + 1),
		})
	}
	root, _, err := pf.btreeBuild(inputs)
	if err != nil {
		t.Fatalf("build: %v", err)
	}
	if err := pf.close(); err != nil {
		t.Fatalf("close: %v", err)
	}

	reopened, err := openPagedFile(path)
	if err != nil {
		t.Fatalf("reopen: %v", err)
	}
	defer reopened.close()
	got, err := reopened.btreeLookup(root, indexValueKey(Int32Value(199)))
	if err != nil {
		t.Fatalf("lookup after reopen: %v", err)
	}
	if len(got) != 1 || got[0] != 200 {
		t.Fatalf("reopened lookup = %v", got)
	}
}

func TestBTreeUsedForCommittedQueries(t *testing.T) {
	dir := t.TempDir()
	db, err := Open(dir)
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	defer db.Close()
	for _, sql := range []string{
		"CREATE TABLE bt (id INTEGER PRIMARY KEY, v VARCHAR(1024))",
		"CREATE INDEX bt_v ON bt(v)",
		"INSERT INTO bt VALUES (1, 'alpha')",
		"INSERT INTO bt VALUES (2, 'beta')",
		"INSERT INTO bt VALUES (3, 'alpha')",
	} {
		if _, err := db.Exec(context.Background(), sql, nil); err != nil {
			t.Fatalf("exec %q: %v", sql, err)
		}
	}
	if err := db.Checkpoint(); err != nil {
		t.Fatalf("checkpoint: %v", err)
	}
	idx := db.indexes["bt_v"]
	if !validPageID(idx.RootPage) {
		t.Fatalf("index has no B+ tree root: %d", idx.RootPage)
	}
	// Force the hash cache away: a committed query must still find both
	// duplicate-key rows through the tree.
	db.tables["bt"].indexCache = nil
	rs, err := db.Query(context.Background(), "SELECT id FROM bt WHERE v = 'alpha'", nil)
	if err != nil {
		t.Fatalf("query: %v", err)
	}
	if len(rs.Rows) != 2 {
		t.Fatalf("tree query returned %d rows, want 2: %v", len(rs.Rows), rs.Rows)
	}
}

func TestVersionLogSurvivesReopen(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "db")
	opts := OpenOptions{PersistVersions: true}
	db, err := OpenWithOptions(dir, opts)
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	for _, sql := range []string{
		"CREATE TABLE vl (id INTEGER PRIMARY KEY, v VARCHAR(1024))",
		"INSERT INTO vl VALUES (1, 'a')",
		"INSERT INTO vl VALUES (2, 'b')",
	} {
		if _, err := db.Exec(context.Background(), sql, nil); err != nil {
			t.Fatalf("exec %q: %v", sql, err)
		}
	}
	if _, err := db.Exec(context.Background(), "UPDATE vl SET v='c' WHERE id=1", nil); err != nil {
		t.Fatalf("update: %v", err)
	}
	if db.loadVersionLogRoot() == 0 {
		t.Fatal("version log root was not persisted")
	}
	before := db.tables["vl"].versionStore().countChains()
	if err := db.Close(); err != nil {
		t.Fatalf("close: %v", err)
	}

	reopened, err := OpenWithOptions(dir, opts)
	if err != nil {
		t.Fatalf("reopen: %v", err)
	}
	defer reopened.Close()
	rs, err := reopened.Query(context.Background(), "SELECT id, v FROM vl ORDER BY id", nil)
	if err != nil {
		t.Fatalf("query: %v", err)
	}
	if len(rs.Rows) != 2 {
		t.Fatalf("rows after reopen = %d, want 2", len(rs.Rows))
	}
	// The version chain should be restored, not collapsed to one seed version.
	after := reopened.tables["vl"].versionStore().countChains()
	if before != after {
		t.Fatalf("version chains: before close=%d, after open=%d", before, after)
	}
}
