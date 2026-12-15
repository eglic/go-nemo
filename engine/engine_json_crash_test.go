// SPDX-License-Identifier: MIT

package engine

// Hard-kill recovery: a child process commits documents and then blocks; the
// parent terminates it without Close() (Windows TerminateProcess / Unix
// SIGKILL), reopens the database and verifies committed documents survive.

import (
	"bufio"
	"context"
	"fmt"
	"git.ziima.cn/eglic/nss-core/consts"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

const (
	jsonCrashEnvChild = consts.NEMO_ENV_JSON_CRASH_CHILD
	jsonCrashEnvDir   = consts.NEMO_ENV_JSON_CRASH_DIR
)

func openJSONCrashEngine(t *testing.T, dir string) *jsonEngine {
	t.Helper()
	j, err := openJSONEngine(dir)
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	return j
}

// child test body: writes docs and blocks until killed.
func TestJSONHardKillChild(t *testing.T) {
	if os.Getenv(jsonCrashEnvChild) != "1" {
		t.Skip("helper process only")
	}
	dir := os.Getenv(jsonCrashEnvDir)
	j := openJSONCrashEngine(t, dir)
	if err := j.CreateCollection("c", nil); err != nil {
		fmt.Printf("SETUP-ERROR %v\n", err)
		os.Exit(1)
	}
	for i := 1; i <= 50; i++ {
		payload, err := encodeJSONDocument(&jsonNode{tag: jsonTagObject})
		if err != nil {
			os.Exit(1)
		}
		node := &jsonNode{tag: jsonTagObject}
		setJSONField(node, "id", jsonIntNode(int64(i)))
		setJSONField(node, "n", jsonIntNode(int64(i*10)))
		payload, err = encodeJSONDocument(node)
		if err != nil {
			os.Exit(1)
		}
		if _, err := j.NewDocument("c", payload); err != nil {
			fmt.Printf("WRITE-ERROR %d %v\n", i, err)
			os.Exit(1)
		}
		fmt.Printf("READY %d\n", i)
	}
	select {} // hold the process open (killed by the parent)
}

// TestJSONHardKillRecovery is the parent: after N committed docs, SIGKILL the
// child and reopen the database.
func TestJSONHardKillRecovery(t *testing.T) {
	dir := t.TempDir()
	cmd := exec.Command(os.Args[0], "-test.run", "TestJSONHardKillChild", "-test.v")
	cmd.Env = append(os.Environ(), jsonCrashEnvChild+"=1", jsonCrashEnvDir+"="+dir)
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	cmd.Stderr = os.Stderr
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}

	const wantReady = 5
	ready := make(chan error, 1)
	go func() {
		sc := bufio.NewScanner(stdout)
		seen := 0
		for sc.Scan() {
			line := sc.Text()
			if strings.HasPrefix(line, "SETUP-ERROR") || strings.HasPrefix(line, "WRITE-ERROR") {
				ready <- fmt.Errorf("child error: %s", line)
				return
			}
			if strings.HasPrefix(line, "READY ") {
				var n int
				if _, err := fmt.Sscanf(line, "READY %d", &n); err == nil {
					seen = n
				}
				if seen >= wantReady {
					ready <- nil
					return
				}
			}
		}
		ready <- fmt.Errorf("child exited before READY (%d)", seen)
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
		t.Fatal("timeout waiting for child commits")
	}
	// 硬杀：不给子进程 Close/checkpoint 的机会
	if err := cmd.Process.Kill(); err != nil {
		t.Fatalf("kill: %v", err)
	}
	_ = cmd.Wait()

	// 文件锁在进程退出时释放；Windows 上偶有短暂延迟，重试几次
	var j *jsonEngine
	for attempt := 0; attempt < 20; attempt++ {
		j, err = openJSONEngine(dir)
		if err == nil {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if err != nil {
		t.Fatalf("reopen after kill: %v", err)
	}
	defer j.Close()
	ctx := context.Background()
	_ = ctx
	for i := uint64(1); i <= wantReady; i++ {
		payload, version, err := j.GetDocument("c", i)
		if err != nil {
			t.Fatalf("doc %d lost after kill: %v", i, err)
		}
		if version < 1 {
			t.Fatalf("doc %d version = %d", i, version)
		}
		doc, err := decodeJSONDocument(payload)
		if err != nil {
			t.Fatalf("doc %d corrupt: %v", i, err)
		}
		if got := jsonFieldFor(t, doc, "n").i; got != int64(i*10) {
			t.Fatalf("doc %d n = %d", i, got)
		}
	}
	// 恢复后段已被清理，只剩当前段
	segs, _ := filepath.Glob(filepath.Join(dir, "wal", "J*.wal"))
	if len(segs) != 1 {
		t.Fatalf("J segments after recovery = %v", segs)
	}
}

// TestJSONUndoUncommittedPages simulates a crash after an uncommitted page
// change was fsynced to the data file: recovery must restore the before image.
func TestJSONUndoUncommittedPages(t *testing.T) {
	dir := t.TempDir()
	j, err := openJSONEngine(dir)
	if err != nil {
		t.Fatal(err)
	}
	if err := j.CreateCollection("c", nil); err != nil {
		t.Fatal(err)
	}
	payload, err := encodeJSONDocument(jsonTestNode(t, `{"id":1,"n":1}`))
	if err != nil {
		t.Fatal(err)
	}
	id, err := j.NewDocument("c", payload)
	if err != nil {
		t.Fatal(err)
	}
	ref, err := j.lookupRef(j.collections["c"], id)
	if err != nil {
		t.Fatal(err)
	}
	// 模拟一个未提交事务：改坏 chunk 页并 fsync，随后"崩溃"。
	loser := j.nextTxn + 1
	if _, err := j.wal.appendBatched(walTypeTxnBegin, loser, nil); err != nil {
		t.Fatal(err)
	}
	j.walTxn = loser
	p, err := j.pf.readPage(ref.chunkRoot)
	if err != nil {
		t.Fatal(err)
	}
	p[pageHeaderSize+jsonChunkHeaderSize+5] ^= 0xff
	if err := j.pf.writePageDirty(ref.chunkRoot, p); err != nil {
		t.Fatal(err)
	}
	if err := j.pf.flushHeader(); err != nil { // 脏页落盘
		t.Fatal(err)
	}
	j.walTxn = 0
	if err := j.wal.flushPending(); err != nil {
		t.Fatal(err)
	}
	// 硬崩溃：不写 commit/abort，也不做 Close 清理。
	if err := j.wal.close(); err != nil {
		t.Fatal(err)
	}
	j.pf.setWALHook(nil)
	if err := j.pf.file.Close(); err != nil {
		t.Fatal(err)
	}
	j.closed = true

	j2, err := openJSONEngine(dir)
	if err != nil {
		t.Fatalf("reopen after uncommitted crash: %v", err)
	}
	defer j2.Close()
	if _, _, err := j2.GetDocument("c", id); err != nil {
		t.Fatalf("document corrupted after recovery: %v", err)
	}
}
