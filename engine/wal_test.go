// SPDX-License-Identifier: MIT

package engine

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"testing"
)

func TestWALRecordRoundTrip(t *testing.T) {
	in := walRecord{
		LSN:         42,
		TxnID:       7,
		PrevLSN:     41,
		UndoNextLSN: 0,
		Type:        walTypePageWrite,
		Payload:     []byte("page-image"),
	}
	b := walRecordBytes(in)
	got, size, err := parseWalRecord(b)
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if size != len(b) {
		t.Fatalf("size = %d, want %d", size, len(b))
	}
	if got.LSN != in.LSN || got.TxnID != in.TxnID || got.PrevLSN != in.PrevLSN || got.Type != in.Type {
		t.Fatalf("header mismatch: %+v", got)
	}
	if !bytes.Equal(got.Payload, in.Payload) {
		t.Fatalf("payload mismatch: %q", got.Payload)
	}
	b[10] ^= 0xff
	if _, _, err := parseWalRecord(b); err == nil {
		t.Fatal("corrupt WAL record checksum was accepted")
	}
}

func TestWALSegmentStartsAtOne(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "db")
	db, err := Open(dir)
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	defer func() { _ = db.Close() }()
	if _, err := os.Stat(filepath.Join(dir, "wal", "00000001.wal")); err != nil {
		t.Fatalf("legacy-style WAL segment missing: %v", err)
	}
}

func TestCheckpointRecoveryKeepsCommittedRows(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "db")
	db, err := Open(dir)
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	ctx := context.Background()
	for _, q := range []string{
		"CREATE TABLE t (id INTEGER, name TEXT)",
		"INSERT INTO t VALUES (1, 'redo')",
		"INSERT INTO t VALUES (2, 'checkpoint')",
	} {
		if _, err := db.exec(ctx, q, nil, nil); err != nil {
			t.Fatalf("exec %q: %v", q, err)
		}
	}
	if err := db.Checkpoint(); err != nil {
		t.Fatalf("checkpoint: %v", err)
	}
	if err := db.Close(); err != nil {
		t.Fatalf("close: %v", err)
	}
	reopened, err := Open(dir)
	if err != nil {
		t.Fatalf("reopen: %v", err)
	}
	defer func() { _ = reopened.Close() }()
	rs, err := reopened.query(ctx, "SELECT id, name FROM t ORDER BY id", nil, nil)
	if err != nil {
		t.Fatalf("query: %v", err)
	}
	if len(rs.Rows) != 2 || rs.Rows[0][1].S != "redo" || rs.Rows[1][1].S != "checkpoint" {
		t.Fatalf("rows after recovery: %+v", rs.Rows)
	}
	if _, err := readMasterRecord(filepath.Join(dir, "master.nm")); err != nil {
		t.Fatalf("master record: %v", err)
	}
}

func TestRecoveryUndoesLoserPageWrite(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "db")
	db, err := Open(dir)
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	ctx := context.Background()
	if _, err := db.exec(ctx, "CREATE TABLE t (id INTEGER)", nil, nil); err != nil {
		t.Fatalf("create: %v", err)
	}
	if _, err := db.exec(ctx, "INSERT INTO t VALUES (7)", nil, nil); err != nil {
		t.Fatalf("insert: %v", err)
	}
	if err := db.Close(); err != nil {
		t.Fatalf("close: %v", err)
	}

	db, err = Open(dir)
	if err != nil {
		t.Fatalf("reopen: %v", err)
	}
	valid, err := db.pf.readPage(1)
	if err != nil {
		t.Fatalf("read page: %v", err)
	}
	before := append([]byte(nil), valid...)
	corrupt := append(Page(nil), valid...)
	corrupt[len(corrupt)-1] ^= 0xff
	txID, err := db.wal.append(walTypeTxnBegin, 999, nil)
	if err != nil {
		t.Fatalf("append begin: %v", err)
	}
	db.walTxn = txID
	if err := db.pf.writePage(1, corrupt); err != nil {
		t.Fatalf("write corrupt page: %v", err)
	}
	db.walTxn = 0
	// Simulate a crash: no commit record, no checkpoint.
	rawClose(t, db)

	recovered, err := Open(dir)
	if err != nil {
		t.Fatalf("recover open: %v", err)
	}
	defer func() { _ = recovered.Close() }()
	got, err := recovered.pf.readPage(1)
	if err != nil {
		t.Fatalf("read recovered page: %v", err)
	}
	// Recovery stamps the CLR LSN into the page header, so compare the
	// corrupted payload byte rather than the whole page image.
	if got[len(got)-1] != before[len(before)-1] {
		t.Fatalf("loser page write was not undone: got %02x want %02x",
			got[len(got)-1], before[len(before)-1])
	}
	h := got.header()
	stored := h.Checksum
	h.Checksum = 0
	got.setHeader(h)
	if stored != calculateChecksum(got) {
		t.Fatal("recovered page checksum mismatch")
	}
	rs, err := recovered.query(ctx, "SELECT id FROM t", nil, nil)
	if err != nil {
		t.Fatalf("query: %v", err)
	}
	if len(rs.Rows) != 1 || rs.Rows[0][0].I != 7 {
		t.Fatalf("rows after undo: %+v", rs.Rows)
	}
}

func TestCorruptWALRecordRejectedOnOpen(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "db")
	db, err := Open(dir)
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	if _, err := db.exec(context.Background(), "CREATE TABLE t (id INTEGER)", nil, nil); err != nil {
		t.Fatalf("create: %v", err)
	}
	if err := db.Close(); err != nil {
		t.Fatalf("close: %v", err)
	}
	seg := filepath.Join(dir, "wal", "00000001.wal")
	b, err := os.ReadFile(seg)
	if err != nil {
		t.Fatalf("read WAL: %v", err)
	}
	if len(b) <= walSegHeaderSize+walRecHeaderSize {
		t.Fatalf("WAL too short: %d", len(b))
	}
	b[walSegHeaderSize+10] ^= 0xff
	if err := os.WriteFile(seg, b, 0o644); err != nil {
		t.Fatalf("corrupt WAL: %v", err)
	}
	if _, err := Open(dir); err == nil {
		t.Fatal("corrupt WAL record was accepted")
	}
}

func TestLegacyWALSegmentNameReadable(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "db")
	db, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if _, err := db.Exec(ctx, "CREATE TABLE legacy (id INTEGER)", nil); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(ctx, "INSERT INTO legacy VALUES (7)", nil); err != nil {
		t.Fatal(err)
	}
	rawClose(t, db)
	short := filepath.Join(dir, "wal", "00000001.wal")
	legacy := filepath.Join(dir, "wal", "0000000000000001.wal")
	if err := os.Rename(short, legacy); err != nil {
		t.Fatal(err)
	}
	re, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer re.Close()
	if got := p0Scalar(t, re, "SELECT COUNT(*) FROM legacy"); got != "1" {
		t.Fatalf("legacy WAL count = %q", got)
	}
}
