// Package transport holds HTTP error handling shared by media and V5 requests.
package transport

import (
	"context"
	"errors"
)

// RequestError hides transport error text, which may contain private media or
// document URLs. The cause stays available to errors.Is and errors.As.
type RequestError struct {
	Operation string
	Cause     error
}

// Error describes the operation without the URL.
func (e *RequestError) Error() string {
	reason := "request failed"
	switch {
	case errors.Is(e.Cause, context.Canceled):
		reason = context.Canceled.Error()
	case errors.Is(e.Cause, context.DeadlineExceeded):
		reason = context.DeadlineExceeded.Error()
	}
	return "youdubot: " + e.Operation + ": " + reason
}

// Unwrap returns the original transport error.
func (e *RequestError) Unwrap() error { return e.Cause }
