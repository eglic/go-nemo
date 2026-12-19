// SPDX-License-Identifier: MIT

package engine

// Host functions are Go callbacks injected by the embedding application. They
// are process-local, not persisted in master.ms: the host must register them on
// every Open. Names are case-insensitive and resolved before builtins.

import (
	"context"
	"fmt"
	"strings"
	"sync"
)

type HostFunctionSpec struct {
	Name     string
	MinArgs  int
	MaxArgs  int // 0 means unlimited
	Fn       func(ctx context.Context, db *DB, args []Value) (Value, error)
	Override bool // allow replacing a builtin with the same name
}

type hostFunction struct {
	spec HostFunctionSpec
}

type hostFuncRegistry struct {
	mu    sync.RWMutex
	funcs map[string]hostFunction
}

func newHostFuncRegistry() *hostFuncRegistry {
	return &hostFuncRegistry{funcs: make(map[string]hostFunction)}
}

func (d *DB) registerHostFunction(spec HostFunctionSpec) error {
	name := strings.ToLower(strings.TrimSpace(spec.Name))
	if name == "" || spec.Fn == nil {
		return fmt.Errorf("host function needs a name and function")
	}
	if spec.MinArgs < 0 || (spec.MaxArgs != 0 && spec.MaxArgs < spec.MinArgs) {
		return fmt.Errorf("host function %q has invalid arity", name)
	}
	if !spec.Override {
		if _, ok := builtins[name]; ok {
			return fmt.Errorf("host function %q conflicts with builtin (set Override)", name)
		}
		if _, ok := dbBuiltins[name]; ok {
			return fmt.Errorf("host function %q conflicts with builtin (set Override)", name)
		}
	}
	d.hostFuncs.mu.Lock()
	defer d.hostFuncs.mu.Unlock()
	if _, ok := d.hostFuncs.funcs[name]; ok && !spec.Override {
		return fmt.Errorf("host function %q already registered", name)
	}
	d.hostFuncs.funcs[name] = hostFunction{spec: spec}
	return nil
}

// RegisterHostFunction injects or replaces one Go callback in this DB.
func (d *DB) RegisterHostFunction(spec HostFunctionSpec) error {
	return d.registerHostFunction(spec)
}

func (d *DB) lookupHostFunction(name string) (hostFunction, bool) {
	if d == nil || d.hostFuncs == nil {
		return hostFunction{}, false
	}
	d.hostFuncs.mu.RLock()
	defer d.hostFuncs.mu.RUnlock()
	fn, ok := d.hostFuncs.funcs[strings.ToLower(name)]
	return fn, ok
}

func (d *DB) callHostFunction(name string, args []Value, env *evalEnv) (Value, error) {
	fn, ok := d.lookupHostFunction(name)
	if !ok {
		return NullValue(), fmt.Errorf("unknown function %q", name)
	}
	if len(args) < fn.spec.MinArgs || (fn.spec.MaxArgs != 0 && len(args) > fn.spec.MaxArgs) {
		return NullValue(), fmt.Errorf("host function %q got %d arguments", name, len(args))
	}
	ctx := context.Background()
	if env != nil && env.ctx != nil {
		ctx = env.ctx
	}
	var out Value
	var err error
	func() {
		defer func() {
			if r := recover(); r != nil {
				err = fmt.Errorf("host function %q panicked: %v", name, r)
				out = NullValue()
			}
		}()
		out, err = fn.spec.Fn(ctx, d, args)
	}()
	if err != nil {
		return NullValue(), err
	}
	if err := checkArrayLimit(out, 0); err != nil {
		return NullValue(), err
	}
	return out, nil
}
