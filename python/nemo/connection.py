# SPDX-License-Identifier: MIT

"""Connection, transaction and result objects."""

from __future__ import annotations

import threading
from typing import Any, Iterator, Sequence

from ._native import Native
from .errors import NemoError, NemoTransactionError


class Result:
    def __init__(self, payload: dict[str, Any]):
        self.columns: tuple[str, ...] = tuple(payload.get("columns") or ())
        self.rows: list[tuple[Any, ...]] = [
            tuple(row) for row in payload.get("rows") or ()
        ]
        self.affected_rows: int = int(payload.get("affected_rows") or 0)
        self.last_insert_id: int = int(payload.get("last_insert_id") or 0)
        self._pos = 0

    def fetchone(self) -> tuple[Any, ...] | None:
        if self._pos >= len(self.rows):
            return None
        row = self.rows[self._pos]
        self._pos += 1
        return row

    def fetchall(self) -> list[tuple[Any, ...]]:
        rows = self.rows[self._pos :]
        self._pos = len(self.rows)
        return rows

    def __iter__(self) -> Iterator[tuple[Any, ...]]:
        return iter(self.rows)

    def __len__(self) -> int:
        return len(self.rows)

    def __repr__(self) -> str:
        return f"Result(columns={self.columns!r}, rows={len(self.rows)}, affected={self.affected_rows})"


class Transaction:
    def __init__(self, connection: "Connection", txid: int):
        self._connection = connection
        self._txid = txid
        self._done = False

    def execute(self, sql: str, params: Sequence[Any] = ()) -> Result:
        if self._done:
            raise NemoTransactionError("transaction already finished")
        return self._connection._execute(self._txid, sql, params)

    def commit(self) -> None:
        if not self._done:
            self._connection._native.commit(self._connection._handle, self._txid)
            self._done = True

    def rollback(self) -> None:
        if not self._done:
            self._connection._native.rollback(self._connection._handle, self._txid)
            self._done = True

    def __enter__(self) -> "Transaction":
        return self

    def __exit__(self, exc_type, exc, tb) -> None:
        if exc_type is None:
            self.commit()
        else:
            self.rollback()


class Connection:
    def __init__(self, path: str, *, native: Native | None = None):
        self._native = native or Native()
        self._handle = self._native.open(path)
        self._lock = threading.RLock()
        self._closed = False

    @property
    def version(self) -> str:
        return self._native.version()

    @property
    def closed(self) -> bool:
        return self._closed

    def _check(self) -> None:
        if self._closed:
            raise NemoError("connection is closed")

    def _execute(self, txid: int, sql: str, params: Sequence[Any]) -> Result:
        with self._lock:
            self._check()
            payload = self._native.execute(self._handle, txid, sql, tuple(params))
            return Result(payload)

    def execute(self, sql: str, params: Sequence[Any] = ()) -> Result:
        return self._execute(0, sql, params)

    def begin(self) -> Transaction:
        with self._lock:
            self._check()
            return Transaction(self, self._native.begin(self._handle))

    def checkpoint(self) -> None:
        with self._lock:
            self._check()
            self._native.checkpoint(self._handle)

    def flush(self) -> None:
        with self._lock:
            self._check()
            self._native.flush(self._handle)

    def close(self) -> None:
        with self._lock:
            if self._closed:
                return
            self._native.close(self._handle)
            self._closed = True

    def __enter__(self) -> "Connection":
        return self

    def __exit__(self, exc_type, exc, tb) -> None:
        self.close()
