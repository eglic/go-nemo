# SPDX-License-Identifier: MIT

"""Python binding for the nss-nemo embedded database.

The package name is intentionally `nemo`; its API is owned by this project and
is not a compatibility layer for py-nemo. Native calls go through the Go
c-shared ABI and use JSON at the variable-width boundary.
"""

from .connection import Connection, Result, Transaction
from .errors import NemoError, NemoInterfaceError, NemoTransactionError

__version__ = "0.1.0"

__all__ = [
    "Connection",
    "Result",
    "Transaction",
    "NemoError",
    "NemoInterfaceError",
    "NemoTransactionError",
    "connect",
]


def connect(path: str) -> Connection:
    """Open a database directory and return a connection."""
    return Connection(path)
