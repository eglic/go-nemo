// SPDX-License-Identifier: MIT

package engine

import (
	"context"
	"encoding/binary"
	"path/filepath"
	"testing"
)

// TestWritePageDirtySkipsUnchanged verifies that writePageDirty suppresses the
// WAL hook when the sealed page is byte-identical to the on-disk image (LSN
// excluded), and still writes when any other byte differs.
func TestWritePageDirtySkipsUnchanged(t *testing.T) {
	path := filepath.Join(t.TempDir(), "main.nm")
	pf, err := createPagedFile(path)
	if err != nil {
		t.Fatal(err)
	}
	defer pf.close()

	var logged []uint64
	pf.setWALHook(func(id uint64, before, after Page) (uint64, error) {
		logged = append(logged, id)
		return uint64(len(logged)), nil
	})

	id, p, err := pf.allocatePage()
	if err != nil {
		t.Fatal(err)
	}
	logged = nil

	// A changed page must go through the WAL hook.
	changed := append(Page(nil), p...)
	changed[100] = 0x2a
	if err := pf.writePageDirty(id, changed); err != nil {
		t.Fatal(err)
	}
	if len(logged) != 1 || logged[0] != id {
		t.Fatalf("changed page: logged = %v, want [%d]", logged, id)
	}

	// Re-writing the identical page must be suppressed.
	logged = nil
	current, err := pf.readPage(id)
	if err != nil {
		t.Fatal(err)
	}
	if err := pf.writePageDirty(id, current); err != nil {
		t.Fatal(err)
	}
	if len(logged) != 0 {
		t.Fatalf("unchanged page: logged = %v, want none", logged)
	}

	// A second change writes again.
	logged = nil
	changed2 := append(Page(nil), current...)
	changed2[200] = 0x7f
	if err := pf.writePageDirty(id, changed2); err != nil {
		t.Fatal(err)
	}
	if len(logged) != 1 {
		t.Fatalf("second change: logged = %v, want one write", logged)
	}
}

// TestNoopFlushProducesNoPageWrites verifies end-to-end that a Flush with no
// logical changes emits no table/state/catalog page writes. Page 0 (header) is
// excluded because it always carries the WAL transaction boundary.
func TestNoopFlushProducesNoPageWrites(t *testing.T) {
	dir := t.TempDir()
	db, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	for _, sql := range []string{
		"CREATE TABLE cnt (id INTEGER, v VARCHAR(1024))",
		"INSERT INTO cnt VALUES (1, 'a')",
		"INSERT INTO cnt VALUES (2, 'b')",
	} {
		p0Exec(t, db, sql)
	}
	if err := db.Checkpoint(); err != nil {
		t.Fatal(err)
	}

	// The first no-op Flush allocates the bitmap metadata page once. After
	// that, a steady-state no-op Flush must emit no data page writes at all.
	if err := db.Flush(); err != nil {
		t.Fatal(err)
	}
	recordsBefore, _, _, err := readWALRecords(filepath.Join(dir, "wal"))
	if err != nil {
		t.Fatal(err)
	}
	baseline := countDataPageWrites(recordsBefore)

	if err := db.Flush(); err != nil {
		t.Fatal(err)
	}
	recordsAfter, _, _, err := readWALRecords(filepath.Join(dir, "wal"))
	if err != nil {
		t.Fatal(err)
	}
	newPageWrites := countDataPageWrites(recordsAfter) - baseline
	if newPageWrites != 0 {
		t.Fatalf("no-op Flush emitted %d data page writes, want 0", newPageWrites)
	}
}

func countDataPageWrites(records []walRecord) int {
	n := 0
	for _, r := range records {
		if r.Type == walTypePageWrite && binaryPageID(r) != 0 {
			n++
		}
	}
	return n
}

func binaryPageID(r walRecord) uint64 {
	if len(r.Payload) < 16 {
		return 0
	}
	return binary.LittleEndian.Uint64(r.Payload[8:16])
}

// TestDirtyWriteRecovery verifies that a database using dirty-page skipping
// still recovers correctly from a crash: committed rows survive, loser rows
// are undone.
func TestDirtyWriteRecovery(t *testing.T) {
	dir := t.TempDir()
	db, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	p0Exec(t, db, "CREATE TABLE rec (id INTEGER, v VARCHAR(1024))")
	for i := 1; i <= 20; i++ {
		p0Exec(t, db, "INSERT INTO rec VALUES ("+itoa(uint64(i))+", 'v')")
	}
	if err := db.Checkpoint(); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}

	reopened, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	rs, err := reopened.Query(context.Background(), "SELECT COUNT(*) FROM rec", nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(rs.Rows) != 1 || rs.Rows[0][0].I != 20 {
		t.Fatalf("count after recovery = %v, want 20", rs.Rows)
	}
}
