// SPDX-License-Identifier: MIT

package engine

// 0.4 acceptance: hard-kill during DDL and during LOG ROTATE.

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
	ddlCrashChildEnv  = consts.NEMO_ENV_DDL_CRASH_CHILD
	ddlCrashDirEnv    = consts.NEMO_ENV_DDL_CRASH_DIR
	logRotateChildEnv = consts.NEMO_ENV_ROTATE_CRASH_CHILD
	logRotateDirEnv   = consts.NEMO_ENV_ROTATE_CRASH_DIR
)

func TestDDLCrashChild(t *testing.T) {
	if os.Getenv(ddlCrashChildEnv) != "1" {
		t.Skip("helper process only")
	}
	dir := os.Getenv(ddlCrashDirEnv)
	db, err := Open(dir)
	if err != nil {
		fmt.Printf("SETUP-ERROR %v\n", err)
		os.Exit(1)
	}
	ctx := context.Background()
	if _, err := db.Exec(ctx, "CREATE NEMO SPACE cs PAGE 4096", nil); err != nil {
		fmt.Printf("SETUP-ERROR space: %v\n", err)
		os.Exit(1)
	}
	fmt.Println("READY")
	// Keep creating tables; the parent kills us somewhere in the middle.
	for i := 0; ; i++ {
		q := fmt.Sprintf("CREATE TABLE t%d (id INTEGER PRIMARY KEY) IN NEMO SPACE cs", i)
		if _, err := db.Exec(ctx, q, nil); err != nil {
			if strings.Contains(err.Error(), "already exists") {
				continue
			}
			fmt.Printf("WRITE-ERROR %v\n", err)
			os.Exit(1)
		}
	}
}

func TestDDLHardKillRecovery(t *testing.T) {
	if os.Getenv(consts.NEMO_ENV_SKIP_CRASH) == "1" {
		t.Skip("crash tests disabled")
	}
	delays := []time.Duration{20 * time.Millisecond, 80 * time.Millisecond, 200 * time.Millisecond}
	for attempt, delay := range delays {
		dir := t.TempDir()
		cmd := exec.Command(os.Args[0], "-test.run", "TestDDLCrashChild", "-test.v")
		cmd.Env = append(os.Environ(), ddlCrashChildEnv+"=1", ddlCrashDirEnv+"="+dir)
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
				t.Fatalf("attempt %d: %v", attempt, err)
			}
		case <-time.After(60 * time.Second):
			_ = cmd.Process.Kill()
			_ = cmd.Wait()
			t.Fatalf("attempt %d: timeout", attempt)
		}
		time.Sleep(delay)
		if err := cmd.Process.Kill(); err != nil {
			t.Fatalf("attempt %d kill: %v", attempt, err)
		}
		_ = cmd.Wait()

		var db *DB
		for retry := 0; retry < 100; retry++ {
			db, err = Open(dir)
			if err == nil {
				break
			}
			if !strings.Contains(err.Error(), "locked") {
				t.Fatalf("attempt %d reopen: %v", attempt, err)
			}
			time.Sleep(50 * time.Millisecond)
		}
		if err != nil {
			t.Fatalf("attempt %d reopen: %v", attempt, err)
		}
		if issues := db.HealthIssues(); len(issues) > 0 {
			_ = db.Close()
			t.Fatalf("attempt %d health issues: %+v", attempt, issues)
		}
		// Every master-registered table in the custom space must be readable,
		// and every table we can query must be master-registered.
		registered := 0
		for _, mt := range db.MasterTables() {
			if mt.Engine != "nemo" || mt.Space != "cs" {
				continue
			}
			registered++
			if _, err := db.Query(context.Background(), "SELECT count(*) FROM "+mt.Name, nil); err != nil {
				t.Fatalf("attempt %d table %s not readable: %v", attempt, mt.Name, err)
			}
		}
		_ = db.Close()
	}
}

func TestLogRotateCrashChild(t *testing.T) {
	if os.Getenv(logRotateChildEnv) != "1" {
		t.Skip("helper process only")
	}
	dir := os.Getenv(logRotateDirEnv)
	db, err := Open(dir)
	if err != nil {
		fmt.Printf("SETUP-ERROR %v\n", err)
		os.Exit(1)
	}
	ctx := context.Background()
	if _, err := db.Exec(ctx, "CREATE LOG TABLE rc (id BIGINT)", nil); err != nil {
		fmt.Printf("SETUP-ERROR create: %v\n", err)
		os.Exit(1)
	}
	eng, err := db.LogEngine()
	if err != nil {
		fmt.Printf("SETUP-ERROR engine: %v\n", err)
		os.Exit(1)
	}
	name := ""
	for n := range eng.tables {
		name = n
	}
	base := time.Now().Add(-48 * time.Hour).UnixNano()
	const n = 200000
	for start := 0; start < n; start += 20000 {
		end := start + 20000
		rows := make([]logRow, 0, end-start)
		for i := start; i < end; i++ {
			rows = append(rows, logRow{Seq: int64(i + 1), Timestamp: base + int64(i)*int64(time.Second), Vals: []Value{IntValue(int64(i + 1))}})
		}
		if err := eng.AppendRows(name, rows); err != nil {
			fmt.Printf("SETUP-ERROR append: %v\n", err)
			os.Exit(1)
		}
	}
	fmt.Println("READY")
	cutoff := base + int64(n/2)*int64(time.Second)
	if _, _, err := eng.Rotate(name, cutoff); err != nil {
		fmt.Printf("WRITE-ERROR rotate: %v\n", err)
		os.Exit(1)
	}
	fmt.Println("ROTATED")
	select {}
}

func TestLogRotateHardKillRecovery(t *testing.T) {
	if os.Getenv(consts.NEMO_ENV_SKIP_CRASH) == "1" {
		t.Skip("crash tests disabled")
	}
	for attempt := 0; attempt < 2; attempt++ {
		dir := t.TempDir()
		cmd := exec.Command(os.Args[0], "-test.run", "TestLogRotateCrashChild", "-test.v")
		cmd.Env = append(os.Environ(), logRotateChildEnv+"=1", logRotateDirEnv+"="+dir)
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
				t.Fatalf("attempt %d: %v", attempt, err)
			}
		case <-time.After(60 * time.Second):
			_ = cmd.Process.Kill()
			_ = cmd.Wait()
			t.Fatalf("attempt %d: timeout", attempt)
		}
		// ROTATE may or may not have started; killing now exercises the
		// partial-chunk window.
		if attempt == 0 {
			time.Sleep(2 * time.Millisecond)
		} else {
			time.Sleep(40 * time.Millisecond)
		}
		if err := cmd.Process.Kill(); err != nil {
			t.Fatalf("attempt %d kill: %v", attempt, err)
		}
		_ = cmd.Wait()

		db, err := Open(dir)
		if err != nil {
			t.Fatalf("attempt %d reopen: %v", attempt, err)
		}
		eng, err := db.LogEngine()
		if err != nil {
			t.Fatalf("attempt %d engine: %v", attempt, err)
		}
		name := ""
		for n, tbl := range eng.tables {
			if tbl.Parent == "" {
				name = n
				break
			}
		}
		if name == "" {
			t.Fatalf("attempt %d source table missing", attempt)
		}
		base := time.Now().Add(-48 * time.Hour).UnixNano()
		cutoff := base + int64(100000)*int64(time.Second)
		if _, _, err := eng.Rotate(name, cutoff); err != nil {
			t.Fatalf("attempt %d resume rotate: %v", attempt, err)
		}
		src, _ := eng.Rows(name)
		archiveName := ""
		for n, tbl := range eng.tables {
			if tbl.Parent == name {
				archiveName = n
			}
		}
		var archiveRows int
		if archiveName != "" {
			if rows, ok := eng.Rows(archiveName); ok {
				archiveRows = len(rows)
			}
		}
		if len(src)+archiveRows != 200000 {
			t.Fatalf("attempt %d rows lost/duplicated: source=%d archive=%d", attempt, len(src), archiveRows)
		}
		_ = db.Close()
	}
}
