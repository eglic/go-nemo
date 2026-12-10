// SPDX-License-Identifier: MIT

package engine

import (
	"context"
	"path/filepath"
	"testing"
)

func schemaDB(t *testing.T) (*DB, string) {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "db")
	db, err := Open(dir)
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	return db, dir
}

func schemaExec(t *testing.T, db *DB, sql string) {
	t.Helper()
	if _, err := db.Exec(context.Background(), sql, nil); err != nil {
		t.Fatalf("exec %q: %v", sql, err)
	}
}

func TestSchemaCreateAndQualifiedTable(t *testing.T) {
	db, _ := schemaDB(t)
	schemaExec(t, db, "CREATE SCHEMA analytics")
	schemaExec(t, db, "CREATE TABLE analytics.events (id INTEGER, label VARCHAR(1024))")
	schemaExec(t, db, "INSERT INTO analytics.events VALUES (1, 'click')")

	rs, err := db.Query(context.Background(), "SELECT id, label FROM analytics.events", nil)
	if err != nil {
		t.Fatalf("query qualified table: %v", err)
	}
	if len(rs.Rows) != 1 || rs.Rows[0][1].S != "click" {
		t.Fatalf("qualified rows = %+v", rs.Rows)
	}

	// main remains the default namespace
	schemaExec(t, db, "CREATE TABLE plain (id INTEGER)")
	schemaExec(t, db, "INSERT INTO plain VALUES (7)")
	rs, err = db.Query(context.Background(), "SELECT id FROM plain", nil)
	if err != nil {
		t.Fatalf("query main table: %v", err)
	}
	if len(rs.Rows) != 1 || rs.Rows[0][0].I != 7 {
		t.Fatalf("main rows = %+v", rs.Rows)
	}

	rs, err = db.Query(context.Background(), "SELECT id FROM main.plain", nil)
	if err != nil || len(rs.Rows) != 1 {
		t.Fatalf("explicit main.plain = %+v, %v", rs.Rows, err)
	}
}

func TestSchemaPersistsAcrossReopen(t *testing.T) {
	db, dir := schemaDB(t)
	schemaExec(t, db, "CREATE SCHEMA reporting")
	schemaExec(t, db, "CREATE TABLE reporting.summary (id INTEGER)")
	schemaExec(t, db, "INSERT INTO reporting.summary VALUES (42)")
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}

	reopened, err := Open(dir)
	if err != nil {
		t.Fatalf("reopen: %v", err)
	}
	defer reopened.Close()
	if _, ok := reopened.schemas["reporting"]; !ok {
		t.Fatalf("schema registry lost after reopen: %+v", reopened.schemas)
	}
	rs, err := reopened.Query(context.Background(), "SELECT id FROM reporting.summary", nil)
	if err != nil {
		t.Fatalf("query after reopen: %v", err)
	}
	if len(rs.Rows) != 1 || rs.Rows[0][0].I != 42 {
		t.Fatalf("rows after reopen = %+v", rs.Rows)
	}
}

func TestSchemaDropRejectsNonEmpty(t *testing.T) {
	db, _ := schemaDB(t)
	schemaExec(t, db, "CREATE SCHEMA s1")
	schemaExec(t, db, "CREATE TABLE s1.t (id INTEGER)")
	if _, err := db.Exec(context.Background(), "DROP SCHEMA s1", nil); err == nil {
		t.Fatal("DROP SCHEMA of a non-empty schema was accepted")
	}
	schemaExec(t, db, "DROP TABLE s1.t")
	schemaExec(t, db, "DROP SCHEMA s1")
	if _, ok := db.schemas["s1"]; ok {
		t.Fatal("schema still registered after DROP SCHEMA")
	}
}

func TestSchemaDuplicateRejected(t *testing.T) {
	db, _ := schemaDB(t)
	schemaExec(t, db, "CREATE SCHEMA x")
	if _, err := db.Exec(context.Background(), "CREATE SCHEMA x", nil); err == nil {
		t.Fatal("duplicate CREATE SCHEMA was accepted")
	}
	schemaExec(t, db, "CREATE SCHEMA IF NOT EXISTS x")
	if _, err := db.Exec(context.Background(), "DROP SCHEMA main", nil); err == nil {
		t.Fatal("DROP SCHEMA main was accepted")
	}
}

func TestSchemaCatalogEncodesSchemaID(t *testing.T) {
	db, _ := schemaDB(t)
	schemaExec(t, db, "CREATE SCHEMA geo")
	schemaExec(t, db, "CREATE TABLE geo.places (id INTEGER)")

	cat, err := serializeCatalogPayload(db.tables, db.indexes, db.schemas)
	if err != nil {
		t.Fatal(err)
	}
	if got := getU32(cat, 12); got != 3 { // magic(8) + version(4) -> next_schema; main(1), geo(2)
		t.Fatalf("next_schema = %d, want 3", got)
	}
	schemaID, bare := resolveCatalogName("geo.places", db.schemas)
	if schemaID != 2 || bare != "places" {
		t.Fatalf("resolve = (%d, %q), want (2, places)", schemaID, bare)
	}
}

func stateSequenceNames(t *testing.T, db *DB) []string {
	t.Helper()
	b, err := serializeStatePayload(db)
	if err != nil {
		t.Fatal(err)
	}
	r := &binReader{b: b[len(stateMagic):]}
	_ = r.u32() // format version
	count := r.u32()
	names := make([]string, 0, count)
	for i := uint32(0); i < count; i++ {
		name, err := r.str()
		if err != nil {
			t.Fatal(err)
		}
		names = append(names, name)
		_ = r.i64()
		_ = r.i64()
		_ = r.i64()
		_ = r.i64()
		_ = r.i64()
		_ = r.u8()
		_ = r.u8()
	}
	return names
}

func hasString(values []string, want string) bool {
	for _, v := range values {
		if v == want {
			return true
		}
	}
	return false
}

func TestSchemaStateUsesCppCompatibleBareNames(t *testing.T) {
	db, _ := schemaDB(t)
	schemaExec(t, db, "CREATE SCHEMA geo")
	schemaExec(t, db, "CREATE TABLE geo.places (id INTEGER)")

	names := stateSequenceNames(t, db)
	for _, want := range []string{"__nemo_schema__geo", "__nemo_table_schema__places"} {
		if !hasString(names, want) {
			t.Fatalf("NST1 reserved entries = %v, missing %q", names, want)
		}
	}

	state, err := serializeStatePayload(db)
	if err != nil {
		t.Fatal(err)
	}
	_, _, tables, _, schemas, _, _, _, err := db.deserializeSpaceState(state, db.nemo)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := tables["geo.places"]; !ok {
		t.Fatalf("deserialized tables = %v, want geo.places restored", tables)
	}
	if _, ok := tables["places"]; ok {
		t.Fatalf("deserialized tables = %v, bare name should be expanded", tables)
	}
	if schemas["geo"] != 2 {
		t.Fatalf("schemas = %v, want geo=2", schemas)
	}
}

func TestSchemaRejectsDuplicateBareTable(t *testing.T) {
	db, _ := schemaDB(t)
	schemaExec(t, db, "CREATE SCHEMA geo")
	schemaExec(t, db, "CREATE TABLE places (id INTEGER)")
	if _, err := db.Exec(context.Background(), "CREATE TABLE geo.places (id INTEGER)", nil); err == nil {
		t.Fatal("duplicate bare table name across schemas was accepted")
	}
}

func TestCurrentSchemaReadFallback(t *testing.T) {
	db, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	ctx := context.Background()
	if _, err := db.Exec(ctx, "CREATE SCHEMA s", nil); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(ctx, "CREATE TABLE s.t (id INT)", nil); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(ctx, "INSERT INTO s.t VALUES (7)", nil); err != nil {
		t.Fatal(err)
	}
	db.SetCurrentSchema("s")
	rs, err := db.Query(ctx, "SELECT * FROM t", nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(rs.Rows) != 1 || rs.Rows[0][0].String() != "7" {
		t.Fatalf("rows = %+v", rs.Rows)
	}
}

func TestCurrentSchemaWriteFallback(t *testing.T) {
	db, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	ctx := context.Background()
	if _, err := db.Exec(ctx, "CREATE SCHEMA s", nil); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(ctx, "CREATE TABLE s.t (id INT)", nil); err != nil {
		t.Fatal(err)
	}
	db.SetCurrentSchema("s")
	if _, err := db.Exec(ctx, "INSERT INTO t VALUES (9)", nil); err != nil {
		t.Fatal(err)
	}
	rs, err := db.Query(ctx, "SELECT * FROM t", nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(rs.Rows) != 1 || rs.Rows[0][0].String() != "9" {
		t.Fatalf("rows = %+v", rs.Rows)
	}
}
