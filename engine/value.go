package engine

import (
	"encoding/json"
	"fmt"
	"math"
	"sort"
	"strconv"
	"strings"
)

// Type mirrors nemo::types::TypeID. The numeric values are part of the on-disk
// format and must never be reordered.
type Type uint16

const (
	TypeNull        Type = 0
	TypeBoolean     Type = 1
	TypeSmallInt    Type = 2
	TypeInteger     Type = 3
	TypeBigInt      Type = 4
	TypeReal        Type = 5
	TypeDouble      Type = 6
	TypeNumeric     Type = 7
	TypeChar        Type = 8
	TypeVarChar     Type = 9
	TypeText        Type = 10
	TypeBytea       Type = 11
	TypeDate        Type = 12
	TypeTime        Type = 13
	TypeTimestamp   Type = 14
	TypeTimestampTZ Type = 15
	TypeInterval    Type = 16
	TypeUUID        Type = 17
	TypeJSON        Type = 18
	TypeJSONB       Type = 19
	TypeDict        Type = 20
	TypeArray       Type = 21
	TypeEnum        Type = 22
	TypeBit         Type = 23
	TypeVarBit      Type = 24
	TypeInet        Type = 25
	TypeCidr        Type = 26
	TypeMacAddr     Type = 27
	TypeRange       Type = 28
	TypeInvalid     Type = 29

	// Backwards-compatible aliases used by the database/sql driver.
	TypeInt    = TypeBigInt
	TypeFloat  = TypeDouble
	TypeString = TypeText
	TypeBool   = TypeBoolean
	TypeBytes  = TypeBytea
)

// Name returns the C++ TypeInfo name for the type.
func (t Type) Name() string {
	switch t {
	case TypeNull:
		return "NULL"
	case TypeBoolean:
		return "BOOLEAN"
	case TypeSmallInt:
		return "SMALLINT"
	case TypeInteger:
		return "INTEGER"
	case TypeBigInt:
		return "BIGINT"
	case TypeReal:
		return "REAL"
	case TypeDouble:
		return "DOUBLE"
	case TypeNumeric:
		return "NUMERIC"
	case TypeChar:
		return "CHAR"
	case TypeVarChar:
		return "VARCHAR"
	case TypeText:
		return "TEXT"
	case TypeBytea:
		return "BYTEA"
	case TypeDate:
		return "DATE"
	case TypeTime:
		return "TIME"
	case TypeTimestamp:
		return "TIMESTAMP"
	case TypeTimestampTZ:
		return "TIMESTAMPTZ"
	case TypeInterval:
		return "INTERVAL"
	case TypeUUID:
		return "UUID"
	case TypeJSON:
		return "JSON"
	case TypeJSONB:
		return "JSONB"
	case TypeDict:
		return "DICT"
	case TypeArray:
		return "ARRAY"
	case TypeEnum:
		return "ENUM"
	case TypeBit:
		return "BIT"
	case TypeVarBit:
		return "VARBIT"
	case TypeInet:
		return "INET"
	case TypeCidr:
		return "CIDR"
	case TypeMacAddr:
		return "MACADDR"
	case TypeRange:
		return "RANGE"
	default:
		return "INVALID"
	}
}

func (t Type) String() string { return t.Name() }

// IsVariableLength mirrors TypeInfo::is_variable_length and drives TupleLayout.
func (t Type) IsVariableLength() bool {
	switch t {
	case TypeNumeric, TypeChar, TypeVarChar, TypeText, TypeBytea,
		TypeJSON, TypeJSONB, TypeDict, TypeArray, TypeEnum,
		TypeBit, TypeVarBit, TypeInet, TypeCidr, TypeMacAddr, TypeRange:
		return true
	default:
		return false
	}
}

// FixedSize mirrors TypeInfo::fixed_size.
func (t Type) FixedSize() int {
	switch t {
	case TypeBoolean:
		return 1
	case TypeSmallInt:
		return 2
	case TypeInteger, TypeReal, TypeDate:
		return 4
	case TypeBigInt, TypeDouble, TypeTime, TypeTimestamp, TypeTimestampTZ:
		return 8
	case TypeInterval:
		return 16
	case TypeUUID:
		return 16
	default:
		return 0
	}
}

// ParseType maps both SQL spellings and C++ TypeInfo names to a TypeID.
func ParseType(s string) (Type, error) {
	name := strings.ToUpper(strings.TrimSpace(s))
	if i := strings.IndexAny(name, "( "); i >= 0 {
		name = name[:i]
	}
	switch name {
	case "NULL":
		return TypeNull, nil
	case "BOOL", "BOOLEAN":
		return TypeBoolean, nil
	case "TINYINT", "INT2", "SMALLINT":
		return TypeSmallInt, nil
	case "INT", "INT4", "INTEGER":
		return TypeInteger, nil
	case "BIGINT", "INT8", "SERIAL", "BIGSERIAL":
		return TypeBigInt, nil
	case "REAL", "FLOAT4":
		return TypeReal, nil
	case "DOUBLE", "FLOAT8", "FLOAT":
		return TypeDouble, nil
	case "NUMERIC", "DECIMAL":
		return TypeNumeric, nil
	case "CHAR", "BPCHAR":
		return TypeChar, nil
	case "VARCHAR", "STRING":
		return TypeVarChar, nil
	case "TEXT":
		return TypeText, nil
	case "BYTEA", "BLOB", "BINARY", "BYTES":
		return TypeBytea, nil
	case "DATE":
		return TypeDate, nil
	case "TIME":
		return TypeTime, nil
	case "TIMESTAMP":
		return TypeTimestamp, nil
	case "TIMESTAMPTZ":
		return TypeTimestampTZ, nil
	case "INTERVAL":
		return TypeInterval, nil
	case "UUID":
		return TypeUUID, nil
	case "JSON":
		return TypeJSON, nil
	case "JSONB":
		return TypeJSONB, nil
	case "DICT":
		return TypeDict, nil
	case "ARRAY":
		return TypeArray, nil
	case "ENUM":
		return TypeEnum, nil
	case "BIT":
		return TypeBit, nil
	case "VARBIT":
		return TypeVarBit, nil
	case "INET":
		return TypeInet, nil
	case "CIDR":
		return TypeCidr, nil
	case "MACADDR":
		return TypeMacAddr, nil
	case "RANGE":
		return TypeRange, nil
	default:
		return TypeInvalid, fmt.Errorf("unsupported type %q", s)
	}
}

// IntervalValue mirrors nemo::types::Interval.
type IntervalValue struct {
	Months       int32
	Days         int32
	Microseconds int64
}

// EnumValue mirrors the Enum payload stored by TypeSerializer.
type EnumValue struct {
	ID    uint32
	Label string
}

// Value is a tagged value. The scalar fields are stored inline to avoid
// interface boxing on the hot path; composite values use Extra.
type Value struct {
	Kind  Type    `json:"kind"`
	I     int64   `json:"i,omitempty"`
	F     float64 `json:"f,omitempty"`
	S     string  `json:"s,omitempty"`
	B     []byte  `json:"b,omitempty"`
	Scale uint8   `json:"scale,omitempty"`
	Extra any     `json:"extra,omitempty"`
}

func NullValue() Value                { return Value{Kind: TypeNull} }
func TypedNull(t Type) Value          { return Value{Kind: t, Extra: nullMarker{}} }
func IntValue(v int64) Value          { return Value{Kind: TypeBigInt, I: v} }
func Int32Value(v int32) Value        { return Value{Kind: TypeInteger, I: int64(v)} }
func FloatValue(v float64) Value      { return Value{Kind: TypeDouble, F: v} }
func RealValue(v float32) Value       { return Value{Kind: TypeReal, F: float64(v)} }
func StringValue(v string) Value      { return Value{Kind: TypeText, S: v} }
func StringOf(t Type, v string) Value { return Value{Kind: t, S: v} }
func BoolValue(v bool) Value {
	if v {
		return Value{Kind: TypeBoolean, I: 1}
	}
	return Value{Kind: TypeBoolean}
}
func BytesValue(v []byte) Value {
	return Value{Kind: TypeBytea, B: append([]byte(nil), v...)}
}
func UUIDValue(v []byte) Value {
	b := make([]byte, 16)
	copy(b, v)
	return Value{Kind: TypeUUID, B: b}
}

type nullMarker struct{}

// IsNull reports both untyped and typed NULLs.
func (v Value) IsNull() bool {
	return v.Kind == TypeNull || (v.Kind != TypeInvalid && isNullMarker(v.Extra))
}

func isNullMarker(x any) bool {
	_, ok := x.(nullMarker)
	return ok
}

func (v Value) String() string {
	if v.IsNull() {
		return "NULL"
	}
	switch v.Kind {
	case TypeBoolean:
		if v.I != 0 {
			return "true"
		}
		return "false"
	case TypeSmallInt, TypeInteger, TypeBigInt, TypeDate, TypeTime,
		TypeTimestamp, TypeTimestampTZ:
		return strconv.FormatInt(v.I, 10)
	case TypeReal:
		return strconv.FormatFloat(v.F, 'g', -1, 32)
	case TypeDouble:
		return strconv.FormatFloat(v.F, 'g', -1, 64)
	case TypeNumeric:
		return formatDecimal(v.I, v.Scale)
	case TypeText, TypeVarChar, TypeChar, TypeJSON, TypeJSONB, TypeBit,
		TypeVarBit, TypeInet, TypeCidr, TypeMacAddr, TypeRange:
		return v.S
	case TypeBytea, TypeUUID:
		return hexEncode(v.B)
	case TypeInterval:
		if iv, ok := v.Extra.(IntervalValue); ok {
			return fmt.Sprintf("%d months %d days %d us", iv.Months, iv.Days, iv.Microseconds)
		}
	case TypeArray:
		if a, ok := v.Extra.([]Value); ok {
			var b strings.Builder
			b.WriteByte('[')
			for i, e := range a {
				if i > 0 {
					b.WriteByte(',')
				}
				b.WriteString(e.String())
			}
			b.WriteByte(']')
			return b.String()
		}
	case TypeDict:
		if m, ok := v.Extra.(map[string]Value); ok {
			keys := make([]string, 0, len(m))
			for k := range m {
				keys = append(keys, k)
			}
			sort.Strings(keys)
			b, _ := json.Marshal(m)
			_ = keys
			return string(b)
		}
	case TypeEnum:
		if e, ok := v.Extra.(EnumValue); ok {
			return fmt.Sprintf("%d:%s", e.ID, e.Label)
		}
	}
	return "UNKNOWN"
}

func formatDecimal(coefficient int64, scale uint8) string {
	if scale == 0 {
		return strconv.FormatInt(coefficient, 10)
	}
	neg := coefficient < 0
	u := coefficient
	if neg {
		u = -u
	}
	s := strconv.FormatUint(uint64(u), 10)
	for len(s) <= int(scale) {
		s = "0" + s
	}
	s = s[:len(s)-int(scale)] + "." + s[len(s)-int(scale):]
	if neg {
		s = "-" + s
	}
	return s
}

func hexEncode(b []byte) string {
	const digits = "0123456789abcdef"
	out := make([]byte, len(b)*2)
	for i, c := range b {
		out[i*2] = digits[c>>4]
		out[i*2+1] = digits[c&0x0f]
	}
	return string(out)
}

func hexDecode(s string) ([]byte, error) {
	if len(s)%2 != 0 {
		return nil, fmt.Errorf("odd hex string")
	}
	out := make([]byte, len(s)/2)
	for i := 0; i < len(out); i++ {
		var v byte
		for j := 0; j < 2; j++ {
			c := s[i*2+j]
			switch {
			case c >= '0' && c <= '9':
				v = v<<4 | (c - '0')
			case c >= 'a' && c <= 'f':
				v = v<<4 | (c - 'a' + 10)
			case c >= 'A' && c <= 'F':
				v = v<<4 | (c - 'A' + 10)
			default:
				return nil, fmt.Errorf("invalid hex character")
			}
		}
		out[i] = v
	}
	return out, nil
}

// ValueFromAny converts a driver value into an engine value.
func ValueFromAny(x any) (Value, error) {
	switch t := x.(type) {
	case nil:
		return NullValue(), nil
	case bool:
		return BoolValue(t), nil
	case int:
		return IntValue(int64(t)), nil
	case int8:
		return IntValue(int64(t)), nil
	case int16:
		return Int32Value(int32(t)), nil
	case int32:
		return Int32Value(t), nil
	case int64:
		return IntValue(t), nil
	case uint:
		return IntValue(int64(t)), nil
	case uint8:
		return Int32Value(int32(t)), nil
	case uint16:
		return Int32Value(int32(t)), nil
	case uint32:
		return IntValue(int64(t)), nil
	case uint64:
		if t > math.MaxInt64 {
			return NullValue(), fmt.Errorf("uint64 value %d overflows int64", t)
		}
		return IntValue(int64(t)), nil
	case float32:
		return RealValue(t), nil
	case float64:
		return FloatValue(t), nil
	case string:
		return StringValue(t), nil
	case []byte:
		return BytesValue(t), nil
	default:
		return NullValue(), fmt.Errorf("unsupported driver value type %T", x)
	}
}

// ParseLiteral parses a SQL literal into a Value.
func ParseLiteral(s string) Value {
	s = strings.TrimSpace(s)
	if s == "" || strings.EqualFold(s, "NULL") {
		return NullValue()
	}
	if len(s) >= 2 && (s[0] == '\'' || s[0] == '"') && s[len(s)-1] == s[0] {
		inner := s[1 : len(s)-1]
		inner = strings.ReplaceAll(inner, string(s[0])+string(s[0]), string(s[0]))
		return StringValue(inner)
	}
	if strings.EqualFold(s, "true") {
		return BoolValue(true)
	}
	if strings.EqualFold(s, "false") {
		return BoolValue(false)
	}
	if i, err := strconv.ParseInt(s, 10, 64); err == nil {
		return IntValue(i)
	}
	if f, err := strconv.ParseFloat(s, 64); err == nil {
		return FloatValue(f)
	}
	return StringValue(s)
}

// CastTo coerce a value to the column's declared type, mirroring TypeCast.
func (v Value) CastTo(t Type) (Value, error) {
	if v.IsNull() {
		return TypedNull(t), nil
	}
	if v.Kind == t {
		return v, nil
	}
	switch t {
	case TypeBoolean:
		if v.Kind == TypeText {
			b, err := strconv.ParseBool(v.S)
			if err == nil {
				return BoolValue(b), nil
			}
		}
		return BoolValue(v.I != 0 || v.F != 0), nil
	case TypeSmallInt, TypeInteger, TypeBigInt, TypeDate, TypeTime,
		TypeTimestamp, TypeTimestampTZ:
		switch v.Kind {
		case TypeBoolean, TypeSmallInt, TypeInteger, TypeBigInt, TypeDate,
			TypeTime, TypeTimestamp, TypeTimestampTZ:
			return Value{Kind: t, I: v.I}, nil
		case TypeReal, TypeDouble:
			return Value{Kind: t, I: int64(v.F)}, nil
		case TypeText, TypeVarChar, TypeChar:
			i, err := strconv.ParseInt(v.S, 10, 64)
			if err != nil {
				return NullValue(), err
			}
			return Value{Kind: t, I: i}, nil
		}
	case TypeReal, TypeDouble:
		switch v.Kind {
		case TypeBoolean, TypeSmallInt, TypeInteger, TypeBigInt:
			return Value{Kind: t, F: float64(v.I)}, nil
		case TypeReal, TypeDouble:
			return Value{Kind: t, F: v.F}, nil
		case TypeText, TypeVarChar, TypeChar:
			f, err := strconv.ParseFloat(v.S, 64)
			if err != nil {
				return NullValue(), err
			}
			return Value{Kind: t, F: f}, nil
		}
	case TypeNumeric:
		switch v.Kind {
		case TypeSmallInt, TypeInteger, TypeBigInt:
			return Value{Kind: t, I: v.I}, nil
		case TypeReal, TypeDouble:
			return Value{Kind: t, I: int64(v.F * 100), Scale: 2}, nil
		case TypeText, TypeVarChar, TypeChar:
			var c int64
			var scale uint8
			if _, err := fmt.Sscanf(v.S, "%d.%d", &c, &scale); err == nil {
				return Value{Kind: t, I: c, Scale: scale}, nil
			}
			if i, err := strconv.ParseInt(v.S, 10, 64); err == nil {
				return Value{Kind: t, I: i}, nil
			}
		}
	case TypeChar, TypeVarChar, TypeText:
		return StringOf(t, v.String()), nil
	case TypeBytea:
		if v.Kind == TypeText || v.Kind == TypeVarChar || v.Kind == TypeChar {
			if b, err := hexDecode(v.S); err == nil {
				return BytesValue(b), nil
			}
			return BytesValue([]byte(v.S)), nil
		}
		return BytesValue(append([]byte(nil), v.B...)), nil
	case TypeUUID:
		if v.Kind == TypeText || v.Kind == TypeVarChar || v.Kind == TypeChar {
			s := strings.ReplaceAll(v.S, "-", "")
			if b, err := hexDecode(s); err == nil && len(b) == 16 {
				return UUIDValue(b), nil
			}
		}
		if len(v.B) == 16 {
			return UUIDValue(v.B), nil
		}
	case TypeJSONB:
		return StringOf(t, v.String()), nil
	}
	return v, nil
}

func equalValues(a, b Value) bool {
	if a.IsNull() || b.IsNull() {
		return a.IsNull() && b.IsNull()
	}
	if a.Kind != b.Kind {
		if isNumericKind(a.Kind) && isNumericKind(b.Kind) {
			return numericFloat(a) == numericFloat(b)
		}
		return false
	}
	switch a.Kind {
	case TypeBoolean, TypeSmallInt, TypeInteger, TypeBigInt, TypeDate,
		TypeTime, TypeTimestamp, TypeTimestampTZ:
		return a.I == b.I
	case TypeReal, TypeDouble:
		return a.F == b.F
	case TypeBytea, TypeUUID:
		return string(a.B) == string(b.B)
	case TypeText, TypeVarChar, TypeChar, TypeJSON, TypeJSONB, TypeBit,
		TypeVarBit, TypeInet, TypeCidr, TypeMacAddr, TypeRange:
		return a.S == b.S
	default:
		return a.String() == b.String()
	}
}

func isNumericKind(t Type) bool {
	switch t {
	case TypeSmallInt, TypeInteger, TypeBigInt, TypeReal, TypeDouble, TypeNumeric,
		TypeBoolean, TypeDate, TypeTime, TypeTimestamp, TypeTimestampTZ:
		return true
	}
	return false
}

func numericFloat(v Value) float64 {
	switch v.Kind {
	case TypeReal, TypeDouble:
		return v.F
	case TypeNumeric:
		f, _ := strconv.ParseFloat(v.String(), 64)
		return f
	default:
		return float64(v.I)
	}
}

func compareValues(a, b Value) int {
	if a.IsNull() && b.IsNull() {
		return 0
	}
	if a.IsNull() {
		return -1
	}
	if b.IsNull() {
		return 1
	}
	if isNumericKind(a.Kind) && isNumericKind(b.Kind) {
		x, y := numericFloat(a), numericFloat(b)
		if x < y {
			return -1
		}
		if x > y {
			return 1
		}
		return 0
	}
	sx, sy := a.String(), b.String()
	if sx < sy {
		return -1
	}
	if sx > sy {
		return 1
	}
	return 0
}

func cloneValue(v Value) Value {
	if v.B != nil {
		v.B = append([]byte(nil), v.B...)
	}
	if v.Extra != nil {
		switch x := v.Extra.(type) {
		case []Value:
			v.Extra = cloneRow(x)
		case map[string]Value:
			m := make(map[string]Value, len(x))
			for k, e := range x {
				m[k] = cloneValue(e)
			}
			v.Extra = m
		}
	}
	return v
}

func cloneRow(r Row) Row {
	out := make(Row, len(r))
	for i, v := range r {
		out[i] = cloneValue(v)
	}
	return out
}
