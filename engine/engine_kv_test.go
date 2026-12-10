// SPDX-License-Identifier: MIT

package engine

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestKVEngineBasics(t *testing.T) {
	dir := t.TempDir()
	k, err := openKVEngine(dir)
	if err != nil {
		t.Fatal(err)
	}
	if err := k.Set("user:1", []byte("a"), 0); err != nil {
		t.Fatal(err)
	}
	if err := k.Set("user:2", []byte("b"), 0); err != nil {
		t.Fatal(err)
	}
	if e, ok := k.Get("user:1"); !ok || string(e.Value) != "a" {
		t.Fatalf("get = %+v %v", e, ok)
	}
	if !k.Exists("user:2") {
		t.Fatal("exists false")
	}
	if ttl, ok := k.TTL("user:1"); !ok || ttl != -1 {
		t.Fatalf("ttl = %d %v", ttl, ok)
	}
	data, err := k.Scan("user:", 1)
	if err != nil || len(data) != 1 || data[0].Key != "user:1" {
		t.Fatalf("scan = %+v (err %v)", data, err)
	}
	if ok, err := k.Delete("user:1"); err != nil || !ok {
		t.Fatalf("delete = %v (err %v)", ok, err)
	}
	if _, ok := k.Get("user:1"); ok {
		t.Fatal("deleted key still present")
	}
	if err := k.Close(); err != nil {
		t.Fatal(err)
	}
	k, err = openKVEngine(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer k.Close()
	if !k.Exists("user:2") {
		t.Fatal("reopen lost key")
	}
}

func TestKVEngineTTLAndReadOnly(t *testing.T) {
	dir := t.TempDir()
	k, err := openKVEngine(dir)
	if err != nil {
		t.Fatal(err)
	}
	if err := k.Set("token", []byte("x"), 1); err != nil {
		t.Fatal(err)
	}
	if ttl, ok := k.TTL("token"); !ok || ttl < 0 || ttl > 1 {
		t.Fatalf("ttl = %d %v", ttl, ok)
	}
	if err := k.Close(); err != nil {
		t.Fatal(err)
	}
	ro, err := openKVEngineReadOnly(dir)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := ro.Get("token"); !ok {
		t.Fatal("read-only get failed")
	}
	if err := ro.Set("x", []byte("y"), 0); err == nil {
		t.Fatal("read-only set accepted")
	}
	_ = ro.Close()
	time.Sleep(1100 * time.Millisecond)
	ro, err = openKVEngineReadOnly(dir)
	if err != nil {
		t.Fatal(err)
	}
	// 过期条目在重开时跳过
	_ = ro.Close()
	k, err = openKVEngine(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer k.Close()
	if k.Exists("token") {
		t.Fatal("expired key visible")
	}
}

func TestKVEngineTailRepairAndCorruption(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "kv.nm")
	k, err := openKVEngine(dir)
	if err != nil {
		t.Fatal(err)
	}
	if err := k.Set("a", []byte("1"), 0); err != nil {
		t.Fatal(err)
	}
	if err := k.Close(); err != nil {
		t.Fatal(err)
	}
	// 尾部半帧：重开应截断并保留 a
	f, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = f.Write([]byte("KVD1partial"))
	_ = f.Close()
	k, err = openKVEngine(dir)
	if err != nil {
		t.Fatal(err)
	}
	if !k.Exists("a") {
		t.Fatal("tail repair lost key")
	}
	_ = k.Close()
	// 完整帧 CRC 损坏应报错
	data, _ := os.ReadFile(path)
	data[len(data)-1] ^= 0xff
	_ = os.WriteFile(path, data, 0o644)
	if _, err := openKVEngine(dir); err == nil || !strings.Contains(err.Error(), "corruption") {
		t.Fatalf("corruption err = %v", err)
	}
}

func TestKVEngineCompact(t *testing.T) {
	dir := t.TempDir()
	k, err := openKVEngine(dir)
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 1000; i++ {
		if err := k.Set("k"+intToString(i), []byte(strings.Repeat("x", 100)), 0); err != nil {
			t.Fatal(err)
		}
	}
	for i := 0; i < 900; i++ {
		if _, err := k.Delete("k" + intToString(i)); err != nil {
			t.Fatal(err)
		}
	}
	before, _ := k.Stats()
	if err := k.Compact(); err != nil {
		t.Fatal(err)
	}
	after, _ := k.Stats()
	if after.Bytes >= before.Bytes || after.Keys != 100 {
		t.Fatalf("compact before=%+v after=%+v", before, after)
	}
	if err := k.Close(); err != nil {
		t.Fatal(err)
	}
	k, err = openKVEngine(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer k.Close()
	if after, _ := k.Stats(); after.Keys != 100 {
		t.Fatalf("reopen keys = %d", after.Keys)
	}
}
