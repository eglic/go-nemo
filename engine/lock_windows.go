// SPDX-License-Identifier: MIT

//go:build windows

package engine

import "syscall"

const (
	processQueryLimitedInformation = 0x1000
	// stillActive is STILL_ACTIVE from GetExitCodeProcess.
	stillActive = 259
)

// processAlive reports whether pid names a running process. A terminated
// process keeps its kernel object (and answers OpenProcess) until every handle
// is closed, so the exit code is the deciding signal: only STILL_ACTIVE means
// the lock owner can still write.
func processAlive(pid int) bool {
	if pid <= 0 {
		return false
	}
	h, err := syscall.OpenProcess(processQueryLimitedInformation, false, uint32(pid))
	if err != nil {
		return false
	}
	defer syscall.CloseHandle(h)
	var code uint32
	if err := syscall.GetExitCodeProcess(h, &code); err != nil {
		return false
	}
	return code == stillActive
}
