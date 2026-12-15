// SPDX-License-Identifier: MIT

package main

import (
	"context"
	"path/filepath"
	"strings"
	"testing"

	"git.ziima.cn/eglic/nss-nemo/engine"
)

func TestSpacesCommand(t *testing.T) {
	dir := t.TempDir()
	db, err := engine.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	s := &session{db: db, dbName: "nss", schema: "main"}
	var out strings.Builder
	if code := s.interactive(context.Background(), strings.NewReader(".spaces\n.quit\n"), &out, &out); code != exitOK {
		t.Fatalf("code = %d out=%q", code, out.String())
	}
	text := out.String()
	for _, want := range []string{"engine", "nemo", "main", "main.nm", "main.lg", "schemas"} {
		if !strings.Contains(text, want) {
			t.Fatalf("missing %q in %q", want, text)
		}
	}
	_ = filepath.Join(dir, "master.ms")
}
