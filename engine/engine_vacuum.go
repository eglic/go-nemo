// SPDX-License-Identifier: MIT

package engine

// DB.Vacuum is the single entry point shared by SQL VACUUM (online) and the
// CLI vacuum command (offline). Engine-specific implementations live in the
// adapters below; FIFO only supports offline mode.

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"git.ziima.cn/eglic/nss-nemo/engine/vacuum"
)

// Vacuum runs the requested engines and returns per-engine stats.
func (d *DB) Vacuum(ctx context.Context, opt vacuum.Options) ([]vacuum.Stats, error) {
	if d.readOnly {
		return nil, wrapError(ErrorReadOnly, ErrReadOnly, "VACUUM requires a writable database")
	}
	engines := opt.Engines
	if len(engines) == 0 {
		engines = []vacuum.Engine{vacuum.Nemo, vacuum.JSON}
		if !opt.Online {
			engines = append(engines, vacuum.FIFO)
		}
	}
	seen := map[vacuum.Engine]bool{}
	var out []vacuum.Stats
	for _, name := range engines {
		if name == vacuum.All {
			name = ""
		}
		if name != "" && seen[name] {
			continue
		}
		if name != "" {
			seen[name] = true
		}
		if err := ctx.Err(); err != nil {
			return out, err
		}
		var target vacuum.Target
		switch name {
		case vacuum.Nemo:
			target = nemoVacuumTarget{d}
		case vacuum.JSON:
			target = jsonVacuumTarget{d}
		case vacuum.FIFO:
			if opt.Online {
				return out, wrapError(ErrorInvalid, ErrInvalid, "FIFO only supports offline VACUUM")
			}
			target = fifoVacuumTarget{d}
		case "":
			// "ALL" in an explicit list expands in default order.
			for _, n := range []vacuum.Engine{vacuum.Nemo, vacuum.JSON} {
				t, err := d.vacuumOne(ctx, n, opt)
				if err != nil {
					return out, err
				}
				if t != nil {
					out = append(out, *t)
				}
			}
			if !opt.Online {
				t, err := d.vacuumOne(ctx, vacuum.FIFO, opt)
				if err != nil {
					return out, err
				}
				if t != nil {
					out = append(out, *t)
				}
			}
			continue
		default:
			return out, fmt.Errorf("unknown vacuum engine %q", name)
		}
		stats, err := target.Vacuum(ctx, opt)
		if err != nil {
			return out, err
		}
		out = append(out, stats)
	}
	return out, nil
}

// vacuumOne is used for the ALL expansion.
func (d *DB) vacuumOne(ctx context.Context, name vacuum.Engine, opt vacuum.Options) (*vacuum.Stats, error) {
	var target vacuum.Target
	switch name {
	case vacuum.Nemo:
		target = nemoVacuumTarget{d}
	case vacuum.JSON:
		target = jsonVacuumTarget{d}
	case vacuum.FIFO:
		if opt.Online {
			return nil, nil
		}
		target = fifoVacuumTarget{d}
	default:
		return nil, fmt.Errorf("unknown vacuum engine %q", name)
	}
	s, err := target.Vacuum(ctx, opt)
	return &s, err
}

type nemoVacuumTarget struct{ db *DB }

func (t nemoVacuumTarget) Engine() vacuum.Engine { return vacuum.Nemo }

func (t nemoVacuumTarget) Vacuum(ctx context.Context, _ vacuum.Options) (vacuum.Stats, error) {
	start := time.Now()
	before := fileSizeOrZero(filepath.Join(t.db.dir, "main.nm"))
	t.db.mu.Lock()
	err := t.db.checkpointLocked(true)
	t.db.mu.Unlock()
	after := fileSizeOrZero(filepath.Join(t.db.dir, "main.nm"))
	return vacuum.Stats{Engine: vacuum.Nemo, BeforeSize: before, AfterSize: after, Duration: time.Since(start)}, err
}

type jsonVacuumTarget struct{ db *DB }

func (t jsonVacuumTarget) Engine() vacuum.Engine { return vacuum.JSON }

func (t jsonVacuumTarget) Vacuum(ctx context.Context, opt vacuum.Options) (vacuum.Stats, error) {
	start := time.Now()
	path := filepath.Join(t.db.dir, "main.jb")
	before := fileSizeOrZero(path)
	eng := t.db.jsonEngineIfExists()
	if eng == nil {
		return vacuum.Stats{Engine: vacuum.JSON, BeforeSize: before, AfterSize: before}, nil
	}
	var err error
	if opt.Full {
		err = eng.VacuumFull()
	} else {
		err = eng.Compact()
	}
	return vacuum.Stats{Engine: vacuum.JSON, BeforeSize: before, AfterSize: fileSizeOrZero(path), Duration: time.Since(start)}, err
}

type fifoVacuumTarget struct{ db *DB }

func (t fifoVacuumTarget) Engine() vacuum.Engine { return vacuum.FIFO }

func (t fifoVacuumTarget) Vacuum(ctx context.Context, opt vacuum.Options) (vacuum.Stats, error) {
	start := time.Now()
	path := filepath.Join(t.db.dir, "main.mq")
	before := fileSizeOrZero(path)
	eng := t.db.fifoEngineIfExists()
	if eng == nil {
		return vacuum.Stats{Engine: vacuum.FIFO, BeforeSize: before, AfterSize: before}, nil
	}
	var err error
	if opt.Full {
		err = eng.VacuumFull()
	} else {
		err = eng.VacuumQuick()
	}
	return vacuum.Stats{Engine: vacuum.FIFO, BeforeSize: before, AfterSize: fileSizeOrZero(path), Duration: time.Since(start)}, err
}

func fileSizeOrZero(path string) int64 {
	if st, err := os.Stat(path); err == nil {
		return st.Size()
	}
	return 0
}
