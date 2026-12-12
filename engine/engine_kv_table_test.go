// SPDX-License-Identifier: MIT

package engine

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func kvTableTestDef() KVTableDef {
	return KVTableDef{
		ID:   7,
		Name: "waht",
		Columns: []Column{
			{Name: "id", Type: TypeInteger},
			{Name: "name", Type: TypeText},
			{Name: "payload", Type: TypeBytea},
			{Name: "meta", Type: TypeDict},
		},
	}
}

func TestKVTablePutGetRestart(t *testing.T) {
	dir := t.TempDir()
	db, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	st, err := db.KVTableStore()
	if err != nil {
		t.Fatal(err)
	}
	def := kvTableTestDef()
	if err := st.Register(def); err != nil {
		t.Fatal(err)
	}
	row := Row{
		Int32Value(1),
		StringValue("alice"),
		BytesValue([]byte{0, 1, 2, 255}),
		{Kind: TypeDict, Extra: map[string]Value{"role": StringValue("admin"), "age": IntValue(42)}},
	}
	exp := time.Now().Add(time.Hour).UnixNano()
	if err := st.Put(def, "user:1", row, exp); err != nil {
		t.Fatal(err)
	}
	got, ok, err := st.Get(def, "user:1")
	if err != nil || !ok {
		t.Fatalf("get: %v ok=%v", err, ok)
	}
	if got.Values[1].S != "alice" || got.Values[2].B[3] != 255 || got.ExpireAt != exp {
		t.Fatalf("row = %+v", got)
	}
	if v, ok := got.Values[3].Extra.(map[string]Value); !ok || v["role"].S != "admin" {
		t.Fatalf("dict = %#v", got.Values[3].Extra)
	}
	if _, err := os.Stat(filepath.Join(dir, "main.kv")); err != nil {
		t.Fatalf("main.kv: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "kv.nm")); !os.IsNotExist(err) {
		t.Fatalf("legacy kv.nm should not be created: %v", err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}

	db, err = Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	st, err = db.KVTableStore()
	if err != nil {
		t.Fatal(err)
	}
	if err := st.Register(def); err != nil {
		t.Fatal(err)
	}
	got, ok, err = st.Get(def, "user:1")
	if err != nil || !ok || got.Values[1].S != "alice" {
		t.Fatalf("after reopen: %+v ok=%v err=%v", got, ok, err)
	}
}

func TestKVTableDeletePrefixTruncateTTL(t *testing.T) {
	dir := t.TempDir()
	db, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	st, _ := db.KVTableStore()
	def := kvTableTestDef()
	if err := st.Register(def); err != nil {
		t.Fatal(err)
	}
	row := Row{Int32Value(1), StringValue("x"), BytesValue(nil), NullValue()}
	for _, k := range []string{"abc:1", "abc:2", "abd:1"} {
		if err := st.Put(def, k, row, 0); err != nil {
			t.Fatal(err)
		}
	}
	n, err := st.DeletePrefix(def, "abc:")
	if err != nil || n != 2 {
		t.Fatalf("delete prefix n=%d err=%v", n, err)
	}
	if _, ok, _ := st.Get(def, "abc:1"); ok {
		t.Fatal("abc:1 still present")
	}
	if _, ok, _ := st.Get(def, "abd:1"); !ok {
		t.Fatal("abd:1 missing")
	}
	if err := st.Truncate(def); err != nil {
		t.Fatal(err)
	}
	if rows, err := st.Scan(def, "", 0); err != nil || len(rows) != 0 {
		t.Fatalf("scan after truncate = %d, %v", len(rows), err)
	}
	if err := st.Put(def, "ttl", row, time.Now().Add(-time.Second).UnixNano()); err != nil {
		t.Fatal(err)
	}
	if _, ok, _ := st.Get(def, "ttl"); ok {
		t.Fatal("expired row visible")
	}
}

func TestKVTableRejectsReservedAndJSON(t *testing.T) {
	dir := t.TempDir()
	db, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	st, _ := db.KVTableStore()
	if err := st.Register(KVTableDef{ID: 1, Name: "bad", Columns: []Column{{Name: "__key", Type: TypeText}}}); err == nil {
		t.Fatal("reserved column accepted")
	}
	if err := st.Register(KVTableDef{ID: 2, Name: "bad", Columns: []Column{{Name: "doc", Type: TypeJSONB}}}); err == nil {
		t.Fatal("json column accepted")
	}
	def := KVTableDef{ID: 3, Name: "typed", Columns: []Column{{Name: "id", Type: TypeInteger}}}
	if err := st.Register(def); err != nil {
		t.Fatal(err)
	}
	if err := st.Put(def, "k", Row{StringValue("not-int")}, 0); err == nil {
		t.Fatal("type mismatch accepted")
	}
}
