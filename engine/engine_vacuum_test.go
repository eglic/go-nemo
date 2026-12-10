// SPDX-License-Identifier: MIT

package engine

import (
	"context"
	"path/filepath"
	"testing"

	"git.ziima.cn/eglic/nss-nemo/engine/vacuum"
)

func TestJSONVacuumFull(t *testing.T) {
	j, dir := openTestJSONEngine(t)
	defer j.Close()
	if err := j.CreateCollection("c", nil); err != nil {
		t.Fatal(err)
	}
	for i := 1; i <= 100; i++ {
		doc, err := encodeJSONDocument(jsonTestNode(t, `{"n":`+intToString(i)+`}`))
		if err != nil {
			t.Fatal(err)
		}
		if _, err := j.NewDocument("c", doc); err != nil {
			t.Fatal(err)
		}
	}
	if err := j.CreateIndex("c", "i_n", "$.n", false); err != nil {
		t.Fatal(err)
	}
	for i := 1; i <= 90; i++ {
		if err := j.DeleteDocument("c", uint64(i)); err != nil {
			t.Fatal(err)
		}
	}
	before := fileSize(t, filepath.Join(dir, "main.jb"))
	if err := j.VacuumFull(); err != nil {
		t.Fatal(err)
	}
	after := fileSize(t, filepath.Join(dir, "main.jb"))
	if after >= before/2 {
		t.Fatalf("JSON full vacuum did not shrink: %d -> %d", before, after)
	}
	payload, _, err := j.GetDocument("c", 100)
	if err != nil {
		t.Fatalf("doc after vacuum: %v", err)
	}
	if len(payload) == 0 {
		t.Fatal("empty document after vacuum")
	}
	if ids, err := j.LookupIndex("c", "i_n", jsonIntNode(100)); err != nil || len(ids) != 1 || ids[0] != 100 {
		t.Fatalf("index after vacuum = %v (err %v)", ids, err)
	}
	if err := j.Close(); err != nil {
		t.Fatal(err)
	}
	j, err = openJSONEngine(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer j.Close()
	if _, _, err := j.GetDocument("c", 100); err != nil {
		t.Fatalf("reopen doc: %v", err)
	}
}

func TestFIFOVacuumFullAndQuick(t *testing.T) {
	dir := t.TempDir()
	f, err := openFIFOEngine(dir, 0)
	if err != nil {
		t.Fatal(err)
	}
	cols := []fifoColumn{{Name: "id", Type: TypeBigInt}}
	if err := f.CreateQueueFull("q", cols, 100000, 0, 30, 3, 0); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 2000; i++ {
		if _, _, err := f.EnqueueMessage("q", []Value{IntValue(int64(i))}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := f.Pop("q", 1990); err != nil {
		t.Fatal(err)
	}
	claims, err := f.Claim("q", 2, 0)
	if err != nil || len(claims) != 2 {
		t.Fatalf("claim = %v (err %v)", claims, err)
	}
	before := fileSize(t, filepath.Join(dir, "main.mq"))
	if err := f.VacuumFull(); err != nil {
		t.Fatal(err)
	}
	after := fileSize(t, filepath.Join(dir, "main.mq"))
	if after >= before/2 {
		t.Fatalf("FIFO full vacuum did not shrink: %d -> %d", before, after)
	}
	if n, _ := f.Count("q"); n != 8 {
		t.Fatalf("ready count = %d", n)
	}
	if st, _ := f.Stats("q"); st.Inflight != 2 {
		t.Fatalf("inflight = %d", st.Inflight)
	}
	if err := f.Ack("q", claims[0].MsgID, claims[0].Token); err != nil {
		t.Fatalf("ack after vacuum: %v", err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	f, err = openFIFOEngine(dir, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if n, _ := f.Count("q"); n != 8 {
		t.Fatalf("reopen ready = %d", n)
	}
	beforeQuick := fileSize(t, filepath.Join(dir, "main.mq"))
	if err := f.VacuumQuick(); err != nil {
		t.Fatal(err)
	}
	_ = beforeQuick
}

func TestDBVacuumEngines(t *testing.T) {
	dir := t.TempDir()
	db, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	ctx := context.Background()
	if _, err := db.Exec(ctx, "CREATE TABLE t (id INT)", nil); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(ctx, "INSERT INTO t VALUES (1)", nil); err != nil {
		t.Fatal(err)
	}
	stats, err := db.Vacuum(ctx, vacuum.Options{Engines: []vacuum.Engine{vacuum.Nemo}})
	if err != nil || len(stats) != 1 || stats[0].Engine != vacuum.Nemo {
		t.Fatalf("nemo vacuum = %+v (err %v)", stats, err)
	}
	if _, err := db.Vacuum(ctx, vacuum.Options{Engines: []vacuum.Engine{vacuum.FIFO}, Online: true}); err == nil {
		t.Fatal("online FIFO vacuum accepted")
	}
	// 默认离线包含 FIFO，但没有 main.mq 时不报错
	if _, err := db.Vacuum(ctx, vacuum.Options{}); err != nil {
		t.Fatal(err)
	}
}

func TestSQLVacuumSelectors(t *testing.T) {
	dir := t.TempDir()
	db, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	ctx := context.Background()
	if _, err := db.Exec(ctx, "CREATE TABLE t (id INT)", nil); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(ctx, "INSERT INTO t VALUES (1)", nil); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(ctx, "VACUUM NEMO", nil); err != nil {
		t.Fatalf("VACUUM NEMO: %v", err)
	}
	if _, err := db.Exec(ctx, "VACUUM FULL JSON", nil); err != nil {
		t.Fatalf("VACUUM FULL JSON: %v", err)
	}
	if _, err := db.Exec(ctx, "VACUUM FIFO", nil); err == nil {
		t.Fatal("online VACUUM FIFO accepted")
	}
	if _, err := db.Exec(ctx, "VACUUM FULL ALL", nil); err != nil {
		t.Fatalf("VACUUM FULL ALL: %v", err)
	}
}
