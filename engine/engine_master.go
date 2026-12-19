// SPDX-License-Identifier: MIT

package engine

// master.ms is the database registry: spaces, schemas, tables, types,
// sequences, functions and log archive links. Format v2 is a binary MST1
// snapshot with CRC; DDL writes it atomically. Engine files keep physical
// roots and are keyed by object_id.

import (
	"encoding/binary"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

const (
	masterFormatVersion = 4
	masterMagic         = "MST1"
	masterHeaderLen     = 32
)

type MasterSpace struct {
	ID       uint64 `json:"id"`
	Engine   string `json:"engine"`
	Name     string `json:"name"`
	File     string `json:"file"`
	PageSize int    `json:"page_size"`
	Builtin  bool   `json:"builtin"`
	State    string `json:"state"`
	Comment  string `json:"comment,omitempty"`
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
	// Category classifies native functions: type, nemo_row, json_row,
	// fifo_row, log_row, system, or user for CREATE FUNCTION records.
	Category string
	Builtin  bool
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
	NextSpaceID  uint64             `json:"next_space_id,omitempty"`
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
			{ID: 1, Engine: "nemo", Name: "main", File: "main.nm", PageSize: nemoPage, Builtin: true, State: "active"},
			{ID: 2, Engine: "json", Name: "main", File: "main.jb", PageSize: jsonPage, Builtin: true, State: "active"},
			{ID: 3, Engine: "fifo", Name: "main", File: "main.mq", PageSize: fifoPage, Builtin: true, State: "active"},
			{ID: 4, Engine: "log", Name: "main", File: "main.lg", PageSize: 8192, Builtin: true, State: "active"},
		},
		Schemas: []MasterSchema{{
			Name:     "main",
			Defaults: map[string]string{"nemo": "main", "json": "main", "fifo": "main", "log": "main"},
		}},
		NextObjectID: 1,
		NextSpaceID:  5,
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
		w.u64(sp.ID)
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
		w.str(sp.Comment)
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
	// id allocators and object definitions
	w.u64(m.NextObjectID)
	w.u64(m.NextSpaceID)
	w.u32(uint32(len(m.Tables)))
	for _, t := range m.Tables {
		w.u64(t.ObjectID)
		w.str(t.Schema)
		w.str(t.Name)
		w.str(t.Engine)
		w.str(t.Space)
		w.u64(t.Version)
		w.str(t.State)
		w.str(t.Definition)
		w.u32(uint32(len(t.Columns)))
		for _, c := range t.Columns {
			w.str(c.Name)
			w.u16(c.Type)
			w.u32(uint32(c.Length))
			if c.Nullable {
				w.u8(1)
			} else {
				w.u8(0)
			}
		}
	}
	w.u32(uint32(len(m.Types)))
	for _, x := range m.Types {
		w.u64(x.ObjectID)
		w.str(x.Name)
		w.str(x.Definition)
		w.u64(x.Version)
	}
	w.u32(uint32(len(m.Sequences)))
	for _, x := range m.Sequences {
		w.u64(x.ObjectID)
		w.str(x.Name)
		w.i64(x.StartWith)
		w.i64(x.Increment)
		w.i64(x.MinVal)
		w.i64(x.MaxVal)
		if x.Cycle {
			w.u8(1)
		} else {
			w.u8(0)
		}
		w.u64(x.Version)
	}
	w.u32(uint32(len(m.Functions)))
	for _, x := range m.Functions {
		w.u64(x.ObjectID)
		w.str(x.Name)
		w.str(x.Signature)
		w.str(x.Definition)
		w.u64(x.Version)
		w.str(x.Category)
		if x.Builtin {
			w.u8(1)
		} else {
			w.u8(0)
		}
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
		sp.ID = r.u64()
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
		if sp.Comment, err = r.str(); err != nil {
			return nil, err
		}
		if sp.ID == 0 {
			return nil, fmt.Errorf("master.ms: space %s.%s has no id", sp.Engine, sp.Name)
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
	m.NextObjectID = r.u64()
	m.NextSpaceID = r.u64()
	tc := int(r.u32())
	for i := 0; i < tc; i++ {
		var t MasterTable
		var err error
		t.ObjectID = r.u64()
		if t.Schema, err = r.str(); err != nil {
			return nil, err
		}
		if t.Name, err = r.str(); err != nil {
			return nil, err
		}
		if t.Engine, err = r.str(); err != nil {
			return nil, err
		}
		if t.Space, err = r.str(); err != nil {
			return nil, err
		}
		t.Version = r.u64()
		if t.State, err = r.str(); err != nil {
			return nil, err
		}
		if t.Definition, err = r.str(); err != nil {
			return nil, err
		}
		cc := int(r.u32())
		t.Columns = make([]MasterColumn, 0, cc)
		for j := 0; j < cc; j++ {
			var c MasterColumn
			if c.Name, err = r.str(); err != nil {
				return nil, err
			}
			c.Type = r.u16()
			c.Length = int(r.u32())
			c.Nullable = r.u8() != 0
			t.Columns = append(t.Columns, c)
		}
		m.Tables = append(m.Tables, t)
	}
	typCount := int(r.u32())
	for i := 0; i < typCount; i++ {
		var x MasterType
		var err error
		x.ObjectID = r.u64()
		if x.Name, err = r.str(); err != nil {
			return nil, err
		}
		if x.Definition, err = r.str(); err != nil {
			return nil, err
		}
		x.Version = r.u64()
		m.Types = append(m.Types, x)
	}
	seqCount := int(r.u32())
	for i := 0; i < seqCount; i++ {
		var x MasterSequence
		var err error
		x.ObjectID = r.u64()
		if x.Name, err = r.str(); err != nil {
			return nil, err
		}
		x.StartWith = r.i64()
		x.Increment = r.i64()
		x.MinVal = r.i64()
		x.MaxVal = r.i64()
		x.Cycle = r.u8() != 0
		x.Version = r.u64()
		m.Sequences = append(m.Sequences, x)
	}
	fnCount := int(r.u32())
	for i := 0; i < fnCount; i++ {
		var x MasterFunction
		var err error
		x.ObjectID = r.u64()
		if x.Name, err = r.str(); err != nil {
			return nil, err
		}
		if x.Signature, err = r.str(); err != nil {
			return nil, err
		}
		if x.Definition, err = r.str(); err != nil {
			return nil, err
		}
		x.Version = r.u64()
		if x.Category, err = r.str(); err != nil {
			return nil, err
		}
		x.Builtin = r.u8() != 0
		m.Functions = append(m.Functions, x)
	}
	m.normalizeCounters()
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

// spacePageDefault returns the engine page size, overridden by the DSN page
// size option for that engine when one was supplied.
func (d *DB) spacePageDefault(engine string) int {
	switch engine {
	case "nemo":
		if d.nemoPageSizeOption != 0 {
			return d.nemoPageSizeOption
		}
	case "json":
		if d.jsonPageSizeOption != 0 {
			return d.jsonPageSizeOption
		}
	case "fifo":
		if d.fifoPageSizeOption != 0 {
			return d.fifoPageSizeOption
		}
	}
	return defaultSpacePage(engine)
}

// masterSpaceName returns the registered space name for an id, or "main".
func (d *DB) masterSpaceName(engine string, id uint64) string {
	d.masterMu.Lock()
	defer d.masterMu.Unlock()
	if d.master != nil {
		for _, sp := range d.master.Spaces {
			if sp.Engine == engine && sp.ID == id {
				return sp.Name
			}
		}
	}
	return "main"
}

// masterSpaceByName returns one registered space record.
func (d *DB) masterSpaceByName(engine, name string) (MasterSpace, bool) {
	d.masterMu.Lock()
	defer d.masterMu.Unlock()
	if d.master == nil {
		return MasterSpace{}, false
	}
	for _, sp := range d.master.Spaces {
		if sp.Engine == engine && sp.Name == name {
			return sp, true
		}
	}
	return MasterSpace{}, false
}

// engineHasTable reports whether a JSON/FIFO space engine already holds a
// registered table (used by the DDL crash-window repair).
func (d *DB) engineHasTable(mt MasterTable) bool {
	sp, ok := d.masterSpaceByName(mt.Engine, mt.Space)
	if !ok {
		return false
	}
	switch mt.Engine {
	case "json":
		eng, err := d.jsonSpaceEngine(sp)
		if err != nil {
			return false
		}
		eng.readMu.RLock()
		defer eng.readMu.RUnlock()
		_, ok := eng.collections[mt.Name]
		return ok
	case "fifo":
		eng, err := d.fifoSpaceEngine(sp)
		if err != nil {
			return false
		}
		eng.readMu.RLock()
		defer eng.readMu.RUnlock()
		_, ok := eng.queues[mt.Name]
		return ok
	}
	return true
}

// masterSpaceForTable resolves the space record that owns a registered table.
func (d *DB) masterSpaceForTable(engine, name string) (MasterSpace, bool) {
	d.masterMu.Lock()
	defer d.masterMu.Unlock()
	if d.master == nil {
		return MasterSpace{}, false
	}
	bare := strings.TrimPrefix(name, "main.")
	for _, mt := range d.master.Tables {
		if mt.Engine != engine {
			continue
		}
		if mt.Name != bare && masterTableInternalName(mt) != name {
			continue
		}
		for _, sp := range d.master.Spaces {
			if sp.Engine == mt.Engine && sp.Name == mt.Space {
				return sp, true
			}
		}
	}
	return MasterSpace{}, false
}

// masterSpaceID returns a registered space id, or 0 when absent.
func (d *DB) masterSpaceID(engine, name string) uint64 {
	d.masterMu.Lock()
	defer d.masterMu.Unlock()
	if d.master == nil {
		return 0
	}
	if id, ok := d.master.spaceID(engine, name); ok {
		return id
	}
	return 0
}

// spaceID resolves a registered space ID by engine and name.
func (m *masterCatalog) spaceID(engine, name string) (uint64, bool) {
	for _, sp := range m.Spaces {
		if sp.Engine == engine && sp.Name == name {
			return sp.ID, true
		}
	}
	return 0, false
}

// normalizeCounters keeps the allocators ahead of every registered object so
// a catalog written without them never reuses an ID.
func (m *masterCatalog) normalizeCounters() {
	var maxObject, maxSpace uint64
	for _, t := range m.Tables {
		if t.ObjectID > maxObject {
			maxObject = t.ObjectID
		}
	}
	for _, x := range m.Types {
		if x.ObjectID > maxObject {
			maxObject = x.ObjectID
		}
	}
	for _, x := range m.Sequences {
		if x.ObjectID > maxObject {
			maxObject = x.ObjectID
		}
	}
	for _, x := range m.Functions {
		if x.ObjectID > maxObject {
			maxObject = x.ObjectID
		}
	}
	for _, sp := range m.Spaces {
		if sp.ID > maxSpace {
			maxSpace = sp.ID
		}
	}
	if maxObject > 0 && m.NextObjectID <= maxObject {
		m.NextObjectID = maxObject + 1
	}
	if maxSpace > 0 && m.NextSpaceID <= maxSpace {
		m.NextSpaceID = maxSpace + 1
	}
	if m.NextObjectID == 0 {
		m.NextObjectID = 1
	}
	if m.NextSpaceID == 0 {
		m.NextSpaceID = 1
	}
}

func (d *DB) nextSpaceIDLocked() uint64 {
	if d.master.NextSpaceID == 0 {
		d.master.NextSpaceID = 1
		for _, sp := range d.master.Spaces {
			if sp.ID >= d.master.NextSpaceID {
				d.master.NextSpaceID = sp.ID + 1
			}
		}
	}
	id := d.master.NextSpaceID
	d.master.NextSpaceID++
	return id
}

func (d *DB) CreateSpace(engine, name string, page int, comment ...string) error {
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
		page = d.spacePageDefault(engine)
	}
	if err := validateSpacePage(page); err != nil {
		return err
	}
	cmt := ""
	if len(comment) > 0 {
		cmt = comment[0]
	}
	d.masterMu.Lock()
	defer d.masterMu.Unlock()
	if d.findSpaceLocked(engine, name) >= 0 {
		return wrapError(ErrorAlreadyExists, ErrAlreadyExists, "space %s.%s already exists", engine, name)
	}
	d.master.Spaces = append(d.master.Spaces, MasterSpace{
		ID: d.nextSpaceIDLocked(), Engine: engine, Name: name, File: name + spaceExt(engine), PageSize: page, State: "empty", Comment: cmt,
	})
	d.invalidateFileCache()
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
	for _, t := range d.master.Tables {
		if t.Engine == engine && t.Space == name {
			return fmt.Errorf("space %s.%s is not empty: table %s.%s lives in it", engine, name, t.Schema, t.Name)
		}
	}
	file := d.master.Spaces[i].File
	d.master.Spaces = append(d.master.Spaces[:i], d.master.Spaces[i+1:]...)
	if err := d.masterSaveLocked(); err != nil {
		return err
	}
	if file != "" {
		_ = os.Remove(filepath.Join(d.dir, file))
	}
	d.invalidateFileCache()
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
	for _, t := range d.master.Tables {
		if t.Engine == engine && t.Space == name {
			return fmt.Errorf("space %s.%s is not empty: table %s.%s lives in it", engine, name, t.Schema, t.Name)
		}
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
		page = d.spacePageDefault(as)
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
	for _, t := range d.master.Tables {
		if t.Engine == engine && t.Space == name {
			return fmt.Errorf("space %s.%s is not empty: table %s.%s lives in it", engine, name, t.Schema, t.Name)
		}
	}
	for _, sc := range d.master.Schemas {
		if sc.Defaults[engine] == name {
			return fmt.Errorf("space %s.%s is the default space of schema %q; detach it first", engine, name, sc.Name)
		}
	}
	sp := &d.master.Spaces[i]
	oldFile := sp.File
	sp.Engine = as
	sp.PageSize = page
	sp.File = name + spaceExt(as)
	if err := d.masterSaveLocked(); err != nil {
		return err
	}
	if oldFile != "" {
		_ = os.Remove(filepath.Join(d.dir, oldFile))
	}
	d.invalidateFileCache()
	return nil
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

// LogArchiveIssues reports master archive records whose local archive table is
// missing. ROTATE is idempotent, so a mismatch points at a lost file or a
// half-copied database rather than normal operation.
func (d *DB) LogArchiveIssues() []string {
	var out []string
	for _, a := range d.LogArchives("") {
		eng, err := d.logEngineAt(filepath.Join(d.dir, a.File))
		if err != nil {
			out = append(out, fmt.Sprintf("%s: %v", a.Archive, err))
			continue
		}
		if _, ok := eng.Table(a.Archive); !ok {
			out = append(out, fmt.Sprintf("archive %s missing from %s", a.Archive, a.File))
		}
	}
	return out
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

// AutoMountSQLite returns the effective mount limit from nemo.cnf (or the
// explicit OpenOptions override), clamped to the supported range.
func (d *DB) AutoMountSQLite() int {
	n := d.autoMountSQLite
	if n < 0 {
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

// SpaceFileSize reports a registered space file's size in bytes (0 when the
// file does not exist yet).
func (d *DB) SpaceFileSize(engine, name string) int64 {
	for _, sp := range d.MasterSpaces() {
		if sp.Engine == engine && sp.Name == name {
			st, err := os.Stat(filepath.Join(d.dir, sp.File))
			if err != nil {
				return 0
			}
			return st.Size()
		}
	}
	return 0
}

// engineSpaceBytes sums the registered space files of one engine.
func (d *DB) engineSpaceBytes(engine string) int64 {
	var total int64
	for _, sp := range d.MasterSpaces() {
		if sp.Engine != engine {
			continue
		}
		st, err := os.Stat(filepath.Join(d.dir, sp.File))
		if err == nil {
			total += st.Size()
		}
	}
	return total
}

// SpaceFileSizeTotal sums every registered space file.
func (d *DB) SpaceFileSizeTotal() int64 {
	var total int64
	for _, sp := range d.MasterSpaces() {
		st, err := os.Stat(filepath.Join(d.dir, sp.File))
		if err == nil {
			total += st.Size()
		}
	}
	return total
}

// ArchiveFiles lists the on-disk files owned by this database: the registry,
// the checkpoint record, every master-registered space file and LOG archive
// file. Unregistered files that merely share an engine extension stay out.
func (d *DB) ArchiveFiles() []string {
	d.masterMu.Lock()
	defer d.masterMu.Unlock()
	seen := map[string]bool{}
	add := func(name string) {
		if name != "" {
			seen[name] = true
		}
	}
	add("master.ms")
	add("master.nm")
	add("nemo.cnf")
	add("main.kv")
	// KV is a single append-only AOF file with no space registry entry.
	if d.master != nil {
		for _, sp := range d.master.Spaces {
			add(sp.File)
		}
		for _, a := range d.master.LogArchives {
			add(a.File)
		}
	}
	out := make([]string, 0, len(seen))
	for name := range seen {
		out = append(out, name)
	}
	sort.Strings(out)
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

// RegisterMasterTable adds or updates an active table definition. Object IDs
// are stable.
func (d *DB) RegisterMasterTable(schema, name, engine, space, definition string, cols []Column) (uint64, error) {
	return d.RegisterMasterTableState(schema, name, engine, space, definition, "active", cols)
}

// RegisterMasterTableState is RegisterMasterTable with an explicit lifecycle
// state. Physical creation registers "creating" first and flips it to
// "active" once the local catalog holds the object.
func (d *DB) RegisterMasterTableState(schema, name, engine, space, definition, state string, cols []Column) (uint64, error) {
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
			t.State = state
			t.Engine, t.Space, t.Definition, t.Columns = engine, space, definition, mcols
			if err := d.masterSaveLocked(); err != nil {
				return 0, err
			}
			return t.ObjectID, nil
		}
	}
	id := d.master.NextObjectID
	d.master.NextObjectID++
	d.master.Tables = append(d.master.Tables, MasterTable{ObjectID: id, Schema: schema, Name: name, Engine: engine, Space: space, Version: 1, State: state, Definition: definition, Columns: mcols})
	if err := d.masterSaveLocked(); err != nil {
		return 0, err
	}
	return id, nil
}

// repairMasterStates resolves DDL crash windows at open: a "creating" table
// with a local object is activated, one without is dropped from the registry;
// an "active" table with no local object refuses the open.
func (d *DB) repairMasterStates() error {
	if d.master == nil {
		return nil
	}
	type change struct {
		schema, name, state string
	}
	var changes []change
	for _, mt := range d.master.Tables {
		switch mt.Engine {
		case "nemo":
			t := d.tables[masterTableInternalName(mt)]
			switch mt.State {
			case "creating":
				if t != nil && t.ObjectID == mt.ObjectID {
					changes = append(changes, change{mt.Schema, mt.Name, "active"})
				} else {
					changes = append(changes, change{mt.Schema, mt.Name, "drop"})
				}
			case "active":
				if t == nil {
					return fmt.Errorf("master table %s.%s has no local object in space %s", mt.Schema, mt.Name, mt.Space)
				}
				if t.ObjectID == 0 {
					t.ObjectID = mt.ObjectID
				}
			}
		case "json", "fifo":
			if mt.State != "creating" {
				continue
			}
			if d.engineHasTable(mt) {
				changes = append(changes, change{mt.Schema, mt.Name, "active"})
			} else {
				changes = append(changes, change{mt.Schema, mt.Name, "drop"})
			}
		}
	}
	if len(changes) == 0 {
		return nil
	}
	if d.readOnly {
		return wrapError(ErrorNeedsRecovery, ErrNeedsRecovery, "database has %d pending DDL record(s); open writable once", len(changes))
	}
	for _, c := range changes {
		if c.state == "drop" {
			if err := d.RemoveMasterTable(c.schema, c.name); err != nil {
				return err
			}
			continue
		}
		if err := d.SetMasterTableState(c.schema, c.name, c.state); err != nil {
			return err
		}
	}
	return nil
}

// SetMasterSpaceState flips a registered space's lifecycle state.
func (d *DB) SetMasterSpaceState(engine, name, state string) error {
	d.masterMu.Lock()
	defer d.masterMu.Unlock()
	if d.master == nil {
		return fmt.Errorf("master catalog is not loaded")
	}
	i := d.findSpaceLocked(engine, name)
	if i < 0 {
		return wrapError(ErrorNotFound, ErrNotFound, "space %s.%s does not exist", engine, name)
	}
	d.master.Spaces[i].State = state
	return d.masterSaveLocked()
}

// setSpaceStateByTables refines a space's state from its registered tables.
func (d *DB) setSpaceStateByTables(engine, name string) error {
	d.masterMu.Lock()
	defer d.masterMu.Unlock()
	if d.master == nil {
		return nil
	}
	i := d.findSpaceLocked(engine, name)
	if i < 0 || d.master.Spaces[i].Builtin {
		return nil
	}
	state := "empty"
	for _, t := range d.master.Tables {
		if t.Engine == engine && t.Space == name {
			state = "active"
			break
		}
	}
	if d.master.Spaces[i].State == state {
		return nil
	}
	d.master.Spaces[i].State = state
	return d.masterSaveLocked()
}

// SetMasterTableState flips a registered table's lifecycle state.
func (d *DB) SetMasterTableState(schema, name, state string) error {
	d.masterMu.Lock()
	defer d.masterMu.Unlock()
	if d.master == nil {
		return fmt.Errorf("master catalog is not loaded")
	}
	for i := range d.master.Tables {
		t := &d.master.Tables[i]
		if t.Schema == schema && t.Name == name {
			t.State = state
			return d.masterSaveLocked()
		}
	}
	return wrapError(ErrorNotFound, ErrNotFound, "table %q is not registered", name)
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
			if x.Builtin {
				return 0, wrapError(ErrorAlreadyExists, ErrAlreadyExists, "function %q is a builtin", name)
			}
			x.Signature, x.Definition = signature, definition
			x.Version++
			x.Category = "user"
			return x.ObjectID, d.masterSaveLocked()
		}
	}
	id := d.nextObjectIDLocked()
	d.master.Functions = append(d.master.Functions, MasterFunction{ObjectID: id, Name: name, Signature: signature, Definition: definition, Version: 1, Category: "user"})
	return id, d.masterSaveLocked()
}

func (d *DB) RemoveMasterFunction(name string) error {
	d.masterMu.Lock()
	defer d.masterMu.Unlock()
	for _, x := range d.master.Functions {
		if x.Name == name && x.Builtin {
			return wrapError(ErrorInvalid, ErrInvalid, "function %q is a builtin and cannot be dropped", name)
		}
	}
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
