package mdd

import (
	"errors"
	"net/http"

	"github.com/metadata-driven/mdd/driver"
)

// ErrNotFound indicates that a requested record does not exist.
var ErrNotFound = driver.ErrNotFound

// HTTPError carries an HTTP status and a display message.
type HTTPError struct {
	status  int
	message string
	cause   error
}

// NewHTTPError creates an error for a 4xx or 5xx response.
// An invalid status is treated as 500. An empty message uses the status text.
func NewHTTPError(status int, message string) *HTTPError {
	if status < 400 || status > 599 {
		status = http.StatusInternalServerError
	}
	if message == "" {
		message = http.StatusText(status)
	}
	if message == "" {
		message = "HTTP error"
	}
	return &HTTPError{status: status, message: message}
}

// NewNotFoundError creates a 404 error that matches ErrNotFound.
func NewNotFoundError(message string) *HTTPError {
	return wrapHTTPError(http.StatusNotFound, message, ErrNotFound)
}

func wrapHTTPError(status int, message string, cause error) *HTTPError {
	err := NewHTTPError(status, message)
	err.cause = cause
	return err
}

func (e *HTTPError) Error() string   { return e.message }
func (e *HTTPError) StatusCode() int { return e.status }
func (e *HTTPError) Unwrap() error   { return e.cause }

// HTTPStatusCode returns 200 for nil, the status carried by an error, or 500
// for other errors. It follows wrapped errors.
func HTTPStatusCode(err error) int {
	if err == nil {
		return http.StatusOK
	}
	var statusError interface {
		error
		StatusCode() int
	}
	if errors.As(err, &statusError) {
		if status := statusError.StatusCode(); status >= 400 && status <= 599 {
			return status
		}
	}
	return http.StatusInternalServerError
}
