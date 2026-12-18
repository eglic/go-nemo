// SPDX-License-Identifier: MIT

package engine

// TypeSerializer mirrors nemo::types::TypeSerializer byte for byte.

import (
	"encoding/binary"
	"fmt"
	"math"
	"sort"
)

func serializeValue(v Value) ([]byte, error) {
	if v.IsNull() {
		return nil, nil
	}
	var b []byte
	put := func(v any) {
		switch x := v.(type) {
		case uint8:
			b = append(b, x)
		case int8:
			b = append(b, byte(x))
		case uint16:
			b = binary.LittleEndian.AppendUint16(b, x)
		case int16:
			b = binary.LittleEndian.AppendUint16(b, uint16(x))
		case uint32:
			b = binary.LittleEndian.AppendUint32(b, x)
		case int32:
			b = binary.LittleEndian.AppendUint32(b, uint32(x))
		case uint64:
			b = binary.LittleEndian.AppendUint64(b, x)
		case int64:
			b = binary.LittleEndian.AppendUint64(b, uint64(x))
		case float32:
			b = binary.LittleEndian.AppendUint32(b, math.Float32bits(x))
		case float64:
			b = binary.LittleEndian.AppendUint64(b, math.Float64bits(x))
		}
	}
	switch v.Kind {
	case TypeBoolean:
		if v.I != 0 {
			b = append(b, 1)
		} else {
			b = append(b, 0)
		}
	case TypeSmallInt:
		put(int16(v.I))
	case TypeInteger:
		put(int32(v.I))
	case TypeBigInt:
		put(v.I)
	case TypeReal:
		put(float32(v.F))
	case TypeDouble:
		put(v.F)
	case TypeNumeric:
		put(v.I)
		b = append(b, v.Scale)
	case TypeChar, TypeVarChar, TypeText:
		b = append(b, []byte(v.S)...)
	case TypeBytea:
		b = append(b, v.B...)
	case TypeDate:
		put(int32(v.I))
	case TypeTime, TypeTimestamp, TypeTimestampTZ:
		put(v.I)
	case TypeInterval:
		iv, _ := v.Extra.(IntervalValue)
		put(iv.Months)
		put(iv.Days)
		put(iv.Microseconds)
	case TypeUUID:
		b = append(b, v.B...)
	case TypeJSONB:
		if node, ok := jsonbNode(v); ok {
			payload, err := encodeJSONDocument(node)
			if err != nil {
				return nil, err
			}
			b = append(b, payload...)
		} else {
			b = append(b, []byte(v.S)...)
		}
	case TypeArray:
		arr := arrayValues(v)
		put(uint32(len(arr)))
		put(uint16(0xffff))
		elemType := TypeInvalid
		if len(arr) > 0 {
			elemType = arr[0].Kind
		}
		put(uint16(elemType))
		for _, e := range arr {
			put(uint16(e.Kind))
			payload, err := serializeValue(e)
			if err != nil {
				return nil, err
			}
			put(uint32(len(payload)))
			b = append(b, payload...)
		}
	case TypeDict:
		m, _ := v.Extra.(map[string]Value)
		keys := make([]string, 0, len(m))
		for k := range m {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		put(uint32(len(keys)))
		for _, k := range keys {
			put(uint32(len(k)))
			b = append(b, []byte(k)...)
			e := m[k]
			put(uint16(e.Kind))
			payload, err := serializeValue(e)
			if err != nil {
				return nil, err
			}
			put(uint32(len(payload)))
			b = append(b, payload...)
		}
	case TypeEnum:
		e, _ := v.Extra.(EnumValue)
		put(e.ID)
	case TypeBit, TypeVarBit, TypeInet, TypeCidr, TypeMacAddr, TypeRange:
		b = append(b, []byte(v.S)...)
	case TypePoint:
		p, _ := v.Extra.(PointValue)
		if p.Dim < 1 || p.Dim > 3 {
			return nil, fmt.Errorf("invalid POINT dimension %d", p.Dim)
		}
		b = append(b, p.Dim)
		coords := []float64{p.X, p.Y, p.Z}
		for i := 0; i < int(p.Dim); i++ {
			b = binary.LittleEndian.AppendUint64(b, math.Float64bits(coords[i]))
		}
	default:
		return nil, fmt.Errorf("serialization not implemented for %s", v.Kind)
	}
	return b, nil
}

func deserializeValue(b []byte, t Type) (Value, error) {
	return deserializeValueWithEnum(b, t, "", nil)
}

// deserializeValueWithEnum decodes a value. Enum values are stored as a stable
// case id; when enums is non-nil the definition label is resolved from the
// column's enum name.
func deserializeValueWithEnum(b []byte, t Type, enumName string, enums map[string]*EnumDef) (Value, error) {
	if t == TypeNull {
		return NullValue(), nil
	}
	take := func(n int) ([]byte, error) {
		if len(b) < n {
			return nil, fmt.Errorf("buffer too small for %s", t)
		}
		out := b[:n]
		b = b[n:]
		return out, nil
	}
	switch t {
	case TypeBoolean:
		p, err := take(1)
		if err != nil {
			return NullValue(), err
		}
		return BoolValue(p[0] != 0), nil
	case TypeSmallInt:
		p, err := take(2)
		if err != nil {
			return NullValue(), err
		}
		return Int32Value(int32(int16(binary.LittleEndian.Uint16(p)))), nil
	case TypeInteger, TypeDate:
		p, err := take(4)
		if err != nil {
			return NullValue(), err
		}
		return Value{Kind: t, I: int64(int32(binary.LittleEndian.Uint32(p)))}, nil
	case TypeBigInt, TypeTime, TypeTimestamp, TypeTimestampTZ:
		p, err := take(8)
		if err != nil {
			return NullValue(), err
		}
		return Value{Kind: t, I: int64(binary.LittleEndian.Uint64(p))}, nil
	case TypeReal:
		p, err := take(4)
		if err != nil {
			return NullValue(), err
		}
		return RealValue(math.Float32frombits(binary.LittleEndian.Uint32(p))), nil
	case TypeDouble:
		p, err := take(8)
		if err != nil {
			return NullValue(), err
		}
		return FloatValue(math.Float64frombits(binary.LittleEndian.Uint64(p))), nil
	case TypeNumeric:
		p, err := take(9)
		if err != nil {
			return NullValue(), err
		}
		return Value{Kind: t, I: int64(binary.LittleEndian.Uint64(p)), Scale: p[8]}, nil
	case TypeJSONB:
		if node, err := decodeJSONDocument(b); err == nil {
			return JSONBValue(node), nil
		}
		// 兼容旧数据：文本形态的 JSONB
		return StringOf(TypeJSONB, string(b)), nil
	case TypeChar, TypeVarChar, TypeText, TypeBit, TypeVarBit,
		TypeInet, TypeCidr, TypeMacAddr, TypeRange:
		return StringOf(t, string(b)), nil
	case TypeBytea:
		return BytesValue(b), nil
	case TypeUUID:
		if len(b) < 16 {
			return NullValue(), fmt.Errorf("buffer too small for UUID")
		}
		return UUIDValue(b[:16]), nil
	case TypeInterval:
		p, err := take(16)
		if err != nil {
			return NullValue(), err
		}
		return Value{Kind: t, Extra: IntervalValue{
			Months:       int32(binary.LittleEndian.Uint32(p[0:4])),
			Days:         int32(binary.LittleEndian.Uint32(p[4:8])),
			Microseconds: int64(binary.LittleEndian.Uint64(p[8:16])),
		}}, nil
	case TypePoint:
		p, err := take(1)
		if err != nil {
			return NullValue(), err
		}
		dim := p[0]
		if dim < 1 || dim > 3 {
			return NullValue(), fmt.Errorf("invalid POINT dimension %d", dim)
		}
		n := int(dim) * 8
		p, err = take(n)
		if err != nil {
			return NullValue(), err
		}
		pt := PointValue{Dim: dim}
		coords := []*float64{&pt.X, &pt.Y, &pt.Z}
		for i := 0; i < int(dim); i++ {
			*coords[i] = math.Float64frombits(binary.LittleEndian.Uint64(p[i*8:]))
		}
		return Value{Kind: TypePoint, Extra: pt}, nil
	case TypeArray:
		p, err := take(4)
		if err != nil {
			return NullValue(), err
		}
		count := binary.LittleEndian.Uint32(p)
		if len(b) >= 4 && getU16(b, 0) == 0xffff {
			if len(b) < 4 {
				return NullValue(), fmt.Errorf("buffer too small for array element type")
			}
			b = b[4:]
		}
		arr := make([]Value, 0, count)
		for i := uint32(0); i < count; i++ {
			p, err = take(2)
			if err != nil {
				return NullValue(), err
			}
			elemType := Type(binary.LittleEndian.Uint16(p))
			p, err = take(4)
			if err != nil {
				return NullValue(), err
			}
			n := binary.LittleEndian.Uint32(p)
			payload, err := take(int(n))
			if err != nil {
				return NullValue(), err
			}
			e, err := deserializeValueWithEnum(payload, elemType, enumName, enums)
			if err != nil {
				return NullValue(), err
			}
			arr = append(arr, e)
		}
		return Value{Kind: t, Extra: arr}, nil
	case TypeDict:
		p, err := take(4)
		if err != nil {
			return NullValue(), err
		}
		count := binary.LittleEndian.Uint32(p)
		m := make(map[string]Value, count)
		for i := uint32(0); i < count; i++ {
			p, err = take(4)
			if err != nil {
				return NullValue(), err
			}
			n := binary.LittleEndian.Uint32(p)
			key, err := take(int(n))
			if err != nil {
				return NullValue(), err
			}
			p, err = take(2)
			if err != nil {
				return NullValue(), err
			}
			elemType := Type(binary.LittleEndian.Uint16(p))
			p, err = take(4)
			if err != nil {
				return NullValue(), err
			}
			sz := binary.LittleEndian.Uint32(p)
			payload, err := take(int(sz))
			if err != nil {
				return NullValue(), err
			}
			e, err := deserializeValueWithEnum(payload, elemType, enumName, enums)
			if err != nil {
				return NullValue(), err
			}
			m[string(key)] = e
		}
		return Value{Kind: t, Extra: m}, nil
	case TypeEnum:
		p, err := take(4)
		if err != nil {
			return NullValue(), err
		}
		id := binary.LittleEndian.Uint32(p[0:4])
		label := ""
		if enums != nil && enumName != "" {
			def := enums[enumName]
			if def == nil {
				return NullValue(), fmt.Errorf("unknown enum type %q", enumName)
			}
			l, ok := def.LabelByID(id)
			if !ok {
				return NullValue(), fmt.Errorf("invalid %s case id %d", enumName, id)
			}
			label = l
		}
		return Value{Kind: t, Extra: EnumValue{ID: id, Label: label}}, nil
	default:
		return NullValue(), fmt.Errorf("deserialization not implemented for %s", t)
	}
}
