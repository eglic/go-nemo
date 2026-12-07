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
	for attempt := 0; attempt < 3; attempt++ {
		f, err := createLockFile(path)
		if err == nil {
			return &dbLock{path: path, file: f}, nil
		}
		if !os.IsExist(err) {
			return nil, err
		}
		b, err := os.ReadFile(path)
		if err != nil {
			if os.IsNotExist(err) {
				continue
			}
			return nil, err
		}
		pid, _ := strconv.Atoi(strings.TrimSpace(string(b)))
		if pid > 0 && processAlive(pid) {
			return nil, wrapError(ErrorLocked, ErrLocked, "database is locked by process %d", pid)
		}
		// Empty/invalid content can only be a stale file from an older build
		// or a crash between create and write; it cannot belong to a live
		// contender because createLockFile publishes the pid atomically.
		if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
			return nil, err
		}
	}
	return nil, wrapError(ErrorLocked, ErrLocked, "could not acquire database lock")
}

// createLockFile publishes a complete pid file atomically. Creating the final
// path with O_EXCL and writing afterwards would let a second process observe an
// empty file and steal the lock.
func createLockFile(path string) (*os.File, error) {
	tmp := fmt.Sprintf("%s.%d.tmp", path, os.Getpid())
	if err := os.WriteFile(tmp, []byte(fmt.Sprintf("%d\n", os.Getpid())), 0o644); err != nil {
		return nil, err
	}
	err := os.Link(tmp, path)
	_ = os.Remove(tmp)
	if err != nil {
		return nil, err
	}
	f, err := os.OpenFile(path, os.O_RDWR, 0o644)
	if err != nil {
		_ = os.Remove(path)
		return nil, err
	}
	return f, nil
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
