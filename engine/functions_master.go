// SPDX-License-Identifier: MIT

package engine

// Native (Go) builtins are registered in master.ms so the catalog is
// self-describing: name, arity class, category and a builtin flag. The Go code
// itself stays in the process; the registry only records what exists.

import (
	"sort"
	"strings"
)

// builtinSystemFunctions are engine/system helpers rather than pure type
// operations: hashing, ciphers, ids, network literals.
var builtinSystemFunctions = map[string]bool{
	"host": true, "netmask": true, "is_ipv4": true, "is_ipv6": true,
	"passwd": true, "random": true, "typeof": true,
	"md5": true, "sha1": true,
	"base64_encode": true, "base64_decode": true,
	"hex_encode": true, "hex_decode": true,
	"uuid_generate": true, "uuid_parse": true, "uuid_to_string": true,
	"nss_cipher_generate": true, "nss_cipher_evaluate": true,
}

// builtinFunctionCategory maps one builtin to the catalog categories.
func builtinFunctionCategory(name string) string {
	switch {
	case jsonBuiltinNames[name]:
		return "json_row"
	case strings.HasPrefix(name, "nemo_"):
		return "nemo_row"
	case strings.HasPrefix(name, "fifo_"):
		return "fifo_row"
	case strings.HasPrefix(name, "log_"):
		return "log_row"
	case builtinSystemFunctions[name]:
		return "system"
	}
	return "type"
}

// syncBuiltinFunctions reconciles master.functions with the compiled-in
// builtins: new names are inserted, changed categories/flags increment the
// version, and records for removed builtins are dropped. User functions
// (Category=user) are left alone.
func (d *DB) syncBuiltinFunctions() error {
	d.masterMu.Lock()
	defer d.masterMu.Unlock()
	if d.master == nil {
		return nil
	}
	names := make([]string, 0, len(builtins))
	for name := range builtins {
		names = append(names, name)
	}
	sort.Strings(names)
	live := make(map[string]bool, len(names))
	for _, name := range names {
		live[name] = true
	}
	changed := false
	// Drop records for builtins that no longer exist.
	kept := d.master.Functions[:0]
	for _, x := range d.master.Functions {
		if x.Builtin && !live[x.Name] {
			changed = true
			continue
		}
		kept = append(kept, x)
	}
	d.master.Functions = kept
	for _, name := range names {
		category := builtinFunctionCategory(name)
		found := false
		for i := range d.master.Functions {
			x := &d.master.Functions[i]
			if x.Name != name {
				continue
			}
			found = true
			if !x.Builtin || x.Category != category {
				x.Builtin = true
				x.Category = category
				if x.Version == 0 {
					x.Version = 1
				} else {
					x.Version++
				}
				changed = true
			}
			break
		}
		if found {
			continue
		}
		id := d.nextObjectIDLocked()
		d.master.Functions = append(d.master.Functions, MasterFunction{
			ObjectID: id, Name: name, Signature: "builtin", Version: 1,
			Category: category, Builtin: true,
		})
		changed = true
	}
	if !changed {
		return nil
	}
	return d.masterSaveLocked()
}
