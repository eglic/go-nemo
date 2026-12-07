// SPDX-License-Identifier: MIT

package engine

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// dbMeta is persisted in a sidecar file. It is deliberately not part of NST1
// so the reference byte layout is untouched.
type dbMeta struct {
	ContentVersion uint64 `json:"content_version"`
	Fingerprint    string `json:"fingerprint"`
}

func metaPath(dir string) string { return filepath.Join(dir, "meta.json") }

func dataFingerprint(dir string) (string, error) {
	b, err := os.ReadFile(filepath.Join(dir, "data.nm"))
	if err != nil {
		if os.IsNotExist(err) {
			return "", nil
		}
		return "", err
	}
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:]), nil
}

func (d *DB) loadMeta() error {
	b, err := os.ReadFile(metaPath(d.dir))
	if os.IsNotExist(err) || len(b) == 0 {
		d.meta = dbMeta{}
		return nil
	}
	if err != nil {
		return err
	}
	if err := json.Unmarshal(b, &d.meta); err != nil {
		return err
	}
	return nil
}

func (d *DB) saveMeta() error {
	tmp := metaPath(d.dir) + ".tmp"
	b, err := json.MarshalIndent(d.meta, "", "  ")
	if err != nil {
		return err
	}
	if err := os.WriteFile(tmp, b, 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, metaPath(d.dir))
}

// syncContentVersion bumps the persisted version only when data.nm actually
// changed. Rollbacks, checkpoints and read-only opens leave it untouched.
func (d *DB) syncContentVersion() error {
	fp, err := dataFingerprint(d.dir)
	if err != nil {
		return err
	}
	if fp == d.meta.Fingerprint {
		return nil
	}
	if d.meta.Fingerprint != "" {
		d.meta.ContentVersion++
	}
	d.meta.Fingerprint = fp
	return d.saveMeta()
}

// refreshFingerprint records the current data.nm bytes without incrementing
// the version. Checkpoint rewrites the same logical content.
func (d *DB) refreshFingerprint() error {
	fp, err := dataFingerprint(d.dir)
	if err != nil {
		return err
	}
	d.meta.Fingerprint = fp
	return d.saveMeta()
}

// ContentVersion returns the committed content version of the database.
func (d *DB) ContentVersion() uint64 { return d.meta.ContentVersion }

// engineVersionString is the SQL-visible engine version string.
const engineVersionString = "nss-nemo/0.3.0"

// systemVariable resolves @@name expressions.
func (d *DB) systemVariable(name string) (Value, bool) {
	dbName := filepath.Base(d.dir)
	switch strings.ToLower(name) {
	case "@@content_version":
		return IntValue(int64(d.meta.ContentVersion)), true
	case "@@engine_version":
		return StringValue(engineVersionString), true
	case "@@database":
		return StringValue(dbName), true
	}
	return NullValue(), false
}

// contentVersionFromString is used by meta.json readers that still store the
// counter as a string (older development builds).
func contentVersionFromString(s string) uint64 {
	v, _ := strconv.ParseUint(s, 10, 64)
	return v
}
