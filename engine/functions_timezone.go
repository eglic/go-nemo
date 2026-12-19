// SPDX-License-Identifier: MIT

package engine

import (
	"strings"
	"time"
)

// dbBuiltin is a scalar builtin that needs the database context (notably the
// database-wide TIMEZONE). Plain builtins stay in functions.go.
type dbBuiltin func(*DB, []Value) (Value, error)

var dbBuiltins = map[string]dbBuiltin{}

func registerDBBuiltin(name string, f dbBuiltin) { dbBuiltins[name] = f }

// callFunction is the DB-context entry point used by SQL evaluation. Temporal
// builtins resolve here so every database uses its own nemo.cnf timezone.
func (d *DB) callFunction(name string, args []Value) (Value, error) {
	lower := strings.ToLower(name)
	if f, ok := dbBuiltins[lower]; ok {
		v, err := f(d, args)
		if err != nil {
			return v, err
		}
		if err := checkArrayLimit(v, 0); err != nil {
			return NullValue(), err
		}
		return v, nil
	}
	return callFunction(name, args)
}

func init() {
	registerDBBuiltin("current_date", func(d *DB, _ []Value) (Value, error) {
		now := time.Now().In(d.location())
		y, m, day := now.Date()
		return Value{Kind: TypeDate, I: time.Date(y, m, day, 0, 0, 0, 0, time.UTC).Unix() / 86400}, nil
	})
	registerDBBuiltin("current_time", func(d *DB, _ []Value) (Value, error) {
		return Value{Kind: TypeTime, I: timeOfDayMicros(time.Now().In(d.location()))}, nil
	})
	registerDBBuiltin("current_timestamp", func(_ *DB, _ []Value) (Value, error) {
		return Value{Kind: TypeTimestamp, I: time.Now().UnixMicro()}, nil
	})
	registerDBBuiltin("now", func(d *DB, a []Value) (Value, error) {
		return dbBuiltins["current_timestamp"](d, a)
	})
	datePart := func(d *DB, a []Value) (Value, error) {
		field := strings.ToLower(asString(arg(a, 0)))
		t, err := temporalValueToTimeInLocation(arg(a, 1), d.location())
		if err != nil {
			return NullValue(), err
		}
		switch field {
		case "year":
			return IntValue(int64(t.Year())), nil
		case "month":
			return IntValue(int64(t.Month())), nil
		case "day":
			return IntValue(int64(t.Day())), nil
		case "hour":
			return IntValue(int64(t.Hour())), nil
		case "minute":
			return IntValue(int64(t.Minute())), nil
		case "second":
			return IntValue(int64(t.Second())), nil
		case "epoch":
			return IntValue(t.Unix()), nil
		case "dow":
			return IntValue(int64(t.Weekday())), nil
		case "doy":
			return IntValue(int64(t.YearDay())), nil
		}
		return FloatValue(0), nil
	}
	registerDBBuiltin("date_part", datePart)
	registerDBBuiltin("extract", datePart)

}
