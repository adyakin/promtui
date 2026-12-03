package alerthistory

import (
	"context"
	"errors"
	"io"
	"net"
)

// Transport errors are not wrapped: a backend-unavailable failure is returned
// natively (for example *url.Error, net.Error, or context.Canceled) so
// errors.As(err, &urlErr) / errors.Is(err, context.Canceled) work directly,
// distinct from API response failure (see DataError and api.ResponseError) and
// from a successful-but-empty result (see Dataset.Availability).

// DataErrorKind classifies a typed data error.
type DataErrorKind uint8

const (
	// DataErrorResponse: the backend answered but the response is a failure
	// or unusable (non-2xx, error envelope, invalid JSON, unsupported type).
	DataErrorResponse DataErrorKind = iota
	// DataErrorPayload: a successful response could not be interpreted as
	// historical alert data.
	DataErrorPayload
	// DataErrorRange: the requested time range is invalid.
	DataErrorRange
)

// DataError is a typed data error: a request produced no usable historical
// alert data. It is distinct from a transport failure (the backend was
// unreachable; returned natively for errors.As) and from a successful query
// with no alert activity, which is reported through Dataset.Availability
// rather than as an error. Unwrap reaches the underlying cause when present.
type DataError struct {
	Kind  DataErrorKind
	Op    string
	Query string
	Err   error
}

func (e *DataError) Error() string {
	msg := "alerthistory: data error"
	switch e.Kind {
	case DataErrorResponse:
		msg = "alerthistory: api response failure"
	case DataErrorPayload:
		msg = "alerthistory: unusable historical data"
	case DataErrorRange:
		msg = "alerthistory: invalid time range"
	}
	if e.Op != "" {
		msg += ": " + e.Op
	}
	if e.Query != "" {
		msg += ": query " + e.Query
	}
	if e.Err != nil {
		msg += ": " + e.Err.Error()
	}
	return msg
}

func (e *DataError) Unwrap() error { return e.Err }

// IsDataError reports whether err (or anything it wraps) is a typed data
// error. Convenience over errors.As.
func IsDataError(err error) bool {
	var d *DataError
	return errors.As(err, &d)
}

// IsTransport reports whether err is a transport-level failure: backend
// unavailable, network error, timeout, or cancellation. Convenience over
// errors.As/errors.Is on the native cause.
func IsTransport(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return true
	}
	var netErr net.Error
	if errors.As(err, &netErr) {
		return true
	}
	// body reads / connection drops
	if errors.Is(err, io.ErrUnexpectedEOF) || errors.Is(err, io.EOF) || errors.Is(err, io.ErrClosedPipe) {
		return true
	}
	return false
}
