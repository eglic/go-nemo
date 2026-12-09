// SPDX-License-Identifier: MIT

package engine

import (
	"fmt"
	"strings"
	"sync"
	"testing"
)

// TestJSONConcurrentReadersWriters hammers reads while another goroutine
// replaces/deletes documents. Deferred page reclamation must keep readers from
// seeing freed/reused chunk pages (CRC/ownership errors).
func TestJSONConcurrentReadersWriters(t *testing.T) {
	j, _ := openTestJSONEngine(t)
	defer j.Close()
	if err := j.CreateCollection("c", nil); err != nil {
		t.Fatal(err)
	}
	payload := func(n int64) []byte {
		doc, err := encodeJSONDocument(jsonTestNode(t, `{"n":`+intToString(int(n))+`,"s":"payload"}`))
		if err != nil {
			t.Fatal(err)
		}
		return doc
	}
	seed := make([][]byte, 40)
	for i := range seed {
		seed[i] = payload(int64(i + 1))
	}
	ids, err := j.InsertDocuments("c", seed)
	if err != nil {
		t.Fatal(err)
	}

	errCh := make(chan error, 64)
	note := func(err error) {
		if err == nil {
			return
		}
		if strings.Contains(err.Error(), "not found") {
			return
		}
		select {
		case errCh <- err:
		default:
		}
	}

	var wg sync.WaitGroup
	// 两个写者：覆盖 / 原地补丁 / 删除 / 新增
	for w := 0; w < 2; w++ {
		wg.Add(1)
		go func(w int) {
			defer wg.Done()
			for i := 0; i < 120; i++ {
				id := ids[(w*120+i)%len(ids)]
				switch i % 4 {
				case 0:
					_, err := j.PutDocument("c", id, payload(int64(1000+i)))
					note(err)
				case 1:
					patched, err := j.PatchDocument("c", id, map[string]*jsonNode{"n": jsonIntNode(int64(i))})
					_ = patched
					note(err)
				case 2:
					_, err := j.DeleteDocumentCAS("c", id, 0)
					note(err)
				case 3:
					_, err := j.NewDocument("c", payload(int64(2000+i)))
					note(err)
				}
			}
		}(w)
	}
	// 四个读者：按 id 读 + 全量扫描解码
	for r := 0; r < 4; r++ {
		wg.Add(1)
		go func(r int) {
			defer wg.Done()
			for i := 0; i < 150; i++ {
				id := ids[(r*37+i)%len(ids)]
				got, _, err := j.GetDocument("c", id)
				if err != nil {
					note(err)
					continue
				}
				if _, err := decodeJSONDocument(got); err != nil {
					note(fmt.Errorf("decode doc %d: %w", id, err))
				}
				if i%10 == 0 {
					if err := j.ScanDocuments("c", func(_ uint64, _ uint64, payload []byte) error {
						_, err := decodeJSONDocument(payload)
						return err
					}); err != nil {
						note(fmt.Errorf("scan: %w", err))
					}
				}
			}
		}(r)
	}
	wg.Wait()
	close(errCh)
	for err := range errCh {
		t.Errorf("concurrent error: %v", err)
	}
	// 收尾：所有存活文档仍可完整读取
	if err := j.ScanDocuments("c", func(_ uint64, _ uint64, payload []byte) error {
		if _, err := decodeJSONDocument(payload); err != nil {
			return err
		}
		return nil
	}); err != nil {
		t.Fatalf("final scan: %v", err)
	}
	if err := j.Compact(); err != nil {
		t.Fatalf("compact after concurrent workload: %v", err)
	}
}
