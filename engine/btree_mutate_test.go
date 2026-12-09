// SPDX-License-Identifier: MIT

package engine

import (
	"fmt"
	"sort"
	"strings"
	"testing"
)

func btreeTestKey(i int) string {
	return fmt.Sprintf("%06d-%s", i, strings.Repeat("k", 40))
}

// TestBTreePutRemove covers incremental inserts (including leaf/internal
// splits), lookups, ordered leaf traversal, deletes and multikey unions.
func TestBTreePutRemove(t *testing.T) {
	pf, path := openTestPagedFile(t)
	defer func() { _ = pf.close() }()

	const n = 3000
	root := uint64(0)
	for i := 0; i < n; i++ {
		var err error
		root, err = pf.btreePut(root, btreeTestKey(i), []uint64{uint64(i)}, true)
		if err != nil {
			t.Fatalf("put %d: %v", i, err)
		}
	}
	// 逐键查找
	for i := 0; i < n; i += 37 {
		got, err := pf.btreeLookup(root, btreeTestKey(i))
		if err != nil || len(got) != 1 || got[0] != uint64(i) {
			t.Fatalf("lookup %d = %v (err %v)", i, got, err)
		}
	}
	// 叶子链完整且有序
	leaf, err := pf.btreeFirstLeaf(root)
	if err != nil {
		t.Fatal(err)
	}
	var keys []string
	for page := leaf; page != nil; {
		for _, e := range page.entries {
			keys = append(keys, e.key)
		}
		if !validPageID(page.next) {
			break
		}
		p, err := pf.readPage(page.next)
		if err != nil {
			t.Fatal(err)
		}
		page, err = btreeNodeFromPage(p)
		if err != nil {
			t.Fatal(err)
		}
	}
	if len(keys) != n {
		t.Fatalf("leaf chain has %d keys, want %d", len(keys), n)
	}
	if !sort.StringsAreSorted(keys) {
		t.Fatal("leaf chain is not sorted")
	}
	rootPage, err := pf.readPage(root)
	if err != nil {
		t.Fatal(err)
	}
	rootNode, err := btreeNodeFromPage(rootPage)
	if err != nil {
		t.Fatal(err)
	}
	if rootNode.kind != btreeInternal {
		t.Fatalf("3000 padded keys should split the root, kind = %d", rootNode.kind)
	}
	// 关闭重开后树仍可读
	if err := pf.close(); err != nil {
		t.Fatal(err)
	}
	pf, err = openPagedFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if got, err := pf.btreeLookup(root, btreeTestKey(123)); err != nil || len(got) != 1 || got[0] != 123 {
		t.Fatalf("reopen lookup = %v (err %v)", got, err)
	}

	// 删除一半
	for i := 0; i < n; i += 2 {
		var err error
		root, err = pf.btreeRemove(root, btreeTestKey(i), nil)
		if err != nil {
			t.Fatalf("remove %d: %v", i, err)
		}
	}
	for i := 0; i < n; i++ {
		got, err := pf.btreeLookup(root, btreeTestKey(i))
		if err != nil {
			t.Fatal(err)
		}
		want := i%2 == 1
		if want != (len(got) == 1) {
			t.Fatalf("key %d presence = %v, want %v", i, got, want)
		}
	}
	// 全部删除后再插入
	for i := 1; i < n; i += 2 {
		var err error
		root, err = pf.btreeRemove(root, btreeTestKey(i), nil)
		if err != nil {
			t.Fatal(err)
		}
	}
	for i := 0; i < n; i += 41 {
		if got, _ := pf.btreeLookup(root, btreeTestKey(i)); len(got) != 0 {
			t.Fatalf("key %d survived delete-all", i)
		}
	}
	root, err = pf.btreePut(root, "again", []uint64{7}, true)
	if err != nil {
		t.Fatal(err)
	}
	if got, _ := pf.btreeLookup(root, "again"); len(got) != 1 || got[0] != 7 {
		t.Fatalf("reinsert after delete-all = %v", got)
	}
}

// TestBTreeMultikeyUnion covers path-index style value lists.
func TestBTreeMultikeyUnion(t *testing.T) {
	pf, _ := openTestPagedFile(t)
	defer pf.close()
	root, err := pf.btreePut(0, "k", []uint64{1, 2}, false)
	if err != nil {
		t.Fatal(err)
	}
	root, err = pf.btreePut(root, "k", []uint64{2, 3}, false)
	if err != nil {
		t.Fatal(err)
	}
	got, err := pf.btreeLookup(root, "k")
	if err != nil || fmt.Sprint(got) != "[1 2 3]" {
		t.Fatalf("union = %v (err %v)", got, err)
	}
	root, err = pf.btreeRemove(root, "k", []uint64{2})
	if err != nil {
		t.Fatal(err)
	}
	got, _ = pf.btreeLookup(root, "k")
	if fmt.Sprint(got) != "[1 3]" {
		t.Fatalf("after remove value = %v", got)
	}
	// 空列表删除整键
	root, err = pf.btreeRemove(root, "k", nil)
	if err != nil {
		t.Fatal(err)
	}
	if got, _ := pf.btreeLookup(root, "k"); len(got) != 0 {
		t.Fatalf("key survived remove-all-values: %v", got)
	}
}

// TestBTreeDeleteMergesEmptyPages checks deletes remove empty leaves/pages and
// collapse the root, instead of leaving holes in the tree.
func TestBTreeDeleteMergesEmptyPages(t *testing.T) {
	pf, _ := openTestPagedFile(t)
	defer pf.close()
	root := uint64(0)
	const n = 1500
	for i := 0; i < n; i++ {
		var err error
		root, err = pf.btreePut(root, btreeTestKey(i), []uint64{uint64(i)}, true)
		if err != nil {
			t.Fatal(err)
		}
	}
	freeBefore := pf.freePageCount()
	for i := 0; i < n; i++ {
		var err error
		root, err = pf.btreeRemove(root, btreeTestKey(i), nil)
		if err != nil {
			t.Fatalf("remove %d: %v", i, err)
		}
	}
	if root != 0 {
		t.Fatalf("tree root after deleting all = %d, want 0", root)
	}
	if pf.freePageCount() <= freeBefore {
		t.Fatalf("pages not returned: %d -> %d", freeBefore, pf.freePageCount())
	}
	// 部分删除：树中不允许留下空叶/空内部页
	root = 0
	for i := 0; i < n; i++ {
		var err error
		root, err = pf.btreePut(root, btreeTestKey(i), []uint64{uint64(i)}, true)
		if err != nil {
			t.Fatal(err)
		}
	}
	for i := 0; i < n/2; i++ {
		var err error
		root, err = pf.btreeRemove(root, btreeTestKey(i), nil)
		if err != nil {
			t.Fatal(err)
		}
	}
	if root == 0 {
		t.Fatal("tree emptied too early")
	}
	seen := map[uint64]bool{}
	var walk func(uint64)
	walk = func(id uint64) {
		if !validPageID(id) || seen[id] {
			return
		}
		seen[id] = true
		p, err := pf.readPage(id)
		if err != nil {
			t.Fatalf("page %d: %v", id, err)
		}
		node, err := btreeNodeFromPage(p)
		if err != nil {
			t.Fatalf("page %d: %v", id, err)
		}
		if len(node.entries) == 0 {
			t.Fatalf("empty tree page %d left behind", id)
		}
		if node.kind == btreeInternal {
			for _, e := range node.entries {
				walk(e.child)
			}
		}
	}
	walk(root)
}
