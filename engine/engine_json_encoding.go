// SPDX-License-Identifier: MIT

package engine

// JSON engine document codec. This is the byte-level format described in
// docs/encoding.md §7: canonical nodes with sorted keys plus an ordinal table
// that preserves the original key order, and offset tables for O(1) field
// access. It is deliberately independent from the NEMO tuple codec.

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"math"
	"sort"
	"strings"
)

const (
	jsonEncodingVersion   = 3 // writer default: compact values + slab-friendly
	jsonEncodingVersionV2 = 2 // 32B scalar cells, read-only support
	jsonEncodingVersionV1 = 1 // legacy compact docs, read-only support
	jsonScalarCellSize    = 32
	// maxJSONDocumentBytes caps one encoded document (16MB, MongoDB-like).
	maxJSONDocumentBytes = 16 << 20
	maxJSONDepth         = 64
	maxJSONFields        = 65535
)

// JSON node tags (kept byte-compatible with the design table).
const (
	jsonTagNull        byte = 0
	jsonTagFalse       byte = 1
	jsonTagTrue        byte = 2
	jsonTagInt         byte = 3
	jsonTagDouble      byte = 4
	jsonTagNumeric     byte = 5
	jsonTagString      byte = 6
	jsonTagBytes       byte = 7
	jsonTagUUID        byte = 8
	jsonTagDate        byte = 9
	jsonTagTime        byte = 10
	jsonTagTimestamp   byte = 11
	jsonTagTimestampTZ byte = 12
	jsonTagArray       byte = 20
	jsonTagObject      byte = 21
)

type jsonField struct {
	key   string
	value *jsonNode
}

// jsonNode is one decoded JSON value. Object fields keep their original order;
// the encoder sorts keys on disk and stores an ordinal table to restore it.
type jsonNode struct {
	tag   byte
	i     int64
	f     float64
	s     string
	arr   []*jsonNode
	obj   []jsonField
	depth int
}

// parseJSONDocument parses JSON text into a canonical document tree. Duplicate
// object keys are rejected (the stored form keeps one value per key).
func parseJSONDocument(src []byte) (*jsonNode, error) {
	dec := json.NewDecoder(bytes.NewReader(src))
	dec.UseNumber()
	node, err := parseJSONValue(dec, 0)
	if err != nil {
		return nil, err
	}
	if dec.More() {
		return nil, fmt.Errorf("invalid JSON: trailing content")
	}
	if _, err := dec.Token(); err == nil {
		return nil, fmt.Errorf("invalid JSON: trailing content")
	}
	return node, nil
}

func parseJSONValue(dec *json.Decoder, depth int) (*jsonNode, error) {
	if depth > maxJSONDepth {
		return nil, fmt.Errorf("JSON document exceeds %d nesting levels", maxJSONDepth)
	}
	tok, err := dec.Token()
	if err != nil {
		return nil, fmt.Errorf("invalid JSON: %v", err)
	}
	switch t := tok.(type) {
	case nil:
		return &jsonNode{tag: jsonTagNull, depth: depth}, nil
	case bool:
		if t {
			return &jsonNode{tag: jsonTagTrue, depth: depth}, nil
		}
		return &jsonNode{tag: jsonTagFalse, depth: depth}, nil
	case json.Number:
		text := t.String()
		if !strings.ContainsAny(text, ".eE") {
			if v, err := t.Int64(); err == nil {
				return &jsonNode{tag: jsonTagInt, i: v, depth: depth}, nil
			}
		}
		f, err := t.Float64()
		if err != nil {
			return nil, fmt.Errorf("invalid JSON number %q", text)
		}
		return &jsonNode{tag: jsonTagDouble, f: f, depth: depth}, nil
	case string:
		return &jsonNode{tag: jsonTagString, s: t, depth: depth}, nil
	case json.Delim:
		switch byte(t) {
		case '[':
			return parseJSONArray(dec, depth+1)
		case '{':
			return parseJSONObject(dec, depth+1)
		}
	}
	return nil, fmt.Errorf("invalid JSON token %v", tok)
}

func parseJSONArray(dec *json.Decoder, depth int) (*jsonNode, error) {
	node := &jsonNode{tag: jsonTagArray, depth: depth}
	for dec.More() {
		item, err := parseJSONValue(dec, depth)
		if err != nil {
			return nil, err
		}
		node.arr = append(node.arr, item)
	}
	if _, err := dec.Token(); err != nil { // closing ']'
		return nil, fmt.Errorf("invalid JSON array: %v", err)
	}
	return node, nil
}

func parseJSONObject(dec *json.Decoder, depth int) (*jsonNode, error) {
	node := &jsonNode{tag: jsonTagObject, depth: depth}
	seen := make(map[string]bool, 8)
	for dec.More() {
		keyTok, err := dec.Token()
		if err != nil {
			return nil, fmt.Errorf("invalid JSON object: %v", err)
		}
		key, ok := keyTok.(string)
		if !ok {
			return nil, fmt.Errorf("invalid JSON object key")
		}
		if seen[key] {
			return nil, fmt.Errorf("duplicate JSON key %q", key)
		}
		seen[key] = true
		if len(node.obj) >= maxJSONFields {
			return nil, fmt.Errorf("JSON object exceeds %d fields", maxJSONFields)
		}
		value, err := parseJSONValue(dec, depth)
		if err != nil {
			return nil, err
		}
		node.obj = append(node.obj, jsonField{key: key, value: value})
	}
	if _, err := dec.Token(); err != nil { // closing '}'
		return nil, fmt.Errorf("invalid JSON object: %v", err)
	}
	return node, nil
}

// encodeJSONDocument produces canonical document bytes with the current
// encoding version (v2: 32B scalar cells, strings with slack for in-place
// patches). v1 documents remain decodable.
func encodeJSONDocument(node *jsonNode) ([]byte, error) {
	return encodeJSONDocumentVersion(node, jsonEncodingVersion)
}

// encodeJSONDocumentV1 writes the legacy compact encoding (tests/migration).
func encodeJSONDocumentV1(node *jsonNode) ([]byte, error) {
	return encodeJSONDocumentVersion(node, jsonEncodingVersionV1)
}

func encodeJSONDocumentVersion(node *jsonNode, version byte) ([]byte, error) {
	if node == nil {
		return nil, fmt.Errorf("nil JSON document")
	}
	b, err := encodeJSONNode(node, 1, version)
	if err != nil {
		return nil, err
	}
	doc := make([]byte, 0, len(b)+1)
	doc = append(doc, version)
	doc = append(doc, b...)
	if len(doc) > maxJSONDocumentBytes {
		return nil, fmt.Errorf("JSON document too large: %d bytes (max %d)", len(doc), maxJSONDocumentBytes)
	}
	return doc, nil
}

func encodeJSONNode(node *jsonNode, base int, version byte) ([]byte, error) {
	if version >= jsonEncodingVersion {
		return encodeJSONNodeV3(node, base, version)
	}
	if version == jsonEncodingVersionV2 {
		switch node.tag {
		case jsonTagNull, jsonTagFalse, jsonTagTrue, jsonTagInt, jsonTagDouble,
			jsonTagNumeric, jsonTagUUID, jsonTagDate, jsonTagTime, jsonTagTimestamp, jsonTagTimestampTZ:
			return encodeJSONScalarCell(node)
		case jsonTagString, jsonTagBytes:
			return encodeJSONStringCell(node, version)
		case jsonTagArray:
			return encodeJSONArray(node, base, version)
		case jsonTagObject:
			return encodeJSONObject(node, base, version)
		}
		return nil, fmt.Errorf("unsupported JSON node tag %d", node.tag)
	}
	switch node.tag {
	case jsonTagNull, jsonTagFalse, jsonTagTrue:
		return []byte{node.tag}, nil
	case jsonTagInt:
		b := []byte{node.tag}
		return binary.LittleEndian.AppendUint64(b, uint64(node.i)), nil
	case jsonTagDouble:
		b := []byte{node.tag}
		return binary.LittleEndian.AppendUint64(b, math.Float64bits(node.f)), nil
	case jsonTagString:
		if len(node.s) > maxJSONDocumentBytes {
			return nil, fmt.Errorf("JSON string too large")
		}
		b := []byte{node.tag}
		b = binary.LittleEndian.AppendUint32(b, uint32(len(node.s)))
		return append(b, node.s...), nil
	case jsonTagArray:
		return encodeJSONArray(node, base, version)
	case jsonTagObject:
		return encodeJSONObject(node, base, version)
	}
	return nil, fmt.Errorf("unsupported JSON node tag %d", node.tag)
}

// encodeJSONNodeV3 writes compact values: null/bool are one byte, numeric
// scalars carry only their payload, strings keep the len/cap cell.
func encodeJSONNodeV3(node *jsonNode, base int, version byte) ([]byte, error) {
	switch node.tag {
	case jsonTagNull, jsonTagFalse, jsonTagTrue:
		return []byte{node.tag}, nil
	case jsonTagInt:
		b := []byte{node.tag}
		return binary.LittleEndian.AppendUint64(b, uint64(node.i)), nil
	case jsonTagDouble:
		b := []byte{node.tag}
		return binary.LittleEndian.AppendUint64(b, math.Float64bits(node.f)), nil
	case jsonTagNumeric:
		b := []byte{node.tag}
		b = binary.LittleEndian.AppendUint64(b, uint64(node.i))
		return append(b, byte(node.f)), nil
	case jsonTagUUID:
		raw := []byte(node.s)
		if len(raw) != 16 {
			return nil, fmt.Errorf("JSON uuid must be 16 bytes")
		}
		return append([]byte{node.tag}, raw...), nil
	case jsonTagDate:
		b := []byte{node.tag}
		return binary.LittleEndian.AppendUint32(b, uint32(node.i)), nil
	case jsonTagTime, jsonTagTimestamp, jsonTagTimestampTZ:
		b := []byte{node.tag}
		return binary.LittleEndian.AppendUint64(b, uint64(node.i)), nil
	case jsonTagString, jsonTagBytes:
		return encodeJSONStringCell(node, version)
	case jsonTagArray:
		return encodeJSONArray(node, base, version)
	case jsonTagObject:
		return encodeJSONObject(node, base, version)
	}
	return nil, fmt.Errorf("unsupported JSON node tag %d", node.tag)
}

// encodeJSONScalarCell writes tag + payload padded to 32 bytes.
func encodeJSONScalarCell(node *jsonNode) ([]byte, error) {
	cell := make([]byte, jsonScalarCellSize)
	cell[0] = node.tag
	switch node.tag {
	case jsonTagNull, jsonTagFalse, jsonTagTrue:
	case jsonTagInt:
		binary.LittleEndian.PutUint64(cell[1:], uint64(node.i))
	case jsonTagDouble:
		binary.LittleEndian.PutUint64(cell[1:], math.Float64bits(node.f))
	case jsonTagNumeric:
		binary.LittleEndian.PutUint64(cell[1:], uint64(node.i))
		cell[9] = byte(node.f) // scale
	case jsonTagUUID, jsonTagBytes:
		raw := []byte(node.s)
		if len(raw) > jsonScalarCellSize-1 {
			return nil, fmt.Errorf("JSON scalar too large")
		}
		copy(cell[1:], raw)
	case jsonTagDate:
		binary.LittleEndian.PutUint32(cell[1:], uint32(node.i))
	case jsonTagTime, jsonTagTimestamp, jsonTagTimestampTZ:
		binary.LittleEndian.PutUint64(cell[1:], uint64(node.i))
	default:
		return nil, fmt.Errorf("unsupported JSON scalar tag %d", node.tag)
	}
	return cell, nil
}

// encodeJSONStringCell writes tag + len + cap + bytes padded to cap. The slack
// (10%, at least 8 bytes) is what allows in-place updates of string fields.
func encodeJSONStringCell(node *jsonNode, version byte) ([]byte, error) {
	if len(node.s) > maxJSONDocumentBytes {
		return nil, fmt.Errorf("JSON string too large")
	}
	capBytes := stringCellCapacity(len(node.s))
	b := make([]byte, 0, 9+capBytes)
	b = append(b, node.tag)
	b = binary.LittleEndian.AppendUint32(b, uint32(len(node.s)))
	b = binary.LittleEndian.AppendUint32(b, uint32(capBytes))
	b = append(b, node.s...)
	b = append(b, make([]byte, capBytes-len(node.s))...)
	return b, nil
}

// stringCellCapacity reserves only the bytes needed to round the string up to
// the next 8-byte boundary. Long strings rarely grow, so the old 10% slack
// wasted space; short status-like strings still get 0-7 bytes of headroom.
func stringCellCapacity(n int) int {
	return (n + 7) &^ 7
}

func encodeJSONArray(node *jsonNode, base int, version byte) ([]byte, error) {
	count := len(node.arr)
	out := make([]byte, 0, 1+4+4*count+8*count)
	out = append(out, node.tag)
	out = binary.LittleEndian.AppendUint32(out, uint32(count))
	tableStart := len(out)
	out = append(out, make([]byte, 4*count)...)
	for i, item := range node.arr {
		childBase := base + len(out)
		b, err := encodeJSONNode(item, childBase, version)
		if err != nil {
			return nil, err
		}
		binary.LittleEndian.PutUint32(out[tableStart+4*i:], uint32(childBase))
		out = append(out, b...)
	}
	return out, nil
}

func encodeJSONObject(node *jsonNode, base int, version byte) ([]byte, error) {
	count := len(node.obj)
	order := make([]int, count)
	for i := range order {
		order[i] = i
	}
	sort.Slice(order, func(a, b int) bool { return node.obj[order[a]].key < node.obj[order[b]].key })

	out := make([]byte, 0, 1+4+2*count+4*count+16*count)
	out = append(out, node.tag)
	out = binary.LittleEndian.AppendUint32(out, uint32(count))
	for _, idx := range order {
		out = binary.LittleEndian.AppendUint16(out, uint16(idx))
	}
	tableStart := len(out)
	out = append(out, make([]byte, 4*count)...)
	for i, idx := range order {
		field := node.obj[idx]
		fieldBase := base + len(out)
		binary.LittleEndian.PutUint32(out[tableStart+4*i:], uint32(fieldBase))
		if len(field.key) > 0xffff {
			return nil, fmt.Errorf("JSON key too long")
		}
		out = binary.LittleEndian.AppendUint16(out, uint16(len(field.key)))
		out = append(out, field.key...)
		b, err := encodeJSONNode(field.value, base+len(out), version)
		if err != nil {
			return nil, err
		}
		out = append(out, b...)
	}
	return out, nil
}

// decodeJSONDocument parses canonical document bytes.
func decodeJSONDocument(b []byte) (*jsonNode, error) {
	if len(b) < 2 {
		return nil, fmt.Errorf("JSON document too short")
	}
	version := b[0]
	if version < jsonEncodingVersionV1 || version > jsonEncodingVersion {
		return nil, fmt.Errorf("unsupported JSON encoding version %d", version)
	}
	node, off, err := decodeJSONNode(b, 1, 0, version)
	if err != nil {
		return nil, err
	}
	if off != len(b) {
		return nil, fmt.Errorf("JSON document has %d trailing bytes", len(b)-off)
	}
	return node, nil
}

func decodeJSONNode(b []byte, off, depth int, version byte) (*jsonNode, int, error) {
	if depth > maxJSONDepth {
		return nil, off, fmt.Errorf("JSON document exceeds %d nesting levels", maxJSONDepth)
	}
	if off >= len(b) {
		return nil, off, fmt.Errorf("truncated JSON node")
	}
	tag := b[off]
	if version == jsonEncodingVersion {
		return decodeJSONNodeV3(b, off, depth)
	}
	if version == jsonEncodingVersionV2 {
		return decodeJSONNodeV2(b, off, depth, version)
	}
	off++
	switch tag {
	case jsonTagNull, jsonTagFalse, jsonTagTrue:
		return &jsonNode{tag: tag, depth: depth}, off, nil
	case jsonTagInt:
		if off+8 > len(b) {
			return nil, off, fmt.Errorf("truncated JSON int")
		}
		v := int64(binary.LittleEndian.Uint64(b[off:]))
		return &jsonNode{tag: tag, i: v, depth: depth}, off + 8, nil
	case jsonTagDouble:
		if off+8 > len(b) {
			return nil, off, fmt.Errorf("truncated JSON double")
		}
		v := math.Float64frombits(binary.LittleEndian.Uint64(b[off:]))
		return &jsonNode{tag: tag, f: v, depth: depth}, off + 8, nil
	case jsonTagString:
		if off+4 > len(b) {
			return nil, off, fmt.Errorf("truncated JSON string length")
		}
		n := int(binary.LittleEndian.Uint32(b[off:]))
		off += 4
		if n < 0 || off+n > len(b) {
			return nil, off, fmt.Errorf("truncated JSON string")
		}
		return &jsonNode{tag: tag, s: string(b[off : off+n]), depth: depth}, off + n, nil
	case jsonTagArray:
		return decodeJSONArray(b, off, depth, version)
	case jsonTagObject:
		return decodeJSONObject(b, off, depth, version)
	}
	return nil, off, fmt.Errorf("unsupported JSON node tag %d", tag)
}

// decodeJSONNodeV3 handles compact scalars (payload only) and len/cap strings.
func decodeJSONNodeV3(b []byte, off, depth int) (*jsonNode, int, error) {
	tag := b[off]
	switch tag {
	case jsonTagNull, jsonTagFalse, jsonTagTrue:
		return &jsonNode{tag: tag, depth: depth}, off + 1, nil
	case jsonTagInt:
		if off+9 > len(b) {
			return nil, off, fmt.Errorf("truncated JSON int")
		}
		return &jsonNode{tag: tag, i: int64(binary.LittleEndian.Uint64(b[off+1:])), depth: depth}, off + 9, nil
	case jsonTagDouble:
		if off+9 > len(b) {
			return nil, off, fmt.Errorf("truncated JSON double")
		}
		return &jsonNode{tag: tag, f: math.Float64frombits(binary.LittleEndian.Uint64(b[off+1:])), depth: depth}, off + 9, nil
	case jsonTagNumeric:
		if off+10 > len(b) {
			return nil, off, fmt.Errorf("truncated JSON numeric")
		}
		return &jsonNode{tag: tag, i: int64(binary.LittleEndian.Uint64(b[off+1:])), f: float64(b[off+9]), depth: depth}, off + 10, nil
	case jsonTagUUID:
		if off+17 > len(b) {
			return nil, off, fmt.Errorf("truncated JSON uuid")
		}
		return &jsonNode{tag: tag, s: string(b[off+1 : off+17]), depth: depth}, off + 17, nil
	case jsonTagDate:
		if off+5 > len(b) {
			return nil, off, fmt.Errorf("truncated JSON date")
		}
		return &jsonNode{tag: tag, i: int64(int32(binary.LittleEndian.Uint32(b[off+1:]))), depth: depth}, off + 5, nil
	case jsonTagTime, jsonTagTimestamp, jsonTagTimestampTZ:
		if off+9 > len(b) {
			return nil, off, fmt.Errorf("truncated JSON timestamp")
		}
		return &jsonNode{tag: tag, i: int64(binary.LittleEndian.Uint64(b[off+1:])), depth: depth}, off + 9, nil
	case jsonTagString, jsonTagBytes:
		if off+9 > len(b) {
			return nil, off, fmt.Errorf("truncated JSON string cell")
		}
		n := int(binary.LittleEndian.Uint32(b[off+1:]))
		capBytes := int(binary.LittleEndian.Uint32(b[off+5:]))
		if n < 0 || capBytes < n || off+9+capBytes > len(b) {
			return nil, off, fmt.Errorf("invalid JSON string cell")
		}
		return &jsonNode{tag: tag, s: string(b[off+9 : off+9+n]), depth: depth}, off + 9 + capBytes, nil
	case jsonTagArray:
		return decodeJSONArray(b, off+1, depth, jsonEncodingVersion)
	case jsonTagObject:
		return decodeJSONObject(b, off+1, depth, jsonEncodingVersion)
	}
	return nil, off, fmt.Errorf("unsupported JSON node tag %d", tag)
}

// decodeJSONNodeV2 handles 32B scalar cells and len/cap string cells.
func decodeJSONNodeV2(b []byte, off, depth int, version byte) (*jsonNode, int, error) {
	tag := b[off]
	switch tag {
	case jsonTagNull, jsonTagFalse, jsonTagTrue:
		if off+jsonScalarCellSize > len(b) {
			return nil, off, fmt.Errorf("truncated JSON scalar cell")
		}
		return &jsonNode{tag: tag, depth: depth}, off + jsonScalarCellSize, nil
	case jsonTagInt:
		if off+jsonScalarCellSize > len(b) {
			return nil, off, fmt.Errorf("truncated JSON int cell")
		}
		return &jsonNode{tag: tag, i: int64(binary.LittleEndian.Uint64(b[off+1:])), depth: depth}, off + jsonScalarCellSize, nil
	case jsonTagDouble:
		if off+jsonScalarCellSize > len(b) {
			return nil, off, fmt.Errorf("truncated JSON double cell")
		}
		return &jsonNode{tag: tag, f: math.Float64frombits(binary.LittleEndian.Uint64(b[off+1:])), depth: depth}, off + jsonScalarCellSize, nil
	case jsonTagNumeric:
		if off+jsonScalarCellSize > len(b) {
			return nil, off, fmt.Errorf("truncated JSON numeric cell")
		}
		return &jsonNode{tag: tag, i: int64(binary.LittleEndian.Uint64(b[off+1:])), f: float64(b[off+9]), depth: depth}, off + jsonScalarCellSize, nil
	case jsonTagUUID, jsonTagBytes:
		if off+jsonScalarCellSize > len(b) {
			return nil, off, fmt.Errorf("truncated JSON cell")
		}
		return &jsonNode{tag: tag, s: string(b[off+1 : off+1+len(b[off+1:off+jsonScalarCellSize])]), depth: depth}, off + jsonScalarCellSize, nil
	case jsonTagDate:
		if off+jsonScalarCellSize > len(b) {
			return nil, off, fmt.Errorf("truncated JSON date cell")
		}
		return &jsonNode{tag: tag, i: int64(int32(binary.LittleEndian.Uint32(b[off+1:]))), depth: depth}, off + jsonScalarCellSize, nil
	case jsonTagTime, jsonTagTimestamp, jsonTagTimestampTZ:
		if off+jsonScalarCellSize > len(b) {
			return nil, off, fmt.Errorf("truncated JSON timestamp cell")
		}
		return &jsonNode{tag: tag, i: int64(binary.LittleEndian.Uint64(b[off+1:])), depth: depth}, off + jsonScalarCellSize, nil
	case jsonTagString:
		if off+9 > len(b) {
			return nil, off, fmt.Errorf("truncated JSON string cell")
		}
		n := int(binary.LittleEndian.Uint32(b[off+1:]))
		capBytes := int(binary.LittleEndian.Uint32(b[off+5:]))
		if n < 0 || capBytes < n || off+9+capBytes > len(b) {
			return nil, off, fmt.Errorf("invalid JSON string cell")
		}
		return &jsonNode{tag: tag, s: string(b[off+9 : off+9+n]), depth: depth}, off + 9 + capBytes, nil
	case jsonTagArray:
		return decodeJSONArray(b, off+1, depth, version)
	case jsonTagObject:
		return decodeJSONObject(b, off+1, depth, version)
	}
	return nil, off, fmt.Errorf("unsupported JSON node tag %d", tag)
}

func decodeJSONArray(b []byte, off, depth int, version byte) (*jsonNode, int, error) {
	if off+4 > len(b) {
		return nil, off, fmt.Errorf("truncated JSON array count")
	}
	count := int(binary.LittleEndian.Uint32(b[off:]))
	off += 4
	if count < 0 || off+4*count > len(b) {
		return nil, off, fmt.Errorf("invalid JSON array offsets")
	}
	table := off
	off += 4 * count
	node := &jsonNode{tag: jsonTagArray, depth: depth, arr: make([]*jsonNode, 0, count)}
	for i := 0; i < count; i++ {
		itemOff := table + 4*i
		rel := int(binary.LittleEndian.Uint32(b[itemOff:]))
		child, childEnd, err := decodeJSONNode(b, rel, depth+1, version)
		if err != nil {
			return nil, off, fmt.Errorf("JSON array element %d: %v", i+1, err)
		}
		if childEnd > off {
			off = childEnd
		}
		node.arr = append(node.arr, child)
	}
	return node, off, nil
}

func decodeJSONObject(b []byte, off, depth int, version byte) (*jsonNode, int, error) {
	if off+4 > len(b) {
		return nil, off, fmt.Errorf("truncated JSON object count")
	}
	count := int(binary.LittleEndian.Uint32(b[off:]))
	off += 4
	if count < 0 || count > maxJSONFields || off+2*count+4*count > len(b) {
		return nil, off, fmt.Errorf("invalid JSON object tables")
	}
	ordStart := off
	table := off + 2*count
	off = table + 4*count
	fields := make([]jsonField, count)
	for i := 0; i < count; i++ {
		rel := int(binary.LittleEndian.Uint32(b[table+4*i:]))
		if rel < 0 || rel+2 > len(b) {
			return nil, off, fmt.Errorf("invalid JSON object field offset")
		}
		keyLen := int(binary.LittleEndian.Uint16(b[rel:]))
		keyStart := rel + 2
		if keyStart+keyLen > len(b) {
			return nil, off, fmt.Errorf("truncated JSON object key")
		}
		key := string(b[keyStart : keyStart+keyLen])
		child, childEnd, err := decodeJSONNode(b, keyStart+keyLen, depth+1, version)
		if err != nil {
			return nil, off, fmt.Errorf("JSON field %q: %v", key, err)
		}
		if childEnd > off {
			off = childEnd
		}
		fields[i] = jsonField{key: key, value: child}
	}
	// ordTable maps sorted position -> original insertion position.
	ordered := make([]jsonField, count)
	for i := 0; i < count; i++ {
		ord := int(binary.LittleEndian.Uint16(b[ordStart+2*i:]))
		if ord < 0 || ord >= count {
			return nil, off, fmt.Errorf("invalid JSON object ordinal")
		}
		ordered[ord] = fields[i]
	}
	return &jsonNode{tag: jsonTagObject, depth: depth, obj: ordered}, off, nil
}

// ---- v2 in-place patch support -------------------------------------------

// jsonPatchUpdate replaces one top-level object field.
type jsonPatchUpdate struct {
	field string
	value *jsonNode
}

// jsonPatchSpan is one byte range to overwrite in the document payload.
type jsonPatchSpan struct {
	start int
	end   int
}

func jsonScalarTag(tag byte) bool {
	switch tag {
	case jsonTagNull, jsonTagFalse, jsonTagTrue, jsonTagInt, jsonTagDouble,
		jsonTagNumeric, jsonTagUUID, jsonTagDate, jsonTagTime, jsonTagTimestamp, jsonTagTimestampTZ:
		return true
	}
	return false
}

// v2NodeEnd returns the byte offset just past the node starting at off.
func v2NodeEnd(payload []byte, off int) (int, error) {
	if off < 0 || off >= len(payload) {
		return 0, fmt.Errorf("invalid JSON node offset")
	}
	tag := payload[off]
	switch {
	case jsonScalarTag(tag):
		if off+jsonScalarCellSize > len(payload) {
			return 0, fmt.Errorf("truncated JSON scalar cell")
		}
		return off + jsonScalarCellSize, nil
	case tag == jsonTagString || tag == jsonTagBytes:
		if off+9 > len(payload) {
			return 0, fmt.Errorf("truncated JSON string cell")
		}
		capBytes := int(binary.LittleEndian.Uint32(payload[off+5:]))
		if off+9+capBytes > len(payload) {
			return 0, fmt.Errorf("invalid JSON string cell")
		}
		return off + 9 + capBytes, nil
	case tag == jsonTagArray:
		return v2ContainerEnd(payload, off, false)
	case tag == jsonTagObject:
		return v2ContainerEnd(payload, off, true)
	}
	return 0, fmt.Errorf("unsupported JSON node tag %d", tag)
}

// jsonNodeEnd dispatches to the layout of the document's encoding version.
func jsonNodeEnd(payload []byte, off int, version byte) (int, error) {
	if version >= jsonEncodingVersion {
		return v3NodeEnd(payload, off)
	}
	return v2NodeEnd(payload, off)
}

func v3ScalarLength(tag byte) (int, bool) {
	switch tag {
	case jsonTagNull, jsonTagFalse, jsonTagTrue:
		return 1, true
	case jsonTagInt, jsonTagDouble, jsonTagTime, jsonTagTimestamp, jsonTagTimestampTZ:
		return 9, true
	case jsonTagNumeric:
		return 10, true
	case jsonTagUUID:
		return 17, true
	case jsonTagDate:
		return 5, true
	}
	return 0, false
}

// v3NodeEnd returns the byte offset just past a compact v3 node.
func v3NodeEnd(payload []byte, off int) (int, error) {
	if off < 0 || off >= len(payload) {
		return 0, fmt.Errorf("invalid JSON node offset")
	}
	tag := payload[off]
	if n, ok := v3ScalarLength(tag); ok {
		if off+n > len(payload) {
			return 0, fmt.Errorf("truncated JSON scalar")
		}
		return off + n, nil
	}
	switch tag {
	case jsonTagString, jsonTagBytes:
		if off+9 > len(payload) {
			return 0, fmt.Errorf("truncated JSON string cell")
		}
		capBytes := int(binary.LittleEndian.Uint32(payload[off+5:]))
		if off+9+capBytes > len(payload) {
			return 0, fmt.Errorf("invalid JSON string cell")
		}
		return off + 9 + capBytes, nil
	case jsonTagArray:
		return v3ContainerEnd(payload, off, false)
	case jsonTagObject:
		return v3ContainerEnd(payload, off, true)
	}
	return 0, fmt.Errorf("unsupported JSON node tag %d", tag)
}

func v3ContainerEnd(payload []byte, off int, object bool) (int, error) {
	p := off + 1
	if p+4 > len(payload) {
		return 0, fmt.Errorf("truncated JSON container")
	}
	count := int(binary.LittleEndian.Uint32(payload[p:]))
	p += 4
	if count < 0 || count > maxJSONFields {
		return 0, fmt.Errorf("invalid JSON container count")
	}
	if object {
		p += 2 * count
	}
	if p+4*count > len(payload) {
		return 0, fmt.Errorf("invalid JSON container tables")
	}
	table := p
	p += 4 * count
	end := p
	for i := 0; i < count; i++ {
		rel := int(binary.LittleEndian.Uint32(payload[table+4*i:]))
		var childStart int
		if object {
			if rel+2 > len(payload) {
				return 0, fmt.Errorf("invalid JSON field offset")
			}
			keyLen := int(binary.LittleEndian.Uint16(payload[rel:]))
			childStart = rel + 2 + keyLen
		} else {
			childStart = rel
		}
		childEnd, err := v3NodeEnd(payload, childStart)
		if err != nil {
			return 0, err
		}
		if childEnd > end {
			end = childEnd
		}
	}
	return end, nil
}

func v2ContainerEnd(payload []byte, off int, object bool) (int, error) {
	p := off + 1
	if p+4 > len(payload) {
		return 0, fmt.Errorf("truncated JSON container")
	}
	count := int(binary.LittleEndian.Uint32(payload[p:]))
	p += 4
	if count < 0 || count > maxJSONFields {
		return 0, fmt.Errorf("invalid JSON container count")
	}
	if object {
		p += 2 * count
	}
	if p+4*count > len(payload) {
		return 0, fmt.Errorf("invalid JSON container tables")
	}
	table := p
	p += 4 * count
	end := p
	for i := 0; i < count; i++ {
		rel := int(binary.LittleEndian.Uint32(payload[table+4*i:]))
		var childStart int
		if object {
			if rel+2 > len(payload) {
				return 0, fmt.Errorf("invalid JSON field offset")
			}
			keyLen := int(binary.LittleEndian.Uint16(payload[rel:]))
			childStart = rel + 2 + keyLen
		} else {
			childStart = rel
		}
		childEnd, err := v2NodeEnd(payload, childStart)
		if err != nil {
			return 0, err
		}
		if childEnd > end {
			end = childEnd
		}
	}
	return end, nil
}

// jsonObjectFieldOffset finds a top-level field value offset by key (the
// object/array layout is shared by v2 and v3).
func jsonObjectFieldOffset(payload []byte, off int, key string) (int, bool, error) {
	if off >= len(payload) || payload[off] != jsonTagObject {
		return 0, false, nil
	}
	p := off + 1
	if p+4 > len(payload) {
		return 0, false, fmt.Errorf("truncated JSON object")
	}
	count := int(binary.LittleEndian.Uint32(payload[p:]))
	p += 4
	if count < 0 || count > maxJSONFields || p+2*count+4*count > len(payload) {
		return 0, false, fmt.Errorf("invalid JSON object tables")
	}
	table := p + 2*count
	for i := 0; i < count; i++ {
		rel := int(binary.LittleEndian.Uint32(payload[table+4*i:]))
		if rel+2 > len(payload) {
			return 0, false, fmt.Errorf("invalid JSON field offset")
		}
		klen := int(binary.LittleEndian.Uint16(payload[rel:]))
		if rel+2+klen > len(payload) {
			return 0, false, fmt.Errorf("truncated JSON key")
		}
		if string(payload[rel+2:rel+2+klen]) == key {
			return rel + 2 + klen, true, nil
		}
	}
	return 0, false, nil
}

// jsonBuildPatchSpans validates that every update fits its existing slot and
// returns the payload copy plus the overwritten ranges. Strings may shrink or
// grow up to their reserved capacity; scalars require an existing 32B cell.
func jsonBuildPatchSpans(payload []byte, updates []jsonPatchUpdate) ([]byte, []jsonPatchSpan, error) {
	if len(payload) < 2 || payload[0] != jsonEncodingVersion {
		return nil, nil, fmt.Errorf("document is not encoding v3")
	}
	out := append([]byte(nil), payload...)
	var spans []jsonPatchSpan
	for _, up := range updates {
		start, ok, err := jsonObjectFieldOffset(out, 1, up.field)
		if err != nil {
			return nil, nil, err
		}
		if !ok {
			return nil, nil, fmt.Errorf("field %q not found", up.field)
		}
		end, err := v3NodeEnd(out, start)
		if err != nil {
			return nil, nil, err
		}
		oldSpan := end - start
		oldTag := out[start]
		switch {
		case jsonScalarTag(up.value.tag):
			if !jsonScalarTag(oldTag) {
				return nil, nil, fmt.Errorf("field %q is not a scalar", up.field)
			}
			encoded, err := encodeJSONNodeV3(up.value, 0, jsonEncodingVersion)
			if err != nil {
				return nil, nil, err
			}
			// Keep the document length/offsets stable: a scalar may only be
			// replaced by one with the same encoded size (int/double/time, etc.).
			if len(encoded) != oldSpan {
				return nil, nil, fmt.Errorf("scalar size change does not fit in place")
			}
			copy(out[start:end], encoded)
		case up.value.tag == jsonTagString || up.value.tag == jsonTagBytes:
			if oldTag != jsonTagString && oldTag != jsonTagBytes {
				return nil, nil, fmt.Errorf("field %q is not a string cell", up.field)
			}
			capBytes := int(binary.LittleEndian.Uint32(out[start+5:]))
			if len(up.value.s) > capBytes {
				return nil, nil, fmt.Errorf("string does not fit reserved capacity")
			}
			replacement := make([]byte, oldSpan)
			replacement[0] = up.value.tag
			binary.LittleEndian.PutUint32(replacement[1:], uint32(len(up.value.s)))
			binary.LittleEndian.PutUint32(replacement[5:], uint32(capBytes))
			copy(replacement[9:], up.value.s)
			copy(out[start:end], replacement)
		default:
			return nil, nil, fmt.Errorf("field %q is not patchable", up.field)
		}
		spans = append(spans, jsonPatchSpan{start: start, end: end})
	}
	return out, spans, nil
}

// JSONBValue wraps a binary document node as a first-class value.
func JSONBValue(node *jsonNode) Value {
	if node == nil {
		return TypedNull(TypeJSONB)
	}
	return Value{Kind: TypeJSONB, Extra: node}
}

// jsonbNode unwraps a JSONB value carrying a document node.
func jsonbNode(v Value) (*jsonNode, bool) {
	if v.Kind != TypeJSONB {
		return nil, false
	}
	n, ok := v.Extra.(*jsonNode)
	return n, ok
}

// cloneJSONNode deep-copies a document node (values are treated as immutable
// by callers, but functions mutate copies).
func cloneJSONNode(n *jsonNode) *jsonNode {
	if n == nil {
		return nil
	}
	out := &jsonNode{tag: n.tag, i: n.i, f: n.f, s: n.s, depth: n.depth}
	if n.arr != nil {
		out.arr = make([]*jsonNode, len(n.arr))
		for i, item := range n.arr {
			out.arr[i] = cloneJSONNode(item)
		}
	}
	if n.obj != nil {
		out.obj = make([]jsonField, len(n.obj))
		for i, f := range n.obj {
			out.obj[i] = jsonField{key: f.key, value: cloneJSONNode(f.value)}
		}
	}
	return out
}

// jsonNodeFromValue converts a SQL value to a JSONB node.
func jsonNodeFromValue(v Value) (*jsonNode, error) {
	if v.IsNull() {
		return &jsonNode{tag: jsonTagNull}, nil
	}
	if n, ok := jsonbNode(v); ok {
		return n, nil
	}
	switch v.Kind {
	case TypeJSONB:
		return parseJSONDocument([]byte(v.S))
	case TypeDict, TypeArray:
		return valueToNode(v)
	case TypeBoolean:
		if v.I != 0 {
			return &jsonNode{tag: jsonTagTrue}, nil
		}
		return &jsonNode{tag: jsonTagFalse}, nil
	case TypeSmallInt, TypeInteger, TypeBigInt, TypeDate, TypeTime, TypeTimestamp, TypeTimestampTZ:
		return &jsonNode{tag: jsonTagInt, i: v.I}, nil
	case TypeReal, TypeDouble:
		return &jsonNode{tag: jsonTagDouble, f: v.F}, nil
	case TypeNumeric:
		return &jsonNode{tag: jsonTagDouble, f: numericFloat(v)}, nil
	case TypeChar, TypeVarChar, TypeText, TypeBit, TypeVarBit, TypeInet, TypeCidr, TypeMacAddr, TypeRange:
		return parseJSONDocument([]byte(v.S))
	}
	return &jsonNode{tag: jsonTagString, s: v.String()}, nil
}

// valueToNode converts DICT/ARRAY/scalar values to nodes.
func valueToNode(v Value) (*jsonNode, error) {
	if v.IsNull() {
		return &jsonNode{tag: jsonTagNull}, nil
	}
	if v.Kind == TypeDict {
		m, _ := v.Extra.(map[string]Value)
		keys := sortedKeys(m)
		node := &jsonNode{tag: jsonTagObject}
		for _, k := range keys {
			child, err := valueToNode(m[k])
			if err != nil {
				return nil, err
			}
			node.obj = append(node.obj, jsonField{key: k, value: child})
		}
		return node, nil
	}
	if v.Kind == TypeArray {
		items := arrayValues(v)
		node := &jsonNode{tag: jsonTagArray}
		for _, item := range items {
			child, err := valueToNode(item)
			if err != nil {
				return nil, err
			}
			node.arr = append(node.arr, child)
		}
		return node, nil
	}
	return jsonNodeFromValue(v)
}
