// SPDX-License-Identifier: MIT

//go:build windows

package engine

import "syscall"

const processQueryLimitedInformation = 0x1000

func processAlive(pid int) bool {
	if pid <= 0 {
		return false
	}
	h, err := syscall.OpenProcess(processQueryLimitedInformation, false, uint32(pid))
	if err != nil {
		return false
	}
	_ = syscall.CloseHandle(h)
	return true
}
