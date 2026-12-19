// SPDX-License-Identifier: MIT

package engine

// DB is the paged, binary-compatible embedded engine. Its on-disk layout
// follows the legacy reference implementation: data.nm contains 8192-byte pages,
// page 0 is the DatabaseHeader, SQL state lives in an NST1 metadata page chain
// and the catalog in an NCAT1 chain.

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

const (
	flagCommitted uint8 = 1 << 0
	flagDeleted   uint8 = 1 << 1
)

type Row []Value

// Table mirrors nemo::api::TableData.
type Table struct {
	mu   sync.RWMutex
	Name string
	Cols []Column
	// Rows holds decoded row values for private transaction views and for
	// rows already loaded into the shared window. Shared tables keep only
	// handles (RecordIDs/RowIDs/Flags); values are loaded on demand by rowAt.
	Rows      []Row
	Flags     []uint8
	RecordIDs []RecordID
	// db is set on shared tables and lets rowAt resolve a logical row id to
	// its disk page through the bounded row window.
	db *DB
	// pf is the PagedFile holding this table's pages; one file per NEMO
	// space. It stays fixed for the table's lifetime.
	pf *PagedFile
	// SpaceID is the master-assigned space this table lives in.
	SpaceID uint64
	// ObjectID is the master-assigned stable identity of this table.
	ObjectID uint64
	// base backs a lazy transaction view. Unmaterialized rows resolve through
	// the version store at snapshotTS.
	base       *Table
	snapshotTS uint64
	// RowIDs gives every logical row a stable identity across DML. Rows that
	// are DELETEd keep their id so a snapshot taken before the delete can
	// still recover the old version from the version chain.
	RowIDs []uint64
	mvcc   *rowVersionStore
	// dirty records the logical rows this private view actually changed. A
	// snapshot view can differ from shared state because of other commits;
	// only explicitly changed rows may be published by this transaction.
	dirty        map[uint64]bool
	RootPage     uint64
	Comment      string
	UniqueGroups [][]string
	PrimaryKey   []string
	JSON         *JSONTableDef
	AutoColIdx   uint64
	AutoSeqName  string
	// indexCache maps index name -> key -> rowIDs. It is built once and then
	// maintained incrementally by DML, so a point lookup never rebuilds it.
	indexCache map[string]map[string][]uint64
	// rowPos maps RowID -> slice position for index candidate materialization.
	// It is maintained with the same deltas as indexCache.
	rowPos      map[uint64]int
	rowPosValid bool
	// uniqueKeys caches each unique group's key set so batch INSERT stays O(1)
	// per candidate row instead of rescanning every visible row (O(N²) imports).
	uniqueKeys       map[string]map[string]struct{}
	pageCacheCurrent bool
	// External marks a read-only table backed by an attached SQLite file.
	External       bool
	external       *sqliteTable
	externalLoaded bool
}

// Result mirrors the minimal part of sql.Result.
type Result struct {
	RowsAffected int64
	LastInsertID int64
	// RowIndices identifies rows changed by INSERT/INSERT ... RETURNING.
	RowIndices []int
}

// ResultSet is a materialized SELECT result.
type ResultSet struct {
	Columns     []string
	ColumnTypes []Type
	Rows        []Row
}

// ensureColumnTypes derives result column types from the first row when the
// executor did not provide declared types.
func (rs *ResultSet) ensureColumnTypes() {
	if len(rs.ColumnTypes) > 0 || len(rs.Rows) == 0 {
		return
	}
	for _, v := range rs.Rows[0] {
		rs.ColumnTypes = append(rs.ColumnTypes, v.Kind)
	}
}

// DB is an embedded database handle; it is safe for concurrent use.
type DB struct {
	dir         string
	nemoConfig  NemoConfig
	timezoneLoc *time.Location
	nemo        *nemoSpace
	nemoSpaces  map[string]*nemoSpace
	mu          sync.RWMutex
	txMu        sync.Mutex // guards nextTx; independent of mu to avoid lock inversion
	writeMu     sync.Mutex // serializes publish critical sections only
	// commitTS is the newest timestamp visible to new snapshots. publishTS is
	// the newest timestamp whose row versions have been installed in memory.
	// A reader whose snapshot is older than publishTS uses the version chain
	// instead of the shared row slices, closing the pre-commit visibility gap.
	commitTS  uint64
	publishTS uint64
	// visMu/completed let the visibility watermark advance only across a
	// contiguous prefix of committed timestamps. A transaction that publishes
	// ts=2 cannot expose another transaction's still-open ts=1.
	visMu     sync.Mutex
	completed map[uint64]bool
	active    *activeSnapshots
	wal       *walManager
	walTxn    uint64 // transaction whose page writes are being persisted
	tables    map[string]*Table
	sequences map[string]*Sequence
	views     map[string]string
	indexes   map[string]*IndexMeta
	// pendingIndexRoots holds B+ tree roots built by an in-flight commit.
	// They are published to indexes only after the WAL commit record is
	// durable, so an aborted transaction cannot expose its tree.
	pendingIndexRoots map[string]uint64
	// pendingIndexOps are incremental B+ tree updates for the in-flight
	// commit; applied when the delta is small enough to maintain the trees.
	pendingIndexOps    map[string][]indexDeltaOp
	incrementalIndexes bool
	// pendingVersionEntries holds encoded version deltas for the in-flight
	// commit, written into the version page chain by persistPagesWith.
	pendingVersionEntries []versionLogEntry
	pendingVersionRoot    uint64
	versionLogRoot        uint64
	persistVersions       bool
	skipIndexRebuild      bool
	// constraints holds column CHECK/FK definitions. They are serialized in
	// the state payload and commit with the table metadata.
	constraints      map[string][]columnConstraint
	contentVersion   uint64
	errorLogOn       atomic.Bool
	pointPrecision   atomic.Int32
	decimalPrecision atomic.Int32
	// lengthStrict is the @@length_strict switch: on (default) raises
	// value-too-long, off silently truncates CHAR/VARCHAR/BYTEA values.
	lengthStrict atomic.Bool
	// engineIdleTime is the @@engine_idle_time value in seconds. It controls
	// how long the managed runtime keeps the engine open after its last
	// reference is closed; zero closes immediately.
	engineIdleTime atomic.Int64
	// json engine is opened lazily; jsonMu guards the lazy open.
	jsonMu             sync.Mutex
	jsonEng            *jsonEngine
	jsonSpaceEngs      map[uint64]*jsonEngine
	jsonPageSizeOption int
	nemoPageSizeOption int
	fifoMu             sync.Mutex
	fifoEng            *fifoEngine
	fifoSpaceEngs      map[uint64]*fifoEngine
	fifoPageSizeOption int
	kvMu               sync.Mutex
	kvTable            *KVTableStore
	kvFsyncGate        atomic.Int32
	kvGarbagePercent   int
	logMu              sync.Mutex
	logEng             *logEngine
	logEngs            map[string]*logEngine
	masterMu           sync.Mutex
	master             *masterCatalog
	hostFuncs          *hostFuncRegistry
	// jsonPlannerHook is a test-only observation hook for index planning.
	jsonPlannerHook func(coll string, candidates int)
	errLog          *errorLogger
	// rows is the bounded LRU window of decoded rows. Shared tables resolve
	// rowAt() through it so resident row values stay O(buffer pool).
	rows            *rowWindow
	rowWindow       int
	autoMountSQLite int
	readOnly        bool
	lock            *dbLock
	schemas         map[string]uint32 // schema name -> catalog schema id
	externalSchemas map[string]bool
	externalSources []*sqliteSource
	// statCache memoizes engine-file existence probes used by every SELECT
	// (os.Stat on Windows costs tens of microseconds). DDL invalidates it.
	statMu         sync.Mutex
	statCache      map[string]bool
	enums          map[string]*EnumDef
	passwordSalt   string
	secretsVisible atomic.Bool
	currentSchema  string
	nextTx         uint64
	closed         bool
	// readHook is a test-only hook invoked at the start of readTable. It stays
	// nil in production and lets a test inject a commit between a statement's
	// FROM scan and a later index probe to verify snapshot consistency.
	readHook func(table string)
	// orphanObjects lists local catalog object ids that master does not
	// know about. They are skipped with a warning, never deleted.
	orphanObjects []uint64
	// healthIssues is the startup consistency check snapshot.
	healthIssues []string
}

// OpenOptions controls how a database is opened.
type OpenOptions struct {
	// ReadOnly forbids all writes, including checkpoint and recovery replay.
	ReadOnly bool
	// Lock is retained for source compatibility. Writable and read-only opens
	// take the process lock by default; use NoLock only for tooling that owns
	// external coordination.
	Lock bool
	// NoLock skips the process lock. Only callers that already coordinate
	// access to the directory should set it.
	NoLock bool
	// PersistVersions writes MVCC version chains to a version log page chain
	// and restores them on reopen. Off by default: the rewrite cost is high
	// for write-heavy workloads and this is an opt-in capability of the
	// post-separation engine.
	PersistVersions bool
	// RowWindowCapacity bounds how many decoded rows stay resident. Zero uses
	// the default. This is the coarse-grained storage model's memory ceiling:
	// resident rows no longer grow with table size.
	RowWindowCapacity int
	// NemoPageSize sets data.nm's page size when the file is first created.
	// Zero uses the 8192 default; existing files keep their header value.
	NemoPageSize int
	// JSONPageSize sets json.nm's page size when the file is first created.
	// Zero uses the 1536 default; existing files keep their header value.
	JSONPageSize int
	// FifoPageSize sets fifo.nm's page size when the file is first created.
	// Zero uses the 1024 default; existing files keep their header value.
	FifoPageSize int
	// AutoMountSQLite is the maximum number of .db files to mount at Open.
	// It is fixed at database creation; zero disables mounting.
	AutoMountSQLite    int
	AutoMountSQLiteSet bool
	// HostFunctions are Go callbacks available to SQL in this database. They
	// are process-local and must be registered again on every Open.
	HostFunctions []HostFunctionSpec
}

// Open opens or creates a database directory. The directory contains data.nm,
// wal/ and (after a checkpoint) master.nm, matching py-nemo's layout.
func Open(dir string) (*DB, error) {
	return OpenWithOptions(dir, OpenOptions{})
}

// OpenWithOptions opens a database with explicit read-only and locking modes.
func OpenWithOptions(dir string, opts OpenOptions) (*DB, error) {
	if dir == "" {
		return nil, wrapError(ErrorInvalid, ErrInvalid, "database directory is empty")
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, err
	}

	var lock *dbLock
	if !opts.NoLock {
		var err error
		lock, err = acquireDBLock(dir)
		if err != nil {
			return nil, err
		}
	}
	fail := func(err error) (*DB, error) {
		if lock != nil {
			_ = lock.release()
		}
		return nil, err
	}
	dataPath := filepath.Join(dir, "main.nm")
	fresh := false
	if st, statErr := os.Stat(dataPath); statErr == nil {
		if st.Size() == 0 {
			fresh = true
			_ = os.Remove(dataPath)
		}
	} else if os.IsNotExist(statErr) {
		fresh = true
	}
	if opts.ReadOnly && fresh {
		return fail(wrapError(ErrorNotFound, ErrNotFound, "database %q does not exist", dir))
	}
	cfg, _, cfgErr := ReadNemoConfig(dir)
	if cfgErr != nil {
		return fail(cfgErr)
	}
	timezoneLoc, tzErr := nemoTimezoneLocation(cfg.Timezone)
	if tzErr != nil {
		return fail(tzErr)
	}
	eagerJSON := opts.JSONPageSize > 0
	eagerFifo := opts.FifoPageSize > 0
	opts = mergeNemoConfig(opts, cfg)
	var pf *PagedFile
	var err error
	if fresh {
		pageSize := opts.NemoPageSize
		if pageSize == 0 {
			pageSize = 8192
		}
		pf, err = createPagedFileSized(dataPath, pageSize)
	} else {
		pf, err = openPagedFile(dataPath)
	}
	if err != nil {
		return fail(err)
	}
	configurePageCache(pf, "nemo")
	d := &DB{
		dir:                dir,
		nemoConfig:         cfg,
		timezoneLoc:        timezoneLoc,
		nemo:               &nemoSpace{name: "main", file: "main.nm", pageSize: pf.pageSize, pf: pf},
		nemoSpaces:         make(map[string]*nemoSpace),
		tables:             make(map[string]*Table),
		sequences:          make(map[string]*Sequence),
		views:              make(map[string]string),
		indexes:            make(map[string]*IndexMeta),
		pendingIndexRoots:  make(map[string]uint64),
		schemas:            map[string]uint32{"main": 1},
		externalSchemas:    make(map[string]bool),
		enums:              make(map[string]*EnumDef),
		currentSchema:      "main",
		active:             newActiveSnapshots(),
		completed:          make(map[uint64]bool),
		constraints:        make(map[string][]columnConstraint),
		readOnly:           opts.ReadOnly,
		lock:               lock,
		persistVersions:    opts.PersistVersions,
		versionLogRoot:     pf.header.VersionLogRoot,
		contentVersion:     pf.header.ContentVersion,
		jsonPageSizeOption: opts.JSONPageSize,
		jsonSpaceEngs:      make(map[uint64]*jsonEngine),
		fifoSpaceEngs:      make(map[uint64]*fifoEngine),
		nemoPageSizeOption: opts.NemoPageSize,
		fifoPageSizeOption: opts.FifoPageSize,
		errLog:             newErrorLogger(dir),
		rowWindow:          opts.RowWindowCapacity,
		rows:               newRowWindow(opts.RowWindowCapacity),
		autoMountSQLite:    opts.AutoMountSQLite,
		logEngs:            make(map[string]*logEngine),
		hostFuncs:          newHostFuncRegistry(),
	}
	d.nemoSpaces["main"] = d.nemo
	d.kvFsyncGate.Store(8)
	d.kvGarbagePercent = cfg.KVGarbagePercent
	d.errorLogOn.Store(pf.header.Flags&headerFlagErrorLogDisabled == 0)
	d.pointPrecision.Store(6)
	d.decimalPrecision.Store(8)
	d.lengthStrict.Store(true)
	d.engineIdleTime.Store(DefaultEngineIdleTime)
	mcat, merr := loadMaster(dir, opts)
	if merr != nil {
		return fail(merr)
	}
	d.master = mcat
	if id, ok := mcat.spaceID("nemo", "main"); ok {
		d.nemo.id = id
	}
	if err := d.openNemoSpaces(); err != nil {
		return fail(err)
	}
	for _, fn := range opts.HostFunctions {
		if err := d.registerHostFunction(fn); err != nil {
			return fail(err)
		}
	}
	cleanup := func(err error) (*DB, error) {
		d.closeExternal()
		if d.errLog != nil {
			_ = d.errLog.close()
		}
		if d.wal != nil {
			_ = d.wal.close()
		}
		_ = pf.close()
		return fail(err)
	}
	if fresh {
		salt, err := generateCipher(16)
		if err != nil {
			return cleanup(err)
		}
		d.passwordSalt = salt
	}
	wm, err := newWALManager(filepath.Join(dir, "wal"), walPrefixNemo)
	if err != nil {
		_ = pf.close()
		return fail(err)
	}
	d.wal = wm
	if opts.ReadOnly {
		needsRecovery, err := walNeedsRecovery(dir)
		if err != nil {
			return cleanup(err)
		}
		if needsRecovery {
			return cleanup(wrapError(ErrorNeedsRecovery, ErrNeedsRecovery, "WAL contains unapplied records"))
		}
		if err := d.loadPages(); err != nil {
			return cleanup(err)
		}
	} else {
		if !fresh {
			if err := recoverWAL(wm, d.recoverySpace); err != nil {
				return cleanup(err)
			}
			if err := d.loadPages(); err != nil {
				return cleanup(err)
			}
		} else if err := d.persistPages(); err != nil {
			return cleanup(err)
		}
	}
	if err := d.repairMasterStates(); err != nil {
		return cleanup(err)
	}
	if !d.readOnly {
		if err := d.syncBuiltinFunctions(); err != nil {
			return cleanup(err)
		}
	}
	if n := len(d.orphanObjects); n > 0 {
		d.logError(nil, "orphan", fmt.Errorf("%d local object(s) not registered in master; left untouched", n))
	}
	d.healthIssues = d.HealthIssues()
	lastStartupHealth.Store(HealthRecord{Path: dir, Issues: append([]string(nil), d.healthIssues...)})
	// Sidecars load after NST1 has populated tables and indexes. Logical row
	// ids must be restored before index roots, otherwise a B+ tree would
	// resolve to different rows after reopen.
	// Restore the MVCC watermark before replaying the version log so the
	// recovered begin/end timestamps remain visible.
	atomic.StoreUint64(&d.commitTS, pf.header.CommitTS)
	atomic.StoreUint64(&d.publishTS, pf.header.PublishTS)
	if err := d.loadVersionLog(); err != nil {
		return cleanup(err)
	}
	// Load the free page bitmap after WAL recovery: redo may have rewritten
	// bitmap pages, and the header root is only final once recovery completes.
	// legacy databases without a bitmap chain simply yield an empty free set.
	if err := pf.initFreePages(); err != nil {
		return cleanup(err)
	}
	d.installWALHooks()
	if max := wm.maxTransactionID(); max > d.nextTx {
		d.nextTx = max
	}
	if !opts.ReadOnly && !fresh {
		// B+ tree pages and their roots share one durability model: tree pages
		// are WAL-logged before commit and the roots are published after it.
		// WAL replay restores the tree images; rebuilding here would double-
		// free pages before the bitmap is refreshed.
		d.mu.Lock()
		ckptErr := d.checkpointLocked(false)
		d.mu.Unlock()
		if ckptErr != nil {
			return cleanup(fmt.Errorf("checkpoint after recovery: %w", ckptErr))
		}
	}
	if d.passwordSalt == "" {
		salt, err := generateCipher(16)
		if err != nil {
			return cleanup(err)
		}
		d.passwordSalt = salt
		if !opts.ReadOnly {
			if err := d.persistPages(); err != nil {
				return cleanup(err)
			}
		}
	}
	if err := d.attachSQLiteSchemas(); err != nil {
		return cleanup(err)
	}
	// 新建库时显式指定了 JsonPageSize：立刻建出空的 json.nm，让页大小随文件
	// header 持久化，后续会话无需再传 DSN 选项。
	if fresh && !opts.ReadOnly && eagerJSON {
		if _, err := d.JSONEngine(); err != nil {
			return cleanup(err)
		}
	}
	if fresh && !opts.ReadOnly && eagerFifo {
		if _, err := d.FIFOEngine(); err != nil {
			return cleanup(err)
		}
	}
	if fresh && !opts.ReadOnly {
		if err := writeDefaultNemoConfig(dir, opts.AutoMountSQLite); err != nil {
			return cleanup(err)
		}
	}
	return d, nil
}

// SetCurrentSchema changes the fallback schema for unqualified reads on this
// handle. It is session state, not persisted; the CLI exposes it via .use.
func (d *DB) SetCurrentSchema(schema string) {
	d.mu.Lock()
	d.currentSchema = strings.ToLower(schema)
	d.mu.Unlock()
}

func (d *DB) currentSchemaName() string {
	d.mu.RLock()
	defer d.mu.RUnlock()
	if d.currentSchema == "" {
		return "main"
	}
	return d.currentSchema
}

func (d *DB) table(name string) (*Table, error) {
	d.mu.RLock()
	defer d.mu.RUnlock()
	t, ok := d.tables[name]
	if !ok {
		return nil, wrapError(ErrorNotFound, ErrNotFound, "table %q does not exist", name)
	}
	if t.External {
		if err := d.ensureExternalTable(t); err != nil {
			return nil, err
		}
	}
	return t, nil
}

// writableTable returns the transaction-private view for DML, or the shared
// table for autocommit. Callers must finish the implicit transaction on error.
func (d *DB) writableTable(name string, tx **Tx) (*Table, error) {
	shared, err := d.table(name)
	if err != nil && !strings.Contains(name, ".") {
		if schema := d.currentSchemaName(); schema != "" && schema != "main" {
			if t, e := d.table(schema + "." + name); e == nil {
				name, shared, err = schema+"."+name, t, nil
			}
		}
	}
	if err != nil {
		return nil, err
	}
	if shared.External {
		return nil, wrapError(ErrorReadOnly, ErrReadOnly, "external SQLite table %q is read-only", name)
	}
	if *tx == nil {
		id := d.allocTxID()
		ts := loadCommitTS(d)
		d.active.add(id, ts)
		*tx = newTx(d, id, true, ts)
	}
	return (*tx).viewFor(name, shared), nil
}

// allocTxID is the single source of transaction identifiers. LSNs are never
// reused as transaction ids; the allocator is seeded from the WAL on Open.
func (d *DB) allocTxID() uint64 {
	d.txMu.Lock()
	defer d.txMu.Unlock()
	d.nextTx++
	return d.nextTx
}

func isRowVisible(flags []uint8, i int) bool {
	if i >= len(flags) {
		return false
	}
	return flags[i]&0x03 == flagCommitted
}

// recoverySpace maps a WAL page-image SpaceID to its PagedFile. It stays
// single-space until NEMO custom space routing lands; unknown IDs fail the
// recovery instead of silently writing to the default file.
func (d *DB) recoverySpace(spaceID uint64) (*PagedFile, error) {
	if d.nemo != nil && d.nemo.id == spaceID {
		return d.nemo.pf, nil
	}
	for _, ns := range d.nemoSpaces {
		if ns.id == spaceID {
			return ns.pf, nil
		}
	}
	return nil, fmt.Errorf("WAL references unknown space %d", spaceID)
}

// installWALHooks wires every open NEMO space to a page-write hook tagged with
// that space's id, so one WAL can route images back to their own file.
func (d *DB) installWALHooks() {
	for _, ns := range d.nemoSpaceList() {
		ns := ns
		ns.pf.setWALHook(func(id uint64, before, after Page) (uint64, error) {
			return d.logPageWriteFor(ns, id, before, after)
		})
	}
}

// logPageWriteFor writes a physical before/after page image tagged with the
// owning space id. d.mu is held by the caller while pages are persisted.
func (d *DB) logPageWriteFor(ns *nemoSpace, id uint64, before, after Page) (uint64, error) {
	payload := makePageImagePayload(ns.id, id, before, after)
	return d.wal.append(walTypePageWrite, d.walTxn, payload)
}

// loadPages restores the local catalogs of every open NEMO space.
func (d *DB) loadPages() error {
	for _, ns := range d.nemoSpaceList() {
		if err := d.loadSpaceState(ns); err != nil {
			return err
		}
	}
	return nil
}

// loadSpaceState merges one space's local catalog into the DB-wide maps. The
// master supplies each object's schema/name; the space file only carries the
// physical roots and column layout.
func (d *DB) loadSpaceState(ns *nemoSpace) error {
	pages, err := ns.pf.chainPages(ns.pf.header.MetadataRootPage, pageStateMagic)
	if err != nil {
		return fmt.Errorf("load SQL state: %w", err)
	}
	if len(pages) == 0 {
		return nil
	}
	payload, err := readChainBytes(pages)
	if err != nil {
		return err
	}
	sequences, views, tables, indexes, schemas, constraints, enums, passwordSalt, err := d.deserializeSpaceState(payload, ns)
	if err != nil {
		return err
	}
	if ns == d.nemo {
		if len(schemas) > 0 {
			d.schemas = schemas
		}
		d.sequences = sequences
		d.views = views
		d.enums = enums
		d.passwordSalt = passwordSalt
	}
	for name, t := range tables {
		// Coarse-grained storage: keep only the physical handles resident.
		// Row values are decoded from their disk page on first access and
		// cached in the bounded window, so opening a large table loads no
		// rows into memory.
		t.db = d
		if len(t.RecordIDs) == 0 && t.RootPage != 0 {
			if err := d.loadTableHandles(t); err != nil {
				return err
			}
		}
		t.Rows = make([]Row, len(t.RecordIDs))
		for range t.RecordIDs {
			t.Flags = append(t.Flags, flagCommitted)
		}
		// Restart begins a new MVCC epoch: every surviving row gets one
		// initial disk-backed version. No transaction snapshot can outlive
		// the process, so the version needs no in-memory row value yet.
		t.ensureRowIDsDisk()
		d.bindTableLoader(t)
		d.tables[name] = t
	}
	for name, idx := range indexes {
		d.indexes[name] = idx
	}
	for name, list := range constraints {
		d.constraints[name] = list
	}
	return nil
}

// persistPages writes all tables and both metadata chains to data.nm.
func (d *DB) persistPages() error {
	return d.persistPagesWith(nil)
}

// persistPagesWith writes all tables using optional private overlays. An
// overlay lets a committing transaction serialize its own write set without
// first installing uncommitted rows into shared tables.
func (d *DB) persistPagesWith(overrides map[string]*Table) error {
	return d.persistPagesWithOptions(overrides, nil, false)
}

func (d *DB) persistPagesWithOptions(overrides map[string]*Table, skip map[string]bool, skipTables bool) error {
	// 1. Table pages. Reuse the existing chain where possible.
	tableState := make(map[string]*Table, len(d.tables))
	for name, t := range d.tables {
		if t.External {
			continue
		}
		src := t
		if overlay := overrides[name]; overlay != nil {
			src = overlay
		}
		src.mu.RLock()
		tableState[name] = src
		src.mu.RUnlock()
	}

	if !skipTables {
		for _, name := range sortedKeys(tableState) {
			if skip[name] {
				continue
			}
			t := tableState[name]
			t.mu.Lock()
			pf := d.pagesOf(t)
			layout := newTupleLayout(columnTypes(t.Cols))
			var chain []Page
			if t.RootPage != 0 {
				ids := []uint64{}
				for id := t.RootPage; validPageID(id); {
					p, err := pf.readPage(id)
					if err != nil {
						t.mu.Unlock()
						return err
					}
					ids = append(ids, id)
					id = asTablePage(p).next()
				}
				for _, id := range ids {
					p, err := pf.readPage(id)
					if err != nil {
						t.mu.Unlock()
						return err
					}
					tp := asTablePage(p)
					tp.init()
					tp.setHeader(p.header())
					chain = append(chain, p)
				}
			}
			recordIDs := make([]RecordID, 0, len(t.Rows))
			for i := range t.Rows {
				if !isRowVisible(t.Flags, i) {
					recordIDs = append(recordIDs, RecordID{})
					continue
				}
				// Overlays carry real rows; shared tables may be sparse, so
				// resolve through the bounded row window before serializing.
				row := t.Rows[i]
				if row == nil {
					var err error
					row, err = t.rowAt(i)
					if err != nil {
						t.mu.Unlock()
						return err
					}
				}
				normalized := make([]Value, len(row))
				for j, v := range row {
					cv, err := d.castValueInLocation(v, t.Cols[j].Type)
					if err != nil {
						t.mu.Unlock()
						return err
					}
					normalized[j] = cv
				}
				b, err := serializeRecordWithID(normalized, layout, t.RowIDs[i])
				if err != nil {
					t.mu.Unlock()
					return err
				}
				if err := checkRecordSize(pf.pageSize, b); err != nil {
					t.mu.Unlock()
					return err
				}
				placed := false
				for _, p := range chain {
					id, err := asTablePage(p).insert(b)
					if err == nil {
						recordIDs = append(recordIDs, id)
						placed = true
						break
					}
					asTablePage(p).compact()
					id, err = asTablePage(p).insert(b)
					if err == nil {
						recordIDs = append(recordIDs, id)
						placed = true
						break
					}
				}
				if !placed {
					_, p, err := pf.allocatePage()
					if err != nil {
						t.mu.Unlock()
						return err
					}
					tp := asTablePage(p)
					tp.init()
					chain = append(chain, p)
					id, err := tp.insert(b)
					if err != nil {
						t.mu.Unlock()
						return err
					}
					recordIDs = append(recordIDs, id)
				}
			}
			// Rows are packed from the front, so any page left with zero live
			// records is a trailing page made redundant by deletes or a shrink.
			// Trim it from the chain and return it to the free set. This keeps the
			// file from growing monotonically under churn and gives VACUUM its
			// compaction semantics without a separate rewrite pass.
			trimAt := len(chain)
			for trimAt > 0 && asTablePage(chain[trimAt-1]).live() == 0 {
				trimAt--
			}
			if trimAt < len(chain) {
				pf.releasePages(pageIDs(chain[trimAt:]))
				chain = chain[:trimAt]
			}
			for i, p := range chain {
				tp := asTablePage(p)
				if i+1 < len(chain) {
					tp.setNext(chain[i+1].header().PageID)
				} else {
					tp.setNext(invalidPageID)
				}
				h := p.header()
				h.PayloadSize = uint32(pf.pageSize - pageHeaderSize)
				p.setHeader(h)
			}
			for _, p := range chain {
				if err := pf.writePageDirty(p.header().PageID, p); err != nil {
					t.mu.Unlock()
					return err
				}
			}
			if len(chain) > 0 {
				t.RootPage = chain[0].header().PageID
			} else {
				t.RootPage = 0
			}
			t.RecordIDs = recordIDs
			t.pageCacheCurrent = true
			t.mu.Unlock()
		}
	}

	// 4. B+ tree index pages. Build fresh trees from the persisted table
	// images so an aborted view never becomes an index root. New roots stay
	// pending until the WAL commit record is durable. Fast commits invalidate
	// the roots instead; queries fall back to the in-memory index cache.
	if len(d.indexes) > 0 {
		if d.incrementalIndexes {
			roots, err := d.applyIndexDeltaOps()
			if err != nil {
				return err
			}
			d.pendingIndexRoots = roots
		} else if !d.skipIndexRebuild {
			roots, err := d.rebuildIndexTrees(overrides)
			if err != nil {
				return err
			}
			d.pendingIndexRoots = make(map[string]uint64, len(roots))
			for name, root := range roots {
				d.pendingIndexRoots[name] = root
			}
		}
	}

	// 2. NST1 state chains, one per open space. Only the default space carries
	// the database-wide sections; every space persists its own tables.
	for _, ns := range d.nemoSpaceList() {
		stateBytes, err := serializeSpaceState(d, ns, overrides)
		if err != nil {
			return err
		}
		if err := d.writeStateChain(ns, stateBytes); err != nil {
			return err
		}
	}

	// 3. NCAT1 catalog mirror. It describes the default space only; each custom
	// space's NST1 chain is its own physical catalog.
	catalogTables := make(map[string]*Table, len(d.tables))
	for name, t := range d.tables {
		if !t.External && t.SpaceID == d.nemo.id {
			catalogTables[name] = t
		}
	}
	catalogSchemas := make(map[string]uint32, len(d.schemas))
	for name, id := range d.schemas {
		if !d.externalSchemas[name] {
			catalogSchemas[name] = id
		}
	}
	catBytes, err := serializeCatalogPayload(catalogTables, d.indexes, catalogSchemas)
	if err != nil {
		return err
	}
	catRoot := d.nemo.pf.header.CatalogRootPage
	if catRoot == 0 {
		id, _, err := d.nemo.pf.allocatePage()
		if err != nil {
			return err
		}
		catRoot = id
		d.nemo.pf.header.CatalogRootPage = catRoot
	}
	catPages, err := writeChainBytes(d.nemo.pf, catRoot, pageCatalogMagic, catBytes)
	if err != nil {
		return err
	}
	for _, p := range catPages {
		if err := d.nemo.pf.writePageDirty(p.header().PageID, p); err != nil {
			return err
		}
	}

	// 5. MVCC version log. Entries were encoded by the committing transaction
	// before this call; they are appended here so page writes join the same
	// WAL transaction as the table and index pages.
	if len(d.pendingVersionEntries) > 0 {
		encoded, err := encodeVersionLog(d.pendingVersionEntries)
		if err != nil {
			return err
		}
		root, err := d.replaceVersionLog(encoded, d.versionLogRoot)
		if err != nil {
			return err
		}
		d.pendingVersionRoot = root
	}

	// 6. Free page bitmap per space. Must come last: it may allocate its own
	// metadata pages, and its contents describe each file after the rewrites.
	for _, ns := range d.nemoSpaceList() {
		if err := ns.pf.persistFreeBitmap(); err != nil {
			return err
		}
	}
	// Persist the MVCC watermark alongside the version log. legacy readers
	// ignore these header bytes, so the layout stays compatible.
	d.nemo.pf.header.CommitTS = loadCommitTS(d)
	d.nemo.pf.header.PublishTS = atomic.LoadUint64(&d.publishTS)
	if d.pendingVersionRoot != 0 {
		d.nemo.pf.header.VersionLogRoot = d.pendingVersionRoot
	} else {
		d.nemo.pf.header.VersionLogRoot = d.versionLogRoot
	}
	for _, ns := range d.nemoSpaceList() {
		if err := ns.pf.flushHeader(); err != nil {
			return err
		}
	}
	return nil
}

// writeStateChain rewrites a space's NST1 chain in place, allocating the chain
// root on first use.
func (d *DB) writeStateChain(ns *nemoSpace, stateBytes []byte) error {
	root := ns.pf.header.MetadataRootPage
	if root == 0 {
		id, _, err := ns.pf.allocatePage()
		if err != nil {
			return err
		}
		root = id
		ns.pf.header.MetadataRootPage = root
	}
	pages, err := writeChainBytes(ns.pf, root, pageStateMagic, stateBytes)
	if err != nil {
		return err
	}
	for _, p := range pages {
		if err := ns.pf.writePageDirty(p.header().PageID, p); err != nil {
			return err
		}
	}
	return nil
}

// Flush persists all in-memory state to data.nm inside an implicit WAL
// transaction, matching the legacy autocommit path. DDL and manual flushes do
// not own row versions, so they never advance the visibility watermark.
func (d *DB) Flush() error {
	return d.flushWithVisibility(0)
}

// flushWithVisibility advances the snapshot watermark to visibleTS only after
// its WAL commit record is durable. A zero visibleTS leaves the watermark on
// the timestamps owned by their respective transactions.
func (d *DB) flushWithVisibility(visibleTS uint64) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.closed {
		return wrapError(ErrorInvalid, ErrInvalid, "database is closed")
	}
	if d.readOnly {
		return wrapError(ErrorReadOnly, ErrReadOnly, "database is read-only")
	}
	if d.walTxn != 0 {
		return d.persistPages()
	}
	// Use the shared transaction-id allocator. Using the WAL LSN here collided
	// with explicit transactions and made a loser look committed after restart.
	id := d.allocTxID()
	if _, err := d.wal.append(walTypeTxnBegin, id, nil); err != nil {
		return err
	}
	d.walTxn = id
	err := d.persistPages()
	d.walTxn = 0
	if err != nil {
		d.discardIndexRoots()
		if _, abortErr := d.wal.append(walTypeTxnAbort, id, nil); abortErr != nil {
			return abortErr
		}
		if _, endErr := d.wal.append(walTypeTxnEnd, id, nil); endErr != nil {
			return endErr
		}
		return err
	}
	if _, err := d.wal.append(walTypeTxnCommit, id, nil); err != nil {
		return err
	}
	if err := d.publishIndexRoots(); err != nil {
		return err
	}
	if err := d.bumpContentVersion(); err != nil {
		return err
	}
	if visibleTS > 0 {
		advanceCommitTS(d, visibleTS)
	}
	return nil
}

// checkpointLocked mirrors CheckpointManager::perform_checkpoint.
// d.mu must be held.
func (d *DB) checkpointLocked(compact bool) error {
	if d.readOnly {
		return wrapError(ErrorReadOnly, ErrReadOnly, "database is read-only")
	}
	old := d.walTxn
	d.walTxn = 0
	var err error
	if compact {
		err = d.persistPages()
	} else {
		err = d.persistPagesWithOptions(nil, nil, true)
	}
	d.walTxn = old
	if err != nil {
		return err
	}
	beginLSN, err := d.wal.append(walTypeCheckpointBegin, 0, nil)
	if err != nil {
		return err
	}
	state := checkpointState{
		MaxTxnID: d.wal.maxTransactionID(),
		Txns:     d.wal.activeTransactions(),
	}
	if _, err := d.wal.appendCheckpointEnd(state); err != nil {
		return err
	}
	if err := d.wal.flush(); err != nil {
		return err
	}
	for _, ns := range d.nemoSpaceList() {
		ns.pf.header.CheckpointLSN = beginLSN
		if err := ns.pf.flushHeader(); err != nil {
			return err
		}
	}
	if err := writeMasterRecord(filepath.Join(d.dir, "master.nm"), beginLSN); err != nil {
		return err
	}
	// With no active transactions the checkpoint is the only durable state
	// needed: rotate to a fresh segment so the WAL shrinks immediately instead
	// of retaining history until the next 256 MiB roll.
	if err := d.wal.rotateAfterCheckpoint(); err != nil {
		return err
	}
	// The state payload already contains the pending roots; publish them to
	// memory only after the checkpoint is durable.
	if err := d.publishIndexRoots(); err != nil {
		return err
	}
	return nil
}

// Checkpoint publishes a durable checkpoint master record.
func (d *DB) Checkpoint() error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.closed {
		return wrapError(ErrorInvalid, ErrInvalid, "database is closed")
	}
	if n := d.active.count(); n > 0 {
		return fmt.Errorf("checkpoint blocked by %d active transaction(s)", n)
	}
	return d.checkpointLocked(false)
}

// Close checkpoints, then releases the WAL and data file handles.
func (d *DB) Close() error {
	d.mu.Lock()
	if d.closed {
		d.mu.Unlock()
		return nil
	}
	if n := d.active.count(); n > 0 {
		d.mu.Unlock()
		return fmt.Errorf("close blocked by %d active transaction(s)", n)
	}
	var err error
	if !d.readOnly {
		err = d.checkpointLocked(false)
		if err != nil {
			d.logError(nil, "close", err)
		}
	}
	d.jsonMu.Lock()
	for id, eng := range d.jsonSpaceEngs {
		if e := eng.Close(); err == nil && e != nil {
			err = e
		}
		delete(d.jsonSpaceEngs, id)
	}
	if d.jsonEng != nil {
		if e := d.jsonEng.Close(); err == nil {
			err = e
		}
		d.jsonEng = nil
	}
	for id, eng := range d.fifoSpaceEngs {
		if e := eng.Close(); err == nil && e != nil {
			err = e
		}
		delete(d.fifoSpaceEngs, id)
	}
	if d.fifoEng != nil {
		if e := d.fifoEng.Close(); err == nil {
			err = e
		}
		d.fifoEng = nil
	}
	if d.kvTable != nil {
		if e := d.kvTable.Close(); err == nil {
			err = e
		}
		d.kvTable = nil
	}
	for path, eng := range d.logEngs {
		if e := eng.Close(); err == nil {
			err = e
		}
		delete(d.logEngs, path)
	}
	d.logEng = nil
	d.jsonMu.Unlock()
	_ = d.errLog.close()
	d.closed = true
	// The final header flush in pf.close() must not append to a closed WAL.
	for name, sp := range d.nemoSpaces {
		if sp == d.nemo {
			continue
		}
		if sp.pf != nil {
			sp.pf.setWALHook(nil)
			_ = sp.pf.close()
		}
		delete(d.nemoSpaces, name)
	}
	d.nemo.pf.setWALHook(nil)
	lock := d.lock
	d.mu.Unlock()
	if lock != nil {
		if e := lock.release(); err == nil {
			err = e
		}
	}
	if e := d.wal.close(); err == nil {
		err = e
	}
	if e := d.nemo.pf.close(); err == nil {
		err = e
	}
	d.closeExternal()
	return err
}

// EngineVersion is exposed to the CLI, web console and drivers.
func EngineVersion() string { return engineVersionString }

// NemoConfig returns the database-level configuration snapshot.
func (d *DB) NemoConfig() NemoConfig { return d.nemoConfig }

// mergeNemoConfig lets explicit open options override nemo.cnf.
func mergeNemoConfig(opts OpenOptions, cfg NemoConfig) OpenOptions {
	if opts.NemoPageSize == 0 {
		opts.NemoPageSize = cfg.NemoPageSize
	}
	if opts.JSONPageSize == 0 {
		opts.JSONPageSize = cfg.JSONPageSize
	}
	if opts.FifoPageSize == 0 {
		opts.FifoPageSize = cfg.FifoPageSize
	}
	if !opts.AutoMountSQLiteSet {
		opts.AutoMountSQLite = cfg.AutoMountSQLite
	}
	opts.AutoMountSQLiteSet = true
	if opts.RowWindowCapacity == 0 {
		opts.RowWindowCapacity = cfg.RowWindowCapacity
	}
	if cfg.PersistVersions {
		opts.PersistVersions = true
	}
	return opts
}
