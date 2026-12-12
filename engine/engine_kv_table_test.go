// SPDX-License-Identifier: MIT

package engine

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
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

func TestKVTableBatchAndCompaction(t *testing.T) {
	dir := t.TempDir()
	db, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	st, _ := db.KVTableStore()
	def := KVTableDef{ID: 9, Name: "cache", Columns: []Column{{Name: "v", Type: TypeText}}}
	if err := st.Register(def); err != nil {
		t.Fatal(err)
	}
	payload := strings.Repeat("x", 256)
	for i := 0; i < 6000; i++ {
		if err := st.Put(def, fmt.Sprintf("k:%06d", i), Row{StringValue(payload)}, 0); err != nil {
			t.Fatal(err)
		}
	}
	if got := st.Stats(); got.WritesSinceSync != 0 {
		t.Fatalf("writesSinceSync = %d, want 0 after a multiple of 8", got.WritesSinceSync)
	}
	before := st.Stats()
	if before.FileBytes < kvTableCompactMin {
		t.Fatalf("test file too small: %+v", before)
	}
	if _, err := st.DeletePrefix(def, "k:"); err != nil {
		t.Fatal(err)
	}
	if err := st.Compact(); err != nil {
		t.Fatal(err)
	}
	after := st.Stats()
	if after.FileBytes >= before.FileBytes {
		t.Fatalf("compaction did not shrink: before=%d after=%d", before.FileBytes, after.FileBytes)
	}
	if after.LiveBytes != 0 || after.GarbageBytes != 0 {
		t.Fatalf("after compact stats = %+v", after)
	}
	if _, err := os.Stat(filepath.Join(dir, "main.kv")); err != nil {
		t.Fatal(err)
	}
}

func TestKVSystemVariables(t *testing.T) {
	dir := t.TempDir()
	db, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if got := p0Scalar(t, db, "SELECT @@kv_fsync_gate"); got != "8" {
		t.Fatalf("default KV_FSYNC_GATE = %s", got)
	}
	if got := p0Scalar(t, db, "SELECT @@kv_garbage_percent"); got != "50" {
		t.Fatalf("default KV_GARBAGE_PERCENT = %s", got)
	}
	if _, err := db.Exec(context.Background(), "SET @@kv_fsync_gate = 3", nil); err != nil {
		t.Fatal(err)
	}
	if got := p0Scalar(t, db, "SELECT @@kv_fsync_gate"); got != "3" {
		t.Fatalf("KV_FSYNC_GATE after SET = %s", got)
	}
	if _, err := db.Exec(context.Background(), "SET @@kv_fsync_gate = 0", nil); err == nil {
		t.Fatal("KV_FSYNC_GATE=0 accepted")
	}
	if _, err := db.Exec(context.Background(), "SET @@kv_garbage_percent = 10", nil); err == nil {
		t.Fatal("KV_GARBAGE_PERCENT accepted online")
	}
	st, err := db.KVTableStore()
	if err != nil {
		t.Fatal(err)
	}
	if got := st.Stats(); got.SyncGate != 3 || got.GarbagePercent != 50 {
		t.Fatalf("store stats = %+v", got)
	}
}

func TestKVGarbagePercentFromConfig(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "nemo.cnf"), []byte("nemo {\n kv_garbage_percent : 25\n}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	db, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if got := p0Scalar(t, db, "SELECT @@kv_garbage_percent"); got != "25" {
		t.Fatalf("KV_GARBAGE_PERCENT = %s", got)
	}
	st, err := db.KVTableStore()
	if err != nil {
		t.Fatal(err)
	}
	if got := st.Stats().GarbagePercent; got != 25 {
		t.Fatalf("store GarbagePercent = %d", got)
	}
}

func TestKVTableReadCache(t *testing.T) {
	dir := t.TempDir()
	db, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	st, _ := db.KVTableStore()
	def := KVTableDef{ID: 11, Name: "cachetest", Columns: []Column{{Name: "v", Type: TypeText}}}
	if err := st.Register(def); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 4; i++ {
		if err := st.Put(def, fmt.Sprintf("k%d", i), Row{StringValue("v")}, 0); err != nil {
			t.Fatal(err)
		}
	}
	for i := 0; i < 20; i++ {
		if _, ok, err := st.Get(def, "k1"); err != nil || !ok {
			t.Fatalf("get: %v %v", ok, err)
		}
	}
	s := st.Stats()
	if s.CacheHits < 20 || s.CacheBytes == 0 {
		t.Fatalf("cache stats = %+v", s)
	}
	if err := st.Put(def, "k1", Row{StringValue("new")}, 0); err != nil {
		t.Fatal(err)
	}
	row, ok, err := st.Get(def, "k1")
	if err != nil || !ok || row.Values[0].S != "new" {
		t.Fatalf("updated row = %+v ok=%v err=%v", row, ok, err)
	}
	if _, err := st.Delete(def, "k1"); err != nil {
		t.Fatal(err)
	}
	if _, ok, _ := st.Get(def, "k1"); ok {
		t.Fatal("deleted row still cached")
	}
}

func TestKVTableCatalogCreateDrop(t *testing.T) {
	dir := t.TempDir()
	db, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	def, err := db.CreateKVTable("main", "kvcat", []Column{{Name: "v", Type: TypeText, Nullable: true}})
	if err != nil {
		t.Fatal(err)
	}
	if def.ID == 0 || def.Name != "kvcat" {
		t.Fatalf("def = %+v", def)
	}
	if got := db.KVTableDefs(); len(got) != 1 || got[0].ID != def.ID {
		t.Fatalf("defs = %+v", got)
	}
	st, err := db.KVTableStore()
	if err != nil {
		t.Fatal(err)
	}
	if err := st.Put(def, "k", Row{StringValue("v")}, 0); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}

	db, err = Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defs := db.KVTableDefs()
	if len(defs) != 1 || defs[0].Name != "kvcat" {
		t.Fatalf("after reopen defs = %+v", defs)
	}
	st, err = db.KVTableStore()
	if err != nil {
		t.Fatal(err)
	}
	if _, ok, err := st.Get(defs[0], "k"); err != nil || !ok {
		t.Fatalf("row after reopen ok=%v err=%v", ok, err)
	}
	if err := db.DropKVTable("main", "kvcat"); err != nil {
		t.Fatal(err)
	}
	if got := db.KVTableDefs(); len(got) != 0 {
		t.Fatalf("after drop defs = %+v", got)
	}
	_ = db.Close()
}
