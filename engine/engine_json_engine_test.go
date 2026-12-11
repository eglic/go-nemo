// SPDX-License-Identifier: MIT

package engine

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func openTestJSONEngine(t *testing.T) (*jsonEngine, string) {
	t.Helper()
	dir := t.TempDir()
	j, err := openJSONEngine(dir)
	if err != nil {
		t.Fatal(err)
	}
	return j, dir
}

func TestJSONEngineCRUD(t *testing.T) {
	j, dir := openTestJSONEngine(t)
	if err := j.CreateCollection("c", []byte(`{"a":1}`)); err != nil {
		t.Fatal(err)
	}
	ids := make([]uint64, 0, 30)
	want := make(map[uint64][]byte)
	for i := 0; i < 30; i++ {
		payload := []byte(`{"idx":` + strings.Repeat("1", 1) + `,"n":` + string(rune('0'+i%10)) + `}`)
		if i == 17 {
			payload = bytes.Repeat([]byte("big-"), 30000) // ~120KB，多 chunk
		}
		id, err := j.NewDocument("c", payload)
		if err != nil {
			t.Fatalf("new %d: %v", i, err)
		}
		ids = append(ids, id)
		want[id] = payload
	}
	for _, id := range ids {
		got, version, err := j.GetDocument("c", id)
		if err != nil || version != 1 || !bytes.Equal(got, want[id]) {
			t.Fatalf("get %d: version=%d err=%v equal=%v", id, version, err, bytes.Equal(got, want[id]))
		}
	}
	// 扫描按 id 升序
	var scanned []uint64
	if err := j.ScanDocuments("c", func(id, _ uint64, _ []byte) error {
		scanned = append(scanned, id)
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if len(scanned) != len(ids) {
		t.Fatalf("scan count = %d, want %d", len(scanned), len(ids))
	}
	for i := 1; i < len(scanned); i++ {
		if scanned[i] <= scanned[i-1] {
			t.Fatalf("scan not ascending: %v", scanned)
		}
	}
	// 更新：版本 +1，旧内容被替换
	newPayload := []byte(`{"updated":true}`)
	version, err := j.PutDocument("c", ids[0], newPayload)
	if err != nil || version != 2 {
		t.Fatalf("put version=%d err=%v", version, err)
	}
	if got, version, _ := j.GetDocument("c", ids[0]); version != 2 || !bytes.Equal(got, newPayload) {
		t.Fatalf("after update version=%d payload=%q", version, got)
	}
	// 删除
	if err := j.DeleteDocument("c", ids[1]); err != nil {
		t.Fatal(err)
	}
	if _, _, err := j.GetDocument("c", ids[1]); err == nil {
		t.Fatal("deleted document still readable")
	}
	// 关闭重开：集合、文档、版本都在
	if err := j.Close(); err != nil {
		t.Fatal(err)
	}
	j, err = openJSONEngine(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer j.Close()
	if _, err := j.Collection("c"); err != nil {
		t.Fatalf("collection after reopen: %v", err)
	}
	if got, version, err := j.GetDocument("c", ids[0]); err != nil || version != 2 || !bytes.Equal(got, newPayload) {
		t.Fatalf("reopen doc: version=%d err=%v", version, err)
	}
	if _, _, err := j.GetDocument("c", ids[1]); err == nil {
		t.Fatal("deleted document survived reopen")
	}
	count := 0
	if err := j.ScanDocuments("c", func(uint64, uint64, []byte) error { count++; return nil }); err != nil || count != 29 {
		t.Fatalf("scan after reopen = %d (err %v), want 29", count, err)
	}
	// DropCollection 后集合消失
	if err := j.DropCollection("c"); err != nil {
		t.Fatal(err)
	}
	if _, err := j.Collection("c"); err == nil {
		t.Fatal("collection survived drop")
	}
}

// TestJSONEngineWAL checks the J segment lifecycle and crash-style recovery
// (the page images are replayed before the segments are dropped).
func TestJSONEngineWAL(t *testing.T) {
	j, dir := openTestJSONEngine(t)
	if err := j.CreateCollection("c", nil); err != nil {
		t.Fatal(err)
	}
	ids := make([]uint64, 0, 3)
	for i := 0; i < 3; i++ {
		id, err := j.NewDocument("c", []byte(`{"i":1}`))
		if err != nil {
			t.Fatal(err)
		}
		ids = append(ids, id)
	}
	if segs, _ := filepath.Glob(filepath.Join(dir, "wal", "J*.wal")); len(segs) == 0 {
		t.Fatal("no J WAL segment written")
	}
	// 模拟崩溃：不 checkpoint，直接关闭底层句柄
	if err := j.wal.close(); err != nil {
		t.Fatal(err)
	}
	j.pf.setWALHook(nil)
	if err := j.pf.file.Close(); err != nil {
		t.Fatal(err)
	}
	j.closed = true

	j2, err := openJSONEngine(dir)
	if err != nil {
		t.Fatalf("reopen after crash: %v", err)
	}
	defer j2.Close()
	for _, id := range ids {
		if _, _, err := j2.GetDocument("c", id); err != nil {
			t.Fatalf("doc %d lost after recovery: %v", id, err)
		}
	}
	// 恢复已 checkpoint，J 段被清掉后由新管理器重建一个空段
	segs, _ := filepath.Glob(filepath.Join(dir, "wal", "J*.wal"))
	if len(segs) != 1 {
		t.Fatalf("J segments after recovery = %v, want 1 fresh segment", segs)
	}
	if st, err := os.Stat(segs[0]); err != nil || st.Size() != walSegHeaderSize {
		t.Fatalf("fresh J segment size = %v (err %v), want %d", st, err, walSegHeaderSize)
	}
}

// TestJSONEngineFreePages checks deleted chunk pages are reused after reopen
// instead of growing main.jb forever.
func TestJSONEngineFreePages(t *testing.T) {
	j, dir := openTestJSONEngine(t)
	if err := j.CreateCollection("c", nil); err != nil {
		t.Fatal(err)
	}
	// 大批文档删除后，chunk/树页必须回到空闲位图并在重开后复用（文件不truncate）。
	payload := bytes.Repeat([]byte("z"), 300)
	payloads := make([][]byte, 2000)
	for i := range payloads {
		payloads[i] = payload
	}
	ids, err := j.InsertDocuments("c", payloads)
	if err != nil {
		t.Fatal(err)
	}
	sizeBeforeDelete := fileSize(t, filepath.Join(dir, "main.jb"))
	// 只删 50 个（< Compact 阈值），验证空闲位图持久化与复用；整体回收由
	// TestJSONCompactTruncatesTail 覆盖。
	if _, err := j.DeleteDocuments("c", ids[:50], 0); err != nil {
		t.Fatal(err)
	}
	if err := j.Close(); err != nil {
		t.Fatal(err)
	}
	sizeAfterDelete := fileSize(t, filepath.Join(dir, "main.jb"))
	if sizeAfterDelete != sizeBeforeDelete {
		t.Fatalf("delete (no compact) changed file size: %d -> %d", sizeBeforeDelete, sizeAfterDelete)
	}

	j, err = openJSONEngine(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer j.Close()
	if free := j.pf.freePageCount(); free == 0 {
		t.Fatal("free bitmap empty after deleting documents")
	}
	if _, err := j.InsertDocuments("c", payloads[:50]); err != nil {
		t.Fatal(err)
	}
	if got := fileSize(t, filepath.Join(dir, "main.jb")); got > sizeAfterDelete+2*int64(pageSize) {
		t.Fatalf("freed pages not reused: %d -> %d", sizeAfterDelete, got)
	}
}

func fileSize(t *testing.T, path string) int64 {
	t.Helper()
	st, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	return st.Size()
}

// TestJSONPageSizeCompatibility: main.jb keeps its own page size; files created
// before the 1.5KB default (8KB/2KB) stay readable.
func TestJSONPageSizeCompatibility(t *testing.T) {
	dir := t.TempDir()
	j, err := openJSONEngineWithPageSize(dir, 8192)
	if err != nil {
		t.Fatal(err)
	}
	if err := j.CreateCollection("c", nil); err != nil {
		t.Fatal(err)
	}
	payload, _ := encodeJSONDocument(jsonTestNode(t, `{"id":1,"name":"legacy"}`))
	if _, err := j.NewDocument("c", payload); err != nil {
		t.Fatal(err)
	}
	if err := j.Close(); err != nil {
		t.Fatal(err)
	}
	j, err = openJSONEngine(dir) // default 1536, file stays 8192
	if err != nil {
		t.Fatal(err)
	}
	defer j.Close()
	if j.pf.pageSize != 8192 {
		t.Fatalf("page size = %d, want 8192", j.pf.pageSize)
	}
	got, _, err := j.GetDocument("c", 1)
	if err != nil || string(got) != string(payload) {
		t.Fatalf("legacy doc read: err=%v equal=%v", err, string(got) == string(payload))
	}
}

func TestJSONCatalogRejectsHugeCounts(t *testing.T) {
	// version 4, collection count = 0xffffffff: must fail, not allocate/loop.
	if _, err := decodeJSONCatalog([]byte{0, 0, 0, 4, 0xff, 0xff, 0xff, 0xff}); err == nil {
		t.Fatal("huge catalog count accepted")
	}
	// One collection with an absurd index count.
	data := []byte{0, 0, 0, 4, 1, 0, 0, 0, 0, 1, 'c', 0, 0, 0, 0,
		0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0,
		0xff, 0xff, 0xff, 0xff}
	if _, err := decodeJSONCatalog(data); err == nil {
		t.Fatal("huge index count accepted")
	}
}
