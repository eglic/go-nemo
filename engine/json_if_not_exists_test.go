// SPDX-License-Identifier: MIT

package engine

import (
	"context"
	"testing"
)

func TestJSONTableIfNotExists(t *testing.T) {
	db, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	ctx := context.Background()
	must := func(q string) {
		t.Helper()
		if _, err := db.Exec(ctx, q, nil); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	must("CREATE SCHEMA ote")
	must("ALTER SCHEMA ote ATTACH JSON SPACE main")
	must(`CREATE JSON TABLE IF NOT EXISTS ote.intent PROTOTYPE {
		intent_id: VARCHAR(40) REQUIRED PRIMARY KEY,
		executor: VARCHAR(16) REQUIRED
	} ALLOW EXTRA`)
	must(`CREATE JSON TABLE IF NOT EXISTS ote.intent PROTOTYPE {
		intent_id: VARCHAR(40) REQUIRED PRIMARY KEY,
		executor: VARCHAR(16) REQUIRED
	} ALLOW EXTRA`)
	must(`INSERT INTO ote.intent (intent_id, executor) VALUES ('01TEST', 'shell')`)
	rs, err := db.Query(ctx, "SELECT intent_id, executor FROM ote.intent", nil)
	if err != nil || len(rs.Rows) != 1 || rs.Rows[0][0].S != "01TEST" || rs.Rows[0][1].S != "shell" {
		t.Fatalf("ote.intent = %v (err %v)", rs.Rows, err)
	}
}
