// SPDX-License-Identifier: MIT

package engine

// Builtin SQL functions. The names follow nemo::execution::FunctionRegistry.

import (
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"math"
	"sort"
	"strconv"
	"strings"
	"time"
)

// maxArrayElements caps ARRAY length. The limit is data-dependent, so it is
// enforced at runtime (array constructors and the row write path), not in the
// parser; there is no array literal syntax to check statically.
const maxArrayElements = 128

// checkArrayLimit rejects arrays above maxArrayElements, recursively through
// arrays and dicts.
// arrayValues returns the elements of an ARRAY value, accepting both []Value
// and the named Row type that cloning used to produce.
func arrayValues(v Value) []Value {
	switch a := v.Extra.(type) {
	case []Value:
		return a
	case Row:
		return []Value(a)
	}
	return nil
}

func checkArrayLimit(v Value, depth int) error {
	if depth > 32 {
		return wrapError(ErrorConstraint, ErrConstraint, "container nesting exceeds 32 levels")
	}
	switch v.Kind {
	case TypeArray:
		arr := arrayValues(v)
		if len(arr) > maxArrayElements {
			return wrapError(ErrorConstraint, ErrConstraint, "ARRAY length %d exceeds maximum %d", len(arr), maxArrayElements)
		}
		for _, e := range arr {
			if err := checkArrayLimit(e, depth+1); err != nil {
				return err
			}
		}
	case TypeDict:
		m, _ := v.Extra.(map[string]Value)
		for _, e := range m {
			if err := checkArrayLimit(e, depth+1); err != nil {
				return err
			}
		}
	}
	return nil
}

func callFunction(name string, args []Value) (Value, error) {
	f, ok := builtins[strings.ToLower(name)]
	if !ok {
		return NullValue(), fmt.Errorf("unknown function %q", name)
	}
	v, err := f(args)
	if err != nil {
		return v, err
	}
	if err := checkArrayLimit(v, 0); err != nil {
		return NullValue(), err
	}
	return v, nil
}

type builtin func([]Value) (Value, error)

var builtins = map[string]builtin{}

func registerBuiltin(name string, f builtin) { builtins[name] = f }

func arg(args []Value, i int) Value {
	if i >= len(args) {
		return NullValue()
	}
	return args[i]
}

func asString(v Value) string { return v.String() }
func asFloat(v Value) float64 { return valueNumber(v) }
func asInt(v Value) int64     { return int64(valueNumber(v)) }

// temporalValueToTime interprets a temporal Value according to its declared
// kind. This is the single place that maps the on-disk integer encodings to a
// civil time, so date_part/extract agree with current_date/current_time and
// with TIMESTAMP columns. Encodings (kept stable for disk compatibility):
//
//	DATE                -> days since 1970-01-01 (UTC)
//	TIME                -> microseconds since midnight
//	TIMESTAMP / TZ      -> microseconds since 1970-01-01 (UTC)
//	INTERVAL / TEXT     -> ISO-8601 string "YYYY-MM-DD[T ]HH:MM:SS[.ffffff]"
//
// TemporalValue converts a DATE/TIME/TIMESTAMP value to time.Time.
func TemporalValue(v Value) (time.Time, error) { return temporalValueToTime(v) }

func temporalValueToTime(v Value) (time.Time, error) {
	switch v.Kind {
	case TypeDate:
		return time.Unix(v.I*86400, 0).UTC(), nil
	case TypeTime:
		base := time.Unix(0, 0).UTC()
		return base.Add(time.Duration(v.I) * time.Microsecond), nil
	case TypeTimestamp, TypeTimestampTZ:
		return time.Unix(0, v.I*int64(time.Microsecond)).UTC(), nil
	case TypeText, TypeVarChar, TypeChar:
		return parseISOTime(v.S)
	default:
		// Numeric columns produced by e.g. CAST still carry microsecond
		// semantics, matching the historical date_part behaviour.
		return parseISOTimeOrMicros(v)
	}
}

var isoLayouts = []string{
	"2006-01-02T15:04:05.999999Z07:00",
	"2006-01-02T15:04:05Z07:00",
	"2006-01-02 15:04:05.999999",
	"2006-01-02T15:04:05.999999",
	"2006-01-02 15:04:05",
	"2006-01-02T15:04:05",
	"2006-01-02",
}

func parseISOTime(s string) (time.Time, error) {
	s = strings.TrimSpace(s)
	for _, layout := range isoLayouts {
		if t, err := time.Parse(layout, s); err == nil {
			return t, nil
		}
	}
	return time.Time{}, fmt.Errorf("cannot parse temporal value %q", s)
}

func parseISOTimeOrMicros(v Value) (time.Time, error) {
	s := v.String()
	if t, err := parseISOTime(s); err == nil {
		return t, nil
	}
	if n, err := strconv.ParseInt(s, 10, 64); err == nil {
		return time.Unix(0, n*int64(time.Microsecond)).UTC(), nil
	}
	return time.Time{}, fmt.Errorf("cannot parse temporal value %q", s)
}

func pointCoordinate(v Value) (float64, error) {
	if v.IsNull() {
		return 0, fmt.Errorf("POINT coordinates cannot be NULL")
	}
	switch v.Kind {
	case TypeNumeric:
		return numericFloat(v), nil
	case TypeText, TypeVarChar, TypeChar:
		f, err := strconv.ParseFloat(strings.TrimSpace(v.S), 64)
		if err != nil {
			return 0, fmt.Errorf("invalid POINT coordinate %q", v.S)
		}
		return f, nil
	case TypeBoolean, TypeSmallInt, TypeInteger, TypeBigInt, TypeReal, TypeDouble:
		return valueNumber(v), nil
	default:
		return 0, fmt.Errorf("invalid POINT coordinate type %s", v.Kind)
	}
}

func init() {
	registerBuiltin("point", func(a []Value) (Value, error) {
		if len(a) < 1 || len(a) > 3 {
			return NullValue(), fmt.Errorf("POINT expects 1, 2 or 3 coordinates")
		}
		coords := make([]float64, len(a))
		for i, v := range a {
			f, err := pointCoordinate(v)
			if err != nil {
				return NullValue(), err
			}
			coords[i] = f
		}
		p := PointValue{Dim: uint8(len(coords)), X: coords[0]}
		if len(coords) > 1 {
			p.Y = coords[1]
		}
		if len(coords) > 2 {
			p.Z = coords[2]
		}
		return Value{Kind: TypePoint, Extra: p}, nil
	})

	// ---- numeric ----
	registerBuiltin("abs", func(a []Value) (Value, error) {
		v := arg(a, 0)
		if v.IsNull() {
			return NullValue(), nil
		}
		return numericResult(v, v, math.Abs(asFloat(v))), nil
	})
	registerBuiltin("ceil", func(a []Value) (Value, error) {
		return FloatValue(math.Ceil(asFloat(arg(a, 0)))), nil
	})
	registerBuiltin("ceiling", builtins["ceil"])
	registerBuiltin("floor", func(a []Value) (Value, error) {
		return FloatValue(math.Floor(asFloat(arg(a, 0)))), nil
	})
	registerBuiltin("round", func(a []Value) (Value, error) {
		v := asFloat(arg(a, 0))
		digits := int(asInt(arg(a, 1)))
		factor := math.Pow(10, float64(digits))
		return FloatValue(math.Round(v*factor) / factor), nil
	})
	registerBuiltin("trunc", func(a []Value) (Value, error) {
		v := asFloat(arg(a, 0))
		digits := int(asInt(arg(a, 1)))
		factor := math.Pow(10, float64(digits))
		return FloatValue(math.Trunc(v*factor) / factor), nil
	})
	registerBuiltin("sign", func(a []Value) (Value, error) {
		v := asFloat(arg(a, 0))
		if v > 0 {
			return IntValue(1), nil
		}
		if v < 0 {
			return IntValue(-1), nil
		}
		return IntValue(0), nil
	})
	registerBuiltin("sqrt", func(a []Value) (Value, error) {
		return FloatValue(math.Sqrt(asFloat(arg(a, 0)))), nil
	})
	registerBuiltin("power", func(a []Value) (Value, error) {
		return FloatValue(math.Pow(asFloat(arg(a, 0)), asFloat(arg(a, 1)))), nil
	})
	registerBuiltin("pow", builtins["power"])
	registerBuiltin("mod", func(a []Value) (Value, error) {
		x, y := asInt(arg(a, 0)), asInt(arg(a, 1))
		if y == 0 {
			return NullValue(), nil
		}
		return IntValue(x % y), nil
	})
	registerBuiltin("greatest", func(a []Value) (Value, error) {
		best := NullValue()
		for _, v := range a {
			if v.IsNull() {
				continue
			}
			if best.IsNull() || compareValues(v, best) > 0 {
				best = v
			}
		}
		return best, nil
	})
	registerBuiltin("least", func(a []Value) (Value, error) {
		best := NullValue()
		for _, v := range a {
			if v.IsNull() {
				continue
			}
			if best.IsNull() || compareValues(v, best) < 0 {
				best = v
			}
		}
		return best, nil
	})
	registerBuiltin("random", func(a []Value) (Value, error) {
		b := make([]byte, 8)
		_, _ = rand.Read(b)
		return FloatValue(float64(uint64(b[0])<<56|uint64(b[1])<<48|uint64(b[2])<<40|uint64(b[3])<<32|
			uint64(b[4])<<24|uint64(b[5])<<16|uint64(b[6])<<8|uint64(b[7])) / float64(math.MaxUint64)), nil
	})

	// ---- null helpers ----
	registerBuiltin("coalesce", func(a []Value) (Value, error) {
		for _, v := range a {
			if !v.IsNull() {
				return v, nil
			}
		}
		return NullValue(), nil
	})
	registerBuiltin("ifnull", builtins["coalesce"])
	registerBuiltin("isnull", func(a []Value) (Value, error) {
		return BoolValue(arg(a, 0).IsNull()), nil
	})
	registerBuiltin("nullif", func(a []Value) (Value, error) {
		if equalValues(arg(a, 0), arg(a, 1)) {
			return NullValue(), nil
		}
		return arg(a, 0), nil
	})
	registerBuiltin("typeof", func(a []Value) (Value, error) {
		return StringValue(strings.ToLower(arg(a, 0).Kind.Name())), nil
	})

	// ---- strings ----
	registerBuiltin("length", func(a []Value) (Value, error) {
		return IntValue(int64(len([]rune(asString(arg(a, 0)))))), nil
	})
	registerBuiltin("char_length", builtins["length"])
	registerBuiltin("character_length", builtins["length"])
	registerBuiltin("octet_length", func(a []Value) (Value, error) {
		return IntValue(int64(len(asString(arg(a, 0))))), nil
	})
	registerBuiltin("bit_length", func(a []Value) (Value, error) {
		return IntValue(int64(len(asString(arg(a, 0))) * 8)), nil
	})
	registerBuiltin("bit_count", func(a []Value) (Value, error) {
		s := asString(arg(a, 0))
		n := 0
		for _, c := range s {
			if c == '1' {
				n++
			}
		}
		return IntValue(int64(n)), nil
	})
	registerBuiltin("lower", func(a []Value) (Value, error) {
		return StringValue(strings.ToLower(asString(arg(a, 0)))), nil
	})
	registerBuiltin("upper", func(a []Value) (Value, error) {
		return StringValue(strings.ToUpper(asString(arg(a, 0)))), nil
	})
	registerBuiltin("trim", func(a []Value) (Value, error) {
		return StringValue(strings.TrimSpace(asString(arg(a, 0)))), nil
	})
	registerBuiltin("ltrim", func(a []Value) (Value, error) {
		return StringValue(strings.TrimLeft(asString(arg(a, 0)), " \t\n\r")), nil
	})
	registerBuiltin("rtrim", func(a []Value) (Value, error) {
		return StringValue(strings.TrimRight(asString(arg(a, 0)), " \t\n\r")), nil
	})
	registerBuiltin("lpad", func(a []Value) (Value, error) {
		s, n, pad := asString(arg(a, 0)), int(asInt(arg(a, 1))), asString(arg(a, 2))
		if pad == "" {
			pad = " "
		}
		for len([]rune(s)) < n {
			s = pad + s
		}
		return StringValue(string([]rune(s)[:minInt(n, len([]rune(s)))])), nil
	})
	registerBuiltin("rpad", func(a []Value) (Value, error) {
		s, n, pad := asString(arg(a, 0)), int(asInt(arg(a, 1))), asString(arg(a, 2))
		if pad == "" {
			pad = " "
		}
		for len([]rune(s)) < n {
			s += pad
		}
		return StringValue(string([]rune(s)[:minInt(n, len([]rune(s)))])), nil
	})
	registerBuiltin("substring", func(a []Value) (Value, error) {
		s := []rune(asString(arg(a, 0)))
		start := int(asInt(arg(a, 1))) - 1
		if start < 0 {
			start = 0
		}
		if start >= len(s) {
			return StringValue(""), nil
		}
		end := len(s)
		if len(a) > 2 {
			end = start + int(asInt(arg(a, 2)))
		}
		if end > len(s) {
			end = len(s)
		}
		return StringValue(string(s[start:end])), nil
	})
	// Alias must be registered after the target exists; taking the map value
	// earlier produced a nil builtin and panicked on every substr() call.
	registerBuiltin("substr", builtins["substring"])
	registerBuiltin("replace", func(a []Value) (Value, error) {
		return StringValue(strings.ReplaceAll(asString(arg(a, 0)), asString(arg(a, 1)), asString(arg(a, 2)))), nil
	})
	registerBuiltin("reverse", func(a []Value) (Value, error) {
		r := []rune(asString(arg(a, 0)))
		for i, j := 0, len(r)-1; i < j; i, j = i+1, j-1 {
			r[i], r[j] = r[j], r[i]
		}
		return StringValue(string(r)), nil
	})
	registerBuiltin("repeat", func(a []Value) (Value, error) {
		return StringValue(strings.Repeat(asString(arg(a, 0)), int(asInt(arg(a, 1))))), nil
	})
	registerBuiltin("position", func(a []Value) (Value, error) {
		return IntValue(int64(strings.Index(asString(arg(a, 1)), asString(arg(a, 0))) + 1)), nil
	})
	registerBuiltin("split_part", func(a []Value) (Value, error) {
		parts := strings.Split(asString(arg(a, 0)), asString(arg(a, 1)))
		idx := int(asInt(arg(a, 2))) - 1
		if idx < 0 || idx >= len(parts) {
			return StringValue(""), nil
		}
		return StringValue(parts[idx]), nil
	})
	registerBuiltin("concat", func(a []Value) (Value, error) {
		var b strings.Builder
		for _, v := range a {
			b.WriteString(asString(v))
		}
		return StringValue(b.String()), nil
	})
	registerBuiltin("concat_ws", func(a []Value) (Value, error) {
		sep := asString(arg(a, 0))
		parts := make([]string, 0, len(a)-1)
		for _, v := range a[1:] {
			parts = append(parts, asString(v))
		}
		return StringValue(strings.Join(parts, sep)), nil
	})
	registerBuiltin("starts_with", func(a []Value) (Value, error) {
		return BoolValue(strings.HasPrefix(asString(arg(a, 0)), asString(arg(a, 1)))), nil
	})
	registerBuiltin("ends_with", func(a []Value) (Value, error) {
		return BoolValue(strings.HasSuffix(asString(arg(a, 0)), asString(arg(a, 1)))), nil
	})
	registerBuiltin("contains", func(a []Value) (Value, error) {
		return BoolValue(strings.Contains(asString(arg(a, 0)), asString(arg(a, 1)))), nil
	})
	registerBuiltin("hex_encode", func(a []Value) (Value, error) {
		return StringValue(hex.EncodeToString([]byte(asString(arg(a, 0))))), nil
	})
	registerBuiltin("hex_decode", func(a []Value) (Value, error) {
		b, err := hex.DecodeString(asString(arg(a, 0)))
		if err != nil {
			return NullValue(), err
		}
		return StringValue(string(b)), nil
	})
	registerBuiltin("base64_encode", func(a []Value) (Value, error) {
		return StringValue(base64.StdEncoding.EncodeToString([]byte(asString(arg(a, 0))))), nil
	})
	registerBuiltin("base64_decode", func(a []Value) (Value, error) {
		b, err := base64.StdEncoding.DecodeString(asString(arg(a, 0)))
		if err != nil {
			return NullValue(), err
		}
		return StringValue(string(b)), nil
	})
	registerBuiltin("string_to_array", func(a []Value) (Value, error) {
		parts := strings.Split(asString(arg(a, 0)), asString(arg(a, 1)))
		arr := make([]Value, len(parts))
		for i, p := range parts {
			arr[i] = StringValue(p)
		}
		return Value{Kind: TypeArray, Extra: arr}, nil
	})
	registerBuiltin("bit_and", func(a []Value) (Value, error) {
		return IntValue(asInt(arg(a, 0)) & asInt(arg(a, 1))), nil
	})
	registerBuiltin("bit_or", func(a []Value) (Value, error) {
		return IntValue(asInt(arg(a, 0)) | asInt(arg(a, 1))), nil
	})
	registerBuiltin("bit_xor", func(a []Value) (Value, error) {
		return IntValue(asInt(arg(a, 0)) ^ asInt(arg(a, 1))), nil
	})
	registerBuiltin("bit_not", func(a []Value) (Value, error) {
		return IntValue(^asInt(arg(a, 0))), nil
	})

	// ---- array ----
	registerBuiltin("array_append", func(a []Value) (Value, error) {
		return appendArray(arg(a, 0), arg(a, 1)), nil
	})
	registerBuiltin("array_prepend", func(a []Value) (Value, error) {
		return appendArray(arg(a, 1), arg(a, 0)), nil
	})
	registerBuiltin("array_concat", func(a []Value) (Value, error) {
		out := toArray(arg(a, 0))
		out = append(out, toArray(arg(a, 1))...)
		return Value{Kind: TypeArray, Extra: out}, nil
	})
	registerBuiltin("array_contains", func(a []Value) (Value, error) {
		for _, v := range toArray(arg(a, 0)) {
			if equalValues(v, arg(a, 1)) {
				return BoolValue(true), nil
			}
		}
		return BoolValue(false), nil
	})
	registerBuiltin("array_get", func(a []Value) (Value, error) {
		arr := toArray(arg(a, 0))
		i := int(asInt(arg(a, 1))) - 1
		if i < 0 || i >= len(arr) {
			return NullValue(), nil
		}
		return arr[i], nil
	})
	registerBuiltin("array_length", func(a []Value) (Value, error) {
		return IntValue(int64(len(toArray(arg(a, 0))))), nil
	})
	registerBuiltin("array_cardinality", builtins["array_length"])
	registerBuiltin("array_is_empty", func(a []Value) (Value, error) {
		return BoolValue(len(toArray(arg(a, 0))) == 0), nil
	})
	registerBuiltin("array_first", func(a []Value) (Value, error) {
		arr := toArray(arg(a, 0))
		if len(arr) == 0 {
			return NullValue(), nil
		}
		return arr[0], nil
	})
	registerBuiltin("array_last", func(a []Value) (Value, error) {
		arr := toArray(arg(a, 0))
		if len(arr) == 0 {
			return NullValue(), nil
		}
		return arr[len(arr)-1], nil
	})
	registerBuiltin("array_sum", func(a []Value) (Value, error) {
		var sum float64
		for _, v := range toArray(arg(a, 0)) {
			sum += asFloat(v)
		}
		return FloatValue(sum), nil
	})
	registerBuiltin("array_avg", func(a []Value) (Value, error) {
		arr := toArray(arg(a, 0))
		if len(arr) == 0 {
			return NullValue(), nil
		}
		var sum float64
		for _, v := range arr {
			sum += asFloat(v)
		}
		return FloatValue(sum / float64(len(arr))), nil
	})
	registerBuiltin("array_min", func(a []Value) (Value, error) {
		return minMaxArray(arg(a, 0), false), nil
	})
	registerBuiltin("array_max", func(a []Value) (Value, error) {
		return minMaxArray(arg(a, 0), true), nil
	})
	registerBuiltin("array_distinct", func(a []Value) (Value, error) {
		arr := toArray(arg(a, 0))
		seen := map[string]bool{}
		out := []Value{}
		for _, v := range arr {
			if !seen[v.String()] {
				seen[v.String()] = true
				out = append(out, v)
			}
		}
		return Value{Kind: TypeArray, Extra: out}, nil
	})
	registerBuiltin("array_sort", func(a []Value) (Value, error) {
		arr := append([]Value(nil), toArray(arg(a, 0))...)
		sort.SliceStable(arr, func(i, j int) bool { return compareValues(arr[i], arr[j]) < 0 })
		return Value{Kind: TypeArray, Extra: arr}, nil
	})
	registerBuiltin("array_reverse", func(a []Value) (Value, error) {
		arr := toArray(arg(a, 0))
		out := make([]Value, len(arr))
		for i, v := range arr {
			out[len(arr)-1-i] = v
		}
		return Value{Kind: TypeArray, Extra: out}, nil
	})
	registerBuiltin("array_slice", func(a []Value) (Value, error) {
		arr := toArray(arg(a, 0))
		lo := int(asInt(arg(a, 1))) - 1
		hi := int(asInt(arg(a, 2)))
		if lo < 0 {
			lo = 0
		}
		if hi > len(arr) {
			hi = len(arr)
		}
		if lo > hi {
			lo = hi
		}
		return Value{Kind: TypeArray, Extra: arr[lo:hi]}, nil
	})
	registerBuiltin("array_dims", func(a []Value) (Value, error) {
		return StringValue(fmt.Sprintf("[1:%d]", len(toArray(arg(a, 0))))), nil
	})
	registerBuiltin("array_ndims", func(a []Value) (Value, error) {
		return IntValue(1), nil
	})
	registerBuiltin("array_lower", func(a []Value) (Value, error) { return IntValue(1), nil })
	registerBuiltin("array_upper", func(a []Value) (Value, error) {
		return IntValue(int64(len(toArray(arg(a, 0))))), nil
	})
	registerBuiltin("array_to_string", func(a []Value) (Value, error) {
		parts := make([]string, 0, len(toArray(arg(a, 0))))
		for _, v := range toArray(arg(a, 0)) {
			parts = append(parts, asString(v))
		}
		return StringValue(strings.Join(parts, asString(arg(a, 1)))), nil
	})

	// ---- dict ----
	registerBuiltin("dict_size", func(a []Value) (Value, error) {
		return IntValue(int64(len(toDict(arg(a, 0))))), nil
	})
	registerBuiltin("dict_is_empty", func(a []Value) (Value, error) {
		return BoolValue(len(toDict(arg(a, 0))) == 0), nil
	})
	registerBuiltin("dict_has_key", func(a []Value) (Value, error) {
		_, ok := toDict(arg(a, 0))[asString(arg(a, 1))]
		return BoolValue(ok), nil
	})
	registerBuiltin("dict_get", func(a []Value) (Value, error) {
		v, ok := toDict(arg(a, 0))[asString(arg(a, 1))]
		if !ok {
			return NullValue(), nil
		}
		return v, nil
	})
	registerBuiltin("dict_get_or", func(a []Value) (Value, error) {
		v, ok := toDict(arg(a, 0))[asString(arg(a, 1))]
		if !ok {
			return arg(a, 2), nil
		}
		return v, nil
	})
	registerBuiltin("dict_set", func(a []Value) (Value, error) {
		m := cloneDict(toDict(arg(a, 0)))
		m[asString(arg(a, 1))] = arg(a, 2)
		return Value{Kind: TypeDict, Extra: m}, nil
	})
	registerBuiltin("dict_remove", func(a []Value) (Value, error) {
		m := cloneDict(toDict(arg(a, 0)))
		delete(m, asString(arg(a, 1)))
		return Value{Kind: TypeDict, Extra: m}, nil
	})
	registerBuiltin("dict_keys", func(a []Value) (Value, error) {
		keys := sortedDictKeys(toDict(arg(a, 0)))
		arr := make([]Value, len(keys))
		for i, k := range keys {
			arr[i] = StringValue(k)
		}
		return Value{Kind: TypeArray, Extra: arr}, nil
	})
	registerBuiltin("dict_values", func(a []Value) (Value, error) {
		m := toDict(arg(a, 0))
		arr := make([]Value, 0, len(m))
		for _, k := range sortedDictKeys(m) {
			arr = append(arr, m[k])
		}
		return Value{Kind: TypeArray, Extra: arr}, nil
	})
	registerBuiltin("dict_merge", func(a []Value) (Value, error) {
		m := cloneDict(toDict(arg(a, 0)))
		for k, v := range toDict(arg(a, 1)) {
			m[k] = v
		}
		return Value{Kind: TypeDict, Extra: m}, nil
	})
	registerBuiltin("array_to_json", func(a []Value) (Value, error) {
		return toJSONablePipe(a)
	})
	registerBuiltin("dict_to_json", func(a []Value) (Value, error) {
		b, err := json.Marshal(toJSONable(arg(a, 0)))
		if err != nil {
			return NullValue(), err
		}
		return StringValue(string(b)), nil
	})
	registerBuiltin("json_to_dict", func(a []Value) (Value, error) {
		var m map[string]any
		if err := json.Unmarshal([]byte(asString(arg(a, 0))), &m); err != nil {
			return NullValue(), err
		}
		out := map[string]Value{}
		for k, v := range m {
			out[k] = fromJSONable(v)
		}
		return Value{Kind: TypeDict, Extra: out}, nil
	})
	registerBuiltin("json_to_array", func(a []Value) (Value, error) {
		var list []any
		if err := json.Unmarshal([]byte(asString(arg(a, 0))), &list); err != nil {
			return NullValue(), err
		}
		out := make([]Value, len(list))
		for i, v := range list {
			out[i] = fromJSONable(v)
		}
		return Value{Kind: TypeArray, Extra: out}, nil
	})

	// ---- JSON ----
	registerBuiltin("json_valid", func(a []Value) (Value, error) {
		var v any
		return BoolValue(json.Unmarshal([]byte(asString(arg(a, 0))), &v) == nil), nil
	})
	registerBuiltin("json_length", func(a []Value) (Value, error) {
		v, err := parseJSON(arg(a, 0))
		if err != nil {
			return NullValue(), err
		}
		switch x := v.(type) {
		case []any:
			return IntValue(int64(len(x))), nil
		case map[string]any:
			return IntValue(int64(len(x))), nil
		default:
			return IntValue(0), nil
		}
	})
	registerBuiltin("json_keys", func(a []Value) (Value, error) {
		v, err := parseJSON(arg(a, 0))
		if err != nil {
			return NullValue(), err
		}
		keys := []string{}
		if m, ok := v.(map[string]any); ok {
			keys = sortedAnyKeys(m)
		}
		arr := make([]Value, len(keys))
		for i, k := range keys {
			arr[i] = StringValue(k)
		}
		return Value{Kind: TypeArray, Extra: arr}, nil
	})
	registerBuiltin("json_values", func(a []Value) (Value, error) {
		v, err := parseJSON(arg(a, 0))
		if err != nil {
			return NullValue(), err
		}
		arr := []Value{}
		if m, ok := v.(map[string]any); ok {
			for _, k := range sortedAnyKeys(m) {
				arr = append(arr, fromJSONable(m[k]))
			}
		}
		return Value{Kind: TypeArray, Extra: arr}, nil
	})
	registerBuiltin("json_extract", func(a []Value) (Value, error) {
		return jsonPath(arg(a, 0), asString(arg(a, 1)))
	})
	registerBuiltin("json_value", builtins["json_extract"])
	registerBuiltin("json_get_text", func(a []Value) (Value, error) {
		v, err := jsonPath(arg(a, 0), asString(arg(a, 1)))
		if err != nil {
			return NullValue(), err
		}
		return StringValue(asString(v)), nil
	})
	registerBuiltin("json_get_int", func(a []Value) (Value, error) {
		v, err := jsonPath(arg(a, 0), asString(arg(a, 1)))
		if err != nil {
			return NullValue(), err
		}
		return IntValue(asInt(v)), nil
	})
	registerBuiltin("json_get_float", func(a []Value) (Value, error) {
		v, err := jsonPath(arg(a, 0), asString(arg(a, 1)))
		if err != nil {
			return NullValue(), err
		}
		return FloatValue(asFloat(v)), nil
	})
	registerBuiltin("json_get_bool", func(a []Value) (Value, error) {
		v, err := jsonPath(arg(a, 0), asString(arg(a, 1)))
		if err != nil {
			return NullValue(), err
		}
		return BoolValue(truthy(v)), nil
	})
	registerBuiltin("json_typeof", func(a []Value) (Value, error) {
		v, err := parseJSON(arg(a, 0))
		if err != nil {
			return NullValue(), err
		}
		switch v.(type) {
		case nil:
			return StringValue("null"), nil
		case bool:
			return StringValue("boolean"), nil
		case float64, int64:
			return StringValue("number"), nil
		case string:
			return StringValue("string"), nil
		case []any:
			return StringValue("array"), nil
		default:
			return StringValue("object"), nil
		}
	})
	registerBuiltin("json_pretty", func(a []Value) (Value, error) {
		v, err := parseJSON(arg(a, 0))
		if err != nil {
			return NullValue(), err
		}
		b, err := json.MarshalIndent(v, "", "  ")
		if err != nil {
			return NullValue(), err
		}
		return StringValue(string(b)), nil
	})
	registerBuiltin("json_contains", func(a []Value) (Value, error) {
		v, err := parseJSON(arg(a, 0))
		if err != nil {
			return NullValue(), err
		}
		raw, _ := json.Marshal(v)
		needle := asString(arg(a, 1))
		return BoolValue(strings.Contains(string(raw), strings.Trim(needle, "\""))), nil
	})
	registerBuiltin("json_exists", func(a []Value) (Value, error) {
		v, err := jsonPath(arg(a, 0), asString(arg(a, 1)))
		return BoolValue(err == nil && !v.IsNull()), nil
	})
	registerBuiltin("json_insert", func(a []Value) (Value, error) {
		return jsonSet(arg(a, 0), asString(arg(a, 1)), arg(a, 2))
	})
	registerBuiltin("json_set", func(a []Value) (Value, error) {
		return jsonSet(arg(a, 0), asString(arg(a, 1)), arg(a, 2))
	})
	registerBuiltin("json_remove", func(a []Value) (Value, error) {
		v, err := parseJSON(arg(a, 0))
		if err != nil {
			return NullValue(), err
		}
		setJSONPath(v, asString(arg(a, 1)), nil, true)
		b, _ := json.Marshal(v)
		return StringValue(string(b)), nil
	})
	registerBuiltin("json_new_object", func(a []Value) (Value, error) {
		return StringOf(TypeJSONB, "{}"), nil
	})
	registerBuiltin("json_object_set", func(a []Value) (Value, error) {
		return jsonObjectSet(arg(a, 0), asString(arg(a, 1)), arg(a, 2), false)
	})
	registerBuiltin("json_object_unset", func(a []Value) (Value, error) {
		return jsonObjectSet(arg(a, 0), asString(arg(a, 1)), NullValue(), true)
	})
	registerBuiltin("json_new_array", func(a []Value) (Value, error) {
		return StringOf(TypeJSONB, "[]"), nil
	})
	registerBuiltin("json_array_push", func(a []Value) (Value, error) {
		return jsonArrayMutate(arg(a, 0), arg(a, 1), "push")
	})
	registerBuiltin("json_array_pop", func(a []Value) (Value, error) {
		return jsonArrayMutate(arg(a, 0), NullValue(), "pop")
	})
	registerBuiltin("json_array_shift", func(a []Value) (Value, error) {
		return jsonArrayMutate(arg(a, 0), NullValue(), "shift")
	})
	registerBuiltin("jsonb_extract", builtins["json_extract"])
	registerBuiltin("jsonb_contains", builtins["json_contains"])
	registerBuiltin("jsonb_set", builtins["json_set"])

	registerBuiltin("nss_cipher_generate", func(a []Value) (Value, error) {
		n := cipherDefaultLength
		if len(a) > 0 && !a[0].IsNull() {
			n = int(asInt(a[0]))
		}
		s, err := generateCipher(n)
		if err != nil {
			return NullValue(), err
		}
		return StringValue(s), nil
	})
	registerBuiltin("nss_cipher_evaluate", func(a []Value) (Value, error) {
		return FloatValue(evaluateCipher(asString(arg(a, 0)))), nil
	})
	registerBuiltin("md5", func(a []Value) (Value, error) {
		return md5Value(asString(arg(a, 0))), nil
	})
	registerBuiltin("sha1", func(a []Value) (Value, error) {
		return sha1Value(asString(arg(a, 0))), nil
	})
	registerBuiltin("passwd", func(a []Value) (Value, error) {
		return NullValue(), fmt.Errorf("PASSWD requires database context")
	})

	// ---- temporal ----
	registerBuiltin("current_date", func(a []Value) (Value, error) {
		return Value{Kind: TypeDate, I: time.Now().Unix() / 86400}, nil
	})
	registerBuiltin("current_time", func(a []Value) (Value, error) {
		return Value{Kind: TypeTime, I: time.Now().UnixNano() % (86400 * int64(time.Second)) / 1000}, nil
	})
	registerBuiltin("current_timestamp", func(a []Value) (Value, error) {
		return Value{Kind: TypeTimestamp, I: time.Now().UnixNano() / 1000}, nil
	})
	registerBuiltin("now", builtins["current_timestamp"])
	registerBuiltin("date_part", func(a []Value) (Value, error) {
		field := strings.ToLower(asString(arg(a, 0)))
		v := arg(a, 1)
		t, err := temporalValueToTime(v)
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
	})
	registerBuiltin("extract", builtins["date_part"])

	// ---- UUID / network / range ----
	registerBuiltin("uuid_generate", func(a []Value) (Value, error) {
		b := make([]byte, 16)
		if _, err := rand.Read(b); err != nil {
			return NullValue(), err
		}
		return UUIDValue(b), nil
	})
	registerBuiltin("uuid_parse", func(a []Value) (Value, error) {
		s := strings.ReplaceAll(asString(arg(a, 0)), "-", "")
		b, err := hex.DecodeString(s)
		if err != nil || len(b) != 16 {
			return NullValue(), fmt.Errorf("invalid UUID")
		}
		return UUIDValue(b), nil
	})
	registerBuiltin("uuid_to_string", func(a []Value) (Value, error) {
		b := arg(a, 0).B
		if len(b) != 16 {
			return NullValue(), nil
		}
		s := hex.EncodeToString(b)
		return StringValue(s[0:8] + "-" + s[8:12] + "-" + s[12:16] + "-" + s[16:20] + "-" + s[20:32]), nil
	})
	registerBuiltin("is_ipv4", func(a []Value) (Value, error) {
		return BoolValue(strings.Count(asString(arg(a, 0)), ".") == 3), nil
	})
	registerBuiltin("is_ipv6", func(a []Value) (Value, error) {
		return BoolValue(strings.Contains(asString(arg(a, 0)), ":")), nil
	})
	registerBuiltin("host", func(a []Value) (Value, error) {
		return StringValue(strings.Split(asString(arg(a, 0)), "/")[0]), nil
	})
	registerBuiltin("netmask", func(a []Value) (Value, error) {
		s := asString(arg(a, 0))
		if i := strings.Index(s, "/"); i >= 0 {
			return StringValue(s[i+1:]), nil
		}
		return StringValue("24"), nil
	})
	registerBuiltin("range", func(a []Value) (Value, error) {
		return StringValue(fmt.Sprintf("[%s, %s)", asString(arg(a, 0)), asString(arg(a, 1)))), nil
	})
	registerBuiltin("range_lower", func(a []Value) (Value, error) {
		s := strings.Trim(asString(arg(a, 0)), "[]()")
		return StringValue(strings.Split(s, ",")[0]), nil
	})
	registerBuiltin("range_upper", func(a []Value) (Value, error) {
		s := strings.Trim(asString(arg(a, 0)), "[]()")
		parts := strings.Split(s, ",")
		if len(parts) < 2 {
			return NullValue(), nil
		}
		return StringValue(strings.TrimSpace(parts[1])), nil
	})
	registerBuiltin("range_contains", func(a []Value) (Value, error) {
		v := asFloat(arg(a, 1))
		lo := asFloat(rangeBound(arg(a, 0), 0))
		hi := asFloat(rangeBound(arg(a, 0), 1))
		return BoolValue(v >= lo && v < hi), nil
	})
}

func minInt(a, b int) int {
	if a < b {
		return a
	}
	return b
}

func toArray(v Value) []Value {
	if v.IsNull() {
		return nil
	}
	if a := arrayValues(v); a != nil {
		return a
	}
	s := strings.TrimSpace(v.String())
	if strings.HasPrefix(s, "[") {
		var list []any
		if json.Unmarshal([]byte(s), &list) == nil {
			out := make([]Value, len(list))
			for i, e := range list {
				out[i] = fromJSONable(e)
			}
			return out
		}
	}
	if v.Kind == TypeArray {
		return nil
	}
	return []Value{v}
}

func appendArray(base, item Value) Value {
	out := append([]Value(nil), toArray(base)...)
	return Value{Kind: TypeArray, Extra: append(out, item)}
}

func minMaxArray(v Value, wantMax bool) Value {
	arr := toArray(v)
	if len(arr) == 0 {
		return NullValue()
	}
	best := arr[0]
	for _, e := range arr[1:] {
		if (wantMax && compareValues(e, best) > 0) || (!wantMax && compareValues(e, best) < 0) {
			best = e
		}
	}
	return best
}

func toDict(v Value) map[string]Value {
	if m, ok := v.Extra.(map[string]Value); ok {
		return m
	}
	s := strings.TrimSpace(v.String())
	if strings.HasPrefix(s, "{") {
		var raw map[string]any
		if json.Unmarshal([]byte(s), &raw) == nil {
			out := make(map[string]Value, len(raw))
			for k, e := range raw {
				out[k] = fromJSONable(e)
			}
			return out
		}
	}
	return map[string]Value{}
}

func cloneDict(m map[string]Value) map[string]Value {
	out := make(map[string]Value, len(m))
	for k, v := range m {
		out[k] = v
	}
	return out
}

func sortedDictKeys(m map[string]Value) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

func sortedAnyKeys(m map[string]any) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

func toJSONable(v Value) any {
	if v.IsNull() {
		return nil
	}
	switch v.Kind {
	case TypeBoolean:
		return v.I != 0
	case TypeSmallInt, TypeInteger, TypeBigInt, TypeDate, TypeTime, TypeTimestamp, TypeTimestampTZ:
		return v.I
	case TypeReal, TypeDouble:
		return v.F
	case TypeArray:
		out := []any{}
		for _, e := range toArray(v) {
			out = append(out, toJSONable(e))
		}
		return out
	case TypeDict:
		out := map[string]any{}
		for k, e := range toDict(v) {
			out[k] = toJSONable(e)
		}
		return out
	case TypeJSON, TypeJSONB:
		var x any
		if json.Unmarshal([]byte(v.S), &x) == nil {
			return x
		}
	}
	return v.String()
}

func fromJSONable(v any) Value {
	switch x := v.(type) {
	case nil:
		return NullValue()
	case bool:
		return BoolValue(x)
	case float64:
		return FloatValue(x)
	case string:
		return StringValue(x)
	case []any:
		arr := make([]Value, len(x))
		for i, e := range x {
			arr[i] = fromJSONable(e)
		}
		return Value{Kind: TypeArray, Extra: arr}
	case map[string]any:
		m := map[string]Value{}
		for k, e := range x {
			m[k] = fromJSONable(e)
		}
		return Value{Kind: TypeDict, Extra: m}
	default:
		return StringValue(fmt.Sprint(v))
	}
}

func parseJSON(v Value) (any, error) {
	if v.Kind == TypeArray || v.Kind == TypeDict {
		return toJSONable(v), nil
	}
	var out any
	if err := json.Unmarshal([]byte(asString(v)), &out); err != nil {
		return nil, err
	}
	return out, nil
}

func jsonPath(v Value, path string) (Value, error) {
	root, err := parseJSON(v)
	if err != nil {
		return NullValue(), err
	}
	cur := root
	for _, part := range strings.Split(strings.TrimPrefix(path, "$"), ".") {
		if part == "" {
			continue
		}
		switch x := cur.(type) {
		case map[string]any:
			cur = x[part]
		case []any:
			i, err := strconv.Atoi(part)
			if err != nil || i < 0 || i >= len(x) {
				return NullValue(), nil
			}
			cur = x[i]
		default:
			return NullValue(), nil
		}
	}
	return fromJSONable(cur), nil
}

func jsonSet(v Value, path string, value Value) (Value, error) {
	root, err := parseJSON(v)
	if err != nil {
		return NullValue(), err
	}
	if !setJSONPath(root, path, toJSONable(value), false) {
		return NullValue(), nil
	}
	b, err := json.Marshal(root)
	if err != nil {
		return NullValue(), err
	}
	return StringValue(string(b)), nil
}

func setJSONPath(root any, path string, value any, remove bool) bool {
	parts := []string{}
	for _, p := range strings.Split(strings.TrimPrefix(path, "$"), ".") {
		if p != "" {
			parts = append(parts, p)
		}
	}
	if len(parts) == 0 {
		return false
	}
	cur := root
	for _, p := range parts[:len(parts)-1] {
		switch x := cur.(type) {
		case map[string]any:
			next, ok := x[p]
			if !ok {
				next = map[string]any{}
				x[p] = next
			}
			cur = next
		case []any:
			i, err := strconv.Atoi(p)
			if err != nil || i < 0 || i >= len(x) {
				return false
			}
			cur = x[i]
		default:
			return false
		}
	}
	last := parts[len(parts)-1]
	switch x := cur.(type) {
	case map[string]any:
		if remove {
			delete(x, last)
		} else {
			x[last] = value
		}
		return true
	case []any:
		i, err := strconv.Atoi(last)
		if err != nil || i < 0 || i >= len(x) {
			return false
		}
		if remove {
			x = append(x[:i], x[i+1:]...)
			return true
		}
		x[i] = value
		return true
	}
	return false
}

func rangeBound(v Value, which int) Value {
	s := strings.Trim(asString(v), "[]()")
	parts := strings.Split(s, ",")
	if which >= len(parts) {
		return NullValue()
	}
	return StringValue(strings.TrimSpace(parts[which]))
}

func toJSONablePipe(a []Value) (Value, error) {
	b, err := json.Marshal(toJSONable(arg(a, 0)))
	if err != nil {
		return NullValue(), err
	}
	return StringValue(string(b)), nil
}

// FunctionNames returns the registered scalar/aggregate function names in
// stable order for documentation and web help.
func FunctionNames() []string {
	names := make([]string, 0, len(builtins))
	for name := range builtins {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}

func jsonObjectSet(v Value, key string, val Value, remove bool) (Value, error) {
	root, err := parseJSON(v)
	if err != nil {
		return NullValue(), err
	}
	m, ok := root.(map[string]any)
	if !ok {
		return NullValue(), fmt.Errorf("JSON object expected")
	}
	if remove {
		delete(m, key)
	} else {
		m[key] = toJSONable(val)
	}
	b, err := json.Marshal(m)
	if err != nil {
		return NullValue(), err
	}
	return StringOf(TypeJSONB, string(b)), nil
}

func jsonArrayMutate(v Value, val Value, op string) (Value, error) {
	root, err := parseJSON(v)
	if err != nil {
		return NullValue(), err
	}
	arr, ok := root.([]any)
	if !ok {
		return NullValue(), fmt.Errorf("JSON array expected")
	}
	switch op {
	case "push":
		arr = append(arr, toJSONable(val))
	case "pop":
		if len(arr) > 0 {
			arr = arr[:len(arr)-1]
		}
	case "shift":
		if len(arr) > 0 {
			arr = arr[1:]
		}
	}
	b, err := json.Marshal(arr)
	if err != nil {
		return NullValue(), err
	}
	return StringOf(TypeJSONB, string(b)), nil
}
