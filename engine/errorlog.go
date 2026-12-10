// SPDX-License-Identifier: MIT

package engine

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
)

const errorLogFileName = "error.log"

type errorLogger struct {
	mu   sync.Mutex
	path string
	file *os.File
}

func newErrorLogger(dir string) *errorLogger {
	return &errorLogger{path: filepath.Join(dir, errorLogFileName)}
}

// write appends one failure line. Logging is best-effort: a failed log write
// must never change the outcome of the SQL operation that produced the error.
type sourceContextKey struct{}

// WithSource tags a query context with the calling surface (shell, web, driver).
func WithSource(ctx context.Context, source string) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	return context.WithValue(ctx, sourceContextKey{}, source)
}

func sourceFromContext(ctx context.Context) string {
	if ctx != nil {
		if v, ok := ctx.Value(sourceContextKey{}).(string); ok && v != "" {
			return v
		}
	}
	return "engine"
}

func (l *errorLogger) write(source, op string, err error) {
	if l == nil || err == nil {
		return
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.file == nil {
		f, openErr := os.OpenFile(l.path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
		if openErr != nil {
			return
		}
		l.file = f
	}
	_, _ = fmt.Fprintf(l.file, "%s , %s , %s , %s , %s\n",
		time.Now().Format(time.RFC3339Nano), source, op, errorKindName(err), oneLine(err.Error()))
}

func (l *errorLogger) close() error {
	if l == nil {
		return nil
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.file == nil {
		return nil
	}
	err := l.file.Close()
	l.file = nil
	return err
}

func oneLine(s string) string {
	out := make([]rune, 0, len(s))
	for _, r := range s {
		if r == '\n' || r == '\r' || r == '\t' {
			out = append(out, ' ')
			continue
		}
		out = append(out, r)
	}
	return string(out)
}

func errorKindName(err error) string {
	k := ErrorKindOf(err)
	return k.String()
}

func parsePrecision(s string, max int) (int, error) {
	s = strings.TrimSpace(s)
	s = strings.Trim(s, `"'`)
	n, err := strconv.Atoi(s)
	if err != nil || n < 0 || n > max {
		return 0, fmt.Errorf("precision must be an integer between 0 and %d", max)
	}
	return n, nil
}

func parseSwitch(s string) (bool, error) {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "on", "true", "1":
		return true, nil
	case "off", "false", "0":
		return false, nil
	default:
		return false, fmt.Errorf("expected ON/OFF/1/0, got %q", s)
	}
}

func (d *DB) setErrorLog(on bool) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.readOnly {
		return wrapError(ErrorReadOnly, ErrReadOnly, "database is read-only")
	}
	d.errorLogOn.Store(on)
	if on {
		d.nemo.pf.header.Flags &^= headerFlagErrorLogDisabled
	} else {
		d.nemo.pf.header.Flags |= headerFlagErrorLogDisabled
		_ = d.errLog.close()
	}
	return d.nemo.pf.flushHeader()
}

func (d *DB) logError(ctx context.Context, op string, err error) {
	if err == nil || d.readOnly || !d.errorLogOn.Load() {
		return
	}
	d.errLog.write(sourceFromContext(ctx), op, err)
}
