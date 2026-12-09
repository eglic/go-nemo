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
	jsonEncodingVersion = 1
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

// encodeJSONDocument produces the canonical document bytes: version byte,
// then a single node with offset tables.
func encodeJSONDocument(node *jsonNode) ([]byte, error) {
	if node == nil {
		return nil, fmt.Errorf("nil JSON document")
	}
	b, err := encodeJSONNode(node, 1)
	if err != nil {
		return nil, err
	}
	doc := make([]byte, 0, len(b)+1)
	doc = append(doc, jsonEncodingVersion)
	doc = append(doc, b...)
	if len(doc) > maxJSONDocumentBytes {
		return nil, fmt.Errorf("JSON document too large: %d bytes (max %d)", len(doc), maxJSONDocumentBytes)
	}
	return doc, nil
}

func encodeJSONNode(node *jsonNode, base int) ([]byte, error) {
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
		return encodeJSONArray(node, base)
	case jsonTagObject:
		return encodeJSONObject(node, base)
	}
	return nil, fmt.Errorf("unsupported JSON node tag %d", node.tag)
}

func encodeJSONArray(node *jsonNode, base int) ([]byte, error) {
	count := len(node.arr)
	out := make([]byte, 0, 1+4+4*count+8*count)
	out = append(out, node.tag)
	out = binary.LittleEndian.AppendUint32(out, uint32(count))
	tableStart := len(out)
	out = append(out, make([]byte, 4*count)...)
	for i, item := range node.arr {
		childBase := base + len(out)
		b, err := encodeJSONNode(item, childBase)
		if err != nil {
			return nil, err
		}
		binary.LittleEndian.PutUint32(out[tableStart+4*i:], uint32(childBase))
		out = append(out, b...)
	}
	return out, nil
}

func encodeJSONObject(node *jsonNode, base int) ([]byte, error) {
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
		b, err := encodeJSONNode(field.value, base+len(out))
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
	if b[0] != jsonEncodingVersion {
		return nil, fmt.Errorf("unsupported JSON encoding version %d", b[0])
	}
	node, off, err := decodeJSONNode(b, 1, 0)
	if err != nil {
		return nil, err
	}
	if off != len(b) {
		return nil, fmt.Errorf("JSON document has %d trailing bytes", len(b)-off)
	}
	return node, nil
}

func decodeJSONNode(b []byte, off, depth int) (*jsonNode, int, error) {
	if depth > maxJSONDepth {
		return nil, off, fmt.Errorf("JSON document exceeds %d nesting levels", maxJSONDepth)
	}
	if off >= len(b) {
		return nil, off, fmt.Errorf("truncated JSON node")
	}
	tag := b[off]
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
		return decodeJSONArray(b, off, depth)
	case jsonTagObject:
		return decodeJSONObject(b, off, depth)
	}
	return nil, off, fmt.Errorf("unsupported JSON node tag %d", tag)
}

func decodeJSONArray(b []byte, off, depth int) (*jsonNode, int, error) {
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
		child, childEnd, err := decodeJSONNode(b, rel, depth+1)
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

func decodeJSONObject(b []byte, off, depth int) (*jsonNode, int, error) {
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
		child, childEnd, err := decodeJSONNode(b, keyStart+keyLen, depth+1)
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
