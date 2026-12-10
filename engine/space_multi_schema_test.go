// SPDX-License-Identifier: MIT

package engine

import (
	"context"
	"testing"
)

func TestJSONMultiSchemaOneSpace(t *testing.T) {
	dir := t.TempDir()
	db, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	for _, q := range []string{
		"CREATE JSON SPACE js PAGE 2048",
		"CREATE SCHEMA app INTO JSON SPACE js",
		"CREATE JSON TABLE app.jt PROTOTYPE { id: BIGINT REQUIRED PRIMARY KEY } IN JSON SPACE js",
		"CREATE JSON TABLE jt2 PROTOTYPE { id: BIGINT REQUIRED PRIMARY KEY } IN JSON SPACE js",
		"INSERT INTO app.jt (id) VALUES (1)",
		"INSERT INTO jt2 (id) VALUES (2)",
	} {
		if _, err := db.Exec(ctx, q, nil); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	if got := countRows(t, db, "SELECT id FROM app.jt"); got != 1 {
		t.Fatalf("app.jt rows = %d", got)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}

	db2, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer db2.Close()
	if got := countRows(t, db2, "SELECT id FROM app.jt"); got != 1 {
		t.Fatalf("app.jt rows after reopen = %d", got)
	}
	if got := countRows(t, db2, "SELECT id FROM jt2"); got != 1 {
		t.Fatalf("jt2 rows after reopen = %d", got)
	}
	for _, q := range []string{"DROP TABLE app.jt", "DROP TABLE jt2", "DROP JSON SPACE js"} {
		if _, err := db2.Exec(ctx, q, nil); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
}

func TestNemoMultiSchemaOneSpace(t *testing.T) {
	dir := t.TempDir()
	db, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	for _, q := range []string{
		"CREATE NEMO SPACE ns2 PAGE 4096",
		"CREATE SCHEMA app",
		"CREATE TABLE app.t (id INTEGER PRIMARY KEY) IN NEMO SPACE ns2",
		"CREATE TABLE u (id INTEGER PRIMARY KEY) IN NEMO SPACE ns2",
		"INSERT INTO app.t (id) VALUES (1)",
		"INSERT INTO u (id) VALUES (2)",
	} {
		if _, err := db.Exec(ctx, q, nil); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}

	db2, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer db2.Close()
	if got := countRows(t, db2, "SELECT id FROM app.t"); got != 1 {
		t.Fatalf("app.t rows after reopen = %d", got)
	}
	if got := countRows(t, db2, "SELECT id FROM u"); got != 1 {
		t.Fatalf("main.u rows after reopen = %d", got)
	}
	for _, q := range []string{"DROP TABLE app.t", "DROP TABLE u", "DROP NEMO SPACE ns2"} {
		if _, err := db2.Exec(ctx, q, nil); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
}

func TestAlterSchemaDefaultSpace(t *testing.T) {
	dir := t.TempDir()
	db, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if _, err := db.Exec(ctx, "CREATE NEMO SPACE alt PAGE 4096", nil); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(ctx, "CREATE TABLE before_t (id INTEGER PRIMARY KEY)", nil); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(ctx, "ALTER SCHEMA main ATTACH NEMO SPACE alt", nil); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(ctx, "CREATE TABLE after_t (id INTEGER PRIMARY KEY)", nil); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(ctx, "INSERT INTO before_t (id) VALUES (1)", nil); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(ctx, "INSERT INTO after_t (id) VALUES (2)", nil); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}

	db2, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer db2.Close()
	spaces := map[string]string{}
	for _, mt := range db2.MasterTables() {
		spaces[mt.Name] = mt.Space
	}
	if spaces["before_t"] != "main" || spaces["after_t"] != "alt" {
		t.Fatalf("space assignment = %v", spaces)
	}
	if got := countRows(t, db2, "SELECT id FROM before_t"); got != 1 {
		t.Fatalf("before_t rows = %d", got)
	}
	if got := countRows(t, db2, "SELECT id FROM after_t"); got != 1 {
		t.Fatalf("after_t rows = %d", got)
	}
}
