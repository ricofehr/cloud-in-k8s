// Package apierror defines the canonical error model shared by every Google-compatible API.
package apierror

import (
	"errors"
	"fmt"
)

// Status is a canonical Google API status name.
type Status string

const (
	InvalidArgument    Status = "INVALID_ARGUMENT"
	FailedPrecondition Status = "FAILED_PRECONDITION"
	Unauthenticated    Status = "UNAUTHENTICATED"
	PermissionDenied   Status = "PERMISSION_DENIED"
	NotFound           Status = "NOT_FOUND"
	AlreadyExists      Status = "ALREADY_EXISTS"
	Aborted            Status = "ABORTED"
	ResourceExhausted  Status = "RESOURCE_EXHAUSTED"
	Internal           Status = "INTERNAL"
	Unimplemented      Status = "UNIMPLEMENTED"
	Unavailable        Status = "UNAVAILABLE"
	// PreconditionFailed answers a write made on a version of a resource that is no longer the
	// current one, which Google APIs report with HTTP 412.
	PreconditionFailed Status = "CONDITION_NOT_MET"
)

type codes struct{ http, rpc int }

var statusCodes = map[Status]codes{
	InvalidArgument:    {400, 3},
	FailedPrecondition: {400, 9},
	Unauthenticated:    {401, 16},
	PermissionDenied:   {403, 7},
	NotFound:           {404, 5},
	AlreadyExists:      {409, 6},
	Aborted:            {409, 10},
	ResourceExhausted:  {429, 8},
	Internal:           {500, 13},
	Unimplemented:      {501, 12},
	Unavailable:        {503, 14},
	PreconditionFailed: {412, 9},
}

// HTTPCode returns the HTTP status code Google APIs pair with the status.
func (s Status) HTTPCode() int { return statusCodes[s].http }

// RPCCode returns the google.rpc.Code number used inside Operation errors.
func (s Status) RPCCode() int { return statusCodes[s].rpc }

// Error is an API error carrying a canonical status.
type Error struct {
	Status  Status
	Message string
	// Reason refines the status for the APIs that report a reason of their own; empty otherwise.
	Reason string
	// Cause is the underlying failure, kept for logs and never sent to clients.
	Cause error
}

func (e *Error) Error() string { return fmt.Sprintf("%s: %s", e.Status, e.Message) }

// Unwrap returns the underlying failure.
func (e *Error) Unwrap() error { return e.Cause }

// New builds an Error with a formatted message.
func New(status Status, format string, args ...any) *Error {
	return &Error{Status: status, Message: fmt.Sprintf(format, args...)}
}

// Wrap builds an Error that hides cause behind a client-safe message.
func Wrap(status Status, cause error, format string, args ...any) *Error {
	return &Error{Status: status, Message: fmt.Sprintf(format, args...), Cause: cause}
}

// From converts any error into an API error. Errors that are not API errors become INTERNAL
// with a fixed message, so internal details never reach a client.
func From(err error) *Error {
	var apiErr *Error
	if errors.As(err, &apiErr) {
		return apiErr
	}
	return New(Internal, "internal error")
}

// Is reports whether err is an API error with the given status.
func Is(err error, status Status) bool {
	var apiErr *Error
	return errors.As(err, &apiErr) && apiErr.Status == status
}
