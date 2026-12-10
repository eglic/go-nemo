// SPDX-License-Identifier: MIT

package cli

import (
	"bytes"
	"context"
	"path/filepath"
	"strings"
	"testing"
)

func TestKVCLIAndArchive(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	dbArg := filepath.Join(dir, "kv-db")
	if code := runCLIInput(ctx, []string{dbArg, "--create"}, ""); code != exitOK {
		t.Fatalf("create = %d", code)
	}
	if code := runCLI(ctx, []string{"-c", `SELECT kv_set('user:1','a'), kv_set('user:2','b')`, dbArg}); code != exitOK {
		t.Fatalf("seed kv = %d", code)
	}
	var scan bytes.Buffer
	if code := runCLIWith(ctx, []string{"-c", "KV SCAN 'user:' LIMIT 10", dbArg}, &scan); code != exitOK {
		t.Fatalf("scan = %d", code)
	}
	if !strings.Contains(scan.String(), "user:1") || !strings.Contains(scan.String(), "user:2") {
		t.Fatalf("scan output = %s", scan.String())
	}
	var info bytes.Buffer
	if code := runCLIWith(ctx, []string{"info", dbArg}, &info); code != exitOK {
		t.Fatalf("info = %d", code)
	}
	if !strings.Contains(info.String(), "kv.nm:") || !strings.Contains(info.String(), "kv_keys:") {
		t.Fatalf("info missing kv: %s", info.String())
	}
	archive := filepath.Join(dir, "out.nmz")
	if code := runCLI(ctx, []string{"archive", dbArg, "-o", archive}); code != exitOK {
		t.Fatalf("archive = %d", code)
	}
	target := filepath.Join(dir, "restored")
	if code := runCLI(ctx, []string{"extract", archive, "-o", target}); code != exitOK {
		t.Fatalf("extract = %d", code)
	}
	var get bytes.Buffer
	if code := runCLIWith(ctx, []string{"-c", "SELECT kv_get('user:1')", target}, &get); code != exitOK {
		t.Fatalf("restored get = %d", code)
	}
	if !strings.Contains(get.String(), "a") {
		t.Fatalf("restored value = %s", get.String())
	}
}
