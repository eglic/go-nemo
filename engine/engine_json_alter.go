// SPDX-License-Identifier: MIT

package engine

// ALTER JSON TABLE prototype changes with document migration. Existing
// documents are re-validated against the new prototype; missing defaults are
// filled, dropped fields are removed from the documents, and incompatible
// documents abort the change.

import (
	"bytes"
	"fmt"
)

// AlterPrototype applies a new prototype. dropField (optional) is removed from
// every document before validation.
func (j *jsonEngine) AlterPrototype(coll, prototype, dropField string) error {
	return j.commit(func() error {
		c, err := j.Collection(coll)
		if err != nil {
			return err
		}
		oldPrototype := c.Prototype
		c.Prototype = prototype
		def, err := parseJSONPrototype(prototype)
		if err != nil {
			c.Prototype = oldPrototype
			return err
		}
		var ids []uint64
		if err := j.forEachRef(c, func(id uint64, _ jsonDocRef) error {
			ids = append(ids, id)
			return nil
		}); err != nil {
			c.Prototype = oldPrototype
			return err
		}
		for _, id := range ids {
			ref, err := j.lookupRef(c, id)
			if err != nil {
				c.Prototype = oldPrototype
				return err
			}
			payload, err := j.pf.readJSONDoc(id, ref)
			if err != nil {
				c.Prototype = oldPrototype
				return err
			}
			doc, err := decodeJSONDocument(payload)
			if err != nil {
				c.Prototype = oldPrototype
				return err
			}
			changed := false
			if dropField != "" && removeJSONField(doc, dropField) {
				changed = true
			}
			if err := finalizeJSONDocument(def, doc); err != nil {
				c.Prototype = oldPrototype
				return fmt.Errorf("existing document %d does not match the new prototype: %v", id, err)
			}
			newPayload, err := encodeJSONDocument(doc)
			if err != nil {
				c.Prototype = oldPrototype
				return err
			}
			if changed || !bytes.Equal(newPayload, payload) {
				if _, _, err := j.replaceLocked(c, id, newPayload, 0); err != nil {
					c.Prototype = oldPrototype
					return err
				}
			}
		}
		return j.persistCatalog()
	})
}

func removeJSONField(doc *jsonNode, name string) bool {
	if doc == nil || doc.tag != jsonTagObject {
		return false
	}
	for i := range doc.obj {
		if doc.obj[i].key == name {
			doc.obj = append(doc.obj[:i], doc.obj[i+1:]...)
			return true
		}
	}
	return false
}
