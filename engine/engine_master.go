// SPDX-License-Identifier: MIT

package engine

// master.ms is the database registry: tablespaces, logical schemas, globals
// and log archive links. Format v1 is a binary MST1 snapshot with CRC; DDL
// writes it atomically. Table definitions still live in the engine files until
// the full master engine lands.

import (
	"encoding/binary"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"
)

const (
	masterFormatVersion = 1
	masterMagic         = "MST1"
	masterHeaderLen     = 32
)

type MasterSpace struct {
	Engine   string `json:"engine"`
	Name     string `json:"name"`
	File     string `json:"file"`
	PageSize int    `json:"page_size"`
	Builtin  bool   `json:"builtin"`
	State    string `json:"state"`
}

type MasterSchema struct {
	Name     string            `json:"name"`
	Defaults map[string]string `json:"defaults"` // engine -> space name
}

type MasterColumn struct {
	Name     string
	Type     uint16
	Length   int
	Nullable bool
}

type MasterTable struct {
	ObjectID   uint64
	Schema     string
	Name       string
	Engine     string
	Space      string
	Version    uint64
	State      string
	Definition string
	Columns    []MasterColumn
}

type MasterType struct {
	ObjectID   uint64
	Name       string
	Definition string
	Version    uint64
}

type MasterSequence struct {
	ObjectID  uint64
	Name      string
	StartWith int64
	Increment int64
	MinVal    int64
	MaxVal    int64
	Cycle     bool
	Version   uint64
}

type MasterFunction struct {
	ObjectID   uint64
	Name       string
	Signature  string
	Definition string
	Version    uint64
}

type MasterLogArchive struct {
	Source  string `json:"source"`
	Archive string `json:"archive"`
	Space   string `json:"space"`
	File    string `json:"file"`
	Cutoff  int64  `json:"cutoff"`
}

type masterCatalog struct {
	Version      int                `json:"version"`
	Spaces       []MasterSpace      `json:"spaces"`
	Schemas      []MasterSchema     `json:"schemas"`
	LogArchives  []MasterLogArchive `json:"log_archives,omitempty"`
	Globals      map[string]string  `json:"globals,omitempty"`
	Tables       []MasterTable      `json:"tables,omitempty"`
	Types        []MasterType       `json:"types,omitempty"`
	Sequences    []MasterSequence   `json:"sequences,omitempty"`
	Functions    []MasterFunction   `json:"functions,omitempty"`
	NextObjectID uint64             `json:"next_object_id,omitempty"`
}

func masterPath(dir string) string { return filepath.Join(dir, "master.ms") }

func defaultMaster(opts OpenOptions) *masterCatalog {
	nemoPage := opts.NemoPageSize
	if nemoPage == 0 {
		nemoPage = 8192
	}
	jsonPage := opts.JSONPageSize
	if jsonPage == 0 {
		jsonPage = jsonDefaultPageSize
	}
	fifoPage := opts.FifoPageSize
	if fifoPage == 0 {
		fifoPage = fifoDefaultPageSize
	}
	auto := "2"
	if opts.AutoMountSQLiteSet {
		auto = fmt.Sprintf("%d", opts.AutoMountSQLite)
	}
	return &masterCatalog{
		Version: masterFormatVersion,
		Globals: map[string]string{"auto_mount_sqlite": auto},
		Spaces: []MasterSpace{
			{Engine: "nemo", Name: "main", File: "main.nm", PageSize: nemoPage, Builtin: true, State: "active"},
			{Engine: "json", Name: "main", File: "main.jb", PageSize: jsonPage, Builtin: true, State: "active"},
			{Engine: "fifo", Name: "main", File: "main.mq", PageSize: fifoPage, Builtin: true, State: "active"},
			{Engine: "log", Name: "main", File: "main.lg", PageSize: 8192, Builtin: true, State: "active"},
		},
		Schemas: []MasterSchema{{
			Name:     "main",
			Defaults: map[string]string{"nemo": "main", "json": "main", "fifo": "main", "log": "main"},
		}},
	}
}

func loadMaster(dir string, opts OpenOptions) (*masterCatalog, error) {
	path := masterPath(dir)
	raw, err := os.ReadFile(path)
	wal, werr := readMasterWAL(dir)
	if werr != nil {
		return nil, werr
	}
	if err != nil {
		if os.IsNotExist(err) {
			if wal != nil {
				return decodeMaster(wal)
			}
			m := defaultMaster(opts)
			if opts.ReadOnly {
				return m, nil
			}
			if err := saveMaster(path, m); err != nil {
				return nil, err
			}
			return m, nil
		}
		return nil, err
	}
	m, err := decodeMaster(raw)
	if err != nil {
		return nil, err
	}
	if wal != nil {
		wm, err := decodeMaster(wal)
		if err != nil {
			return nil, err
		}
		return wm, nil
	}
	return m, nil
}

func encodeMaster(m *masterCatalog) ([]byte, error) {
	if m == nil {
		return nil, fmt.Errorf("master catalog is nil")
	}
	w := &binWriter{}
	// globals
	keys := make([]string, 0, len(m.Globals))
	for k := range m.Globals {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	w.u32(uint32(len(keys)))
	for _, k := range keys {
		w.str(k)
		w.str(m.Globals[k])
	}
	// spaces
	w.u32(uint32(len(m.Spaces)))
	for _, sp := range m.Spaces {
		w.str(sp.Engine)
		w.str(sp.Name)
		w.str(sp.File)
		w.u32(uint32(sp.PageSize))
		if sp.Builtin {
			w.u8(1)
		} else {
			w.u8(0)
		}
		w.str(sp.State)
	}
	// schemas
	w.u32(uint32(len(m.Schemas)))
	for _, sc := range m.Schemas {
		w.str(sc.Name)
		engines := make([]string, 0, len(sc.Defaults))
		for e := range sc.Defaults {
			engines = append(engines, e)
		}
		sort.Strings(engines)
		w.u32(uint32(len(engines)))
		for _, e := range engines {
			w.str(e)
			w.str(sc.Defaults[e])
		}
	}
	// log archives
	w.u32(uint32(len(m.LogArchives)))
	for _, a := range m.LogArchives {
		w.str(a.Source)
		w.str(a.Archive)
		w.str(a.Space)
		w.str(a.File)
		w.i64(a.Cutoff)
	}
	payload := w.b
	header := make([]byte, masterHeaderLen)
	copy(header[0:4], masterMagic)
	binary.LittleEndian.PutUint16(header[4:6], masterFormatVersion)
	binary.LittleEndian.PutUint64(header[8:16], uint64(time.Now().UnixNano()))
	binary.LittleEndian.PutUint32(header[16:20], uint32(len(payload)))
	binary.LittleEndian.PutUint32(header[20:24], calculateChecksum(payload))
	binary.LittleEndian.PutUint32(header[24:28], calculateChecksum(header[:24]))
	return append(header, payload...), nil
}

func decodeMaster(raw []byte) (*masterCatalog, error) {
	if len(raw) < masterHeaderLen || string(raw[:4]) != masterMagic {
		return nil, fmt.Errorf("master.ms: invalid MST1 header")
	}
	if v := binary.LittleEndian.Uint16(raw[4:6]); v != masterFormatVersion {
		return nil, fmt.Errorf("master.ms: unsupported version %d", v)
	}
	if binary.LittleEndian.Uint32(raw[24:28]) != calculateChecksum(raw[:24]) {
		return nil, fmt.Errorf("master.ms: header checksum mismatch")
	}
	n := int(binary.LittleEndian.Uint32(raw[16:20]))
	if n < 0 || masterHeaderLen+n > len(raw) {
		return nil, fmt.Errorf("master.ms: truncated payload")
	}
	payload := raw[masterHeaderLen : masterHeaderLen+n]
	if binary.LittleEndian.Uint32(raw[20:24]) != calculateChecksum(payload) {
		return nil, fmt.Errorf("master.ms: payload checksum mismatch")
	}
	r := &binReader{b: payload}
	m := &masterCatalog{Version: masterFormatVersion, Globals: map[string]string{}}
	gc := int(r.u32())
	for i := 0; i < gc; i++ {
		k, err := r.str()
		if err != nil {
			return nil, err
		}
		v, err := r.str()
		if err != nil {
			return nil, err
		}
		m.Globals[k] = v
	}
	sc := int(r.u32())
	for i := 0; i < sc; i++ {
		var sp MasterSpace
		var err error
		if sp.Engine, err = r.str(); err != nil {
			return nil, err
		}
		if sp.Name, err = r.str(); err != nil {
			return nil, err
		}
		if sp.File, err = r.str(); err != nil {
			return nil, err
		}
		sp.PageSize = int(r.u32())
		sp.Builtin = r.u8() != 0
		if sp.State, err = r.str(); err != nil {
			return nil, err
		}
		m.Spaces = append(m.Spaces, sp)
	}
	schemac := int(r.u32())
	for i := 0; i < schemac; i++ {
		name, err := r.str()
		if err != nil {
			return nil, err
		}
		sc := MasterSchema{Name: name, Defaults: map[string]string{}}
		dc := int(r.u32())
		for j := 0; j < dc; j++ {
			e, err := r.str()
			if err != nil {
				return nil, err
			}
			s, err := r.str()
			if err != nil {
				return nil, err
			}
			sc.Defaults[e] = s
		}
		m.Schemas = append(m.Schemas, sc)
	}
	ac := int(r.u32())
	for i := 0; i < ac; i++ {
		var a MasterLogArchive
		var err error
		if a.Source, err = r.str(); err != nil {
			return nil, err
		}
		if a.Archive, err = r.str(); err != nil {
			return nil, err
		}
		if a.Space, err = r.str(); err != nil {
			return nil, err
		}
		if a.File, err = r.str(); err != nil {
			return nil, err
		}
		a.Cutoff = r.i64()
		m.LogArchives = append(m.LogArchives, a)
	}
	if !r.empty() {
		return nil, fmt.Errorf("master.ms: trailing payload")
	}
	return m, nil
}

func saveMaster(path string, m *masterCatalog) error {
	raw, err := encodeMaster(m)
	if err != nil {
		return err
	}
	if err := appendMasterWAL(filepath.Dir(path), raw); err != nil {
		return err
	}
	tmp := path + ".tmp"
	f, err := os.OpenFile(tmp, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}
	if _, err := f.Write(raw); err != nil {
		_ = f.Close()
		_ = os.Remove(tmp)
		return err
	}
	if err := f.Sync(); err != nil {
		_ = f.Close()
		_ = os.Remove(tmp)
		return err
	}
	if err := f.Close(); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	if err := os.Rename(tmp, path); err != nil {
		return err
	}
	return removeMasterWAL(filepath.Dir(path))
}

// MasterSpaces returns the logical tablespace registry.
func (d *DB) MasterSpaces() []MasterSpace {
	d.masterMu.Lock()
	defer d.masterMu.Unlock()
	if d.master == nil {
		return nil
	}
	out := append([]MasterSpace(nil), d.master.Spaces...)
	sort.Slice(out, func(i, j int) bool {
		if out[i].Engine != out[j].Engine {
			return out[i].Engine < out[j].Engine
		}
		return out[i].Name < out[j].Name
	})
	return out
}

// MasterSchemas returns the logical schemas and their per-engine defaults.
func (d *DB) MasterSchemas() []MasterSchema {
	d.masterMu.Lock()
	defer d.masterMu.Unlock()
	if d.master == nil {
		return nil
	}
	out := make([]MasterSchema, len(d.master.Schemas))
	for i, s := range d.master.Schemas {
		out[i] = MasterSchema{Name: s.Name, Defaults: map[string]string{}}
		for k, v := range s.Defaults {
			out[i].Defaults[k] = v
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

// masterSaveLocked must be called with masterMu held.
func (d *DB) masterSaveLocked() error {
	if d.readOnly {
		return wrapError(ErrorReadOnly, ErrReadOnly, "master catalog is read-only")
	}
	return saveMaster(masterPath(d.dir), d.master)
}

func spaceExt(engine string) string {
	switch engine {
	case "nemo":
		return ".nm"
	case "json":
		return ".jb"
	case "fifo":
		return ".mq"
	case "log":
		return ".lg"
	case "kv":
		return ".kv"
	}
	return ""
}

func defaultSpacePage(engine string) int {
	switch engine {
	case "nemo", "log":
		return 8192
	case "json":
		return jsonDefaultPageSize
	case "fifo":
		return fifoDefaultPageSize
	}
	return 0
}

func validateSpacePage(page int) error {
	if page < 512 || page > 8192 || page%512 != 0 {
		return fmt.Errorf("space page size must be 512..8192 and a multiple of 512")
	}
	return nil
}

func (d *DB) findSpaceLocked(engine, name string) int {
	for i, sp := range d.master.Spaces {
		if sp.Engine == engine && sp.Name == name {
			return i
		}
	}
	return -1
}

func (d *DB) CreateSpace(engine, name string, page int) error {
	if engine == "" {
		engine = "nemo"
	}
	if spaceExt(engine) == "" {
		return fmt.Errorf("unsupported space engine %q", engine)
	}
	if name == "" {
		return fmt.Errorf("space name is empty")
	}
	if page == 0 {
		page = defaultSpacePage(engine)
	}
	if err := validateSpacePage(page); err != nil {
		return err
	}
	d.masterMu.Lock()
	defer d.masterMu.Unlock()
	if d.findSpaceLocked(engine, name) >= 0 {
		return wrapError(ErrorAlreadyExists, ErrAlreadyExists, "space %s.%s already exists", engine, name)
	}
	d.master.Spaces = append(d.master.Spaces, MasterSpace{
		Engine: engine, Name: name, File: name + spaceExt(engine), PageSize: page, State: "empty",
	})
	return d.masterSaveLocked()
}

func (d *DB) DropSpace(engine, name string) error {
	if engine == "" {
		engine = "nemo"
	}
	d.masterMu.Lock()
	defer d.masterMu.Unlock()
	i := d.findSpaceLocked(engine, name)
	if i < 0 {
		return wrapError(ErrorNotFound, ErrNotFound, "space %s.%s does not exist", engine, name)
	}
	if d.master.Spaces[i].Builtin {
		return fmt.Errorf("cannot drop builtin space %s.%s", engine, name)
	}
	file := d.master.Spaces[i].File
	d.master.Spaces = append(d.master.Spaces[:i], d.master.Spaces[i+1:]...)
	if err := d.masterSaveLocked(); err != nil {
		return err
	}
	if file != "" {
		_ = os.Remove(filepath.Join(d.dir, file))
	}
	return nil
}

func (d *DB) AlterSpacePage(engine, name string, page int) error {
	if engine == "" {
		engine = "nemo"
	}
	if err := validateSpacePage(page); err != nil {
		return err
	}
	d.masterMu.Lock()
	defer d.masterMu.Unlock()
	i := d.findSpaceLocked(engine, name)
	if i < 0 {
		return wrapError(ErrorNotFound, ErrNotFound, "space %s.%s does not exist", engine, name)
	}
	if d.master.Spaces[i].Builtin {
		return fmt.Errorf("cannot alter builtin space %s.%s", engine, name)
	}
	d.master.Spaces[i].PageSize = page
	return d.masterSaveLocked()
}

func (d *DB) FormatSpace(engine, name, as string, page int) error {
	if engine == "" {
		engine = "nemo"
	}
	if as == "" {
		return fmt.Errorf("FORMAT SPACE requires AS <engine>")
	}
	if spaceExt(as) == "" {
		return fmt.Errorf("unsupported space engine %q", as)
	}
	if page == 0 {
		page = defaultSpacePage(as)
	}
	if err := validateSpacePage(page); err != nil {
		return err
	}
	d.masterMu.Lock()
	defer d.masterMu.Unlock()
	i := d.findSpaceLocked(engine, name)
	if i < 0 {
		return wrapError(ErrorNotFound, ErrNotFound, "space %s.%s does not exist", engine, name)
	}
	if d.master.Spaces[i].Builtin {
		return fmt.Errorf("cannot format builtin space %s.%s", engine, name)
	}
	sp := &d.master.Spaces[i]
	oldFile := sp.File
	sp.Engine = as
	sp.PageSize = page
	sp.File = name + spaceExt(as)
	if oldFile != "" && oldFile != sp.File {
		_ = os.Remove(filepath.Join(d.dir, oldFile))
	}
	return d.masterSaveLocked()
}

func (d *DB) findSchemaLocked(name string) int {
	for i, s := range d.master.Schemas {
		if s.Name == name {
			return i
		}
	}
	return -1
}

// HasSchema reports whether the logical schema exists.
func (d *DB) HasSchema(name string) bool {
	d.masterMu.Lock()
	defer d.masterMu.Unlock()
	return d.master != nil && d.findSchemaLocked(name) >= 0
}

// SchemaDefaultSpace returns the default space for one engine in the schema.
func (d *DB) SchemaDefaultSpace(schema, engine string) (string, bool) {
	d.masterMu.Lock()
	defer d.masterMu.Unlock()
	if d.master == nil {
		return "", false
	}
	i := d.findSchemaLocked(schema)
	if i < 0 {
		return "", false
	}
	name, ok := d.master.Schemas[i].Defaults[engine]
	return name, ok
}

func (d *DB) CreateSchema(name, spaceEngine, spaceName string) error {
	if name == "" {
		return fmt.Errorf("schema name is empty")
	}
	d.masterMu.Lock()
	defer d.masterMu.Unlock()
	if d.master == nil {
		return fmt.Errorf("master catalog is not loaded")
	}
	if d.findSchemaLocked(name) >= 0 {
		return wrapError(ErrorAlreadyExists, ErrAlreadyExists, "schema %q already exists", name)
	}
	s := MasterSchema{Name: name, Defaults: map[string]string{}}
	if spaceName != "" {
		if spaceEngine == "" {
			spaceEngine = "nemo"
		}
		i := d.findSpaceLocked(spaceEngine, spaceName)
		if i < 0 {
			return wrapError(ErrorNotFound, ErrNotFound, "space %s.%s does not exist", spaceEngine, spaceName)
		}
		s.Defaults[spaceEngine] = spaceName
	}
	d.master.Schemas = append(d.master.Schemas, s)
	return d.masterSaveLocked()
}

func (d *DB) AttachSchemaSpace(schema, spaceEngine, spaceName string) error {
	if spaceEngine == "" {
		spaceEngine = "nemo"
	}
	d.masterMu.Lock()
	defer d.masterMu.Unlock()
	if d.master == nil {
		return fmt.Errorf("master catalog is not loaded")
	}
	i := d.findSchemaLocked(schema)
	if i < 0 {
		return wrapError(ErrorNotFound, ErrNotFound, "schema %q does not exist", schema)
	}
	if d.findSpaceLocked(spaceEngine, spaceName) < 0 {
		return wrapError(ErrorNotFound, ErrNotFound, "space %s.%s does not exist", spaceEngine, spaceName)
	}
	if d.master.Schemas[i].Defaults == nil {
		d.master.Schemas[i].Defaults = map[string]string{}
	}
	d.master.Schemas[i].Defaults[spaceEngine] = spaceName
	return d.masterSaveLocked()
}

func (d *DB) DetachSchemaSpace(schema, spaceEngine string) error {
	if spaceEngine == "" {
		spaceEngine = "nemo"
	}
	d.masterMu.Lock()
	defer d.masterMu.Unlock()
	if d.master == nil {
		return fmt.Errorf("master catalog is not loaded")
	}
	i := d.findSchemaLocked(schema)
	if i < 0 {
		return wrapError(ErrorNotFound, ErrNotFound, "schema %q does not exist", schema)
	}
	if _, ok := d.master.Schemas[i].Defaults[spaceEngine]; !ok {
		return wrapError(ErrorNotFound, ErrNotFound, "schema %q has no %s default space", schema, spaceEngine)
	}
	delete(d.master.Schemas[i].Defaults, spaceEngine)
	return d.masterSaveLocked()
}

// requireSchemaDefault validates that a table's schema has a default space for
// the engine. Bare names use the main schema.
func (d *DB) requireSchemaDefault(table, engine string) (string, error) {
	schema := "main"
	if i := strings.IndexByte(table, '.'); i > 0 {
		schema = table[:i]
	}
	if !d.HasSchema(schema) {
		return "", wrapError(ErrorNotFound, ErrNotFound, "schema %q does not exist", schema)
	}
	if space, ok := d.SchemaDefaultSpace(schema, engine); ok {
		return space, nil
	}
	upper := strings.ToUpper(engine)
	return "", fmt.Errorf("schema %s has no %s space; run CREATE %s SPACE %s; ALTER SCHEMA %s ATTACH %s SPACE %s", schema, upper, upper, schema, schema, upper, schema)
}

func (d *DB) DropSchema(name string) error {
	if name == "main" {
		return fmt.Errorf("cannot drop schema %q", name)
	}
	d.masterMu.Lock()
	defer d.masterMu.Unlock()
	if d.master == nil {
		return fmt.Errorf("master catalog is not loaded")
	}
	i := d.findSchemaLocked(name)
	if i < 0 {
		return wrapError(ErrorNotFound, ErrNotFound, "schema %q does not exist", name)
	}
	d.master.Schemas = append(d.master.Schemas[:i], d.master.Schemas[i+1:]...)
	return d.masterSaveLocked()
}

func (d *DB) RegisterLogArchive(a MasterLogArchive) error {
	d.masterMu.Lock()
	defer d.masterMu.Unlock()
	if d.master == nil {
		return fmt.Errorf("master catalog is not loaded")
	}
	for _, old := range d.master.LogArchives {
		if old.Source == a.Source && old.Archive == a.Archive {
			return nil
		}
	}
	d.master.LogArchives = append(d.master.LogArchives, a)
	return d.masterSaveLocked()
}

func (d *DB) RemoveLogArchives(source string) error {
	d.masterMu.Lock()
	defer d.masterMu.Unlock()
	if d.master == nil {
		return fmt.Errorf("master catalog is not loaded")
	}
	out := d.master.LogArchives[:0]
	for _, a := range d.master.LogArchives {
		if a.Source != source {
			out = append(out, a)
		}
	}
	d.master.LogArchives = out
	return d.masterSaveLocked()
}

func (d *DB) LogArchives(source string) []MasterLogArchive {
	d.masterMu.Lock()
	defer d.masterMu.Unlock()
	if d.master == nil {
		return nil
	}
	var out []MasterLogArchive
	for _, a := range d.master.LogArchives {
		if source == "" || a.Source == source {
			out = append(out, a)
		}
	}
	return out
}

// AutoMountSQLite returns the persisted mount limit (default 2).
func (d *DB) AutoMountSQLite() int {
	d.masterMu.Lock()
	defer d.masterMu.Unlock()
	if d.master == nil || d.master.Globals == nil {
		return 2
	}
	v := d.master.Globals["auto_mount_sqlite"]
	if v == "" {
		return 2
	}
	n, err := strconv.Atoi(v)
	if err != nil || n < 0 {
		return 2
	}
	if n > 12 {
		return 12
	}
	return n
}

// ExternalSpaces returns the transient SQLite spaces (not persisted).
func (d *DB) ExternalSpaces() []MasterSpace {
	d.mu.RLock()
	defer d.mu.RUnlock()
	out := make([]MasterSpace, 0, len(d.externalSources))
	for _, src := range d.externalSources {
		out = append(out, MasterSpace{Engine: "sqlite", Name: src.schema, File: filepath.Base(src.path), PageSize: 0, State: "external"})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

// MasterTables returns registered table definitions.
func (d *DB) MasterTables() []MasterTable {
	d.masterMu.Lock()
	defer d.masterMu.Unlock()
	if d.master == nil {
		return nil
	}
	out := make([]MasterTable, len(d.master.Tables))
	for i, t := range d.master.Tables {
		out[i] = t
		out[i].Columns = append([]MasterColumn(nil), t.Columns...)
	}
	return out
}

// RegisterMasterTable adds or updates a table definition and increments its
// version. Object IDs are stable.
func (d *DB) RegisterMasterTable(schema, name, engine, space, definition string, cols []Column) (uint64, error) {
	d.masterMu.Lock()
	defer d.masterMu.Unlock()
	if d.master == nil {
		return 0, fmt.Errorf("master catalog is not loaded")
	}
	if d.master.NextObjectID == 0 {
		d.master.NextObjectID = 1
	}
	mcols := make([]MasterColumn, 0, len(cols))
	for _, c := range cols {
		mcols = append(mcols, MasterColumn{Name: c.Name, Type: uint16(c.Type), Length: c.Length, Nullable: c.Nullable})
	}
	for i := range d.master.Tables {
		t := &d.master.Tables[i]
		if t.Schema == schema && t.Name == name {
			t.Version++
			t.State = "active"
			t.Engine, t.Space, t.Definition, t.Columns = engine, space, definition, mcols
			if err := d.masterSaveLocked(); err != nil {
				return 0, err
			}
			return t.ObjectID, nil
		}
	}
	id := d.master.NextObjectID
	d.master.NextObjectID++
	d.master.Tables = append(d.master.Tables, MasterTable{ObjectID: id, Schema: schema, Name: name, Engine: engine, Space: space, Version: 1, State: "active", Definition: definition, Columns: mcols})
	if err := d.masterSaveLocked(); err != nil {
		return 0, err
	}
	return id, nil
}

func (d *DB) RemoveMasterTable(schema, name string) error {
	d.masterMu.Lock()
	defer d.masterMu.Unlock()
	if d.master == nil {
		return fmt.Errorf("master catalog is not loaded")
	}
	out := d.master.Tables[:0]
	for _, t := range d.master.Tables {
		if t.Schema == schema && t.Name == name {
			continue
		}
		out = append(out, t)
	}
	d.master.Tables = out
	return d.masterSaveLocked()
}

func (d *DB) BumpMasterTableVersion(schema, name string) error {
	d.masterMu.Lock()
	defer d.masterMu.Unlock()
	if d.master == nil {
		return fmt.Errorf("master catalog is not loaded")
	}
	for i := range d.master.Tables {
		t := &d.master.Tables[i]
		if t.Schema == schema && t.Name == name {
			t.Version++
			return d.masterSaveLocked()
		}
	}
	return nil
}

// masterTableParts splits a qualified table name and resolves its default
// space for metadata registration.
func (d *DB) masterTableParts(table, engine string) (schema, name, space string) {
	schema, name = "main", table
	if i := strings.IndexByte(table, '.'); i > 0 {
		schema, name = table[:i], table[i+1:]
	}
	if sp, ok := d.SchemaDefaultSpace(schema, engine); ok {
		space = sp
	} else {
		space = "main"
	}
	return
}

func (d *DB) nextObjectIDLocked() uint64 {
	if d.master.NextObjectID == 0 {
		d.master.NextObjectID = 1
	}
	id := d.master.NextObjectID
	d.master.NextObjectID++
	return id
}

func (d *DB) RegisterMasterType(name, definition string) (uint64, error) {
	d.masterMu.Lock()
	defer d.masterMu.Unlock()
	if d.master == nil {
		return 0, fmt.Errorf("master catalog is not loaded")
	}
	for i := range d.master.Types {
		if d.master.Types[i].Name == name {
			d.master.Types[i].Definition = definition
			d.master.Types[i].Version++
			return d.master.Types[i].ObjectID, d.masterSaveLocked()
		}
	}
	id := d.nextObjectIDLocked()
	d.master.Types = append(d.master.Types, MasterType{ObjectID: id, Name: name, Definition: definition, Version: 1})
	return id, d.masterSaveLocked()
}

func (d *DB) RemoveMasterType(name string) error {
	d.masterMu.Lock()
	defer d.masterMu.Unlock()
	out := d.master.Types[:0]
	for _, x := range d.master.Types {
		if x.Name != name {
			out = append(out, x)
		}
	}
	d.master.Types = out
	return d.masterSaveLocked()
}

func (d *DB) RegisterMasterSequence(seq *Sequence) (uint64, error) {
	if seq == nil {
		return 0, fmt.Errorf("sequence is nil")
	}
	d.masterMu.Lock()
	defer d.masterMu.Unlock()
	for i := range d.master.Sequences {
		x := &d.master.Sequences[i]
		if x.Name == seq.Name {
			x.StartWith, x.Increment, x.MinVal, x.MaxVal, x.Cycle = seq.StartWith, seq.IncrementBy, seq.MinVal, seq.MaxVal, seq.IsCycle
			x.Version++
			return x.ObjectID, d.masterSaveLocked()
		}
	}
	id := d.nextObjectIDLocked()
	d.master.Sequences = append(d.master.Sequences, MasterSequence{ObjectID: id, Name: seq.Name, StartWith: seq.StartWith, Increment: seq.IncrementBy, MinVal: seq.MinVal, MaxVal: seq.MaxVal, Cycle: seq.IsCycle, Version: 1})
	return id, d.masterSaveLocked()
}

func (d *DB) RemoveMasterSequence(name string) error {
	d.masterMu.Lock()
	defer d.masterMu.Unlock()
	out := d.master.Sequences[:0]
	for _, x := range d.master.Sequences {
		if x.Name != name {
			out = append(out, x)
		}
	}
	d.master.Sequences = out
	return d.masterSaveLocked()
}

func (d *DB) RegisterMasterFunction(name, signature, definition string) (uint64, error) {
	d.masterMu.Lock()
	defer d.masterMu.Unlock()
	for i := range d.master.Functions {
		x := &d.master.Functions[i]
		if x.Name == name {
			x.Signature, x.Definition = signature, definition
			x.Version++
			return x.ObjectID, d.masterSaveLocked()
		}
	}
	id := d.nextObjectIDLocked()
	d.master.Functions = append(d.master.Functions, MasterFunction{ObjectID: id, Name: name, Signature: signature, Definition: definition, Version: 1})
	return id, d.masterSaveLocked()
}

func (d *DB) RemoveMasterFunction(name string) error {
	d.masterMu.Lock()
	defer d.masterMu.Unlock()
	out := d.master.Functions[:0]
	for _, x := range d.master.Functions {
		if x.Name != name {
			out = append(out, x)
		}
	}
	d.master.Functions = out
	return d.masterSaveLocked()
}

func (d *DB) MasterTypes() []MasterType {
	d.masterMu.Lock()
	defer d.masterMu.Unlock()
	if d.master == nil {
		return nil
	}
	return append([]MasterType(nil), d.master.Types...)
}
func (d *DB) MasterSequences() []MasterSequence {
	d.masterMu.Lock()
	defer d.masterMu.Unlock()
	if d.master == nil {
		return nil
	}
	return append([]MasterSequence(nil), d.master.Sequences...)
}
func (d *DB) MasterFunctions() []MasterFunction {
	d.masterMu.Lock()
	defer d.masterMu.Unlock()
	if d.master == nil {
		return nil
	}
	return append([]MasterFunction(nil), d.master.Functions...)
}

// bumpTableVersion increments a table version by qualified/unqualified name.
func (d *DB) bumpTableVersion(table string) error {
	schema, name := "main", table
	if i := strings.IndexByte(table, '.'); i > 0 {
		schema, name = table[:i], table[i+1:]
	}
	return d.BumpMasterTableVersion(schema, name)
}
