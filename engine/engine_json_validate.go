// SPDX-License-Identifier: MIT

package engine

// Prototype validation for JSON collections. Applies defaults, enforces
// REQUIRED / ALLOW EXTRA and checks that top-level (and nested) field values
// match the declared prototype types. Documents are canonicalised in place so
// the stored form always satisfies the prototype.

import (
	"fmt"
	"strings"
)

// finalizeJSONDocument validates doc against def and fills defaults in place.
func finalizeJSONDocument(def *JSONTableDef, doc *jsonNode) error {
	if def == nil || len(def.Fields) == 0 {
		return nil
	}
	if doc == nil || doc.tag != jsonTagObject {
		return fmt.Errorf("JSON document must be an object")
	}
	return finalizeJSONFields(def.Fields, doc, def.AllowExtra, true)
}

func finalizeJSONFields(fields []JSONFieldDef, obj *jsonNode, allowExtra bool, topLevel bool) error {
	known := make(map[string]bool, len(fields))
	for _, f := range fields {
		known[strings.ToLower(f.Name)] = true
	}
	for _, f := range fields {
		val := jsonFieldLookup(obj, f.Name)
		if val == nil {
			if f.HasDefault {
				node, err := jsonArgValue(f.Default)
				if err != nil {
					return err
				}
				setJSONField(obj, f.Name, node)
				continue
			}
			if f.Required {
				return wrapError(ErrorConstraint, ErrConstraint, "JSON field %s is required", f.Name)
			}
			continue
		}
		if val.tag == jsonTagNull {
			if f.Required {
				return wrapError(ErrorConstraint, ErrConstraint, "JSON field %s is required", f.Name)
			}
			continue
		}
		if err := validateJSONFieldValue(f, val); err != nil {
			return err
		}
	}
	if topLevel && !allowExtra {
		for _, f := range obj.obj {
			if !known[strings.ToLower(f.key)] {
				return wrapError(ErrorConstraint, ErrConstraint, "JSON field %s is not allowed", f.key)
			}
		}
	}
	return nil
}

func validateJSONFieldValue(f JSONFieldDef, val *jsonNode) error {
	if f.ObjectArray {
		if val.tag != jsonTagArray {
			return fmt.Errorf("JSON field %s expects an array", f.Name)
		}
		for i, item := range val.arr {
			if item.tag != jsonTagObject {
				return fmt.Errorf("JSON field %s[%d] expects an object", f.Name, i)
			}
			if err := finalizeJSONFields(f.Children, item, true, false); err != nil {
				return err
			}
		}
		return nil
	}
	if len(f.Children) > 0 {
		if val.tag != jsonTagObject {
			return fmt.Errorf("JSON field %s expects an object", f.Name)
		}
		return finalizeJSONFields(f.Children, val, true, false)
	}
	if !jsonNodeFitsType(val, jsonColumnType(f)) {
		return fmt.Errorf("JSON field %s expects %s", f.Name, jsonColumnType(f).Name())
	}
	return nil
}

// jsonNodeFitsType reports whether a scalar node matches a SQL type.
func jsonNodeFitsType(n *jsonNode, t Type) bool {
	switch t {
	case TypeJSONB, TypeInvalid, TypeNull:
		return true
	case TypeBoolean:
		return n.tag == jsonTagTrue || n.tag == jsonTagFalse
	case TypeDict:
		return n.tag == jsonTagObject
	case TypeSmallInt, TypeInteger, TypeBigInt:
		return n.tag == jsonTagInt
	case TypeReal, TypeDouble, TypeNumeric:
		return n.tag == jsonTagInt || n.tag == jsonTagDouble
	case TypeDate, TypeTime, TypeTimestamp, TypeTimestampTZ:
		return n.tag == jsonTagInt || n.tag == jsonTagString
	}
	return n.tag == jsonTagString
}
