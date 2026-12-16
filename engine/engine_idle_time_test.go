// SPDX-License-Identifier: MIT

package engine

import (
	"context"
	"testing"
	"time"
)

func TestEngineIdleTimeVariable(t *testing.T) {
	db, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	ctx := context.Background()

	if got := p0Scalar(t, db, "SELECT @@ENGINE_IDLE_TIME"); got != "5" {
		t.Fatalf("default @@engine_idle_time = %q, want 5", got)
	}
	if got := db.EngineIdleTime(); got != 5*time.Second {
		t.Fatalf("EngineIdleTime = %s, want 5s", got)
	}
	var writable bool
	for _, v := range db.SystemVariables() {
		if v.Name == "@@engine_idle_time" {
			writable = v.Writable
		}
	}
	if !writable {
		t.Fatal("@@engine_idle_time should be writable")
	}

	for _, tc := range []struct {
		sql  string
		want string
	}{
		{"SET @@ENGINE_IDLE_TIME = 0", "0"},
		{"SET @@ENGINE_IDLE_TIME = 86400", "86400"},
	} {
		if _, err := db.Exec(ctx, tc.sql, nil); err != nil {
			t.Fatalf("%q: %v", tc.sql, err)
		}
		if got := p0Scalar(t, db, "SELECT @@ENGINE_IDLE_TIME"); got != tc.want {
			t.Fatalf("%q: value = %q, want %q", tc.sql, got, tc.want)
		}
	}
	for _, sql := range []string{
		"SET @@ENGINE_IDLE_TIME = -1",
		"SET @@ENGINE_IDLE_TIME = 86401",
		"SET @@ENGINE_IDLE_TIME = nope",
	} {
		if _, err := db.Exec(ctx, sql, nil); err == nil {
			t.Fatalf("%q: expected error", sql)
		}
	}
}
