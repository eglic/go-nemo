// SPDX-License-Identifier: MIT

package web

import "sort"

func sortSchemas(v *schemaView) {
	sort.Slice(v.Tables, func(i, j int) bool { return v.Tables[i].Name < v.Tables[j].Name })
}

func sortSchemaList(v []schemaView) {
	sort.Slice(v, func(i, j int) bool { return v[i].Name < v[j].Name })
}

func sortSpaces(v []spaceUseView) {
	sort.Slice(v, func(i, j int) bool {
		if v[i].Engine != v[j].Engine {
			return v[i].Engine < v[j].Engine
		}
		return v[i].Space < v[j].Space
	})
}
