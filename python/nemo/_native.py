# SPDX-License-Identifier: MIT

"""ctypes bridge to the Go c-shared library."""

from __future__ import annotations

import ctypes
import json
import os
from pathlib import Path
from typing import Any

from .errors import NemoError, NemoInterfaceError

_LIB_ENV = "NSS_NEMO_LIBRARY"
_LIB_NAMES = ("_nemo_native.dll", "lib_nemo_native.so", "_nemo_native.so")


def _library_path() -> Path:
    override = os.environ.get(_LIB_ENV)
    if override:
        return Path(override)
    here = Path(__file__).resolve().parent
    for name in _LIB_NAMES:
        candidate = here / name
        if candidate.exists():
            return candidate
    raise NemoInterfaceError(
        "nemo native library not found; run `python tools/build_python.py` "
        f"or set {_LIB_ENV}"
    )


class Native:
    def __init__(self) -> None:
        path = _library_path()
        try:
            self._lib = ctypes.CDLL(str(path))
        except OSError as exc:
            raise NemoInterfaceError(f"cannot load {path}: {exc}") from exc
        lib = self._lib
        lib.nemo_open.argtypes = [ctypes.c_char_p]
        lib.nemo_open.restype = ctypes.c_uint64
        lib.nemo_close.argtypes = [ctypes.c_uint64]
        lib.nemo_close.restype = ctypes.c_int
        lib.nemo_flush.argtypes = [ctypes.c_uint64]
        lib.nemo_flush.restype = ctypes.c_int
        lib.nemo_checkpoint.argtypes = [ctypes.c_uint64]
        lib.nemo_checkpoint.restype = ctypes.c_int
        lib.nemo_begin.argtypes = [ctypes.c_uint64]
        lib.nemo_begin.restype = ctypes.c_uint64
        lib.nemo_commit.argtypes = [ctypes.c_uint64, ctypes.c_uint64]
        lib.nemo_commit.restype = ctypes.c_int
        lib.nemo_rollback.argtypes = [ctypes.c_uint64, ctypes.c_uint64]
        lib.nemo_rollback.restype = ctypes.c_int
        lib.nemo_exec.argtypes = [
            ctypes.c_uint64,
            ctypes.c_uint64,
            ctypes.c_char_p,
            ctypes.c_char_p,
        ]
        lib.nemo_exec.restype = ctypes.c_void_p
        lib.nemo_version.argtypes = []
        lib.nemo_version.restype = ctypes.c_void_p
        lib.nemo_free_string.argtypes = [ctypes.c_void_p]
        lib.nemo_free_string.restype = None

    def _take_string(self, ptr: int | None) -> str:
        if not ptr:
            return ""
        try:
            return ctypes.string_at(ptr).decode("utf-8")
        finally:
            self._lib.nemo_free_string(ptr)

    def open(self, path: str) -> int:
        handle = self._lib.nemo_open(os.fsencode(str(path)))
        if handle == 0:
            raise NemoError(f"cannot open database at {path!r}")
        return int(handle)

    def close(self, handle: int) -> None:
        if self._lib.nemo_close(ctypes.c_uint64(handle)) == 0:
            raise NemoError("close failed")

    def flush(self, handle: int) -> None:
        if self._lib.nemo_flush(ctypes.c_uint64(handle)) == 0:
            raise NemoError("flush failed")

    def checkpoint(self, handle: int) -> None:
        if self._lib.nemo_checkpoint(ctypes.c_uint64(handle)) == 0:
            raise NemoError("checkpoint failed")

    def begin(self, handle: int) -> int:
        txid = int(self._lib.nemo_begin(ctypes.c_uint64(handle)))
        if txid == 0:
            raise NemoError("cannot begin transaction")
        return txid

    def commit(self, handle: int, txid: int) -> None:
        if self._lib.nemo_commit(ctypes.c_uint64(handle), ctypes.c_uint64(txid)) == 0:
            raise NemoError("commit failed")

    def rollback(self, handle: int, txid: int) -> None:
        if self._lib.nemo_rollback(ctypes.c_uint64(handle), ctypes.c_uint64(txid)) == 0:
            raise NemoError("rollback failed")

    def execute(
        self, handle: int, txid: int, sql: str, params: tuple[Any, ...] | list[Any]
    ) -> dict[str, Any]:
        raw = json.dumps(list(params), separators=(",", ":"))
        ptr = self._lib.nemo_exec(
            ctypes.c_uint64(handle),
            ctypes.c_uint64(txid),
            sql.encode("utf-8"),
            raw.encode("utf-8"),
        )
        text = self._take_string(ptr)
        try:
            payload = json.loads(text)
        except json.JSONDecodeError as exc:
            raise NemoError(f"invalid native response: {text!r}") from exc
        if "error" in payload:
            raise NemoError(str(payload["error"]))
        return payload

    def version(self) -> str:
        return self._take_string(self._lib.nemo_version())
