// SPDX-License-Identifier: MIT

package engine

// Startup health: every Open runs the cheap consistency checks and records the
// result in a process-global variable, so the CLI and embedding applications can
// surface problems without re-opening the database.

import (
	"fmt"
	"sync/atomic"
)

// HealthRecord is the last startup check result.
type HealthRecord struct {
	Path   string
	Issues []string
}

var lastStartupHealth atomic.Value

// StartupHealth returns the most recent startup check result.
func StartupHealth() HealthRecord {
	v, _ := lastStartupHealth.Load().(HealthRecord)
	return v
}

// HealthIssues lists consistency problems that do not block opening: orphan
// local objects and master archive records whose archive table is missing.
func (d *DB) HealthIssues() []string {
	var out []string
	for _, id := range d.orphanObjects {
		out = append(out, fmt.Sprintf("orphan local object %d is not registered in master", id))
	}
	out = append(out, d.LogArchiveIssues()...)
	return out
}

// StartupIssues returns the issues found when this handle was opened.
func (d *DB) StartupIssues() []string {
	return append([]string(nil), d.healthIssues...)
}
