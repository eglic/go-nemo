// SPDX-License-Identifier: MIT

package engine

import (
	"fmt"
	"math"
	"math/big"
	"strconv"
	"strings"
	"time"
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
	TypePoint       Type = 30

	// Backwards-compatible aliases used by the database/sql driver.
	TypeInt    = TypeBigInt
	TypeFloat  = TypeDouble
	TypeString = TypeText
	TypeBool   = TypeBoolean
	TypeBytes  = TypeBytea
)

// Name returns the legacy TypeInfo name for the type.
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
	case TypePoint:
		return "POINT"
	default:
		return "INVALID"
	}
}

func (t Type) String() string { return t.Name() }

// IsVariableLength mirrors TypeInfo::is_variable_length and drives TupleLayout.
func (t Type) IsVariableLength() bool {
	switch t {
	case TypeNumeric, TypeChar, TypeVarChar, TypeText, TypeBytea,
		TypeJSONB, TypeDict, TypeArray, TypeEnum,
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

// ParseType maps both SQL spellings and legacy TypeInfo names to a TypeID.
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
	case "BIGINT", "INT8", "LONG", "SERIAL", "BIGSERIAL":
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
	case "TIMESTAMP", "DTIMESTAMP":
		return TypeTimestamp, nil
	case "TIMESTAMPTZ":
		return TypeTimestampTZ, nil
	case "INTERVAL":
		return TypeInterval, nil
	case "UUID":
		return TypeUUID, nil
	case "JSON":
		return TypeJSONB, nil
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
	case "POINT":
		return TypePoint, nil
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

// PointValue is a 1D, 2D or 3D point. Dim is 1, 2 or 3; unused coordinates
// are zero. Coordinates are stored at full float64 precision; display
// precision is controlled separately by @@POINT_PRECISION.
type EnumDef struct {
	Name       string
	Values     []string
	Comments   []string
	IDs        []uint32
	NextCaseID uint32
	CaseMode   string // "", "UPPER", "LOWER"
	Comment    string
}

// IndexByLabel finds a case by label ignoring case, regardless of CaseMode.
// DDL statements use this to refer to a defined label.
func (e *EnumDef) IndexByLabel(label string) int {
	for i, v := range e.Values {
		if strings.EqualFold(v, label) {
			return i
		}
	}
	return -1
}

// LabelByID resolves a stable case id to its definition label.
func (e *EnumDef) LabelByID(id uint32) (string, bool) {
	for i, cid := range e.IDs {
		if cid == id {
			return e.Values[i], true
		}
	}
	return "", false
}

// IDByIndex returns the stable case id at a definition-order index.
func (e *EnumDef) IDByIndex(i int) uint32 {
	if i < 0 || i >= len(e.IDs) {
		return 0
	}
	return e.IDs[i]
}

// AddCase appends a case and allocates its stable id.
func (e *EnumDef) AddCase(label, comment string) uint32 {
	id := e.NextCaseID
	if id == 0 {
		id = 1
	}
	e.NextCaseID = id + 1
	e.Values = append(e.Values, label)
	e.Comments = append(e.Comments, comment)
	e.IDs = append(e.IDs, id)
	return id
}

// Lookup resolves a label against the enum. Labels are case-insensitive by
// default; UPPER/LOWER additionally require the input to be all upper/all lower.
func (e *EnumDef) Lookup(label string) (uint32, string, bool) {
	switch e.CaseMode {
	case "UPPER":
		if label != strings.ToUpper(label) {
			return 0, "", false
		}
	case "LOWER":
		if label != strings.ToLower(label) {
			return 0, "", false
		}
	}
	for i, v := range e.Values {
		if strings.EqualFold(v, label) {
			return e.IDs[i], v, true
		}
	}
	return 0, "", false
}

type PointValue struct {
	Dim uint8
	X   float64
	Y   float64
	Z   float64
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

func PointOf(dim uint8, x, y, z float64) Value {
	if dim < 1 {
		dim = 1
	}
	if dim > 3 {
		dim = 3
	}
	return Value{Kind: TypePoint, Extra: PointValue{Dim: dim, X: x, Y: y, Z: z}}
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
	case TypeJSONB:
		if n, ok := jsonbNode(v); ok {
			return jsonNodeText(n)
		}
		return v.S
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
	case TypeText, TypeVarChar, TypeChar, TypeBit,
		TypeVarBit, TypeInet, TypeCidr, TypeMacAddr, TypeRange:
		return v.S
	case TypeBytea, TypeUUID:
		return hexEncode(v.B)
	case TypePoint:
		p, _ := v.Extra.(PointValue)
		return formatPoint(p, -1)
	}
	if text, ok := extraString(v.Extra); ok {
		return text
	}
	return "UNKNOWN"
}

// extraString is the single place that knows how composite payloads stored in
// Value.Extra render as text. Keeping one type switch avoids the kinds of
// drift that appear when String, clone and serialization each re-dispatch.
func extraString(extra any) (string, bool) {
	switch x := extra.(type) {
	case IntervalValue:
		return fmt.Sprintf("%d months %d days %d us", x.Months, x.Days, x.Microseconds), true
	case []Value:
		var b strings.Builder
		b.WriteByte('[')
		for i, e := range x {
			if i > 0 {
				b.WriteByte(',')
			}
			b.WriteString(e.String())
		}
		b.WriteByte(']')
		return b.String(), true
	case map[string]Value:
		if n, err := valueToNode(Value{Kind: TypeDict, Extra: x}); err == nil {
			return jsonNodeText(n), true
		}
		return "", false
	case EnumValue:
		return x.Label, true
	default:
		return "", false
	}
}

// DisplayString renders a value for a human-facing result set. It is kept
// separate from String so @@POINT_PRECISION and @@DECIMAL_PRECISION can never
// change storage, index keys or internal comparisons.
func (d *DB) DisplayString(v Value) string {
	if v.IsNull() {
		return "NULL"
	}
	switch v.Kind {
	case TypePoint:
		p, _ := v.Extra.(PointValue)
		return formatPoint(p, int(d.pointPrecision.Load()))
	case TypeNumeric:
		return formatDecimalAt(v.I, v.Scale, int(d.decimalPrecision.Load()))
	default:
		return v.String()
	}
}

func formatPoint(p PointValue, precision int) string {
	coords := []float64{p.X}
	if p.Dim >= 2 {
		coords = append(coords, p.Y)
	}
	if p.Dim >= 3 {
		coords = append(coords, p.Z)
	}
	parts := make([]string, len(coords))
	for i, c := range coords {
		if precision < 0 {
			parts[i] = strconv.FormatFloat(c, 'g', -1, 64)
		} else {
			parts[i] = strconv.FormatFloat(c, 'f', precision, 64)
		}
	}
	return "POINT(" + strings.Join(parts, ", ") + ")"
}

func formatDecimalAt(coefficient int64, scale uint8, precision int) string {
	if precision < 0 || int(scale) <= precision {
		return formatDecimal(coefficient, scale)
	}
	drop := int(scale) - precision
	div := int64(1)
	for i := 0; i < drop; i++ {
		div *= 10
	}
	q := coefficient / div
	r := coefficient % div
	if r < 0 {
		r = -r
	}
	if r*2 >= div {
		if coefficient < 0 {
			q--
		} else {
			q++
		}
	}
	return formatDecimal(q, uint8(precision))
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
	case time.Time:
		return IntValue(t.UnixMicro()), nil
	case PointValue:
		return PointOf(t.Dim, t.X, t.Y, t.Z), nil
	default:
		return NullValue(), fmt.Errorf("unsupported driver value type %T", x)
	}
}

// isIntegerKind reports types stored in the inline I field as exact integers.
func isIntegerKind(t Type) bool {
	switch t {
	case TypeBoolean, TypeSmallInt, TypeInteger, TypeBigInt, TypeDate,
		TypeTime, TypeTimestamp, TypeTimestampTZ:
		return true
	}
	return false
}

func pow10Big(scale uint8) *big.Int {
	return new(big.Int).Exp(big.NewInt(10), big.NewInt(int64(scale)), nil)
}

// parseDecimalValue converts a decimal string into the scaled integer form
// used by TypeNumeric. The scale is the number of fractional digits.
func parseDecimalValue(s string) (Value, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return NullValue(), fmt.Errorf("empty numeric literal")
	}
	neg := false
	if s[0] == '+' || s[0] == '-' {
		neg = s[0] == '-'
		s = s[1:]
	}
	if s == "" {
		return NullValue(), fmt.Errorf("invalid numeric literal")
	}
	scale := 0
	digits := s
	if dot := strings.IndexByte(s, '.'); dot >= 0 {
		digits = s[:dot] + s[dot+1:]
		scale = len(s) - dot - 1
	}
	if digits == "" || scale > 18 {
		return NullValue(), fmt.Errorf("invalid numeric literal")
	}
	coef, err := strconv.ParseInt(digits, 10, 64)
	if err != nil {
		f, ferr := strconv.ParseFloat(s, 64)
		if ferr != nil {
			return NullValue(), ferr
		}
		return Value{Kind: TypeNumeric, I: int64(math.Round(f * 100)), Scale: 2}, nil
	}
	if neg {
		coef = -coef
	}
	return Value{Kind: TypeNumeric, I: coef, Scale: uint8(scale)}, nil
}

func numericRat(v Value) *big.Rat {
	switch v.Kind {
	case TypeNumeric:
		return new(big.Rat).SetFrac(big.NewInt(v.I), pow10Big(v.Scale))
	case TypeReal, TypeDouble:
		if r := new(big.Rat).SetFloat64(v.F); r != nil {
			return r
		}
	}
	if isIntegerKind(v.Kind) {
		return new(big.Rat).SetInt64(v.I)
	}
	return nil
}

func asNumericValue(v Value) (Value, error) {
	switch v.Kind {
	case TypeNumeric:
		return v, nil
	case TypeReal, TypeDouble:
		return parseDecimalValue(strconv.FormatFloat(v.F, 'f', -1, 64))
	case TypeText, TypeVarChar, TypeChar:
		return parseDecimalValue(v.S)
	}
	if isIntegerKind(v.Kind) {
		return Value{Kind: TypeNumeric, I: v.I}, nil
	}
	return NullValue(), fmt.Errorf("value %s is not numeric", v.Kind)
}

func scaleCoefficient(v Value, scale uint8) *big.Int {
	z := big.NewInt(v.I)
	if scale > v.Scale {
		z.Mul(z, pow10Big(scale-v.Scale))
	}
	return z
}

func numericFromBig(z *big.Int, scale uint8) (Value, error) {
	if !z.IsInt64() {
		return NullValue(), fmt.Errorf("numeric overflow")
	}
	return Value{Kind: TypeNumeric, I: z.Int64(), Scale: scale}, nil
}

func numericArithmetic(op string, l, r Value) (Value, error) {
	a, err := asNumericValue(l)
	if err != nil {
		return NullValue(), err
	}
	b, err := asNumericValue(r)
	if err != nil {
		return NullValue(), err
	}
	switch op {
	case "+", "-":
		scale := a.Scale
		if b.Scale > scale {
			scale = b.Scale
		}
		ai, bi := scaleCoefficient(a, scale), scaleCoefficient(b, scale)
		z := new(big.Int)
		if op == "+" {
			z.Add(ai, bi)
		} else {
			z.Sub(ai, bi)
		}
		return numericFromBig(z, scale)
	case "*":
		scale := uint16(a.Scale) + uint16(b.Scale)
		if scale > 255 {
			return NullValue(), fmt.Errorf("numeric scale overflow")
		}
		z := new(big.Int).Mul(big.NewInt(a.I), big.NewInt(b.I))
		return numericFromBig(z, uint8(scale))
	case "/":
		ar, br := numericRat(a), numericRat(b)
		if ar == nil || br == nil || br.Sign() == 0 {
			return NullValue(), nil
		}
		q := new(big.Rat).Quo(ar, br)
		scale := a.Scale
		if b.Scale > scale {
			scale = b.Scale
		}
		scale += 4
		if scale > 12 {
			scale = 12
		}
		num := new(big.Int).Mul(q.Num(), pow10Big(scale))
		num.Quo(num, q.Denom())
		return numericFromBig(num, scale)
	}
	return NullValue(), fmt.Errorf("unsupported numeric operator %q", op)
}

// CastTo coerce a value to the column's declared type, mirroring TypeCast.
func (v Value) CastTo(t Type) (Value, error) { return v.castTo(t, false) }

// CastExplicit is the CAST(... AS type) path: it allows JSONB -> TEXT while
// implicit column coercion rejects storing JSONB in text columns.
func (v Value) CastExplicit(t Type) (Value, error) { return v.castTo(t, true) }

func (v Value) castTo(t Type, explicit bool) (Value, error) {
	return v.castToInLocation(t, explicit, defaultTimezoneLocation())
}

func (v Value) castToInLocation(t Type, explicit bool, loc *time.Location) (Value, error) {
	if loc == nil {
		loc = defaultTimezoneLocation()
	}
	if v.IsNull() {
		return TypedNull(t), nil
	}
	if v.Kind == t {
		return v, nil
	}
	if t == TypeJSONB && explicit {
		node, err := parseJSONDocument([]byte(v.String()))
		if err != nil {
			return Value{}, err
		}
		return JSONBValue(node), nil
	}
	if v.Kind == TypeJSONB && t != TypeJSONB {
		if !explicit {
			return Value{}, fmt.Errorf("cannot store JSONB in %s; use CAST(... AS TEXT) for text", t.Name())
		}
		if t == TypeText || t == TypeVarChar || t == TypeChar {
			return StringOf(t, v.String()), nil
		}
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
			if v.Kind == TypeDate && (t == TypeTimestamp || t == TypeTimestampTZ) {
				return Value{Kind: t, I: dateTimeFromDays(v.I, loc).UnixMicro()}, nil
			}
			if (v.Kind == TypeTimestamp || v.Kind == TypeTimestampTZ) && t == TypeDate {
				tm := time.Unix(0, v.I*int64(time.Microsecond)).In(loc)
				return Value{Kind: t, I: dateDayFromTime(tm, loc)}, nil
			}
			if (v.Kind == TypeTimestamp || v.Kind == TypeTimestampTZ) && t == TypeTime {
				tm := time.Unix(0, v.I*int64(time.Microsecond)).In(loc)
				return Value{Kind: t, I: timeOfDayMicros(tm)}, nil
			}
			return Value{Kind: t, I: v.I}, nil
		case TypeReal, TypeDouble:
			return Value{Kind: t, I: int64(v.F)}, nil
		case TypeNumeric:
			return Value{Kind: t, I: int64(numericFloat(v))}, nil
		case TypeText, TypeVarChar, TypeChar:
			if i, err := strconv.ParseInt(v.S, 10, 64); err == nil {
				return Value{Kind: t, I: i}, nil
			}
			if tm, err := parseISOTimeInLocation(v.S, loc); err == nil {
				switch t {
				case TypeDate:
					return Value{Kind: t, I: dateDayFromTime(tm, loc)}, nil
				case TypeTime:
					return Value{Kind: t, I: timeOfDayMicros(tm.In(loc))}, nil
				default:
					return Value{Kind: t, I: tm.UnixMicro()}, nil
				}
			}
			return NullValue(), fmt.Errorf("invalid value %q for type %s", v.S, t.String())
		}
	case TypeReal, TypeDouble:
		switch v.Kind {
		case TypeBoolean, TypeSmallInt, TypeInteger, TypeBigInt:
			return Value{Kind: t, F: float64(v.I)}, nil
		case TypeReal, TypeDouble:
			return Value{Kind: t, F: v.F}, nil
		case TypeNumeric:
			return Value{Kind: t, F: numericFloat(v)}, nil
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
			return parseDecimalValue(strconv.FormatFloat(v.F, 'f', -1, 64))
		case TypeText, TypeVarChar, TypeChar:
			return parseDecimalValue(v.S)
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
	case TypePoint:
		if v.Kind == TypePoint {
			return v, nil
		}
		return NullValue(), fmt.Errorf("cannot cast %s to POINT", v.Kind)
	}
	return v, nil
}

func equalValues(a, b Value) bool {
	if a.IsNull() || b.IsNull() {
		return false
	}
	if isNumericKind(a.Kind) && isNumericKind(b.Kind) {
		ar, br := numericRat(a), numericRat(b)
		if ar != nil && br != nil {
			return ar.Cmp(br) == 0
		}
		return numericFloat(a) == numericFloat(b)
	}
	if a.Kind == TypeJSONB && b.Kind == TypeJSONB {
		return a.String() == b.String()
	}
	if (isTextKind(a.Kind) || a.Kind == TypeEnum) && (isTextKind(b.Kind) || b.Kind == TypeEnum) {
		return a.String() == b.String()
	}
	if a.Kind != b.Kind {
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
	case TypePoint:
		pa, _ := a.Extra.(PointValue)
		pb, _ := b.Extra.(PointValue)
		return pa == pb
	case TypeText, TypeVarChar, TypeChar, TypeJSONB, TypeBit,
		TypeVarBit, TypeInet, TypeCidr, TypeMacAddr, TypeRange:
		return a.S == b.S
	default:
		return a.String() == b.String()
	}
}

func isTextKind(t Type) bool {
	switch t {
	case TypeChar, TypeVarChar, TypeText, TypeJSONB:
		return true
	}
	return false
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
		if v.Scale == 0 {
			return float64(v.I)
		}
		return float64(v.I) / math.Pow10(int(v.Scale))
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
		ar, br := numericRat(a), numericRat(b)
		if ar != nil && br != nil {
			return ar.Cmp(br)
		}
		x, y := numericFloat(a), numericFloat(b)
		if x < y {
			return -1
		}
		if x > y {
			return 1
		}
		return 0
	}
	if a.Kind == TypeJSONB && b.Kind == TypeJSONB {
		x, y := a.String(), b.String()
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
	if n, ok := v.Extra.(*jsonNode); ok {
		v.Extra = cloneJSONNode(n)
		return v
	}
	if v.Extra != nil {
		switch x := v.Extra.(type) {
		case []Value:
			// Keep the concrete []Value type: a named Row here would break the
			// Extra.([]Value) assertions used by array serialization/functions.
			v.Extra = []Value(cloneRow(x))
		case map[string]Value:
			m := make(map[string]Value, len(x))
			for k, e := range x {
				m[k] = cloneValue(e)
			}
			v.Extra = m
		case PointValue:
			v.Extra = x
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
