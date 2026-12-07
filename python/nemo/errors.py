# SPDX-License-Identifier: MIT

"""Error types for the nemo Python package."""


class NemoError(Exception):
    """Base error raised by nemo.

    The C ABI currently returns a message string rather than a stable numeric
    error code; callers should treat the type as stable and the message as
    diagnostic.
    """


class NemoInterfaceError(NemoError):
    """The native library is missing or the C ABI call failed."""


class NemoTransactionError(NemoError):
    """A transaction handle is invalid or already finished."""
