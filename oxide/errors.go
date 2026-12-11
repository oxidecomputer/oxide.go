package oxide

import (
	"errors"
	"fmt"
	"net/http"
)

// APIError represents an error response returned by the Oxide API.
//
// Use errors.AsType[*oxide.APIError](err) (Go 1.26+) or AsAPIError(err) to
// inspect the HTTP status code, Oxide error code, message, and request ID.
type APIError struct {
	StatusCode int
	ErrorCode  string
	Message    string
	RequestID  string
	Header     http.Header
	RawBody    []byte
}

// Error implements the error interface with structured diagnostics.
func (e *APIError) Error() string {
	status := http.StatusText(e.StatusCode)
	if status == "" {
		status = fmt.Sprintf("HTTP %d", e.StatusCode)
	} else {
		status = fmt.Sprintf("%d %s", e.StatusCode, status)
	}
	switch {
	case e.ErrorCode != "" && e.RequestID != "":
		return fmt.Sprintf("oxide api error (%s, code=%s, request_id=%s): %s", status, e.ErrorCode, e.RequestID, e.Message)
	case e.RequestID != "":
		return fmt.Sprintf("oxide api error (%s, request_id=%s): %s", status, e.RequestID, e.Message)
	case e.Message != "":
		return fmt.Sprintf("oxide api error (%s): %s", status, e.Message)
	default:
		return fmt.Sprintf("oxide api error (%s)", status)
	}
}

// AsAPIError extracts an *APIError from err if present.
func AsAPIError(err error) (*APIError, bool) {
	return errors.AsType[*APIError](err)
}

// IsNotFound reports whether err is a 404 Not Found API error.
func IsNotFound(err error) bool {
	apiErr, ok := errors.AsType[*APIError](err)
	return ok && apiErr.StatusCode == http.StatusNotFound
}

// IsUnauthorized reports whether err is a 401 Unauthorized API error.
func IsUnauthorized(err error) bool {
	apiErr, ok := errors.AsType[*APIError](err)
	return ok && apiErr.StatusCode == http.StatusUnauthorized
}

// IsForbidden reports whether err is a 403 Forbidden API error.
func IsForbidden(err error) bool {
	apiErr, ok := errors.AsType[*APIError](err)
	return ok && apiErr.StatusCode == http.StatusForbidden
}

// IsConflict reports whether err is a 409 Conflict API error.
func IsConflict(err error) bool {
	apiErr, ok := errors.AsType[*APIError](err)
	return ok && apiErr.StatusCode == http.StatusConflict
}

// IsBadRequest reports whether err is a 400 Bad Request API error.
func IsBadRequest(err error) bool {
	apiErr, ok := errors.AsType[*APIError](err)
	return ok && apiErr.StatusCode == http.StatusBadRequest
}

// IsTooManyRequests reports whether err is a 429 Too Many Requests API error.
func IsTooManyRequests(err error) bool {
	apiErr, ok := errors.AsType[*APIError](err)
	return ok && apiErr.StatusCode == http.StatusTooManyRequests
}
