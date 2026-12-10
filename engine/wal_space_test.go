// SPDX-License-Identifier: MIT

package engine

import (
	"bytes"
	"fmt"
	"path/filepath"
	"testing"
)

func TestCheckpointStateCarriesSpaceID(t *testing.T) {
	in := checkpointState{
		MaxTxnID: 9,
		Txns:     []checkpointTxn{{ID: 3, First: 5, Last: 7}},
		Dirty: []checkpointDirty{
			{SpaceID: 2, PageID: 2, RecLSN: 12},
			{SpaceID: 1, PageID: 2, RecLSN: 11},
		},
	}
	b := marshalCheckpointState(in)
	if got := walCheckpointStateVersion; got != 2 {
		t.Fatalf("checkpoint state version = %d, want 2", got)
	}
	out, err := parseCheckpointState(b)
	if err != nil {
		t.Fatal(err)
	}
	if len(out.Dirty) != 2 {
		t.Fatalf("dirty entries = %+v", out.Dirty)
	}
	if out.Dirty[0] != (checkpointDirty{SpaceID: 1, PageID: 2, RecLSN: 11}) {
		t.Fatalf("dirty[0] = %+v", out.Dirty[0])
	}
	if out.Dirty[1] != (checkpointDirty{SpaceID: 2, PageID: 2, RecLSN: 12}) {
		t.Fatalf("dirty[1] = %+v", out.Dirty[1])
	}
}

func TestRecoverWALDispatchesBySpaceID(t *testing.T) {
	dir := t.TempDir()
	walDir := filepath.Join(dir, "wal")
	w, err := newWALManager(walDir, walPrefixNemo)
	if err != nil {
		t.Fatal(err)
	}
	defer w.close()

	pfA, err := createPagedFileSized(filepath.Join(dir, "a.nm"), 8192)
	if err != nil {
		t.Fatal(err)
	}
	defer pfA.close()
	pfB, err := createPagedFileSized(filepath.Join(dir, "b.nm"), 8192)
	if err != nil {
		t.Fatal(err)
	}
	defer pfB.close()

	before := make(Page, 8192)
	afterA := pfA.newPage(5)
	copy(afterA[pageHeaderSize:], []byte("space-one"))
	afterB := pfB.newPage(5)
	copy(afterB[pageHeaderSize:], []byte("space-two"))

	if _, err := w.append(walTypeTxnBegin, 1, nil); err != nil {
		t.Fatal(err)
	}
	for _, img := range []struct {
		space uint64
		after Page
	}{{1, afterA}, {2, afterB}} {
		payload := makePageImagePayload(img.space, 5, before, img.after)
		if _, err := w.append(walTypePageWrite, 1, payload); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := w.append(walTypeTxnCommit, 1, nil); err != nil {
		t.Fatal(err)
	}
	if err := w.flush(); err != nil {
		t.Fatal(err)
	}

	spaces := map[uint64]*PagedFile{1: pfA, 2: pfB}
	resolve := func(spaceID uint64) (*PagedFile, error) {
		pf, ok := spaces[spaceID]
		if !ok {
			return nil, fmt.Errorf("unknown space %d", spaceID)
		}
		return pf, nil
	}
	if err := recoverWAL(w, resolve); err != nil {
		t.Fatal(err)
	}

	gotA, err := pfA.readPage(5)
	if err != nil {
		t.Fatal(err)
	}
	gotB, err := pfB.readPage(5)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.HasPrefix(gotA[pageHeaderSize:], []byte("space-one")) {
		t.Fatalf("space 1 page content = %q", gotA[pageHeaderSize:pageHeaderSize+9])
	}
	if !bytes.HasPrefix(gotB[pageHeaderSize:], []byte("space-two")) {
		t.Fatalf("space 2 page content = %q", gotB[pageHeaderSize:pageHeaderSize+9])
	}

	if err := recoverWAL(w, func(uint64) (*PagedFile, error) {
		return nil, fmt.Errorf("unknown space")
	}); err == nil {
		t.Fatal("recovery accepted an unknown space id")
	}
}
