// SPDX-License-Identifier: MIT

package engine

import (
	"context"
	"testing"
)

func TestSpaceRouterResolvesMasterTables(t *testing.T) {
	db, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	ctx := context.Background()
	if _, err := db.Exec(ctx, "CREATE TABLE n (id INT)", nil); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(ctx, "CREATE JSON TABLE j PROTOTYPE { id: BIGINT REQUIRED PRIMARY KEY }", nil); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(ctx, "CREATE FIFO TABLE q (id BIGINT) DELAY 0", nil); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(ctx, "CREATE LOG TABLE l (id BIGINT)", nil); err != nil {
		t.Fatal(err)
	}
	sm := db.Spaces()
	for _, tc := range []struct{ q, engine string }{{"n", "nemo"}, {"j", "json"}, {"q", "fifo"}, {"l", "log"}} {
		ref, ok := db.ResolveQualifiedTable(tc.q)
		if !ok || ref.Engine != tc.engine {
			t.Fatalf("resolve %s = %+v/%v", tc.q, ref, ok)
		}
		if err := sm.ValidateTable(ref); err != nil {
			t.Fatalf("validate %s: %v", tc.q, err)
		}
		sp, ok := sm.Get(ref.Engine, ref.Space)
		if !ok || sp.File == "" || sm.Path(sp) == "" {
			t.Fatalf("space %s/%s = %+v/%v", ref.Engine, ref.Space, sp, ok)
		}
	}
	if _, ok := db.ResolveQualifiedTable("missing"); ok {
		t.Fatal("missing table resolved")
	}
}
