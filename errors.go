package youdubot

import (
	"errors"
	"fmt"

	"github.com/flc1125/youdu-bot-sdk/internal/wire"
)

var (
	// ErrNotStarted means a send or media operation ran before [Client.Start]
	// or [Client.Run] began. [Client.WaitReady] can wait across startup.
	ErrNotStarted = errors.New("youdubot: client has not started")
	// ErrAlreadyStarted is returned by a second call to [Client.Start] or
	// [Client.Run] on the same client.
	ErrAlreadyStarted = errors.New("youdubot: client has already been started")
	// ErrClosed is wrapped by operations that require a connection after
	// the client stops. The returned error also wraps the reason it stopped.
	ErrClosed = errors.New("youdubot: client closed")
	// ErrNotReplyable means the value did not come from a callback or the
	// server supplied no request ID.
	ErrNotReplyable = errors.New("youdubot: message has no reply context")
	// ErrDeliveryUnknown means the client did not receive an acknowledgment
	// after attempting a send or reply. The message may have been delivered.
	ErrDeliveryUnknown = errors.New("youdubot: delivery outcome unknown")
)

// Error codes returned by the Youdu server.
const (
	// CodeAuthFailed means Youdu rejected the credentials. [Client.Run],
	// [Client.Start] or [Client.Wait] returns a [*ProtocolError] with this code.
	CodeAuthFailed = wire.CodeAuthFailed
	// CodeTokenInvalid means Youdu rejected the session token. The client
	// automatically re-authenticates.
	CodeTokenInvalid = wire.CodeTokenInvalid
	// CodeContextMissing means the callback's reply context is unavailable.
	CodeContextMissing = wire.CodeContextMissing
)

// ProtocolError reports a request rejected by the Youdu server.
type ProtocolError struct {
	// Command is the operation rejected by Youdu.
	Command string
	// Code is the nonzero server error code.
	Code int
	// Message is the server's diagnostic detail. It may contain private data
	// and is omitted from Error and JSON.
	Message string `json:"-"`
}

// Error returns the operation and server error code.
func (e *ProtocolError) Error() string {
	return fmt.Sprintf("youdubot: %s rejected (%d)", e.Command, e.Code)
}

// MediaHTTPError reports a non-200 upload or download response.
// It retains neither the response body nor the server's status text.
type MediaHTTPError struct {
	// Operation is "upload" or "download".
	Operation string
	// HTTPStatus is the numeric HTTP response status.
	HTTPStatus int
}

// Error returns the media operation and HTTP status code.
func (e *MediaHTTPError) Error() string {
	return fmt.Sprintf("youdubot: %s failed (HTTP %d)", e.Operation, e.HTTPStatus)
}

// PanicError reports a panic in a callback. It goes to [Client.OnError].
type PanicError struct {
	// Value is the value passed to panic.
	Value any
	// Stack is the stack trace of the callback.
	Stack []byte
}

// Error returns the panic value without the stack trace.
func (e *PanicError) Error() string {
	return fmt.Sprintf("youdubot: callback panicked: %v", e.Value)
}

func ackError(command string, f wire.Frame) error {
	if f.Code == nil {
		return fmt.Errorf("youdubot: %s ACK has no errCode", command)
	}
	if *f.Code != wire.CodeOK {
		return &ProtocolError{Command: command, Code: *f.Code, Message: f.Msg}
	}
	return nil
}

func deliveryUnknown(command string, cause error) error {
	return fmt.Errorf("%w: %s: %w", ErrDeliveryUnknown, command, cause)
}
