// SPDX-License-Identifier: MIT

package engine

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// recoverPagedEngine replays committed page images from a per-engine WAL
// prefix, then removes those segments (the per-commit header flush makes the
// .nm file the checkpoint). Uncommitted page images are undone in reverse so a
// crash between flushHeader and commit cannot leave half-written state.
func recoverPagedEngine(pf *PagedFile, walDir, prefix string) error {
	records, _, _, err := readWALRecordsFor(walDir, prefix)
	if err != nil {
		return err
	}
	committed := make(map[uint64]bool)
	for _, r := range records {
		if r.Type == walTypeTxnCommit {
			committed[r.TxnID] = true
		}
	}
	applied := 0
	for i := len(records) - 1; i >= 0; i-- {
		r := records[i]
		if r.Type != walTypePageWrite || committed[r.TxnID] {
			continue
		}
		img, err := parsePageImage(r)
		if err != nil {
			return err
		}
		if err := pf.writeRecoveryPage(img.PageID, Page(append([]byte(nil), img.Before...))); err != nil {
			return err
		}
	}
	for _, r := range records {
		if r.Type != walTypePageWrite || !committed[r.TxnID] {
			continue
		}
		if err := redoPage(pf, r); err != nil {
			return err
		}
		applied++
	}
	removeWALSegments(walDir, prefix)
	if applied > 0 {
		return pf.reloadHeader()
	}
	return nil
}

func removeWALSegments(walDir, prefix string) {
	entries, err := os.ReadDir(walDir)
	if err != nil {
		return
	}
	for _, e := range entries {
		if e.IsDir() || !strings.HasPrefix(e.Name(), prefix) {
			continue
		}
		_ = os.Remove(filepath.Join(walDir, e.Name()))
	}
}

// ensurePagedWALClean rejects read-only opens when a paged engine's WAL may
// still need replay (recovery writes pages).
func ensurePagedWALClean(walDir, prefix, name string) error {
	if _, err := os.ReadDir(walDir); err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	records, _, _, err := readWALRecordsFor(walDir, prefix)
	if err != nil {
		return fmt.Errorf("%s WAL needs recovery: %w", name, err)
	}
	if len(records) > 0 {
		return fmt.Errorf("%s WAL has %d record(s); open the database writable once to recover before using read-only mode", name, len(records))
	}
	return nil
}
