// SPDX-License-Identifier: MIT

package engine

import (
	"path/filepath"
	"strings"
)

// bumpContentVersion records one committed mutation in the database header.
// Checkpoints and read-only opens do not call this.
func (d *DB) bumpContentVersion() error {
	d.contentVersion++
	d.pf.header.ContentVersion = d.contentVersion
	return d.pf.flushHeader()
}

// ContentVersion returns the committed content version of the database.
func (d *DB) ContentVersion() uint64 { return d.contentVersion }

// engineVersionString is the SQL-visible engine version string.
const engineVersionString = "nss-nemo/0.4.0"

// systemVariable resolves @@name expressions.
func (d *DB) systemVariable(name string) (Value, bool) {
	dbName := filepath.Base(d.dir)
	switch strings.ToLower(name) {
	case "@@content_version":
		return IntValue(int64(d.contentVersion)), true
	case "@@error_log":
		if d.errorLogOn.Load() {
			return IntValue(1), true
		}
		return IntValue(0), true
	case "@@point_precision":
		return IntValue(int64(d.pointPrecision.Load())), true
	case "@@decimal_precision":
		return IntValue(int64(d.decimalPrecision.Load())), true
	case "@@engine_version":
		return StringValue(engineVersionString), true
	case "@@database":
		return StringValue(dbName), true
	}
	return NullValue(), false
}
