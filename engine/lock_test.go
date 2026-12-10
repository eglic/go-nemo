// SPDX-License-Identifier: MIT

package engine

import (
	"os"
	"os/exec"
	"testing"
)

func TestProcessAliveAfterExit(t *testing.T) {
	cmd := exec.Command(os.Args[0], "-test.run", "TestNoSuchTestName")
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	pid := cmd.Process.Pid
	if err := cmd.Wait(); err != nil {
		t.Fatalf("helper run: %v", err)
	}
	if processAlive(pid) {
		t.Fatalf("exited process %d reported alive", pid)
	}
}
