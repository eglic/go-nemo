// SPDX-License-Identifier: MIT

package engine

// nemo.cnf is the per-database parameter file. It intentionally uses a tiny
// self-contained syntax so nss-nemo never depends on nss-core/nss-conf.

import (
	"errors"
	"fmt"
	"git.ziima.cn/eglic/nss-core/consts"
	"git.ziima.cn/eglic/nss-core/timezone"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// NemoConfig is the database-level configuration loaded from <db>/nemo.cnf.
type NemoConfig struct {
	NemoPageSize      int
	JSONPageSize      int
	FifoPageSize      int
	AutoMountSQLite   int
	RowWindowCapacity int
	PersistVersions   bool

	// Pool defaults consumed by nemo.Runtime; the nss layer may override them.
	MaxActive      int
	AcquireTimeout time.Duration
	HoldTimeout    time.Duration
	TxTimeout      time.Duration

	// KVGarbagePercent is the compaction threshold for main.kv. It is a
	// database-level setting, not a writable runtime variable.
	KVGarbagePercent int
	// Timezone is the database-wide floating timezone name (CST or UTC).
	Timezone string
}

// DefaultNemoConfig returns the built-in defaults written to a new database.
func DefaultNemoConfig() NemoConfig {
	return NemoConfig{
		NemoPageSize:     8192,
		JSONPageSize:     1536,
		FifoPageSize:     1024,
		AutoMountSQLite:  2,
		MaxActive:        32,
		AcquireTimeout:   3 * time.Second,
		HoldTimeout:      30 * time.Second,
		KVGarbagePercent: 50,
		Timezone:         timezone.NameCST,
	}
}

const nemoConfigName = consts.NEMO_CONFIG_NAME

// ReadNemoConfig loads <dir>/nemo.cnf. A missing file yields defaults with
// exists=false. A broken symlink is an error, never a silent fallback.
func ReadNemoConfig(dir string) (cfg NemoConfig, exists bool, err error) {
	path := filepath.Join(dir, nemoConfigName)
	if _, lerr := os.Lstat(path); lerr != nil {
		if os.IsNotExist(lerr) {
			return DefaultNemoConfig(), false, nil
		}
		return cfg, false, lerr
	}
	b, err := os.ReadFile(path)
	if err != nil {
		return cfg, true, fmt.Errorf("read %s: %w", nemoConfigName, err)
	}
	cfg = DefaultNemoConfig()
	if err := parseNemoConfig(string(b), &cfg); err != nil {
		return cfg, true, fmt.Errorf("%s: %w", nemoConfigName, err)
	}
	return cfg, true, nil
}

// writeDefaultNemoConfig writes the built-in defaults when a new database is
// created. Existing files (including symlinks) are never overwritten. The
// effective auto-mount limit is written because it is not stored in a file
// header (unlike page sizes).
func writeDefaultNemoConfig(dir string, autoMountSQLite int) error {
	path := filepath.Join(dir, nemoConfigName)
	if _, err := os.Lstat(path); err == nil {
		return nil
	} else if !os.IsNotExist(err) {
		return err
	}
	cfg := DefaultNemoConfig()
	cfg.AutoMountSQLite = autoMountSQLite
	body := fmt.Sprintf(`# nemo database configuration (generated at creation)
# Page sizes are fixed in the data file header after creation.
nemo {
    nemo_page_size : %d
    json_page_size : %d
    fifo_page_size : %d
    auto_mount_sqlite : %d
    row_window_capacity : %d
    persist_versions : %t
    pool {
        max_active : %d
        acquire_timeout : %s
        hold_timeout : %s
        tx_timeout : %s
    }
    kv_garbage_percent : %d
    timezone : %s
}
`, cfg.NemoPageSize, cfg.JSONPageSize, cfg.FifoPageSize, cfg.AutoMountSQLite,
		cfg.RowWindowCapacity, cfg.PersistVersions, cfg.MaxActive,
		cfg.AcquireTimeout, cfg.HoldTimeout, cfg.TxTimeout, cfg.KVGarbagePercent, cfg.Timezone)
	return os.WriteFile(path, []byte(body), 0o644)
}

// parseNemoConfig accepts a tiny nemo { key : value } subset: comments (# or
// //), key/value separated by : or =, statements separated by newline or ;,
// and the nested "pool" block. Unknown keys and malformed values are errors.
func parseNemoConfig(text string, cfg *NemoConfig) error {
	text = stripConfigComments(text)
	pos := 0
	for {
		key, val, block, ok, err := nextConfigStmt(text, &pos)
		if err != nil {
			return err
		}
		if !ok {
			return nil
		}
		if block != "" {
			if !strings.EqualFold(key, "nemo") && !strings.EqualFold(key, "pool") {
				return fmt.Errorf("unknown block %q", key)
			}
			if err := parseNemoConfig(block, cfg); err != nil {
				return err
			}
			continue
		}
		if err := setNemoConfig(cfg, key, val); err != nil {
			return err
		}
	}
}

func stripConfigComments(s string) string {
	var out strings.Builder
	for _, line := range strings.Split(s, "\n") {
		if i := strings.IndexAny(line, "#"); i >= 0 {
			line = line[:i]
		}
		// only strip // when not inside a value; nemo.cnf has no URLs today.
		if i := strings.Index(line, "//"); i >= 0 {
			line = line[:i]
		}
		out.WriteString(line)
		out.WriteByte('\n')
	}
	return out.String()
}

// nextConfigStmt returns either key/value or key/block. A block body is the
// text inside the next balanced braces pair.
func nextConfigStmt(s string, pos *int) (key, val, block string, ok bool, err error) {
	for *pos < len(s) && (s[*pos] == ' ' || s[*pos] == '\t' || s[*pos] == '\r' || s[*pos] == '\n' || s[*pos] == ';') {
		*pos++
	}
	if *pos >= len(s) {
		return "", "", "", false, nil
	}
	start := *pos
	for *pos < len(s) && s[*pos] != ':' && s[*pos] != '=' && s[*pos] != '{' && s[*pos] != ';' && s[*pos] != '\n' {
		*pos++
	}
	key = strings.TrimSpace(s[start:*pos])
	if key == "" {
		return "", "", "", false, fmt.Errorf("empty key at offset %d", start)
	}
	if *pos < len(s) && s[*pos] == '{' {
		depth := 1
		begin := *pos + 1
		for *pos++; *pos < len(s) && depth > 0; *pos++ {
			switch s[*pos] {
			case '{':
				depth++
			case '}':
				depth--
			}
		}
		if depth != 0 {
			return "", "", "", false, fmt.Errorf("unclosed block %q", key)
		}
		return key, "", s[begin : *pos-1], true, nil
	}
	if *pos < len(s) && (s[*pos] == ':' || s[*pos] == '=') {
		*pos++
	}
	vstart := *pos
	for *pos < len(s) && s[*pos] != ';' && s[*pos] != '\n' {
		*pos++
	}
	return key, strings.TrimSpace(s[vstart:*pos]), "", true, nil
}

func setNemoConfig(cfg *NemoConfig, key, val string) error {
	k := strings.ToLower(strings.TrimSpace(key))
	v := strings.TrimSpace(val)
	parseInt := func(name string) (int, error) {
		n, err := strconv.Atoi(v)
		if err != nil {
			return 0, fmt.Errorf("%s: invalid integer %q", name, v)
		}
		return n, nil
	}
	switch k {
	case "nemo_page_size":
		n, err := parseInt(k)
		if err != nil {
			return err
		}
		cfg.NemoPageSize = n
	case "json_page_size":
		n, err := parseInt(k)
		if err != nil {
			return err
		}
		cfg.JSONPageSize = n
	case "fifo_page_size":
		n, err := parseInt(k)
		if err != nil {
			return err
		}
		cfg.FifoPageSize = n
	case "auto_mount_sqlite":
		n, err := parseInt(k)
		if err != nil {
			return err
		}
		cfg.AutoMountSQLite = n
	case "row_window_capacity":
		n, err := parseInt(k)
		if err != nil {
			return err
		}
		cfg.RowWindowCapacity = n
	case "persist_versions":
		b, err := strconv.ParseBool(v)
		if err != nil {
			return fmt.Errorf("%s: invalid bool %q", k, v)
		}
		cfg.PersistVersions = b
	case "max_active":
		n, err := parseInt(k)
		if err != nil {
			return err
		}
		cfg.MaxActive = n
	case "kv_garbage_percent":
		n, err := parseInt(k)
		if err != nil {
			return err
		}
		if n < 1 || n > 99 {
			return fmt.Errorf("%s must be 1..99", k)
		}
		cfg.KVGarbagePercent = n
	case "timezone":
		name := strings.ToUpper(strings.TrimSpace(v))
		if _, err := timezone.Parse(name); err != nil {
			return err
		}
		cfg.Timezone = name
	case "acquire_timeout", "hold_timeout", "tx_timeout":
		d, err := time.ParseDuration(v)
		if err != nil {
			return fmt.Errorf("%s: invalid duration %q", k, v)
		}
		switch k {
		case "acquire_timeout":
			cfg.AcquireTimeout = d
		case "hold_timeout":
			cfg.HoldTimeout = d
		case "tx_timeout":
			cfg.TxTimeout = d
		}
	default:
		return errors.New("unknown key " + strconv.Quote(k))
	}
	return nil
}

func validPageSize(n int) bool { return n == 0 || (n >= 512 && n <= 65536) }
