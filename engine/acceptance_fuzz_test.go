// SPDX-License-Identifier: MIT

package engine

import "testing"

// FuzzParseSQL feeds arbitrary bytes to the SQL parser; it must never panic.
func FuzzParseSQL(f *testing.F) {
	for _, seed := range []string{
		"SELECT 1",
		"CREATE TABLE t (id INTEGER PRIMARY KEY)",
		"CREATE INDEX i ON t(id)",
		"CREATE NEMO SPACE s PAGE 4096",
		"INSERT INTO t VALUES (1)",
		"ROTATE LOG TABLE l BEFORE '2026-01-01'",
		"SELECT * FROM t WHERE a=? AND b>?",
	} {
		f.Add([]byte(seed))
	}
	f.Fuzz(func(t *testing.T, data []byte) {
		if len(data) > 8192 {
			return
		}
		_, _ = parseX(string(data))
	})
}

// FuzzDecodeMaster feeds arbitrary bytes to the master.ms payload decoder.
func FuzzDecodeMaster(f *testing.F) {
	f.Add([]byte{})
	f.Add([]byte("MST1"))
	f.Fuzz(func(t *testing.T, data []byte) {
		if len(data) > 1<<20 {
			return
		}
		_, _ = decodeMaster(data)
	})
}

// FuzzDecodeJSONCatalog feeds arbitrary bytes to the JSON catalog decoder.
func FuzzDecodeJSONCatalog(f *testing.F) {
	f.Add([]byte{})
	f.Add([]byte{0, 0, 0, 0})
	f.Fuzz(func(t *testing.T, data []byte) {
		if len(data) > 1<<20 {
			return
		}
		_, _ = decodeJSONCatalog(data)
	})
}
