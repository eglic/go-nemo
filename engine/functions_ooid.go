// SPDX-License-Identifier: MIT

package engine

import (
	"fmt"
	"strings"
	"time"

	"git.ziima.cn/eglic/nss-core/ooid"
)

// OOID raw layout (kept in sync with nss-core/ooid):
//
//	crc 4 | seq 16 | uid 12 | min 26 | cat 5 | reserved 1
//	          (low bits)                         (high bits)
//
// cat is 1..26 for A..Z, uid 0..4095, min is the number of minutes since
// 2020-01-01T00:00:00Z.
const ooidEpochUnix = 1577836800

func ooidRawArg(v Value) (int64, error) {
	if v.IsNull() {
		return 0, nil
	}
	switch v.Kind {
	case TypeSmallInt, TypeInteger, TypeBigInt:
		return v.I, nil
	}
	return 0, fmt.Errorf("ooid field expects an integer, got %s", v.Kind.Name())
}

func ooidMatchCat(raw int64, cat string) (bool, error) {
	cat = strings.ToUpper(strings.TrimSpace(cat))
	if cat == "_" {
		return (uint64(raw)>>58)&0x1F == 0, nil
	}
	if len(cat) != 1 || cat[0] < 'A' || cat[0] > 'Z' {
		return false, fmt.Errorf("ooid category must be one letter A..Z")
	}
	want := uint64(cat[0]-'A') + 1
	return (uint64(raw)>>58)&0x1F == want, nil
}

func registerOOIDBuiltins() {
	registerDBBuiltin("ooid_valid", func(_ *DB, a []Value) (Value, error) {
		if len(a) < 1 {
			return NullValue(), fmt.Errorf("ooid_valid expects one argument")
		}
		if a[0].IsNull() {
			return NullValue(), nil
		}
		raw, err := ooidRawArg(a[0])
		if err != nil {
			return NullValue(), err
		}
		return BoolValue(ooid.Valid(raw)), nil
	})
	registerDBBuiltin("ooid_stringfy", func(_ *DB, a []Value) (Value, error) {
		if len(a) < 1 {
			return NullValue(), fmt.Errorf("ooid_stringfy expects one argument")
		}
		if a[0].IsNull() {
			return NullValue(), nil
		}
		raw, err := ooidRawArg(a[0])
		if err != nil {
			return NullValue(), err
		}
		return StringValue(ooid.ToString(raw)), nil
	})
	registerDBBuiltin("ooid_match_cat", func(_ *DB, a []Value) (Value, error) {
		if len(a) < 2 {
			return NullValue(), fmt.Errorf("ooid_match_cat expects two arguments")
		}
		if a[0].IsNull() {
			return NullValue(), nil
		}
		raw, err := ooidRawArg(a[0])
		if err != nil {
			return NullValue(), err
		}
		ok, err := ooidMatchCat(raw, asString(a[1]))
		if err != nil {
			return NullValue(), err
		}
		return BoolValue(ok), nil
	})
	registerDBBuiltin("ooid_match_uid", func(_ *DB, a []Value) (Value, error) {
		if len(a) < 2 {
			return NullValue(), fmt.Errorf("ooid_match_uid expects two arguments")
		}
		if a[0].IsNull() {
			return NullValue(), nil
		}
		raw, err := ooidRawArg(a[0])
		if err != nil {
			return NullValue(), err
		}
		uid := int64(valueNumber(a[1]))
		if uid < 0 || uid > 0xFFF {
			return BoolValue(false), nil
		}
		return BoolValue(int64((uint64(raw)>>20)&0xFFF) == uid), nil
	})
	ooidTimeCompare := func(d *DB, a []Value, after bool) (Value, error) {
		if len(a) < 2 {
			return NullValue(), fmt.Errorf("ooid time predicate expects two arguments")
		}
		if a[0].IsNull() {
			return NullValue(), nil
		}
		raw, err := ooidRawArg(a[0])
		if err != nil {
			return NullValue(), err
		}
		bound, err := ooidTimeBound(asString(a[1]), d.location(), after)
		if err != nil {
			return NullValue(), err
		}
		minute := int64((uint64(raw) >> 32) & 0x3FFFFFF)
		fieldTime := time.Unix(ooidEpochUnix+minute*60, 0).UTC()
		if after {
			return BoolValue(fieldTime.After(bound)), nil
		}
		return BoolValue(fieldTime.Before(bound)), nil
	}
	registerDBBuiltin("ooid_time_before", func(d *DB, a []Value) (Value, error) {
		return ooidTimeCompare(d, a, false)
	})
	registerDBBuiltin("ooid_time_after", func(d *DB, a []Value) (Value, error) {
		return ooidTimeCompare(d, a, true)
	})
}

func init() { registerOOIDBuiltins() }
