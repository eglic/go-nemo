# Copyright 2026 Pravanjan Roy (kingmon6996)
# SPDX-License-Identifier: Apache-2.0
"""ctypes facade over the nss-nemo Go engine.

It reproduces the surface of the original pybind11 ``_nemo`` module so the
upstream Python API layer and test suite can run unchanged.
"""

import ctypes
import json
import os
import sys
from types import SimpleNamespace

from .errors import DatabaseError, OperationalError, IntegrityError, TransactionError

_LIB_DIR = os.path.dirname(os.path.abspath(__file__))
_LIB_PATH = next(
    (os.path.join(_LIB_DIR, name) for name in ("_nemo_native.dll", "_nemo_native.so")
     if os.path.exists(os.path.join(_LIB_DIR, name))),
    None,
)
if _LIB_PATH is None:
    raise ImportError(f"nss-nemo native library not found in {_LIB_DIR}")

_lib = ctypes.CDLL(_LIB_PATH)
_lib.nemo_open.argtypes = [ctypes.c_char_p]
_lib.nemo_open.restype = ctypes.c_uint64
_lib.nemo_close.argtypes = [ctypes.c_uint64]
_lib.nemo_close.restype = ctypes.c_int
_lib.nemo_flush.argtypes = [ctypes.c_uint64]
_lib.nemo_flush.restype = ctypes.c_int
_lib.nemo_checkpoint.argtypes = [ctypes.c_uint64]
_lib.nemo_checkpoint.restype = ctypes.c_int
_lib.nemo_begin.argtypes = [ctypes.c_uint64]
_lib.nemo_begin.restype = ctypes.c_uint64
_lib.nemo_commit.argtypes = [ctypes.c_uint64, ctypes.c_uint64]
_lib.nemo_commit.restype = ctypes.c_int
_lib.nemo_rollback.argtypes = [ctypes.c_uint64, ctypes.c_uint64]
_lib.nemo_rollback.restype = ctypes.c_int
_lib.nemo_exec.argtypes = [ctypes.c_uint64, ctypes.c_uint64, ctypes.c_char_p, ctypes.c_char_p]
_lib.nemo_exec.restype = ctypes.c_void_p
_lib.nemo_free_string.argtypes = [ctypes.c_void_p]
_lib.nemo_free_string.restype = None
_lib.nemo_version.argtypes = []
_lib.nemo_version.restype = ctypes.c_void_p


def _call_exec(db_id, tx_id, sql, params):
    if params is None:
        params = ()
    try:
        payload = json.dumps(list(params), ensure_ascii=False, default=str)
    except (TypeError, ValueError):
        payload = "[]"
    ptr = _lib.nemo_exec(db_id, tx_id, str(sql).encode("utf-8"), payload.encode("utf-8"))
    if not ptr:
        raise OperationalError("native call returned no result")
    try:
        raw = ctypes.string_at(ptr).decode("utf-8")
    finally:
        _lib.nemo_free_string(ptr)
    result = json.loads(raw)
    if "error" in result:
        message = result["error"]
        lowered = message.lower()
        if "unique" in lowered or "constraint" in lowered or "duplicate" in lowered:
            raise IntegrityError(message)
        raise OperationalError(message)
    return result


def _empty_result_data():
    return {
        "columns": [],
        "rows": [],
        "affected_rows": 0,
        "last_insert_id": 0,
        "has_rows": False,
    }


class DatabaseConfig:
    def __init__(self):
        self.buffer_pool_size = 0
        self.connection_pool_size = 16
        self.worker_count = 4


class ConnectionConfig:
    def __init__(self):
        self.read_only = False


class QueryStatistics:
    def __init__(self):
        self.rows_scanned = 0
        self.rows_returned = 0
        self.execution_time_ms = 0.0


class ColumnMetadata:
    def __init__(self, name, type_name="TEXT"):
        self.name = name
        self.type = type_name
        self.table = ""
        self.nullable = True


class Row:
    def __init__(self, values, names):
        self._values = tuple(values)
        self._names = tuple(names)

    def get_by_index(self, i):
        return self._values[i]

    def get_by_name(self, name):
        for i, n in enumerate(self._names):
            if n.lower() == name.lower():
                return self._values[i]
        raise KeyError(name)

    def to_tuple(self):
        return self._values

    def __len__(self):
        return len(self._values)

    def __getitem__(self, key):
        if isinstance(key, str):
            return self.get_by_name(key)
        return self._values[key]

    def __iter__(self):
        return iter(self._values)

    def __eq__(self, other):
        if isinstance(other, Row):
            return self._values == other._values
        if isinstance(other, tuple):
            return self._values == other
        return NotImplemented

    def __repr__(self):
        return repr(self._values)


class Result:
    def __init__(self, data):
        self._data = data
        self._rows = data.get("rows", [])
        self._pos = 0
        self._columns = [ColumnMetadata(c) for c in data.get("columns", [])]

    def has_rows(self):
        return bool(self._columns)

    def affected_rows(self):
        return int(self._data.get("affected_rows", 0))

    def last_insert_id(self):
        return int(self._data.get("last_insert_id", 0))

    def columns(self):
        return self._columns

    def statistics(self):
        return {
            "rows_scanned": len(self._rows),
            "rows_returned": len(self._rows),
            "execution_time_ms": 0.0,
            "recovery_complete": True,
        }

    def fetchone(self):
        if self._pos >= len(self._rows):
            return None
        row = self._rows[self._pos]
        self._pos += 1
        names = [c.name for c in self._columns]
        return Row(row, names) if names else tuple(row)

    def fetchmany(self, size=1):
        out = []
        for _ in range(max(0, int(size))):
            row = self.fetchone()
            if row is None:
                break
            out.append(row)
        return tuple(out)

    def fetchall(self):
        return self.fetchmany(len(self._rows) - self._pos)

    def next(self):
        return self.fetchone()

    def __iter__(self):
        return self

    def __next__(self):
        row = self.fetchone()
        if row is None:
            raise StopIteration
        return row


class Transaction:
    def __init__(self, db, conn):
        self._db = db
        self._conn = conn
        self._txid = _lib.nemo_begin(db._id)
        if not self._txid:
            raise TransactionError("failed to begin transaction")
        conn._txid = self._txid

    def begin(self):
        # The native transaction is created in __init__; this keeps the
        # SyncTransaction.begin() contract without opening a second one.
        return self

    def _finish(self, ok):
        txid = self._txid
        if not txid:
            return
        if not ok:
            raise TransactionError("transaction operation failed")
        self._txid = 0
        if self._conn is not None and self._conn._txid == txid:
            self._conn._txid = 0
            self._conn._tx = None

    def commit(self):
        ok = _lib.nemo_commit(self._db._id, self._txid) != 0
        self._finish(ok)

    def rollback(self):
        ok = _lib.nemo_rollback(self._db._id, self._txid) != 0
        self._finish(ok)

    def savepoint(self, name):
        self._conn.execute(f"SAVEPOINT {name}")

    def rollback_to(self, name):
        self._conn.execute(f"ROLLBACK TO SAVEPOINT {name}")

    def release_savepoint(self, name):
        self._conn.execute(f"RELEASE SAVEPOINT {name}")

    def __enter__(self):
        return self

    def __exit__(self, exc_type, exc, tb):
        if exc_type is None:
            self.commit()
        else:
            self.rollback()
        return False


class PreparedStatement:
    def __init__(self, conn, sql):
        self._conn = conn
        self._sql = sql

    def bind(self, index, value):
        raise NotImplementedError("bind is not supported by the Go backend")

    def execute(self, params):
        return self._conn.execute(self._sql, params)


class Connection:
    def __init__(self, db):
        self._db = db
        self._id = db._id
        self._autocommit = True
        self._closed = False
        self._txid = 0
        self._tx = None

    @staticmethod
    def _control_kind(sql):
        text = str(sql).strip().rstrip(";").strip().upper()
        if text == "BEGIN" or text.startswith("BEGIN "):
            return "BEGIN"
        if text == "COMMIT" or text.startswith("COMMIT "):
            return "COMMIT"
        if text == "ROLLBACK" or text == "ROLLBACK WORK" or text == "ROLLBACK TRANSACTION":
            return "ROLLBACK"
        return ""

    def execute(self, sql, parameters=None, timeout=0.0):
        if self._closed:
            raise OperationalError("connection is closed")
        kind = self._control_kind(sql)
        if kind == "BEGIN":
            if not self._txid:
                self.transaction()
            return Result(_empty_result_data())
        if kind == "COMMIT":
            if self._txid:
                if _lib.nemo_commit(self._id, self._txid) == 0:
                    raise TransactionError("commit failed")
                self._txid = 0
                self._tx = None
            return Result(_empty_result_data())
        if kind == "ROLLBACK":
            if self._txid:
                if _lib.nemo_rollback(self._id, self._txid) == 0:
                    raise TransactionError("rollback failed")
                self._txid = 0
                self._tx = None
            return Result(_empty_result_data())
        return Result(_call_exec(self._id, self._txid, sql, parameters))

    def executemany(self, sql, parameters_list):
        for params in parameters_list:
            self.execute(sql, params)

    def prepare(self, sql):
        return PreparedStatement(self, sql)

    def transaction(self):
        if self._tx is not None and self._tx._txid:
            return self._tx
        tx = Transaction(self._db, self)
        self._tx = tx
        return tx

    def begin(self):
        return self.transaction()

    def commit(self):
        self.execute("COMMIT")

    def rollback(self):
        self.execute("ROLLBACK")

    def flush(self):
        if _lib.nemo_flush(self._id) == 0:
            raise OperationalError("flush failed")

    def checkpoint(self):
        if _lib.nemo_checkpoint(self._id) == 0:
            raise OperationalError("checkpoint failed")

    def set_autocommit(self, enabled):
        self._autocommit = bool(enabled)

    def cancel(self):
        pass

    def close(self):
        if self._txid:
            _lib.nemo_rollback(self._id, self._txid)
            self._txid = 0
            self._tx = None
        self._closed = True

    def count(self, table):
        res = self.execute(f"SELECT COUNT(*) FROM {table}").fetchone()
        if res is None:
            return 0
        value = res[0] if isinstance(res, tuple) else res.to_tuple()[0]
        return int(value or 0)

    def truncate(self, table):
        res = self.execute(f"DELETE FROM {table}")
        return res.affected_rows()

    def pop(self, table, count=1, direction="fifo"):
        order = "ASC" if str(direction).lower() == "fifo" else "DESC"
        rows = self.execute(f"SELECT * FROM {table} ORDER BY 1 {order} LIMIT {int(count)}").fetchall()
        if rows:
            self.execute(f"DELETE FROM {table} LIMIT {int(count)}")
        return [tuple(r) if isinstance(r, tuple) else r.to_tuple() for r in rows]

    def explain(self, sql):
        return "\n".join(str(r[0]) for r in self.execute(f"EXPLAIN {sql}").fetchall())

    def analyze(self, table=""):
        self.execute(f"ANALYZE {table}".strip())
        return True

    def allocate_id_range(self, sequence_name, count=1):
        res = self.execute(f"SELECT NEXTVAL_RANGE('{sequence_name}', {int(count)})").fetchone()
        value = res[0] if isinstance(res, tuple) else res.to_tuple()[0]
        if isinstance(value, str):
            value = json.loads(value)
        return tuple(value)

    def extract_columnar(self, table, columns=None, limit=0):
        cols = ", ".join(columns) if columns else "*"
        lim = f" LIMIT {int(limit)}" if limit else ""
        rows = self.execute(f"SELECT {cols} FROM {table}{lim}").fetchall()
        names = columns or [c.name for c in self.execute(f"SELECT * FROM {table} LIMIT 0").columns()]
        return {name: [tuple(r)[i] if isinstance(r, tuple) else r.to_tuple()[i] for r in rows]
                for i, name in enumerate(names)}


class Database:
    def __init__(self, native_db):
        self._id = native_db

    @staticmethod
    def engine_version():
        ptr = _lib.nemo_version()
        try:
            return ctypes.string_at(ptr).decode("utf-8")
        finally:
            _lib.nemo_free_string(ptr)

    def connect(self, config=None):
        return Connection(self)

    def create_pool(self, max_conns):
        return self

    def acquire(self, config=None):
        return self.connect()

    def close(self):
        if self._id:
            _lib.nemo_close(self._id)
            self._id = 0

    def flush(self):
        if _lib.nemo_flush(self._id) == 0:
            raise OperationalError("flush failed")

    def checkpoint(self):
        if _lib.nemo_checkpoint(self._id) == 0:
            raise OperationalError("checkpoint failed")

    def statistics(self):
        return {
            "recovery_complete": True,
            "buffer_pool_frames": 0,
            "checkpoint_lsn": 0,
            "wal_bytes": 0,
        }


class ConnectionPool:
    def __init__(self, db, max_connections):
        self._db = db

    def acquire(self):
        return self._db.connect()

    def close(self):
        pass


def open(path, config=None):
    handle = _lib.nemo_open(str(path).encode("utf-8"))
    if not handle:
        raise DatabaseError(f"failed to open database at {path}")
    return Database(handle)


__all__ = [
    "DatabaseConfig", "ConnectionConfig", "QueryStatistics", "ColumnMetadata",
    "Row", "Result", "Transaction", "PreparedStatement", "Connection",
    "ConnectionPool", "Database", "open",
]
