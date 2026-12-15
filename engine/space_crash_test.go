// SPDX-License-Identifier: MIT

package engine

// Hard-kill recovery for NEMO multi-space commits: committed cross-space rows
// must survive, an uncommitted cross-space transaction must be rolled back.

import (
	"bufio"
	"context"
	"fmt"
	"git.ziima.cn/eglic/nss-core/consts"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"
)

const (
	nemoSpaceCrashChild = consts.NEMO_ENV_SPACE_CRASH_CHILD
	nemoSpaceCrashDir   = consts.NEMO_ENV_SPACE_CRASH_DIR
)

func TestNemoSpaceCrashChild(t *testing.T) {
	if os.Getenv(nemoSpaceCrashChild) != "1" {
		t.Skip("helper process only")
	}
	dir := os.Getenv(nemoSpaceCrashDir)
	db, err := Open(dir)
	if err != nil {
		fmt.Printf("SETUP-ERROR %v\n", err)
		os.Exit(1)
	}
	ctx := context.Background()
	for _, q := range []string{
		"CREATE NEMO SPACE cs PAGE 4096",
		"CREATE TABLE ca (id INTEGER PRIMARY KEY)",
		"CREATE TABLE cb (id INTEGER PRIMARY KEY) IN NEMO SPACE cs",
	} {
		if _, err := db.Exec(ctx, q, nil); err != nil {
			fmt.Printf("SETUP-ERROR %s: %v\n", q, err)
			os.Exit(1)
		}
	}
	for i := 1; i <= 3; i++ {
		tx, err := db.Begin()
		if err != nil {
			fmt.Printf("WRITE-ERROR begin %v\n", err)
			os.Exit(1)
		}
		if _, err := tx.Exec(ctx, "INSERT INTO ca (id) VALUES (?)", []any{int64(i)}); err != nil {
			fmt.Printf("WRITE-ERROR ca %v\n", err)
			os.Exit(1)
		}
		if _, err := tx.Exec(ctx, "INSERT INTO cb (id) VALUES (?)", []any{int64(i)}); err != nil {
			fmt.Printf("WRITE-ERROR cb %v\n", err)
			os.Exit(1)
		}
		if err := tx.Commit(); err != nil {
			fmt.Printf("WRITE-ERROR commit %v\n", err)
			os.Exit(1)
		}
	}
	// Leave a cross-space transaction uncommitted; the parent kills us so the
	// rows must be undone by recovery.
	tx, err := db.Begin()
	if err != nil {
		fmt.Printf("WRITE-ERROR begin2 %v\n", err)
		os.Exit(1)
	}
	if _, err := tx.Exec(ctx, "INSERT INTO ca (id) VALUES (4)", nil); err != nil {
		fmt.Printf("WRITE-ERROR ca2 %v\n", err)
		os.Exit(1)
	}
	if _, err := tx.Exec(ctx, "INSERT INTO cb (id) VALUES (4)", nil); err != nil {
		fmt.Printf("WRITE-ERROR cb2 %v\n", err)
		os.Exit(1)
	}
	fmt.Println("READY")
	select {}
}

func TestNemoSpaceHardKillRecovery(t *testing.T) {
	dir := t.TempDir()
	cmd := exec.Command(os.Args[0], "-test.run", "TestNemoSpaceCrashChild", "-test.v")
	cmd.Env = append(os.Environ(), nemoSpaceCrashChild+"=1", nemoSpaceCrashDir+"="+dir)
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	cmd.Stderr = os.Stderr
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	ready := make(chan error, 1)
	go func() {
		sc := bufio.NewScanner(stdout)
		for sc.Scan() {
			line := sc.Text()
			if strings.HasPrefix(line, "SETUP-ERROR") || strings.HasPrefix(line, "WRITE-ERROR") {
				ready <- fmt.Errorf("child error: %s", line)
				return
			}
			if strings.HasPrefix(line, "READY") {
				ready <- nil
				return
			}
		}
		ready <- fmt.Errorf("child exited before READY")
	}()
	select {
	case err := <-ready:
		if err != nil {
			_ = cmd.Process.Kill()
			_ = cmd.Wait()
			t.Fatal(err)
		}
	case <-time.After(60 * time.Second):
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		t.Fatal("timeout waiting for child")
	}
	if err := cmd.Process.Kill(); err != nil {
		t.Fatalf("kill: %v", err)
	}
	_ = cmd.Wait()

	var db *DB
	for attempt := 0; attempt < 100; attempt++ {
		db, err = Open(dir)
		if err == nil {
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	if err != nil {
		t.Fatalf("reopen after kill: %v", err)
	}
	defer db.Close()
	ctx := context.Background()
	for _, q := range []string{"SELECT id FROM ca ORDER BY id", "SELECT id FROM cb ORDER BY id"} {
		rs, err := db.Query(ctx, q, nil)
		if err != nil {
			t.Fatalf("%s: %v", q, err)
		}
		if len(rs.Rows) != 3 {
			t.Fatalf("%s rows = %d, want 3 (committed only)", q, len(rs.Rows))
		}
		for i, row := range rs.Rows {
			if row[0].I != int64(i+1) {
				t.Fatalf("%s row %d = %v", q, i, row[0].I)
			}
		}
	}
}
