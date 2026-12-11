// SPDX-License-Identifier: MIT

package engine

// JSONB builtins. Values flow as binary document nodes (JSONBValue); text is
// only parsed at the boundary (VARCHAR/query literal input) and serialized
// when a value leaves SQL (result rendering) or is explicitly CAST to TEXT.

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
)

// jsonBuiltinNames marks which builtins belong to the JSON row-function
// category so master can classify them.
var jsonBuiltinNames = map[string]bool{}

func registerJSONBuiltins(b map[string]builtin) {
	reg := func(name string, f builtin) {
		b[name] = f
		jsonBuiltinNames[name] = true
	}

	reg("array_to_json", func(a []Value) (Value, error) {
		node, err := valueToNode(arg(a, 0))
		if err != nil {
			return NullValue(), err
		}
		return JSONBValue(node), nil
	})
	reg("dict_to_json", func(a []Value) (Value, error) {
		node, err := valueToNode(arg(a, 0))
		if err != nil {
			return NullValue(), err
		}
		return JSONBValue(node), nil
	})
	reg("json_to_dict", func(a []Value) (Value, error) {
		node, err := jsonNodeFromValue(arg(a, 0))
		if err != nil {
			return NullValue(), err
		}
		if node.tag != jsonTagObject {
			return NullValue(), fmt.Errorf("JSON object expected")
		}
		out := map[string]Value{}
		for _, f := range node.obj {
			out[f.key] = jsonNodeScalarValue(f.value)
		}
		return Value{Kind: TypeDict, Extra: out}, nil
	})
	reg("json_to_array", func(a []Value) (Value, error) {
		node, err := jsonNodeFromValue(arg(a, 0))
		if err != nil {
			return NullValue(), err
		}
		if node.tag != jsonTagArray {
			return NullValue(), fmt.Errorf("JSON array expected")
		}
		out := make([]Value, len(node.arr))
		for i, item := range node.arr {
			out[i] = jsonNodeScalarValue(item)
		}
		return Value{Kind: TypeArray, Extra: out}, nil
	})

	reg("json_valid", func(a []Value) (Value, error) {
		_, err := jsonNodeFromValue(arg(a, 0))
		return BoolValue(err == nil), nil
	})
	reg("json_length", func(a []Value) (Value, error) {
		node, err := jsonNodeFromValue(arg(a, 0))
		if err != nil {
			return NullValue(), err
		}
		switch node.tag {
		case jsonTagArray:
			return IntValue(int64(len(node.arr))), nil
		case jsonTagObject:
			return IntValue(int64(len(node.obj))), nil
		}
		return IntValue(0), nil
	})
	reg("json_keys", func(a []Value) (Value, error) {
		node, err := jsonNodeFromValue(arg(a, 0))
		if err != nil {
			return NullValue(), err
		}
		arr := []Value{}
		if node.tag == jsonTagObject {
			for _, f := range node.obj {
				arr = append(arr, StringValue(f.key))
			}
		}
		return Value{Kind: TypeArray, Extra: arr}, nil
	})
	reg("json_values", func(a []Value) (Value, error) {
		node, err := jsonNodeFromValue(arg(a, 0))
		if err != nil {
			return NullValue(), err
		}
		arr := []Value{}
		if node.tag == jsonTagObject {
			for _, f := range node.obj {
				arr = append(arr, jsonNodeScalarValue(f.value))
			}
		}
		return Value{Kind: TypeArray, Extra: arr}, nil
	})
	reg("json_extract", func(a []Value) (Value, error) {
		return jsonExtract(arg(a, 0), asString(arg(a, 1)))
	})
	reg("json_value", b["json_extract"])
	reg("json_get_text", func(a []Value) (Value, error) {
		v, err := jsonExtract(arg(a, 0), asString(arg(a, 1)))
		if err != nil {
			return NullValue(), err
		}
		return StringValue(asString(v)), nil
	})
	reg("json_get_int", func(a []Value) (Value, error) {
		v, err := jsonExtract(arg(a, 0), asString(arg(a, 1)))
		if err != nil {
			return NullValue(), err
		}
		return IntValue(asInt(v)), nil
	})
	reg("json_get_float", func(a []Value) (Value, error) {
		v, err := jsonExtract(arg(a, 0), asString(arg(a, 1)))
		if err != nil {
			return NullValue(), err
		}
		return FloatValue(asFloat(v)), nil
	})
	reg("json_get_bool", func(a []Value) (Value, error) {
		v, err := jsonExtract(arg(a, 0), asString(arg(a, 1)))
		if err != nil {
			return NullValue(), err
		}
		return BoolValue(truthy(v)), nil
	})
	reg("json_typeof", func(a []Value) (Value, error) {
		node, err := jsonNodeFromValue(arg(a, 0))
		if err != nil {
			return NullValue(), err
		}
		switch node.tag {
		case jsonTagNull:
			return StringValue("null"), nil
		case jsonTagTrue, jsonTagFalse:
			return StringValue("boolean"), nil
		case jsonTagInt, jsonTagDouble, jsonTagNumeric:
			return StringValue("number"), nil
		case jsonTagString:
			return StringValue("string"), nil
		case jsonTagArray:
			return StringValue("array"), nil
		default:
			return StringValue("object"), nil
		}
	})
	reg("json_pretty", func(a []Value) (Value, error) {
		node, err := jsonNodeFromValue(arg(a, 0))
		if err != nil {
			return NullValue(), err
		}
		var out bytes.Buffer
		if err := json.Indent(&out, []byte(jsonNodeText(node)), "", "  "); err != nil {
			return NullValue(), err
		}
		return StringValue(out.String()), nil
	})
	reg("json_contains", func(a []Value) (Value, error) {
		node, err := jsonNodeFromValue(arg(a, 0))
		if err != nil {
			return NullValue(), err
		}
		needle := strings.Trim(asString(arg(a, 1)), "\"")
		return BoolValue(strings.Contains(jsonNodeText(node), needle)), nil
	})
	reg("json_exists", func(a []Value) (Value, error) {
		node, err := jsonNodeFromValue(arg(a, 0))
		if err != nil {
			return NullValue(), err
		}
		segs, err := jsonPathSegments(asString(arg(a, 1)))
		if err != nil {
			return BoolValue(false), nil
		}
		_, ok := nodeFollowPath(node, segs)
		return BoolValue(ok), nil
	})
	reg("json_insert", func(a []Value) (Value, error) { return jsonSetPathValue(a) })
	reg("json_set", func(a []Value) (Value, error) { return jsonSetPathValue(a) })
	reg("json_remove", func(a []Value) (Value, error) {
		root, err := jsonNodeFromValue(arg(a, 0))
		if err != nil {
			return NullValue(), err
		}
		out := cloneJSONNode(root)
		segs, err := jsonPathSegments(asString(arg(a, 1)))
		if err != nil {
			return NullValue(), err
		}
		nodeRemovePath(out, segs)
		return JSONBValue(out), nil
	})
	reg("json_new_object", func(a []Value) (Value, error) {
		return JSONBValue(&jsonNode{tag: jsonTagObject}), nil
	})
	reg("json_object_set", func(a []Value) (Value, error) {
		return jsonObjectMutate(arg(a, 0), asString(arg(a, 1)), arg(a, 2), false)
	})
	reg("json_object_unset", func(a []Value) (Value, error) {
		return jsonObjectMutate(arg(a, 0), asString(arg(a, 1)), NullValue(), true)
	})
	reg("json_new_array", func(a []Value) (Value, error) {
		return JSONBValue(&jsonNode{tag: jsonTagArray}), nil
	})
	reg("json_array_push", func(a []Value) (Value, error) {
		return jsonArrayMutateNode(arg(a, 0), arg(a, 1), "push")
	})
	reg("json_array_pop", func(a []Value) (Value, error) {
		return jsonArrayMutateNode(arg(a, 0), NullValue(), "pop")
	})
	reg("json_array_shift", func(a []Value) (Value, error) {
		return jsonArrayMutateNode(arg(a, 0), NullValue(), "shift")
	})
	reg("jsonb_extract", b["json_extract"])
	reg("jsonb_contains", b["json_contains"])
	reg("jsonb_set", b["json_set"])
}

func jsonExtract(v Value, path string) (Value, error) {
	node, err := jsonNodeFromValue(v)
	if err != nil {
		return NullValue(), err
	}
	segs, err := jsonPathSegments(path)
	if err != nil {
		return NullValue(), err
	}
	found, ok := nodeFollowPath(node, segs)
	if !ok {
		return NullValue(), nil
	}
	return jsonNodeScalarValue(found), nil
}

func jsonSetPathValue(a []Value) (Value, error) {
	root, err := jsonNodeFromValue(arg(a, 0))
	if err != nil {
		return NullValue(), err
	}
	segs, err := jsonPathSegments(asString(arg(a, 1)))
	if err != nil {
		return NullValue(), err
	}
	value, err := jsonArgValue(arg(a, 2))
	if err != nil {
		return NullValue(), err
	}
	out := cloneJSONNode(root)
	if !nodeSetPath(out, segs, value) {
		return NullValue(), nil
	}
	return JSONBValue(out), nil
}

func jsonObjectMutate(v Value, key string, val Value, remove bool) (Value, error) {
	root, err := jsonNodeFromValue(v)
	if err != nil {
		return NullValue(), err
	}
	if root.tag != jsonTagObject {
		return NullValue(), fmt.Errorf("JSON object expected")
	}
	out := cloneJSONNode(root)
	if remove {
		for i := range out.obj {
			if out.obj[i].key == key {
				out.obj = append(out.obj[:i], out.obj[i+1:]...)
				break
			}
		}
		return JSONBValue(out), nil
	}
	value, err := jsonArgValue(val)
	if err != nil {
		return NullValue(), err
	}
	setJSONField(out, key, value)
	return JSONBValue(out), nil
}

func jsonArrayMutateNode(v Value, val Value, op string) (Value, error) {
	root, err := jsonNodeFromValue(v)
	if err != nil {
		return NullValue(), err
	}
	if root.tag != jsonTagArray {
		return NullValue(), fmt.Errorf("JSON array expected")
	}
	out := cloneJSONNode(root)
	switch op {
	case "push":
		value, err := jsonArgValue(val)
		if err != nil {
			return NullValue(), err
		}
		out.arr = append(out.arr, value)
	case "pop":
		if len(out.arr) > 0 {
			out.arr = out.arr[:len(out.arr)-1]
		}
	case "shift":
		if len(out.arr) > 0 {
			out.arr = out.arr[1:]
		}
	}
	return JSONBValue(out), nil
}

// jsonNodeScalarValue maps a node to a typed SQL value; composites stay JSONB.
func jsonNodeScalarValue(n *jsonNode) Value {
	if n == nil {
		return NullValue()
	}
	switch n.tag {
	case jsonTagNull:
		return NullValue()
	case jsonTagTrue:
		return BoolValue(true)
	case jsonTagFalse:
		return BoolValue(false)
	case jsonTagInt:
		return IntValue(n.i)
	case jsonTagDouble:
		return FloatValue(n.f)
	case jsonTagString:
		return StringValue(n.s)
	}
	return JSONBValue(n)
}

// jsonPathSegments parses $.a.b[0] (fields and array indexes; wildcards are
// rejected for scalar paths).
func jsonPathSegments(path string) ([]jsonPathSeg, error) {
	segs, err := parseJSONIndexPath(path)
	if err != nil {
		return nil, err
	}
	for _, seg := range segs {
		if seg.wildcard {
			return nil, fmt.Errorf("wildcard paths are not supported here")
		}
	}
	return segs, nil
}

func nodeFollowPath(n *jsonNode, segs []jsonPathSeg) (*jsonNode, bool) {
	cur := n
	for _, seg := range segs {
		if seg.field != "" {
			if cur.tag != jsonTagObject {
				return nil, false
			}
			next := jsonFieldLookup(cur, seg.field)
			if next == nil {
				return nil, false
			}
			cur = next
			continue
		}
		if cur.tag != jsonTagArray || seg.index < 0 || seg.index >= len(cur.arr) {
			return nil, false
		}
		cur = cur.arr[seg.index]
	}
	return cur, true
}

// nodeSetPath creates intermediate objects/arrays and overwrites the leaf.
func nodeSetPath(root *jsonNode, segs []jsonPathSeg, val *jsonNode) bool {
	if len(segs) == 0 || root == nil {
		return false
	}
	cur := root
	for i, seg := range segs {
		last := i == len(segs)-1
		if seg.field != "" {
			if cur.tag != jsonTagObject {
				if i == 0 {
					cur.tag = jsonTagObject
					cur.arr = nil
				} else {
					return false
				}
			}
			next := jsonFieldLookup(cur, seg.field)
			if next == nil {
				next = &jsonNode{tag: jsonTagNull}
				setJSONField(cur, seg.field, next)
			}
			if last {
				*next = *cloneJSONNode(val)
				return true
			}
			if !ensureContainerFor(next, segs[i+1]) {
				return false
			}
			cur = next
			continue
		}
		if seg.index < 0 {
			return false
		}
		if cur.tag != jsonTagArray {
			if i == 0 {
				cur.tag = jsonTagArray
				cur.obj = nil
			} else {
				return false
			}
		}
		for len(cur.arr) <= seg.index {
			cur.arr = append(cur.arr, &jsonNode{tag: jsonTagNull})
		}
		if last {
			cur.arr[seg.index] = cloneJSONNode(val)
			return true
		}
		if !ensureContainerFor(cur.arr[seg.index], segs[i+1]) {
			return false
		}
		cur = cur.arr[seg.index]
	}
	return false
}

func ensureContainerFor(n *jsonNode, next jsonPathSeg) bool {
	if next.field != "" {
		if n.tag != jsonTagObject {
			*n = jsonNode{tag: jsonTagObject}
		}
		return true
	}
	if n.tag != jsonTagArray {
		*n = jsonNode{tag: jsonTagArray}
	}
	return true
}

func nodeRemovePath(root *jsonNode, segs []jsonPathSeg) bool {
	if len(segs) == 0 {
		return false
	}
	parent := root
	for i := 0; i < len(segs)-1; i++ {
		next, ok := nodeFollowPath(parent, segs[i:i+1])
		if !ok {
			return false
		}
		parent = next
	}
	seg := segs[len(segs)-1]
	if seg.field != "" {
		if parent.tag != jsonTagObject {
			return false
		}
		for i := range parent.obj {
			if parent.obj[i].key == seg.field {
				parent.obj = append(parent.obj[:i], parent.obj[i+1:]...)
				return true
			}
		}
		return false
	}
	if parent.tag != jsonTagArray || seg.index < 0 || seg.index >= len(parent.arr) {
		return false
	}
	parent.arr = append(parent.arr[:seg.index], parent.arr[seg.index+1:]...)
	return true
}

// jsonNodeTextSortKey is used by tests/debug when a stable text form is needed.
func jsonNodeTextSortKey(n *jsonNode) string {
	return jsonNodeText(n)
}

var _ = strconv.Itoa

// jsonNodeToValues converts a JSON array node to a SQL ARRAY value.
func jsonNodeToValues(n *jsonNode) []Value {
	out := make([]Value, len(n.arr))
	for i, item := range n.arr {
		out[i] = jsonNodeToValueDeep(item)
	}
	return out
}

// jsonNodeToDict converts a JSON object node to a SQL DICT value.
func jsonNodeToDict(n *jsonNode) map[string]Value {
	out := make(map[string]Value, len(n.obj))
	for _, f := range n.obj {
		out[f.key] = jsonNodeToValueDeep(f.value)
	}
	return out
}

func jsonNodeToValueDeep(n *jsonNode) Value {
	switch n.tag {
	case jsonTagArray:
		return Value{Kind: TypeArray, Extra: jsonNodeToValues(n)}
	case jsonTagObject:
		return Value{Kind: TypeDict, Extra: jsonNodeToDict(n)}
	default:
		return jsonNodeScalarValue(n)
	}
}

// jsonArgValue converts a function argument used as a JSON *value* (not a
// document): text stays a JSON string, scalars keep their type.
func jsonArgValue(v Value) (*jsonNode, error) {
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
	}
	return &jsonNode{tag: jsonTagString, s: v.String()}, nil
}
