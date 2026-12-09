// SPDX-License-Identifier: MIT

package engine

// TypeSerializer mirrors nemo::types::TypeSerializer byte for byte.

import (
	"encoding/binary"
	"encoding/json"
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
	case TypeJSON:
		var node any
		var err error
		if err = json.Unmarshal([]byte(v.S), &node); err != nil {
			return nil, err
		}
		b, err = writeJSONNode(node)
		if err != nil {
			return nil, err
		}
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
		put(uint32(len(e.Label)))
		b = append(b, []byte(e.Label)...)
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
	case TypeJSON:
		if len(b) == 0 {
			return NullValue(), fmt.Errorf("buffer too small for JSON")
		}
		if b[0] > 5 {
			return StringOf(t, string(b)), nil
		}
		node, _, err := readJSONNode(b, 0)
		if err != nil {
			return NullValue(), err
		}
		raw, err := json.Marshal(node)
		if err != nil {
			return NullValue(), err
		}
		return StringOf(t, string(raw)), nil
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
			e, err := deserializeValue(payload, elemType)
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
			e, err := deserializeValue(payload, elemType)
			if err != nil {
				return NullValue(), err
			}
			m[string(key)] = e
		}
		return Value{Kind: t, Extra: m}, nil
	case TypeEnum:
		p, err := take(8)
		if err != nil {
			return NullValue(), err
		}
		id := binary.LittleEndian.Uint32(p[0:4])
		n := binary.LittleEndian.Uint32(p[4:8])
		label, err := take(int(n))
		if err != nil {
			return NullValue(), err
		}
		return Value{Kind: t, Extra: EnumValue{ID: id, Label: string(label)}}, nil
	default:
		return NullValue(), fmt.Errorf("deserialization not implemented for %s", t)
	}
}

// JSON node type tags match nemo::types::JsonNode::Type.
func writeJSONNode(node any) ([]byte, error) {
	var out []byte
	switch x := node.(type) {
	case nil:
		out = append(out, 0)
	case bool:
		out = append(out, 1)
		if x {
			out = append(out, 1)
		} else {
			out = append(out, 0)
		}
	case float64:
		out = append(out, 2)
		out = binary.LittleEndian.AppendUint64(out, math.Float64bits(x))
	case string:
		out = append(out, 3)
		out = binary.LittleEndian.AppendUint32(out, uint32(len(x)))
		out = append(out, []byte(x)...)
	case []any:
		out = append(out, 4)
		out = binary.LittleEndian.AppendUint32(out, uint32(len(x)))
		for _, item := range x {
			b, err := writeJSONNode(item)
			if err != nil {
				return nil, err
			}
			out = append(out, b...)
		}
	case map[string]any:
		out = append(out, 5)
		out = binary.LittleEndian.AppendUint32(out, uint32(len(x)))
		keys := make([]string, 0, len(x))
		for k := range x {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			out = binary.LittleEndian.AppendUint32(out, uint32(len(k)))
			out = append(out, []byte(k)...)
			b, err := writeJSONNode(x[k])
			if err != nil {
				return nil, err
			}
			out = append(out, b...)
		}
	default:
		return nil, fmt.Errorf("unsupported JSON node %T", node)
	}
	return out, nil
}

func readJSONNode(b []byte, off int) (any, int, error) {
	if off >= len(b) {
		return nil, off, fmt.Errorf("buffer too small for JSON node")
	}
	tag := b[off]
	off++
	switch tag {
	case 0:
		return nil, off, nil
	case 1:
		if off >= len(b) {
			return nil, off, fmt.Errorf("buffer too small for JSON boolean")
		}
		v := b[off] != 0
		off++
		return v, off, nil
	case 2:
		if off+8 > len(b) {
			return nil, off, fmt.Errorf("buffer too small for JSON number")
		}
		v := math.Float64frombits(binary.LittleEndian.Uint64(b[off:]))
		off += 8
		if v == math.Trunc(v) && v >= math.MinInt64 && v <= math.MaxInt64 {
			return int64(v), off, nil
		}
		return v, off, nil
	case 3:
		if off+4 > len(b) {
			return nil, off, fmt.Errorf("buffer too small for JSON string")
		}
		n := binary.LittleEndian.Uint32(b[off:])
		off += 4
		if off+int(n) > len(b) {
			return nil, off, fmt.Errorf("buffer too small for JSON string")
		}
		s := string(b[off : off+int(n)])
		off += int(n)
		return s, off, nil
	case 4:
		if off+4 > len(b) {
			return nil, off, fmt.Errorf("buffer too small for JSON array")
		}
		n := binary.LittleEndian.Uint32(b[off:])
		off += 4
		arr := make([]any, 0, n)
		for i := uint32(0); i < n; i++ {
			v, next, err := readJSONNode(b, off)
			if err != nil {
				return nil, off, err
			}
			arr = append(arr, v)
			off = next
		}
		return arr, off, nil
	case 5:
		if off+4 > len(b) {
			return nil, off, fmt.Errorf("buffer too small for JSON object")
		}
		n := binary.LittleEndian.Uint32(b[off:])
		off += 4
		m := make(map[string]any, n)
		for i := uint32(0); i < n; i++ {
			if off+4 > len(b) {
				return nil, off, fmt.Errorf("buffer too small for JSON key")
			}
			ln := binary.LittleEndian.Uint32(b[off:])
			off += 4
			if off+int(ln) > len(b) {
				return nil, off, fmt.Errorf("buffer too small for JSON key")
			}
			k := string(b[off : off+int(ln)])
			off += int(ln)
			v, next, err := readJSONNode(b, off)
			if err != nil {
				return nil, off, err
			}
			m[k] = v
			off = next
		}
		return m, off, nil
	default:
		return nil, off, fmt.Errorf("invalid JSON node type %d", tag)
	}
}
