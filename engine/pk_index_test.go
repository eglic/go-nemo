// SPDX-License-Identifier: MIT

package engine

import (
	"context"
	"strings"
	"testing"
)

func TestSingleColumnPrimaryKeyIndex(t *testing.T) {
	db, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	ctx := context.Background()
	if _, err := db.Exec(ctx, "CREATE TABLE pk (id INTEGER PRIMARY KEY, v INTEGER)", nil); err != nil {
		t.Fatal(err)
	}
	name := hiddenUniqueIndexName("pk", "id")
	d := db
	d.mu.RLock()
	idx := d.indexes[name]
	d.mu.RUnlock()
	if idx == nil || !idx.Unique || idx.Column != "id" {
		t.Fatalf("pk index = %+v", idx)
	}
	for i := 0; i < 300; i++ {
		if _, err := db.Exec(ctx, "INSERT INTO pk (id, v) VALUES (?, ?)", []any{int64(i), int64(i * 2)}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := db.Exec(ctx, "INSERT INTO pk (id, v) VALUES (1, 9)", nil); err == nil {
		t.Fatal("duplicate primary key accepted")
	}
	if err := db.Checkpoint(); err != nil {
		t.Fatal(err)
	}
	d.mu.RLock()
	root := d.indexes[name].RootPage
	d.mu.RUnlock()
	if !validPageID(root) {
		t.Fatalf("pk index root not published after checkpoint: %d", root)
	}
	rs, err := db.Query(ctx, "SELECT v FROM pk WHERE id = 150", nil)
	if err != nil || len(rs.Rows) != 1 || rs.Rows[0][0].I != 300 {
		t.Fatalf("pk lookup = %+v (err %v)", rs.Rows, err)
	}
}

func TestCompositePrimaryKeyIndex(t *testing.T) {
	dir := t.TempDir()
	db, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if _, err := db.Exec(ctx, "CREATE TABLE cpk (a INTEGER, b INTEGER, v INTEGER, PRIMARY KEY (a, b))", nil); err != nil {
		t.Fatal(err)
	}
	db.mu.RLock()
	var idx *IndexMeta
	for _, candidate := range db.indexes {
		if candidate.Table == "cpk" {
			idx = candidate
		}
	}
	db.mu.RUnlock()
	if idx == nil || !sameColumns(idx.columns(), []string{"a", "b"}) {
		t.Fatalf("composite pk index = %+v", idx)
	}
	for i := 0; i < 200; i++ {
		if _, err := db.Exec(ctx, "INSERT INTO cpk VALUES (?, ?, ?)", []any{int64(i), int64(i % 10), int64(i)}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := db.Exec(ctx, "INSERT INTO cpk VALUES (1, 1, 9)", nil); err == nil {
		t.Fatal("duplicate composite primary key accepted")
	}
	if err := db.Checkpoint(); err != nil {
		t.Fatal(err)
	}
	check := func(a, b, want int64) {
		t.Helper()
		rs, err := db.Query(ctx, "SELECT v FROM cpk WHERE a = ? AND b = ?", []any{a, b})
		if err != nil || len(rs.Rows) != 1 || rs.Rows[0][0].I != want {
			t.Fatalf("lookup (%d,%d) = %+v (err %v)", a, b, rs.Rows, err)
		}
	}
	check(1, 1, 1)
	check(150, 0, 150)
	// Cache-maintained updates/deletes must move/remove the composite key.
	if _, err := db.Exec(ctx, "UPDATE cpk SET b = 99 WHERE a = 1 AND b = 1", nil); err != nil {
		t.Fatal(err)
	}
	if rs, err := db.Query(ctx, "SELECT v FROM cpk WHERE a = 1 AND b = 1", nil); err != nil || len(rs.Rows) != 0 {
		t.Fatalf("stale composite key rows = %v (err %v)", rs.Rows, err)
	}
	check(1, 99, 1)
	if _, err := db.Exec(ctx, "DELETE FROM cpk WHERE a = 150 AND b = 0", nil); err != nil {
		t.Fatal(err)
	}
	if rs, err := db.Query(ctx, "SELECT v FROM cpk WHERE a = 150 AND b = 0", nil); err != nil || len(rs.Rows) != 0 {
		t.Fatalf("deleted composite key rows = %v (err %v)", rs.Rows, err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	db, err = Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	check(1, 99, 1)
}

func TestJSONPrototypeKeyAutoUniqueIndex(t *testing.T) {
	db, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	ctx := context.Background()
	if _, err := db.Exec(ctx, "CREATE JSON TABLE jk PROTOTYPE { id: BIGINT REQUIRED PRIMARY KEY, v: BIGINT }", nil); err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{
		"INSERT INTO jk (id, v) VALUES (1, 10)",
		"INSERT INTO jk (id, v) VALUES (2, 20)",
	} {
		if _, err := db.Exec(ctx, q, nil); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	if _, err := db.Exec(ctx, "INSERT INTO jk (id, v) VALUES (1, 30)", nil); err == nil || !strings.Contains(err.Error(), "duplicate key") {
		t.Fatalf("duplicate JSON key error = %v", err)
	}
	rs, err := db.Query(ctx, "SELECT v FROM jk WHERE id = 2", nil)
	if err != nil || len(rs.Rows) != 1 || rs.Rows[0][0].I != 20 {
		t.Fatalf("json key lookup = %+v (err %v)", rs.Rows, err)
	}
	// The auto index is hidden from dumps.
	for _, idx := range db.jsonCollectionsIfAny()[0].Indexes {
		if strings.HasPrefix(idx.Name, hiddenJSONKeyIndexPrefix) {
			return
		}
	}
	t.Fatal("JSON prototype key index missing")
}

func TestCompositePrimaryKeyPrefix(t *testing.T) {
	db, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	ctx := context.Background()
	if _, err := db.Exec(ctx, "CREATE TABLE cp (a INTEGER, b INTEGER, v INTEGER, PRIMARY KEY (a, b))", nil); err != nil {
		t.Fatal(err)
	}
	for a := 0; a < 5; a++ {
		for b := 0; b < 10; b++ {
			if _, err := db.Exec(ctx, "INSERT INTO cp VALUES (?, ?, ?)", []any{int64(a), int64(b), int64(a*10 + b)}); err != nil {
				t.Fatal(err)
			}
		}
	}
	// Prefix WHERE a=? must use the composite index (10 rows for a=3).
	rs, err := db.Query(ctx, "SELECT count(*) FROM cp WHERE a = 3", nil)
	if err != nil || rs.Rows[0][0].I != 10 {
		t.Fatalf("prefix count = %v (err %v)", rs.Rows, err)
	}
	stmt, err := parseX("SELECT v FROM cp WHERE a = 3")
	if err != nil {
		t.Fatal(err)
	}
	cand, table := db.indexCandidates(stmt.(*xselect), nil, nil, &evalEnv{db: db})
	if table != "cp" || len(cand) != 10 {
		t.Fatalf("prefix candidates = %d for %q, want 10", len(cand), table)
	}
	// Checkpoint publishes the B+ tree; the same prefix must scan the tree.
	if err := db.Checkpoint(); err != nil {
		t.Fatal(err)
	}
	cand, table = db.indexCandidates(stmt.(*xselect), nil, nil, &evalEnv{db: db})
	if table != "cp" || len(cand) != 10 {
		t.Fatalf("tree prefix candidates = %d for %q, want 10", len(cand), table)
	}
	// Full key still resolves exactly one row.
	rs, err = db.Query(ctx, "SELECT v FROM cp WHERE a = 3 AND b = 4", nil)
	if err != nil || len(rs.Rows) != 1 || rs.Rows[0][0].I != 34 {
		t.Fatalf("full key = %v (err %v)", rs.Rows, err)
	}
}

func TestCreateCompositeIndex(t *testing.T) {
	db, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	ctx := context.Background()
	if _, err := db.Exec(ctx, "CREATE TABLE ci (a INTEGER, b INTEGER, c INTEGER)", nil); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(ctx, "CREATE INDEX ix_ab ON ci(a,b)", nil); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 20; i++ {
		if _, err := db.Exec(ctx, "INSERT INTO ci VALUES (?, ?, ?)", []any{int64(i % 4), int64(i / 4), int64(i)}); err != nil {
			t.Fatal(err)
		}
	}
	rs, err := db.Query(ctx, "SELECT count(*) FROM ci WHERE a = 2 AND b = 1", nil)
	if err != nil || rs.Rows[0][0].I != 1 {
		t.Fatalf("multi-column index lookup = %v (err %v)", rs.Rows, err)
	}
	stmt, _ := parseX("SELECT c FROM ci WHERE a = 2")
	cand, table := db.indexCandidates(stmt.(*xselect), nil, nil, &evalEnv{db: db})
	if table != "ci" || len(cand) != 5 {
		t.Fatalf("prefix candidates = %d for %q, want 5", len(cand), table)
	}
	cat, err := db.Catalog(ctx)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, idx := range cat.Indexes {
		if idx.Name == "ix_ab" {
			found = len(idx.Columns) == 2 && idx.Columns[0] == "a" && idx.Columns[1] == "b"
		}
	}
	if !found {
		t.Fatalf("catalog index columns = %+v", cat.Indexes)
	}
	if _, err := db.Exec(ctx, "CREATE UNIQUE INDEX ux_ab ON ci(a,b)", nil); err != nil {
		t.Fatalf("composite UNIQUE index rejected: %v", err)
	}
}

func TestCompositePrefixTailRange(t *testing.T) {
	db, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	ctx := context.Background()
	if _, err := db.Exec(ctx, "CREATE TABLE tr (a INTEGER, b INTEGER, v INTEGER, PRIMARY KEY (a, b))", nil); err != nil {
		t.Fatal(err)
	}
	for a := 0; a < 3; a++ {
		for b := 0; b < 10; b++ {
			if _, err := db.Exec(ctx, "INSERT INTO tr VALUES (?, ?, ?)", []any{int64(a), int64(b), int64(a*100 + b)}); err != nil {
				t.Fatal(err)
			}
		}
	}
	count := func(sql string, args []any) int64 {
		t.Helper()
		rs, err := db.Query(ctx, sql, args)
		if err != nil || len(rs.Rows) != 1 {
			t.Fatalf("%s: %v %v", sql, rs, err)
		}
		return rs.Rows[0][0].I
	}
	if got := count("SELECT count(*) FROM tr WHERE a = 1 AND b >= 5", nil); got != 5 {
		t.Fatalf("b>=5 count = %d", got)
	}
	if got := count("SELECT count(*) FROM tr WHERE a = 1 AND b BETWEEN 2 AND 4", nil); got != 3 {
		t.Fatalf("b between count = %d", got)
	}
	// Both the cache path and the tree path must use the index.
	stmt, _ := parseX("SELECT v FROM tr WHERE a = 1 AND b > 6")
	cand, table := db.indexCandidates(stmt.(*xselect), nil, nil, &evalEnv{db: db})
	if table != "tr" || len(cand) != 3 {
		t.Fatalf("cache tail candidates = %d for %q, want 3", len(cand), table)
	}
	if err := db.Checkpoint(); err != nil {
		t.Fatal(err)
	}
	cand, table = db.indexCandidates(stmt.(*xselect), nil, nil, &evalEnv{db: db})
	if table != "tr" || len(cand) != 3 {
		t.Fatalf("tree tail candidates = %d for %q, want 3", len(cand), table)
	}
	if got := count("SELECT count(*) FROM tr WHERE a = 1 AND b > 6", nil); got != 3 {
		t.Fatalf("tree tail count = %d", got)
	}
}

func TestCompositeUniqueIndex(t *testing.T) {
	db, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	ctx := context.Background()
	if _, err := db.Exec(ctx, "CREATE TABLE cu (a INTEGER, b INTEGER, v INTEGER)", nil); err != nil {
		t.Fatal(err)
	}
	for _, row := range [][3]int64{{1, 1, 1}, {1, 1, 2}} {
		if _, err := db.Exec(ctx, "INSERT INTO cu VALUES (?, ?, ?)", []any{row[0], row[1], row[2]}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := db.Exec(ctx, "CREATE UNIQUE INDEX ux_cu ON cu(a,b)", nil); err == nil || !strings.Contains(err.Error(), "duplicate") {
		t.Fatalf("duplicate backfill error = %v", err)
	}
	if _, err := db.Exec(ctx, "DELETE FROM cu WHERE v = 2", nil); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(ctx, "CREATE UNIQUE INDEX ux_cu ON cu(a,b)", nil); err != nil {
		t.Fatalf("create unique index: %v", err)
	}
	if _, err := db.Exec(ctx, "INSERT INTO cu VALUES (1, 1, 3)", nil); err == nil || !strings.Contains(err.Error(), "UNIQUE") {
		t.Fatalf("duplicate insert error = %v", err)
	}
	if _, err := db.Exec(ctx, "INSERT INTO cu VALUES (2, 2, 4)", nil); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(ctx, "UPDATE cu SET a = 1, b = 1 WHERE a = 2 AND b = 2", nil); err == nil || !strings.Contains(err.Error(), "UNIQUE") {
		t.Fatalf("duplicate update error = %v", err)
	}
	if _, err := db.Exec(ctx, "DROP INDEX ux_cu", nil); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(ctx, "INSERT INTO cu VALUES (1, 1, 5)", nil); err != nil {
		t.Fatalf("insert after drop: %v", err)
	}
}

func TestIncrementalIndexMaintenance(t *testing.T) {
	dir := t.TempDir()
	db, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if _, err := db.Exec(ctx, "CREATE TABLE inc (id INTEGER PRIMARY KEY, v INTEGER)", nil); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(ctx, "INSERT INTO inc VALUES (1, 10), (2, 20), (3, 30)", nil); err != nil {
		t.Fatal(err)
	}
	if err := db.Checkpoint(); err != nil {
		t.Fatal(err)
	}
	name := hiddenUniqueIndexName("inc", "id")
	root := func() uint64 {
		db.mu.RLock()
		r := db.indexes[name].RootPage
		db.mu.RUnlock()
		return r
	}
	if !validPageID(root()) {
		t.Fatalf("index root not published: %d", root())
	}
	// Small commits keep the tree valid (incremental maintenance).
	for id := 4; id <= 8; id++ {
		if _, err := db.Exec(ctx, "INSERT INTO inc VALUES (?, ?)", []any{int64(id), int64(id * 10)}); err != nil {
			t.Fatal(err)
		}
		if !validPageID(root()) {
			t.Fatalf("insert %d invalidated the index root", id)
		}
		if rs, err := db.Query(ctx, "SELECT v FROM inc WHERE id = ?", []any{id}); err != nil || len(rs.Rows) != 1 {
			t.Fatalf("lookup %d = %v (err %v)", id, rs.Rows, err)
		}
	}
	if _, err := db.Exec(ctx, "UPDATE inc SET id = 99 WHERE id = 8", nil); err != nil {
		t.Fatal(err)
	}
	if !validPageID(root()) {
		t.Fatal("update invalidated the index root")
	}
	if rs, err := db.Query(ctx, "SELECT v FROM inc WHERE id = 8", nil); err != nil || len(rs.Rows) != 0 {
		t.Fatalf("stale key after update: %v (err %v)", rs.Rows, err)
	}
	if rs, err := db.Query(ctx, "SELECT v FROM inc WHERE id = 99", nil); err != nil || len(rs.Rows) != 1 {
		t.Fatalf("new key after update: %v (err %v)", rs.Rows, err)
	}
	if _, err := db.Exec(ctx, "DELETE FROM inc WHERE id = 99", nil); err != nil {
		t.Fatal(err)
	}
	if !validPageID(root()) {
		t.Fatal("delete invalidated the index root")
	}
	if rs, err := db.Query(ctx, "SELECT v FROM inc WHERE id = 99", nil); err != nil || len(rs.Rows) != 0 {
		t.Fatalf("deleted key still indexed: %v (err %v)", rs.Rows, err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	db, err = Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if rs, err := db.Query(ctx, "SELECT v FROM inc WHERE id = 7", nil); err != nil || len(rs.Rows) != 1 {
		t.Fatalf("after reopen: %v (err %v)", rs.Rows, err)
	}
}

func TestCompositeSkippedColumnFilters(t *testing.T) {
	db, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	ctx := context.Background()
	if _, err := db.Exec(ctx, "CREATE TABLE sk (a INTEGER, b INTEGER, c INTEGER, v INTEGER)", nil); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(ctx, "CREATE INDEX ix_sk ON sk(a,b,c)", nil); err != nil {
		t.Fatal(err)
	}
	for a := 0; a < 3; a++ {
		for b := 0; b < 4; b++ {
			for c := 0; c < 5; c++ {
				if _, err := db.Exec(ctx, "INSERT INTO sk VALUES (?, ?, ?, ?)", []any{int64(a), int64(b), int64(c), int64(a*100 + b*10 + c)}); err != nil {
					t.Fatal(err)
				}
			}
		}
	}
	check := func(sql string, want int) {
		t.Helper()
		rs, err := db.Query(ctx, sql, nil)
		if err != nil || len(rs.Rows) != 1 || int(rs.Rows[0][0].I) != want {
			t.Fatalf("%s = %v (err %v), want %d", sql, rs.Rows, err, want)
		}
	}
	check("SELECT count(*) FROM sk WHERE a = 1 AND c = 3", 4)
	check("SELECT count(*) FROM sk WHERE a = 1 AND b = 1 AND c >= 3", 2)
	// White-box: skipped-column equality/range must turn into index candidates.
	stmt, _ := parseX("SELECT v FROM sk WHERE a = 1 AND c = 3")
	cand, table := db.indexCandidates(stmt.(*xselect), nil, nil, &evalEnv{db: db})
	if table != "sk" || len(cand) != 4 {
		t.Fatalf("cache skip candidates = %d for %q, want 4", len(cand), table)
	}
	if err := db.Checkpoint(); err != nil {
		t.Fatal(err)
	}
	cand, table = db.indexCandidates(stmt.(*xselect), nil, nil, &evalEnv{db: db})
	if table != "sk" || len(cand) != 4 {
		t.Fatalf("tree skip candidates = %d for %q, want 4", len(cand), table)
	}
	stmt, _ = parseX("SELECT v FROM sk WHERE a = 1 AND b = 1 AND c >= 3")
	cand, _ = db.indexCandidates(stmt.(*xselect), nil, nil, &evalEnv{db: db})
	if len(cand) != 2 {
		t.Fatalf("tree tail candidates = %d, want 2", len(cand))
	}
}

func TestPointUpdateDeleteWithIndex(t *testing.T) {
	db, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	ctx := context.Background()
	if _, err := db.Exec(ctx, "CREATE TABLE pd (id INTEGER PRIMARY KEY, v INTEGER)", nil); err != nil {
		t.Fatal(err)
	}
	for i := 1; i <= 200; i++ {
		if _, err := db.Exec(ctx, "INSERT INTO pd VALUES (?, ?)", []any{int64(i), int64(i)}); err != nil {
			t.Fatal(err)
		}
	}
	res, err := db.Exec(ctx, "UPDATE pd SET v = 999 WHERE id = 42", nil)
	if err != nil || res.RowsAffected != 1 {
		t.Fatalf("point update = %+v (err %v)", res, err)
	}
	rs, err := db.Query(ctx, "SELECT v FROM pd WHERE id = 42", nil)
	if err != nil || len(rs.Rows) != 1 || rs.Rows[0][0].I != 999 {
		t.Fatalf("after update = %v (err %v)", rs.Rows, err)
	}
	res, err = db.Exec(ctx, "DELETE FROM pd WHERE id = 42", nil)
	if err != nil || res.RowsAffected != 1 {
		t.Fatalf("point delete = %+v (err %v)", res, err)
	}
	rs, err = db.Query(ctx, "SELECT v FROM pd WHERE id = 42", nil)
	if err != nil || len(rs.Rows) != 0 {
		t.Fatalf("after delete = %v (err %v)", rs.Rows, err)
	}
	if got := countRows(t, db, "SELECT v FROM pd"); got != 199 {
		t.Fatalf("row count = %d", got)
	}
}

func (d *DB) debugRoots(table string) (uint64, uint64) {
	d.mu.RLock()
	defer d.mu.RUnlock()
	t := d.tables[table]
	if t == nil {
		return 0, 0
	}
	var idxRoot uint64
	for _, idx := range d.indexes {
		if idx.Table == table {
			idxRoot = idx.RootPage
			break
		}
	}
	return t.RootPage, idxRoot
}

func TestUpdateNoOpSkipsRewrite(t *testing.T) {
	db, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	ctx := context.Background()
	if _, err := db.Exec(ctx, "CREATE TABLE np (id INTEGER PRIMARY KEY, v INTEGER)", nil); err != nil {
		t.Fatal(err)
	}
	for i := 1; i <= 50; i++ {
		if _, err := db.Exec(ctx, "INSERT INTO np VALUES (?, ?)", []any{int64(i), int64(i)}); err != nil {
			t.Fatal(err)
		}
	}
	if err := db.Checkpoint(); err != nil {
		t.Fatal(err)
	}
	tableRoot, indexRoot := db.debugRoots("np")
	res, err := db.Exec(ctx, "UPDATE np SET v = v WHERE id = 7", nil)
	if err != nil || res.RowsAffected != 1 {
		t.Fatalf("no-op update = %+v (err %v)", res, err)
	}
	tableRoot2, indexRoot2 := db.debugRoots("np")
	if tableRoot2 != tableRoot || indexRoot2 != indexRoot {
		t.Fatalf("no-op update rewrote pages: table %d->%d index %d->%d", tableRoot, tableRoot2, indexRoot, indexRoot2)
	}
	rs, err := db.Query(ctx, "SELECT v FROM np WHERE id = 7", nil)
	if err != nil || len(rs.Rows) != 1 || rs.Rows[0][0].I != 7 {
		t.Fatalf("no-op row = %v (err %v)", rs.Rows, err)
	}
}

func TestUniqueKeySwapUpdate(t *testing.T) {
	db, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	ctx := context.Background()
	if _, err := db.Exec(ctx, "CREATE TABLE us (a INTEGER UNIQUE, v INTEGER)", nil); err != nil {
		t.Fatal(err)
	}
	for _, row := range [][2]int64{{1, 10}, {2, 20}} {
		if _, err := db.Exec(ctx, "INSERT INTO us VALUES (?, ?)", []any{row[0], row[1]}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := db.Exec(ctx, "UPDATE us SET a = 3 - a", nil); err != nil {
		t.Fatalf("swap update: %v", err)
	}
	rs, err := db.Query(ctx, "SELECT a FROM us ORDER BY a", nil)
	if err != nil || len(rs.Rows) != 2 || rs.Rows[0][0].I != 1 || rs.Rows[1][0].I != 2 {
		t.Fatalf("after swap = %v (err %v)", rs.Rows, err)
	}
	if _, err := db.Exec(ctx, "UPDATE us SET a = 2 WHERE a = 1", nil); err == nil || !strings.Contains(err.Error(), "UNIQUE") {
		t.Fatalf("duplicate update error = %v", err)
	}
}

func TestExplicitTxDMLCandidates(t *testing.T) {
	db, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	ctx := context.Background()
	if _, err := db.Exec(ctx, "CREATE TABLE et (id INTEGER PRIMARY KEY, v INTEGER)", nil); err != nil {
		t.Fatal(err)
	}
	for i := 1; i <= 100; i++ {
		if _, err := db.Exec(ctx, "INSERT INTO et VALUES (?, ?)", []any{int64(i), int64(i)}); err != nil {
			t.Fatal(err)
		}
	}
	tx, err := db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	// Two updates in one transaction: the second WHERE matches only the value
	// written by the first (the shared tree still holds the old value).
	if _, err := tx.Exec(ctx, "UPDATE et SET v = 555 WHERE id = 1", nil); err != nil {
		t.Fatal(err)
	}
	res, err := tx.Exec(ctx, "UPDATE et SET v = 777 WHERE v = 555", nil)
	if err != nil || res.RowsAffected != 1 {
		t.Fatalf("chained update = %+v (err %v)", res, err)
	}
	// Inserted-in-transaction rows are dirty and must be reachable by WHERE.
	if _, err := tx.Exec(ctx, "INSERT INTO et VALUES (999, 999)", nil); err != nil {
		t.Fatal(err)
	}
	res, err = tx.Exec(ctx, "UPDATE et SET v = 1000 WHERE id = 999", nil)
	if err != nil || res.RowsAffected != 1 {
		t.Fatalf("update inserted row = %+v (err %v)", res, err)
	}
	res, err = tx.Exec(ctx, "DELETE FROM et WHERE id = 999", nil)
	if err != nil || res.RowsAffected != 1 {
		t.Fatalf("delete inserted row = %+v (err %v)", res, err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	rs, err := db.Query(ctx, "SELECT v FROM et WHERE id = 1", nil)
	if err != nil || len(rs.Rows) != 1 || rs.Rows[0][0].I != 777 {
		t.Fatalf("after chained update = %v (err %v)", rs.Rows, err)
	}
	if rs, err := db.Query(ctx, "SELECT v FROM et WHERE id = 999", nil); err != nil || len(rs.Rows) != 0 {
		t.Fatalf("inserted row survived delete: %v (err %v)", rs.Rows, err)
	}
}
