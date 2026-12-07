// SPDX-License-Identifier: MIT

package engine

import (
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// dbLock is a pid-based exclusive lock file. It is reclaimed automatically
// after a crash: a stale pid is detected on the next open and the file is
// removed before retrying.
type dbLock struct {
	path string
	file *os.File
}

func acquireDBLock(dir string) (*dbLock, error) {
	path := filepath.Join(dir, "lock")
	for attempt := 0; attempt < 2; attempt++ {
		f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_RDWR, 0o644)
		if err == nil {
			if _, err := fmt.Fprintf(f, "%d\n", os.Getpid()); err != nil {
				_ = f.Close()
				_ = os.Remove(path)
				return nil, err
			}
			return &dbLock{path: path, file: f}, nil
		}
		if !os.IsExist(err) {
			return nil, err
		}
		b, err := os.ReadFile(path)
		if err != nil {
			return nil, err
		}
		pid, _ := strconv.Atoi(strings.TrimSpace(string(b)))
		if pid > 0 && processAlive(pid) {
			return nil, wrapError(ErrorLocked, ErrLocked, "database is locked by process %d", pid)
		}
		if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
			return nil, err
		}
	}
	return nil, wrapError(ErrorLocked, ErrLocked, "could not acquire database lock")
}

func (l *dbLock) release() error {
	if l == nil || l.file == nil {
		return nil
	}
	err := l.file.Close()
	_ = os.Remove(l.path)
	l.file = nil
	return err
}
