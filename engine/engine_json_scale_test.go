// SPDX-License-Identifier: MIT

package engine

// Scale validation for the JSON engine. Skipped by default:
//
//	NEMO_JSON_SCALE=1 NEMO_JSON_SCALE_DIR=D:/Temp/nemo-scale \
//	  go test ./engine -run TestJSONScale100k -v -timeout 30m
//
// It writes ~800MB (100k documents × one 8KB chunk page) and reports write,
// index-build, read and scan timings.

import (
	"fmt"
	"git.ziima.cn/eglic/nss-core/consts"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestJSONScale100k(t *testing.T) {
	if os.Getenv(consts.NEMO_ENV_JSON_SCALE) != "1" {
		t.Skip("set NEMO_JSON_SCALE=1 to run the 100k-document scale test")
	}
	dir := os.Getenv(consts.NEMO_ENV_JSON_SCALE_DIR)
	if dir == "" {
		dir = t.TempDir()
	} else {
		_ = os.RemoveAll(dir)
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if os.Getenv(consts.NEMO_ENV_JSON_SCALE_KEEP) != "1" {
		defer os.RemoveAll(dir)
	}

	pageSize := jsonDefaultPageSize
	if v := os.Getenv(consts.NEMO_ENV_JSON_PAGE_SIZE); v != "" {
		if _, err := fmt.Sscanf(v, "%d", &pageSize); err != nil {
			t.Fatal(err)
		}
	}
	j, err := openJSONEngineWithPageSize(dir, pageSize)
	if err != nil {
		t.Fatal(err)
	}
	if err := j.CreateCollection("c", nil); err != nil {
		t.Fatal(err)
	}

	const total = 100000
	const batchSize = 2000
	start := time.Now()
	for base := 0; base < total; base += batchSize {
		batch := make([][]byte, 0, batchSize)
		for i := base; i < base+batchSize && i < total; i++ {
			node := &jsonNode{tag: jsonTagObject}
			setJSONField(node, "id", jsonIntNode(int64(i+1)))
			setJSONField(node, "n", jsonIntNode(int64(i%1000)))
			setJSONField(node, "s", &jsonNode{tag: jsonTagString, s: "value-" + intToString(i%100)})
			payload, err := encodeJSONDocument(node)
			if err != nil {
				t.Fatal(err)
			}
			batch = append(batch, payload)
		}
		if _, err := j.InsertDocuments("c", batch); err != nil {
			t.Fatal(err)
		}
	}
	writeDur := time.Since(start)
	jsonSize := int64(0)
	if st, err := os.Stat(filepath.Join(dir, "main.jb")); err == nil {
		jsonSize = st.Size()
	}

	idxStart := time.Now()
	if err := j.CreateIndex("c", "i_n", "$.n", false); err != nil {
		t.Fatal(err)
	}
	indexDur := time.Since(idxStart)

	getStart := time.Now()
	for k := 0; k < 1000; k++ {
		id := uint64((k*97)%total + 1)
		if _, _, err := j.GetDocument("c", id); err != nil {
			t.Fatal(err)
		}
	}
	getDur := time.Since(getStart)

	scanStart := time.Now()
	scanned := 0
	if err := j.ScanDocuments("c", func(_ uint64, _ uint64, payload []byte) error {
		if _, err := decodeJSONDocument(payload); err != nil {
			return err
		}
		scanned++
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	scanDur := time.Since(scanStart)

	queryStart := time.Now()
	ids, err := j.LookupIndex("c", "i_n", jsonIntNode(123))
	if err != nil {
		t.Fatal(err)
	}
	queryDur := time.Since(queryStart)

	// 存储层关闭后通过 DB 层测量 Web 表页路径（JSONTablePage：只读页内文档）。
	if err := j.Close(); err != nil {
		t.Fatal(err)
	}
	db, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	ctx := t.Context()
	pageStart := time.Now()
	sc, totalRows, err := db.JSONTablePage(ctx, "c", 50000, 100)
	if err != nil {
		t.Fatal(err)
	}
	pageRows := 0
	for {
		if _, err := sc.Next(); err != nil {
			break
		}
		pageRows++
	}
	sc.Close()
	if pageRows != 100 || totalRows != total {
		t.Fatalf("page rows=%d total=%d", pageRows, totalRows)
	}
	pageDur := time.Since(pageStart)

	t.Logf("100k docs: write=%v (%.2f ms/doc), main.jb=%.1f MiB",
		writeDur, float64(writeDur.Milliseconds())/total, float64(jsonSize)/(1<<20))
	t.Logf("index build=%v, get1000=%v (%.0f µs/get), scan=%v (%d docs, %.1f µs/doc), index query=%v (%d ids)",
		indexDur, getDur, float64(getDur.Microseconds())/1000,
		scanDur, scanned, float64(scanDur.Microseconds())/float64(scanned),
		queryDur, len(ids))
	t.Logf("web page (JSONTablePage offset 50000 limit 100) = %v", pageDur)
}

// TestJSONEnvelopeGrowth models the envelope workflow: insert small documents,
// then grow each one through successive batch updates. Gated like the 100k test:
//
//	NEMO_JSON_ENVELOPE=1 NEMO_JSON_ENVELOPE_DIR=D:/Temp/nemo-envelope \
//	  go test ./engine -run TestJSONEnvelopeGrowth -v
func TestJSONEnvelopeGrowth(t *testing.T) {
	if os.Getenv(consts.NEMO_ENV_JSON_ENVELOPE) != "1" {
		t.Skip("set NEMO_JSON_ENVELOPE=1 to run the envelope-growth test")
	}
	dir := os.Getenv(consts.NEMO_ENV_JSON_ENVELOPE_DIR)
	if dir == "" {
		dir = t.TempDir()
	} else {
		_ = os.RemoveAll(dir)
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if os.Getenv(consts.NEMO_ENV_JSON_ENVELOPE_KEEP) != "1" {
		defer os.RemoveAll(dir)
	}
	pageSize := jsonDefaultPageSize
	if v := os.Getenv(consts.NEMO_ENV_JSON_PAGE_SIZE); v != "" {
		if _, err := fmt.Sscanf(v, "%d", &pageSize); err != nil {
			t.Fatal(err)
		}
	}
	j, err := openJSONEngineWithPageSize(dir, pageSize)
	if err != nil {
		t.Fatal(err)
	}
	if err := j.CreateCollection("c", nil); err != nil {
		t.Fatal(err)
	}
	const docs = 2000
	const steps = 10
	empty := make([][]byte, docs)
	for i := range empty {
		node := &jsonNode{tag: jsonTagObject}
		setJSONField(node, "id", jsonIntNode(int64(i+1)))
		empty[i], _ = encodeJSONDocument(node)
	}
	start := time.Now()
	ids, err := j.InsertDocuments("c", empty)
	if err != nil {
		t.Fatal(err)
	}
	insertDur := time.Since(start)
	stat := func() int64 {
		st, err := os.Stat(filepath.Join(dir, "main.jb"))
		if err != nil {
			t.Fatal(err)
		}
		return st.Size()
	}
	sizeEmpty := stat()

	stepStart := time.Now()
	payloadLen := 200
	for step := 0; step < steps; step++ {
		updates := make([]jsonDocUpdate, docs)
		for i := 0; i < docs; i++ {
			node := &jsonNode{tag: jsonTagObject}
			setJSONField(node, "id", jsonIntNode(int64(i+1)))
			for k := 0; k <= step; k++ {
				setJSONField(node, "f"+intToString(k), &jsonNode{tag: jsonTagString, s: strings.Repeat("x", payloadLen)})
			}
			updates[i] = jsonDocUpdate{ID: ids[i], Document: node}
		}
		if _, err := j.UpdateDocuments("c", updates); err != nil {
			t.Fatal(err)
		}
	}
	updateDur := time.Since(stepStart)
	sizeFull := stat()

	if _, err := j.DeleteDocuments("c", ids, 0); err != nil {
		t.Fatal(err)
	}
	sizeDeleted := stat()
	if err := j.Close(); err != nil {
		t.Fatal(err)
	}
	j, err = openJSONEngine(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer j.Close()
	if free := j.pf.freePageCount(); free == 0 {
		t.Fatal("free bitmap empty after deleting grown documents")
	}
	if _, err := j.InsertDocuments("c", empty); err != nil {
		t.Fatal(err)
	}
	sizeReuse := stat()
	if sizeReuse > sizeDeleted+2*int64(pageSize) {
		t.Fatalf("freed pages not reused: %d -> %d", sizeDeleted, sizeReuse)
	}
	t.Logf("envelope: %d docs, empty=%.1f MiB, full=%.1f MiB, deleted=%.1f MiB, reuse=%.1f MiB",
		docs, float64(sizeEmpty)/(1<<20), float64(sizeFull)/(1<<20),
		float64(sizeDeleted)/(1<<20), float64(sizeReuse)/(1<<20))
	t.Logf("envelope: insert=%v (%.2f ms/doc), %d grow steps=%v (%.2f ms/update)",
		insertDur, float64(insertDur.Milliseconds())/docs, steps, updateDur,
		float64(updateDur.Milliseconds())/float64(docs*steps))
}
