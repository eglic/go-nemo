// SPDX-License-Identifier: MIT

// Package vacuum defines the storage-engine vacuum capability. It deliberately
// imports no engine packages: engines implement Target and the DB orchestrates
// online (SQL) and offline (CLI) calls with the same Options.
package vacuum

import (
	"context"
	"fmt"
	"time"
)

type Engine string

const (
	Nemo Engine = "nemo"
	JSON Engine = "json"
	FIFO Engine = "fifo"
	All  Engine = "all"
)

// ParseEngine accepts the SQL/CLI spelling of an engine name.
func ParseEngine(s string) (Engine, error) {
	switch Engine(s) {
	case Nemo, JSON, FIFO, All:
		return Engine(s), nil
	}
	return "", fmt.Errorf("unknown vacuum engine %q (want nemo/json/fifo/all)", s)
}

// Options is shared by the SQL and CLI entry points. Engines empty means all
// engines that support the selected mode.
type Options struct {
	Engines []Engine
	Full    bool
	Online  bool
}

// Stats reports one engine's result.
type Stats struct {
	Engine     Engine
	BeforeSize int64
	AfterSize  int64
	Duration   time.Duration
}

// Target is implemented by each storage engine adapter.
type Target interface {
	Engine() Engine
	Vacuum(ctx context.Context, opt Options) (Stats, error)
}
