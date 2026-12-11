// SPDX-License-Identifier: MIT

package engine

import (
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"unicode"

	_ "modernc.org/sqlite"
)

// sqliteSource is one read-only external database file discovered at Open.
// It is deliberately not part of persistent state: it is reattached on every
// Open and closed with the DB.
type sqliteSource struct {
	path   string
	schema string
	db     *sql.DB
}

type sqliteTable struct {
	source *sqliteSource
	name   string
}

var reservedExternalSchemas = map[string]bool{
	"main": true, "public": true, "master": true, "meta": true,
	"metadata": true, "data": true, "catalog": true, "volumn": true,
	"volume": true, "user": true, "role": true,
}

// SQL keywords accepted by the parser. External schema names must not collide
// with a keyword because they are referenced as schema.table.
var sqlKeywords = map[string]bool{
	"add": true, "all": true, "alter": true, "analyze": true, "and": true,
	"as": true, "asc": true, "autoincrement": true, "begin": true,
	"between": true, "by": true, "case": true, "cast": true, "check": true,
	"column": true, "commit": true, "conflict": true, "constraint": true,
	"create": true, "cross": true, "current": true, "database": true,
	"default": true, "delete": true, "desc": true, "distinct": true,
	"drop": true, "else": true, "end": true, "escape": true, "exists": true,
	"explain": true, "false": true, "fetch": true, "for": true, "foreign": true,
	"from": true, "full": true, "group": true, "having": true, "if": true,
	"in": true, "index": true, "inner": true, "insert": true, "into": true,
	"is": true, "join": true, "key": true, "left": true, "like": true,
	"limit": true, "not": true, "null": true, "offset": true, "on": true,
	"or": true, "order": true, "outer": true, "primary": true, "references": true,
	"returning": true, "right": true, "rollback": true, "savepoint": true,
	"select": true, "set": true, "table": true, "then": true, "to": true,
	"transaction": true, "true": true, "truncate": true, "union": true,
	"unique": true, "update": true, "using": true, "vacuum": true,
	"values": true, "view": true, "when": true, "where": true, "with": true,
}

func validExternalSchemaName(name string) error {
	if name == "" || strings.HasPrefix(name, ".") {
		return fmt.Errorf("external SQLite schema name %q is empty or hidden", name)
	}
	if strings.EqualFold(filepath.Ext(name), ".db") {
		name = strings.TrimSuffix(name, filepath.Ext(name))
	}
	if name == "" {
		return fmt.Errorf("external SQLite schema name is empty")
	}
	if reservedExternalSchemas[strings.ToLower(name)] {
		return fmt.Errorf("external SQLite schema name %q is reserved", name)
	}
	if sqlKeywords[strings.ToLower(name)] {
		return fmt.Errorf("external SQLite schema name %q is an SQL keyword", name)
	}
	for i, r := range name {
		if unicode.IsLetter(r) || r == '_' || (i > 0 && unicode.IsDigit(r)) {
			continue
		}
		return fmt.Errorf("external SQLite schema name %q is not a valid identifier", name)
	}
	return nil
}

func (d *DB) attachSQLiteSchemas() error {
	limit := d.AutoMountSQLite()
	if limit <= 0 {
		return nil
	}
	entries, err := os.ReadDir(d.dir)
	if err != nil {
		return err
	}
	names := make([]string, 0)
	for _, e := range entries {
		if e.IsDir() || !strings.EqualFold(filepath.Ext(e.Name()), ".db") {
			continue
		}
		names = append(names, e.Name())
	}
	sort.Strings(names)
	if len(names) > limit {
		names = names[:limit]
	}
	for _, file := range names {
		stem := strings.TrimSuffix(file, filepath.Ext(file))
		if err := validExternalSchemaName(stem); err != nil {
			return err
		}
		schema := strings.ToLower(stem)
		if _, exists := d.schemas[schema]; exists {
			return fmt.Errorf("external SQLite schema %q conflicts with an existing schema", schema)
		}
		source, err := openSQLiteSource(filepath.Join(d.dir, file))
		if err != nil {
			d.logError(nil, "external.attach", err)
			return fmt.Errorf("attach %s: %w", file, err)
		}
		source.schema = schema
		tables, err := source.tables()
		if err != nil {
			_ = source.db.Close()
			return fmt.Errorf("attach %s: %w", file, err)
		}
		d.schemas[schema] = 0
		d.externalSchemas[schema] = true
		d.externalSources = append(d.externalSources, source)
		for _, name := range tables {
			cols, err := source.columns(name)
			if err != nil {
				return fmt.Errorf("attach %s.%s: %w", schema, name, err)
			}
			key := schema + "." + strings.ToLower(name)
			if _, exists := d.tables[key]; exists {
				return fmt.Errorf("external SQLite table %q conflicts with an existing table", key)
			}
			d.tables[key] = &Table{
				Name:     key,
				Cols:     cols,
				External: true,
				external: &sqliteTable{source: source, name: name},
			}
		}
	}
	return nil
}

func openSQLiteSource(path string) (*sqliteSource, error) {
	dsn := "file:" + filepath.ToSlash(path) + "?mode=ro&immutable=1"
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	if err := db.Ping(); err != nil {
		_ = db.Close()
		return nil, err
	}
	if _, err := db.Exec("PRAGMA query_only = ON"); err != nil {
		_ = db.Close()
		return nil, err
	}
	return &sqliteSource{path: path, db: db}, nil
}

func (s *sqliteSource) tables() ([]string, error) {
	rows, err := s.db.Query("SELECT name FROM sqlite_master WHERE type='table' AND name NOT LIKE 'sqlite_%' ORDER BY name")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var names []string
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			return nil, err
		}
		names = append(names, name)
	}
	return names, rows.Err()
}

func (s *sqliteSource) columns(table string) ([]Column, error) {
	q := fmt.Sprintf("PRAGMA table_info(%s)", quoteSQLiteIdent(table))
	rows, err := s.db.Query(q)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var cols []Column
	for rows.Next() {
		var (
			cid      int
			name     string
			decl     string
			notNull  int
			defaultV any
			primary  int
		)
		if err := rows.Scan(&cid, &name, &decl, &notNull, &defaultV, &primary); err != nil {
			return nil, err
		}
		cols = append(cols, Column{
			Name:       strings.ToLower(name),
			Type:       sqliteDeclType(decl),
			Nullable:   notNull == 0 && primary == 0,
			PrimaryKey: primary > 0,
		})
	}
	return cols, rows.Err()
}

func sqliteDeclType(decl string) Type {
	u := strings.ToUpper(decl)
	switch {
	case strings.Contains(u, "INT"):
		return TypeBigInt
	case strings.Contains(u, "CHAR"), strings.Contains(u, "CLOB"), strings.Contains(u, "TEXT"):
		return TypeText
	case strings.Contains(u, "BLOB"):
		return TypeBytea
	case strings.Contains(u, "REAL"), strings.Contains(u, "FLOA"), strings.Contains(u, "DOUB"):
		return TypeDouble
	case strings.Contains(u, "BOOL"):
		return TypeBoolean
	case strings.Contains(u, "DATE"), strings.Contains(u, "TIME"):
		return TypeText
	default:
		return TypeText
	}
}

func quoteSQLiteIdent(s string) string {
	return `"` + strings.ReplaceAll(s, `"`, `""`) + `"`
}

func (d *DB) ensureExternalTable(t *Table) error {
	if t == nil || !t.External {
		return nil
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if !t.externalLoaded {
		if err := t.external.load(t); err != nil {
			d.logError(nil, "external.load", err)
			return err
		}
		t.externalLoaded = true
	}
	return nil
}

func (st *sqliteTable) load(t *Table) error {
	rows, err := st.source.db.Query("SELECT * FROM " + quoteSQLiteIdent(st.name))
	if err != nil {
		return err
	}
	defer rows.Close()
	cols, err := rows.Columns()
	if err != nil {
		return err
	}
	if len(cols) != len(t.Cols) {
		return fmt.Errorf("external table %s column count changed", t.Name)
	}
	var out []Row
	for rows.Next() {
		dest := make([]any, len(cols))
		ptrs := make([]any, len(cols))
		for i := range dest {
			ptrs[i] = &dest[i]
		}
		if err := rows.Scan(ptrs...); err != nil {
			return err
		}
		row := make(Row, len(cols))
		for i, raw := range dest {
			row[i] = externalValue(raw, t.Cols[i].Type)
		}
		out = append(out, row)
	}
	if err := rows.Err(); err != nil {
		return err
	}
	t.Rows = out
	t.Flags = make([]uint8, len(out))
	t.RowIDs = make([]uint64, len(out))
	for i := range out {
		t.Flags[i] = flagCommitted
		t.RowIDs[i] = uint64(i + 1)
	}
	return nil
}

func externalValue(raw any, typ Type) Value {
	switch v := raw.(type) {
	case nil:
		return TypedNull(typ)
	case int64:
		if typ == TypeBoolean {
			return BoolValue(v != 0)
		}
		return IntValue(v)
	case float64:
		return FloatValue(v)
	case bool:
		return BoolValue(v)
	case string:
		return StringOf(typ, v)
	case []byte:
		if typ == TypeBytea {
			return BytesValue(v)
		}
		return StringValue(string(v))
	default:
		return StringValue(fmt.Sprint(v))
	}
}

func (d *DB) closeExternal() {
	for _, s := range d.externalSources {
		_ = s.db.Close()
	}
	d.externalSources = nil
}

func (d *DB) externalTable(name string) bool {
	t := d.tables[name]
	return t != nil && t.External
}

func (d *DB) externalSchema(name string) bool {
	return d.externalSchemas[strings.ToLower(name)]
}

// rejectExternalDML blocks SQL writes on mounted SQLite tables: the file is
// owned by the SQLite driver/application, so external changes are followed by
// REMOUNT instead of going through this engine.
func (d *DB) rejectExternalDML(name string) error {
	if d.externalTable(name) {
		return wrapError(ErrorReadOnly, ErrReadOnly, "external SQLite table %q is written outside the engine; use the SQLite driver and REMOUNT", name)
	}
	if strings.HasPrefix(name, "main.") && d.externalTable(strings.TrimPrefix(name, "main.")) {
		return wrapError(ErrorReadOnly, ErrReadOnly, "external SQLite table %q is written outside the engine; use the SQLite driver and REMOUNT", name)
	}
	return nil
}

func (d *DB) rejectExternalDDL(name string) error {
	if d.externalTable(name) {
		return wrapError(ErrorReadOnly, ErrReadOnly, "external SQLite table %q is read-only", name)
	}
	if i := strings.IndexByte(name, '.'); i > 0 && d.externalSchema(name[:i]) {
		return wrapError(ErrorReadOnly, ErrReadOnly, "external SQLite schema %q is read-only", name[:i])
	}
	return nil
}

// RemountExternal reloads one external SQLite schema from its file: it reopens
// the file, re-reads its table/column metadata and replaces the cached tables.
// Writes are left to the SQLite driver/application; call this after external
// changes so the catalog and row cache see them.
func (d *DB) RemountExternal(schema string) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.remountExternalLocked(schema)
}

// RemountAllExternal reloads every mounted SQLite schema.
func (d *DB) RemountAllExternal() []error {
	d.mu.Lock()
	defer d.mu.Unlock()
	var errs []error
	schemas := make([]string, 0, len(d.externalSources))
	for _, s := range d.externalSources {
		schemas = append(schemas, s.schema)
	}
	sort.Strings(schemas)
	for _, schema := range schemas {
		if err := d.remountExternalLocked(schema); err != nil {
			errs = append(errs, err)
		}
	}
	return errs
}

func (d *DB) remountExternalLocked(schema string) error {
	schema = strings.ToLower(schema)
	var old *sqliteSource
	for _, s := range d.externalSources {
		if s.schema == schema {
			old = s
			break
		}
	}
	if old == nil {
		return wrapError(ErrorNotFound, ErrNotFound, "external schema %q is not mounted", schema)
	}
	next, err := openSQLiteSource(old.path)
	if err != nil {
		return fmt.Errorf("remount %s: %w", schema, err)
	}
	next.schema = schema
	tables, err := next.tables()
	if err != nil {
		_ = next.db.Close()
		return fmt.Errorf("remount %s: %w", schema, err)
	}
	prefix := schema + "."
	plan := make([]*Table, 0, len(tables))
	for _, name := range tables {
		key := schema + "." + strings.ToLower(name)
		if existing, ok := d.tables[key]; ok && !existing.External {
			_ = next.db.Close()
			return fmt.Errorf("external SQLite table %q conflicts with an existing table", key)
		}
		cols, err := next.columns(name)
		if err != nil {
			_ = next.db.Close()
			return fmt.Errorf("remount %s.%s: %w", schema, name, err)
		}
		plan = append(plan, &Table{
			Name:     key,
			Cols:     cols,
			External: true,
			external: &sqliteTable{source: next, name: name},
		})
	}
	// Swap the source first, then the cached tables; readers holding the lock
	// never observe a half-remounted schema.
	for i, s := range d.externalSources {
		if s == old {
			d.externalSources[i] = next
			break
		}
	}
	for key, t := range d.tables {
		if t.External && strings.HasPrefix(key, prefix) {
			delete(d.tables, key)
		}
	}
	_ = old.db.Close()
	for _, t := range plan {
		d.tables[t.Name] = t
	}
	return nil
}
