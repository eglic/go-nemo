// SPDX-License-Identifier: MIT

package engine

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestNemoConfigCreatedAndApplied(t *testing.T) {
	dir := t.TempDir()
	db, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, "nemo.cnf")); err != nil {
		t.Fatalf("nemo.cnf missing: %v", err)
	}
	raw, err := os.ReadFile(filepath.Join(dir, "nemo.cnf"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), "nemo_page_size : 8192") || strings.Contains(string(raw), "\n    page_size :") {
		t.Fatalf("generated nemo.cnf = %q", raw)
	}
	if got := db.NemoConfig(); got.NemoPageSize != 8192 || got.JSONPageSize != 1536 || got.FifoPageSize != 1024 || got.AutoMountSQLite != 2 {
		t.Fatalf("defaults = %+v", got)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}

	body := `nemo {
  nemo_page_size : 4096
  json_page_size : 2048
  fifo_page_size : 512
  auto_mount_sqlite : 3
  row_window_capacity : 123
  persist_versions : true
  pool {
    max_active : 7
    acquire_timeout : 2s
    hold_timeout : 11s
    tx_timeout : 13s
  }
}`
	if err := os.WriteFile(filepath.Join(dir, "nemo.cnf"), []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	db, err = Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	cfg := db.NemoConfig()
	if cfg.NemoPageSize != 4096 || cfg.JSONPageSize != 2048 || cfg.FifoPageSize != 512 ||
		cfg.AutoMountSQLite != 3 || cfg.RowWindowCapacity != 123 || !cfg.PersistVersions ||
		cfg.MaxActive != 7 || cfg.AcquireTimeout.String() != "2s" ||
		cfg.HoldTimeout.String() != "11s" || cfg.TxTimeout.String() != "13s" {
		t.Fatalf("config = %+v", cfg)
	}
}

func TestNemoConfigConnectionOverride(t *testing.T) {
	dir := t.TempDir()
	db, err := OpenWithOptions(dir, OpenOptions{NemoPageSize: 4096, JSONPageSize: 2048})
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if got := db.nemo.pf.pageSize; got != 4096 {
		t.Fatalf("page size = %d, want 4096", got)
	}
	if got := db.jsonPageSize(); got != 2048 {
		t.Fatalf("json page size = %d, want 2048", got)
	}
	// The config file records built-in defaults; the header is authoritative.
	if cfg, _, err := ReadNemoConfig(dir); err != nil || cfg.NemoPageSize != 8192 {
		t.Fatalf("config defaults = %+v (err %v)", cfg, err)
	}
}

func TestNemoConfigSymlinkAndBrokenLink(t *testing.T) {
	dir := t.TempDir()
	db, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	central := filepath.Join(t.TempDir(), "central.cnf")
	if err := os.WriteFile(central, []byte("nemo {\n row_window_capacity : 42\n}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(dir, "nemo.cnf")
	_ = os.Remove(link)
	if err := os.Symlink(central, link); err != nil {
		t.Skipf("symlink unavailable: %v", err)
	}
	db, err = Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	if got := db.NemoConfig().RowWindowCapacity; got != 42 {
		t.Fatalf("row window = %d", got)
	}
	_ = db.Close()
	if err := os.Remove(central); err != nil {
		t.Fatal(err)
	}
	if _, err := Open(dir); err == nil || !strings.Contains(err.Error(), "nemo.cnf") {
		t.Fatalf("broken symlink err = %v", err)
	}
}

func TestNemoConfigUnknownKeyRejected(t *testing.T) {
	dir := t.TempDir()
	db, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	_ = db.Close()
	if err := os.WriteFile(filepath.Join(dir, "nemo.cnf"), []byte("nemo {\n bogus : 1\n}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := Open(dir); err == nil || !strings.Contains(err.Error(), "unknown key") {
		t.Fatalf("unknown key err = %v", err)
	}
}
