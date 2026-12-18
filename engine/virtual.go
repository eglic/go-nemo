// SPDX-License-Identifier: MIT

package engine

import (
	"context"
	"fmt"
	"strings"
)

// virtualTable returns a read-only metadata relation. It is generated from the
// current catalog on every read and never enters state or the page store.
func (d *DB) virtualTable(name string) (*Table, error) {
	if !strings.HasPrefix(name, "metadata.") {
		return nil, fmt.Errorf("table %q does not exist", name)
	}
	cat, err := d.Catalog(context.Background())
	if err != nil {
		return nil, err
	}
	table := &Table{Name: name}
	add := func(cols ...Column) {
		for _, c := range cols {
			c.Table = name
			table.Cols = append(table.Cols, c)
		}
	}
	addText := func(name string) Column { return Column{Name: name, Type: TypeText, Nullable: true} }
	addInt := func(name string) Column { return Column{Name: name, Type: TypeInteger, Nullable: true} }
	addBool := func(name string) Column { return Column{Name: name, Type: TypeBoolean, Nullable: true} }
	addRow := func(vals ...Value) {
		table.Rows = append(table.Rows, Row(vals))
		table.Flags = append(table.Flags, flagCommitted)
		table.RowIDs = append(table.RowIDs, table.versionStore().allocID())
		table.RecordIDs = append(table.RecordIDs, RecordID{})
	}
	switch strings.TrimPrefix(name, "metadata.") {
	case "schemas":
		add(addText("schema_name"), addText("schema_type"))
		addRow(StringOf(TypeText, "main"), StringOf(TypeText, "local"))
		for _, s := range cat.Schemas {
			if s != "main" {
				addRow(StringOf(TypeText, s), StringOf(TypeText, "local"))
			}
		}
		for _, s := range cat.ExternalSchemas {
			addRow(StringOf(TypeText, s), StringOf(TypeText, "external"))
		}
		addRow(StringOf(TypeText, "metadata"), StringOf(TypeText, "virtual"))
	case "tables":
		add(addText("table_schema"), addText("table_name"), addText("table_type"), addText("comment"), addBool("is_external"), addText("engine"))
		for _, t := range cat.Tables {
			schema, base := splitQualified(t.Name)
			addRow(StringOf(TypeText, schema), StringOf(TypeText, base), StringOf(TypeText, "BASE TABLE"), StringValue(t.Comment), BoolValue(t.External), StringOf(TypeText, tableEngine(t)))
		}
		for _, name := range virtualTableNames() {
			// 虚拟元数据关系不属于任何存储引擎。
			addRow(StringOf(TypeText, "metadata"), StringValue(name), StringOf(TypeText, "VIEW"), StringValue(""), BoolValue(false), NullValue())
		}
		for _, c := range d.jsonCollectionsIfAny() {
			addRow(StringOf(TypeText, "main"), StringValue(c.Name), StringOf(TypeText, "BASE TABLE"), StringValue(""), BoolValue(false), StringOf(TypeText, "json"))
		}
		for _, q := range d.fifoQueuesIfAny() {
			addRow(StringOf(TypeText, "main"), StringValue(q.Name), StringOf(TypeText, "BASE TABLE"), StringValue(""), BoolValue(false), StringOf(TypeText, "fifo"))
		}
	case "columns":
		add(addText("table_schema"), addText("table_name"), addInt("ordinal_position"), addText("column_name"), addText("data_type"),
			addBool("is_nullable"), addText("column_default"), addInt("character_maximum_length"), addBool("is_primary_key"), addBool("is_unique"), addText("comment"))
		for _, t := range cat.Tables {
			schema, base := splitQualified(t.Name)
			for i, c := range t.Columns {
				var def Value
				if c.HasDefault {
					def = StringValue(c.Default)
				} else {
					def = NullValue()
				}
				addRow(StringOf(TypeText, schema), StringOf(TypeText, base), IntValue(int64(i+1)), StringValue(c.Name), StringValue(c.Type),
					BoolValue(c.Nullable), def, IntValue(int64(c.Length)), BoolValue(c.PrimaryKey), BoolValue(c.Unique), StringValue(c.Comment))
			}
		}
		for _, q := range d.fifoQueuesIfAny() {
			for i, c := range q.Columns {
				defVal := NullValue()
				addRow(StringOf(TypeText, "main"), StringValue(q.Name), IntValue(int64(i+1)), StringValue(c.Name),
					StringValue(c.Type), BoolValue(c.Nullable), defVal, IntValue(int64(c.Length)),
					BoolValue(false), BoolValue(false), StringValue(""))
			}
		}
		for _, c := range d.jsonCollectionsIfAny() {
			def, err := parseJSONPrototype(c.Prototype)
			if err != nil {
				continue
			}
			for i, f := range def.Fields {
				var defVal Value = NullValue()
				if f.HasDefault {
					defVal = StringValue(f.Default.String())
				}
				// JSON 原型字段的 $ 文档不进入 metadata.columns。
				addRow(StringOf(TypeText, "main"), StringValue(c.Name), IntValue(int64(i+1)), StringValue(f.Name),
					StringValue(jsonColumnType(f).Name()), BoolValue(!f.Required), defVal, IntValue(0),
					BoolValue(f.Key), BoolValue(false), StringValue(""))
			}
		}
	case "sequences":
		add(addText("sequence_name"), addInt("start_value"), addInt("current_value"), addInt("increment_by"), addInt("minimum_value"), addInt("maximum_value"), addBool("cycle"))
		for _, s := range cat.Sequences {
			addRow(StringValue(s.Name), IntValue(s.StartWith), IntValue(s.CurrentVal), IntValue(s.IncrementBy), IntValue(s.MinVal), IntValue(s.MaxVal), BoolValue(s.IsCycle))
		}
	case "enums":
		add(addText("enum_name"), addText("enum_values"))
		for _, e := range cat.Enums {
			values := make([]string, len(e.Values))
			for i, v := range e.Values {
				values[i] = v.Value
			}
			addRow(StringValue(e.Name), StringValue(strings.Join(values, ",")))
		}
	case "indexes":
		add(addText("index_name"), addText("table_schema"), addText("table_name"), addText("column_name"), addBool("is_unique"))
		for _, idx := range cat.Indexes {
			schema, base := splitQualified(idx.Table)
			addRow(StringValue(idx.Name), StringValue(schema), StringValue(base), StringValue(strings.Join(idx.Columns, ",")), BoolValue(idx.Unique))
		}
	case "views":
		add(addText("table_schema"), addText("table_name"), addText("view_definition"))
		for name, sql := range cat.Views {
			schema, base := splitQualified(name)
			addRow(StringValue(schema), StringValue(base), StringValue(sql))
		}
	default:
		return nil, fmt.Errorf("table %q does not exist", name)
	}
	return table, nil
}

// tableEngine reports the storage engine that owns a catalog table. Only the
// NEMO engine exists today; external tables are attached SQLite schemas.
func tableEngine(t TableInfo) string {
	if t.External {
		return "sqlite"
	}
	return "nemo"
}

func virtualTableNames() []string {
	return []string{"schemas", "tables", "columns", "sequences", "enums", "indexes", "views"}
}

func splitQualified(name string) (string, string) {
	if i := strings.IndexByte(name, '.'); i >= 0 {
		return name[:i], name[i+1:]
	}
	return "main", name
}
