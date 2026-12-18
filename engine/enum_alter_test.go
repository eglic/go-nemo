// SPDX-License-Identifier: MIT

package engine

import (
	"context"
	"errors"
	"strings"
	"testing"
)

func TestEnumAlterAndReplace(t *testing.T) {
	dir := t.TempDir()
	db, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	exec := func(sql string, args ...any) error {
		_, err := db.Exec(ctx, sql, args)
		return err
	}
	if err := exec("CREATE TYPE moon AS ENUM ('happy', 'sad', 'smile')"); err != nil {
		t.Fatal(err)
	}
	if err := exec("CREATE TYPE IF NOT EXISTS moon AS ENUM ('other')"); err != nil {
		t.Fatalf("IF NOT EXISTS should no-op: %v", err)
	}
	if err := exec("CREATE TABLE t (id INT PRIMARY KEY, m moon DEFAULT 'happy')"); err != nil {
		t.Fatal(err)
	}
	if err := exec("CREATE INDEX idx_t_m ON t (m)"); err != nil {
		t.Fatal(err)
	}
	if err := exec("INSERT INTO t (id, m) VALUES (1, 'happy'), (2, 'sad')"); err != nil {
		t.Fatal(err)
	}
	rs, err := db.Query(ctx, "SELECT id FROM t WHERE m = 'happy' ORDER BY id", nil)
	if err != nil || len(rs.Rows) != 1 {
		t.Fatalf("indexed enum lookup before rename = %v, %v", rs, err)
	}
	if err := exec("ALTER TYPE moon ADD CASE 'cry' COMMENT '哭泣'"); err != nil {
		t.Fatal(err)
	}
	if err := exec("INSERT INTO t (id, m) VALUES (3, 'CRY')"); err != nil {
		t.Fatalf("new case: %v", err)
	}
	// Default is replaced during rename.
	if err := exec("ALTER TYPE moon RENAME CASE 'happy' TO 'joy' COMMENT '开心'"); err != nil {
		t.Fatal(err)
	}
	if err := exec("INSERT INTO t (id) VALUES (4)"); err != nil {
		t.Fatalf("renamed default: %v", err)
	}
	rs, err = db.Query(ctx, "SELECT id FROM t WHERE m = 'joy' ORDER BY id", nil)
	if err != nil || len(rs.Rows) != 2 || rs.Rows[0][0].I != 1 || rs.Rows[1][0].I != 4 {
		t.Fatalf("indexed enum lookup after rename = %v, %v", rs, err)
	}
	rs, err = db.Query(ctx, "SELECT id, m FROM t ORDER BY id", nil)
	if err != nil {
		t.Fatal(err)
	}
	if rs.Rows[0][1].String() != "joy" || rs.Rows[1][1].String() != "sad" || rs.Rows[3][1].String() != "joy" {
		t.Fatalf("renamed rows = %s %s %s", rs.Rows[0][1].String(), rs.Rows[1][1].String(), rs.Rows[3][1].String())
	}
	if err := exec("INSERT INTO t (id, m) VALUES (5, 'happy')"); err == nil {
		t.Fatal("old label should not resolve after rename")
	}
	if err := exec("ALTER TYPE moon DROP CASE 'sad'"); err == nil || !errors.Is(err, ErrConstraint) {
		t.Fatalf("drop used case = %v", err)
	}
	if err := exec("ALTER TYPE moon DROP CASE 'sad' REPLACE WITH 'smile'"); err != nil {
		t.Fatal(err)
	}
	rs, err = db.Query(ctx, "SELECT id, m FROM t ORDER BY id", nil)
	if err != nil {
		t.Fatal(err)
	}
	if rs.Rows[1][1].String() != "smile" {
		t.Fatalf("replaced row = %q", rs.Rows[1][1].String())
	}
	if err := exec("INSERT INTO t (id, m) VALUES (6, 'sad')"); err == nil {
		t.Fatal("dropped case should not resolve")
	}
	if err := exec("ALTER TYPE moon DROP CASE 'cry' REPLACE WITH 'joy'"); err != nil {
		t.Fatal(err)
	}
	if err := exec("INSERT INTO t (id, m) VALUES (7, 'cry')"); err == nil {
		t.Fatal("unused dropped case should not resolve")
	}
	if err := exec("ALTER TYPE moon ADD CASE 'unused'"); err != nil {
		t.Fatal(err)
	}
	if err := exec("ALTER TYPE moon DROP CASE 'unused'"); err != nil {
		t.Fatal(err)
	}
	if err := exec("DROP TYPE moon"); err == nil || !strings.Contains(err.Error(), "still used") {
		t.Fatalf("drop used type = %v", err)
	}

	// ARRAY(ENUM) columns cannot be converted to VARCHAR.
	if err := exec("CREATE TYPE arr_e AS ENUM ('a', 'b')"); err != nil {
		t.Fatal(err)
	}
	if err := exec("CREATE TABLE ta (id INT PRIMARY KEY, xs ARRAY(arr_e, 2))"); err != nil {
		t.Fatal(err)
	}
	if err := exec("DROP TYPE arr_e REPLACE WITH VARCHAR"); err == nil || !strings.Contains(err.Error(), "ARRAY") {
		t.Fatalf("drop array enum = %v", err)
	}
	if err := exec("CREATE TYPE gone AS ENUM ('x', 'long-value')"); err != nil {
		t.Fatal(err)
	}
	if err := exec("CREATE TABLE tg (id INT PRIMARY KEY, g gone)"); err != nil {
		t.Fatal(err)
	}
	if err := exec("INSERT INTO tg VALUES (1, 'long-value'), (2, 'x')"); err != nil {
		t.Fatal(err)
	}
	if err := exec("DROP TYPE gone REPLACE WITH VARCHAR"); err != nil {
		t.Fatal(err)
	}
	rs, err = db.Query(ctx, "SELECT g FROM tg ORDER BY id", nil)
	if err != nil {
		t.Fatal(err)
	}
	if rs.Rows[0][0].String() != "long-value" || rs.Rows[1][0].String() != "x" {
		t.Fatalf("varchar rows = %v", rs.Rows)
	}
	cat, err := db.Catalog(ctx)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, ti := range cat.Tables {
		if ti.Name == "tg" {
			for _, c := range ti.Columns {
				if c.Name == "g" {
					found = true
					if c.Type != "VARCHAR" || c.Length != 10 || c.EnumName != "" {
						t.Fatalf("converted column = %+v", c)
					}
				}
			}
		}
	}
	if !found {
		t.Fatal("converted column not in catalog")
	}
	if err := exec("INSERT INTO tg VALUES (3, 'anything')"); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	db, err = Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	rs, err = db.Query(ctx, "SELECT g FROM tg ORDER BY id", nil)
	if err != nil {
		t.Fatal(err)
	}
	if rs.Rows[0][0].String() != "long-value" || rs.Rows[2][0].String() != "anything" {
		t.Fatalf("reopened varchar rows = %v", rs.Rows)
	}
}
