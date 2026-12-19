// SPDX-License-Identifier: MIT

package web

import "strings"

// splitQualified splits "schema.name" into its parts; a bare name belongs to main.
func splitQualified(qualified string) (string, string) {
	if i := strings.IndexByte(qualified, '.'); i > 0 {
		return qualified[:i], qualified[i+1:]
	}
	return "main", qualified
}

// spaceWritable reports whether the named space accepts writes. A space is
// writable only while its state is active or empty; external SQLite spaces
// and any other lifecycle state are read-only. An unknown space is left to
// the engine to validate so the existing error message is preserved.
func (s *Server) spaceWritable(engineName, spaceName string) bool {
	if spaceName == "" {
		return true
	}
	for _, sp := range s.cfg.DB.MasterSpaces() {
		if sp.Engine == engineName && sp.Name == spaceName {
			return sp.State == "active" || sp.State == "empty"
		}
	}
	for _, sp := range s.cfg.DB.ExternalSpaces() {
		if strings.EqualFold(sp.Name, spaceName) {
			return false
		}
	}
	return true
}

// WritableTarget checks the three read-only gates for a write on an existing
// table: directory, schema and tablespace. It returns (allowed, reason).
func (s *Server) WritableTarget(schemaName, tableName string) (bool, string) {
	if s.IsReadOnly() {
		return false, "当前目录为只读模式"
	}
	sv, t := s.FindTable(schemaName, tableName)
	if t == nil {
		// 表不存在时交由引擎给出标准的 not-found 错误。
		return true, ""
	}
	if (sv != nil && sv.External) || t.External {
		return false, "当前模式为只读模式"
	}
	if !s.spaceWritable(t.Engine, t.Space) {
		return false, "当前表空间为只读模式"
	}
	return true, ""
}

// WritableTable is WritableTarget for a qualified "schema.name" table name.
func (s *Server) WritableTable(qualified string) (bool, string) {
	schemaName, name := splitQualified(qualified)
	return s.WritableTarget(schemaName, name)
}

// WritableSchemaSpace checks the three read-only gates for creating a table
// in a schema/space (the table does not exist yet).
func (s *Server) WritableSchemaSpace(schemaName, engineName, spaceName string) (bool, string) {
	if s.IsReadOnly() {
		return false, "当前目录为只读模式"
	}
	if schemaName != "" {
		if schemas, _, err := s.Schemas(); err == nil {
			for i := range schemas {
				if schemas[i].Name == schemaName && schemas[i].External {
					return false, "当前模式为只读模式"
				}
			}
		}
	}
	if !s.spaceWritable(engineName, spaceName) {
		return false, "当前表空间为只读模式"
	}
	return true, ""
}
