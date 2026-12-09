// SPDX-License-Identifier: MIT

package engine

import (
	"context"
	"strings"
	"testing"
)

func TestMetadataVirtualTables(t *testing.T) {
	db, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	ctx := context.Background()
	if _, err := db.Exec(ctx, "CREATE TABLE t (id INT PRIMARY KEY, name VARCHAR(1024) COMMENT 'n')", nil); err != nil {
		t.Fatal(err)
	}
	rs, err := db.Query(ctx, "SELECT table_schema, table_name FROM metadata.tables WHERE table_name = 't'", nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(rs.Rows) != 1 || rs.Rows[0][0].String() != "main" {
		t.Fatalf("tables = %+v", rs.Rows)
	}
	rs, err = db.Query(ctx, "SELECT column_name, data_type FROM metadata.columns WHERE table_name = 't' ORDER BY ordinal_position", nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(rs.Rows) != 2 || rs.Rows[1][0].String() != "name" {
		t.Fatalf("columns = %+v", rs.Rows)
	}
	rs, err = db.Query(ctx, "SELECT schema_name FROM metadata.schemas ORDER BY schema_name", nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(rs.Rows) != 2 {
		t.Fatalf("schemas = %+v", rs.Rows)
	}
}

func TestPasswordSaltMaskAndPasswd(t *testing.T) {
	dir := t.TempDir()
	db, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	rs, err := db.Query(ctx, "SELECT @@password_salt", nil)
	if err != nil {
		t.Fatal(err)
	}
	if got := rs.Rows[0][0].String(); got != "****************" {
		t.Fatalf("masked salt = %q", got)
	}
	db.SetSecretsVisible(true)
	rs, err = db.Query(ctx, "SELECT @@password_salt", nil)
	if err != nil {
		t.Fatal(err)
	}
	salt := rs.Rows[0][0].String()
	if len(salt) != 16 || strings.Contains(salt, "*") {
		t.Fatalf("salt = %q", salt)
	}
	if _, err := db.Exec(ctx, "CREATE TABLE u (name VARCHAR(1024), passwd VARCHAR(1024))", nil); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(ctx, "INSERT INTO u VALUES ('eglic', PASSWD('123456'))", nil); err != nil {
		t.Fatal(err)
	}
	rs, err = db.Query(ctx, "SELECT name FROM u WHERE passwd = PASSWD('123456')", nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(rs.Rows) != 1 {
		t.Fatalf("passwd match = %+v", rs.Rows)
	}
	rs, err = db.Query(ctx, "SELECT md5('abc'), sha1('abc')", nil)
	if err != nil {
		t.Fatal(err)
	}
	if rs.Rows[0][0].String() != "900150983cd24fb0d6963f7d28e17f72" {
		t.Fatalf("md5 = %+v", rs.Rows)
	}
	db.Close()
	db, err = Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	db.SetSecretsVisible(true)
	rs, err = db.Query(ctx, "SELECT @@password_salt", nil)
	if err != nil {
		t.Fatal(err)
	}
	if rs.Rows[0][0].String() != salt {
		t.Fatalf("salt changed: %q != %q", rs.Rows[0][0].String(), salt)
	}
}
