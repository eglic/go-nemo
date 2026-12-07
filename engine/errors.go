// SPDX-License-Identifier: MIT

package engine

import (
	"errors"
	"fmt"
)

// ErrorKind classifies an error so callers (CLI, HTTP handlers, drivers) can
// map it to an exit code or status without matching message strings.
type ErrorKind uint8

const (
	ErrorOther ErrorKind = iota
	ErrorNotFound
	ErrorAlreadyExists
	ErrorConstraint
	ErrorConflict
	ErrorInvalid
	ErrorReadOnly
	ErrorNeedsRecovery
	ErrorLocked
	ErrorCancelled
)

func (k ErrorKind) String() string {
	switch k {
	case ErrorNotFound:
		return "not_found"
	case ErrorAlreadyExists:
		return "already_exists"
	case ErrorConstraint:
		return "constraint"
	case ErrorConflict:
		return "conflict"
	case ErrorInvalid:
		return "invalid"
	case ErrorReadOnly:
		return "read_only"
	case ErrorNeedsRecovery:
		return "needs_recovery"
	case ErrorLocked:
		return "locked"
	case ErrorCancelled:
		return "cancelled"
	default:
		return "other"
	}
}

// Sentinel errors let callers use errors.Is for the common cases.
var (
	ErrNotFound      = errors.New("not found")
	ErrAlreadyExists = errors.New("already exists")
	ErrConstraint    = errors.New("constraint violation")
	ErrWriteConflict = errors.New("write conflict")
	ErrInvalid       = errors.New("invalid operation")
	ErrReadOnly      = errors.New("database is read-only")
	ErrNeedsRecovery = errors.New("database needs recovery")
	ErrLocked        = errors.New("database is locked")
	ErrCancelled     = errors.New("operation cancelled")
)

// Error is the typed error returned by engine operations.
type Error struct {
	Kind    ErrorKind
	Op      string
	Table   string
	Column  string
	Message string
	Err     error
}

func (e *Error) Error() string {
	if e.Message != "" {
		return e.Message
	}
	if e.Err != nil {
		return e.Err.Error()
	}
	return e.Kind.String()
}

func (e *Error) Unwrap() error { return e.Err }

// ErrorKindOf returns the kind of the first typed error in the chain.
func ErrorKindOf(err error) ErrorKind {
	var e *Error
	if errors.As(err, &e) {
		return e.Kind
	}
	switch {
	case errors.Is(err, ErrNotFound):
		return ErrorNotFound
	case errors.Is(err, ErrAlreadyExists):
		return ErrorAlreadyExists
	case errors.Is(err, ErrConstraint):
		return ErrorConstraint
	case errors.Is(err, ErrWriteConflict):
		return ErrorConflict
	case errors.Is(err, ErrInvalid):
		return ErrorInvalid
	case errors.Is(err, ErrReadOnly):
		return ErrorReadOnly
	case errors.Is(err, ErrNeedsRecovery):
		return ErrorNeedsRecovery
	case errors.Is(err, ErrLocked):
		return ErrorLocked
	case errors.Is(err, ErrCancelled):
		return ErrorCancelled
	default:
		return ErrorOther
	}
}

func wrapError(kind ErrorKind, sentinel error, format string, args ...any) error {
	msg := fmt.Sprintf(format, args...)
	return &Error{Kind: kind, Message: msg, Err: fmt.Errorf("%w: %s", sentinel, msg)}
}
