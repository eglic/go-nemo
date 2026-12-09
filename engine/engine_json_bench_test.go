// SPDX-License-Identifier: MIT

package engine

// JSON engine benchmarks. The write benchmark pays one WAL commit (fsync) per
// document — that is the honest cost model for the current engine. The scan
// benchmark seeds documents inside one commit so it measures reads.

import (
	"bytes"
	"fmt"
	"testing"
)

func benchJSONEngine(b *testing.B) (*jsonEngine, func()) {
	b.Helper()
	dir := b.TempDir()
	j, err := openJSONEngine(dir)
	if err != nil {
		b.Fatal(err)
	}
	return j, func() { _ = j.Close() }
}

// seedJSONDocs writes n documents inside a single commit (fast fixture).
func seedJSONDocs(b *testing.B, j *jsonEngine, coll string, n int) {
	b.Helper()
	if err := j.CreateCollection(coll, nil); err != nil {
		b.Fatal(err)
	}
	err := j.commit(func() error {
		c, err := j.Collection(coll)
		if err != nil {
			return err
		}
		for i := 0; i < n; i++ {
			id := uint64(i + 1)
			node := &jsonNode{tag: jsonTagObject}
			setJSONField(node, "id", jsonIntNode(int64(id)))
			setJSONField(node, "n", jsonIntNode(int64(i%1000)))
			setJSONField(node, "s", &jsonNode{tag: jsonTagString, s: fmt.Sprintf("doc-%06d", i)})
			payload, err := encodeJSONDocument(node)
			if err != nil {
				return err
			}
			root, err := j.pf.writeJSONDoc(id, payload)
			if err != nil {
				return err
			}
			ref := jsonDocRef{chunkRoot: root, version: 1, totalLen: uint32(len(payload)), crc: jsonDocChecksum(payload)}
			c.DocRoot, err = j.pf.btreePutRaw(c.DocRoot, jsonDocKey(id), ref.encode(), true)
			if err != nil {
				return err
			}
			c.NextDocID = id + 1
		}
		return j.persistCatalog()
	})
	if err != nil {
		b.Fatal(err)
	}
}

func BenchmarkJSONCodec(b *testing.B) {
	node, err := parseJSONDocument([]byte(`{"user_id":12345,"name":"benchmark","tags":["a","b","c"],"view":{"size":5,"active":true}}`))
	if err != nil {
		b.Fatal(err)
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		doc, err := encodeJSONDocument(node)
		if err != nil {
			b.Fatal(err)
		}
		if _, err := decodeJSONDocument(doc); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkJSONDocPut(b *testing.B) {
	j, cleanup := benchJSONEngine(b)
	defer cleanup()
	if err := j.CreateCollection("c", nil); err != nil {
		b.Fatal(err)
	}
	payload, err := encodeJSONDocument(jsonTestNodeB(b, `{"id":1,"n":1,"s":"hello"}`))
	if err != nil {
		b.Fatal(err)
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := j.NewDocument("c", payload); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkJSONDocGet(b *testing.B) {
	j, cleanup := benchJSONEngine(b)
	defer cleanup()
	seedJSONDocs(b, j, "c", 1000)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		id := uint64(i%1000 + 1)
		if _, _, err := j.GetDocument("c", id); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkJSONDocPatchInPlace(b *testing.B) {
	j, cleanup := benchJSONEngine(b)
	defer cleanup()
	if err := j.CreateCollection("c", nil); err != nil {
		b.Fatal(err)
	}
	payload, err := encodeJSONDocument(jsonTestNodeB(b, `{"id":1,"n":1,"s":"hello"}`))
	if err != nil {
		b.Fatal(err)
	}
	id, err := j.NewDocument("c", payload)
	if err != nil {
		b.Fatal(err)
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		patched, err := j.PatchDocument("c", id, map[string]*jsonNode{"n": jsonIntNode(int64(i))})
		if err != nil || !patched {
			b.Fatalf("patch = %v (err %v)", patched, err)
		}
	}
}

func BenchmarkJSONScanTable5000(b *testing.B) {
	j, cleanup := benchJSONEngine(b)
	defer cleanup()
	seedJSONDocs(b, j, "c", 5000)
	c, _ := j.Collection("c")
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		tbl, err := jsonVirtualTableTestHook(j, c)
		if err != nil {
			b.Fatal(err)
		}
		if len(tbl.Rows) != 5000 {
			b.Fatalf("rows = %d", len(tbl.Rows))
		}
	}
}

// jsonVirtualTableTestHook exposes the materialisation for benchmarks.
func jsonVirtualTableTestHook(j *jsonEngine, c *jsonCollection) (*Table, error) {
	d := &DB{dir: j.dir, jsonEng: j}
	return d.jsonVirtualTable(j, c)
}

func jsonTestNodeB(b *testing.B, src string) *jsonNode {
	b.Helper()
	n, err := parseJSONDocument([]byte(src))
	if err != nil {
		b.Fatal(err)
	}
	return n
}

var _ = bytes.Equal

func BenchmarkJSONDocBatchInsert100(b *testing.B) {
	j, cleanup := benchJSONEngine(b)
	defer cleanup()
	if err := j.CreateCollection("c", nil); err != nil {
		b.Fatal(err)
	}
	payload, err := encodeJSONDocument(jsonTestNodeB(b, `{"id":1,"n":1,"s":"hello"}`))
	if err != nil {
		b.Fatal(err)
	}
	batch := make([][]byte, 100)
	for i := range batch {
		batch[i] = payload
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := j.InsertDocuments("c", batch); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkJSONDocBatchUpdate100(b *testing.B) {
	j, cleanup := benchJSONEngine(b)
	defer cleanup()
	seedJSONDocs(b, j, "c", 100)
	updates := make([]jsonDocUpdate, 100)
	for i := range updates {
		updates[i] = jsonDocUpdate{ID: uint64(i + 1), Sets: map[string]*jsonNode{"n": jsonIntNode(int64(i))}}
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := j.UpdateDocuments("c", updates); err != nil {
			b.Fatal(err)
		}
	}
}
