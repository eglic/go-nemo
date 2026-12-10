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
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestJSONScale100k(t *testing.T) {
	if os.Getenv("NEMO_JSON_SCALE") != "1" {
		t.Skip("set NEMO_JSON_SCALE=1 to run the 100k-document scale test")
	}
	dir := os.Getenv("NEMO_JSON_SCALE_DIR")
	if dir == "" {
		dir = t.TempDir()
	} else {
		_ = os.RemoveAll(dir)
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if os.Getenv("NEMO_JSON_SCALE_KEEP") != "1" {
		defer os.RemoveAll(dir)
	}

	j, err := openJSONEngine(dir)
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
	if st, err := os.Stat(filepath.Join(dir, "json.nm")); err == nil {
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

	t.Logf("100k docs: write=%v (%.2f ms/doc), json.nm=%.1f MiB",
		writeDur, float64(writeDur.Milliseconds())/total, float64(jsonSize)/(1<<20))
	t.Logf("index build=%v, get1000=%v (%.0f µs/get), scan=%v (%d docs, %.1f µs/doc), index query=%v (%d ids)",
		indexDur, getDur, float64(getDur.Microseconds())/1000,
		scanDur, scanned, float64(scanDur.Microseconds())/float64(scanned),
		queryDur, len(ids))
	t.Logf("web page (JSONTablePage offset 50000 limit 100) = %v", pageDur)
}
