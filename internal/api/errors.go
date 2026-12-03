package api

// ResponseError reports a response that was received but is unusable: a
// non-2xx HTTP status, a Prometheus error envelope, invalid JSON, an
// unsupported result type, or a missing query result. The backend was
// reachable; it answered with a failure or malformed body. Message contains
// the full human-readable text; HTTPStatus, ErrorType and Op are provided for
// programmatic inspection. Unwrap reaches the underlying cause when present.
//
// Transport failures (backend unavailable, connection reset, TLS, timeout,
// context cancellation, body reads) are NOT wrapped: they are returned
// natively (for example *url.Error or context.Canceled) so errors.As/errors.Is
// keep working and no duplicate wrapper layer is added.
type ResponseError struct {
	StatusCode                         int
	Op, HTTPStatus, ErrorType, Message string
	Err                                error
}

func (e *ResponseError) Error() string {
	if e == nil || e.Message == "" {
		return "response error"
	}
	return e.Message
}

func (e *ResponseError) Unwrap() error { return e.Err }
