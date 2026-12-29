package youdubot

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/flc1125/youdu-bot-sdk/internal/wire"
)

// DeliveryOutcome classifies a single request independently of connection errors.
type DeliveryOutcome uint8

const (
	// NotAttempted means no write was attempted.
	NotAttempted DeliveryOutcome = iota
	// Unknown means a write was attempted without a conclusive ACK.
	// The message may have been delivered.
	Unknown
	// Rejected means the server explicitly rejected this request.
	Rejected
	// Accepted means the server accepted this request, regardless of read status.
	Accepted
)

// String returns a stable label for logging a delivery outcome.
func (o DeliveryOutcome) String() string {
	switch o {
	case NotAttempted:
		return "not_attempted"
	case Unknown:
		return "unknown"
	case Rejected:
		return "rejected"
	case Accepted:
		return "accepted"
	default:
		return fmt.Sprintf("DeliveryOutcome(%d)", o)
	}
}

// DeliveryResult describes one send or reply attempt. The zero value means
// no write was attempted. A successful ACK confirms server acceptance only.
type DeliveryResult struct {
	// Command is send_msg or respond_msg.
	Command string
	// RequestID correlates the ACK. Replies reuse the callback request ID,
	// so this value is unsuitable as a global idempotency key.
	RequestID string
	// AckCode is nil without an ACK, zero on success and nonzero on rejection.
	AckCode *int
	// MessageID and MessageUID are set only when the server supplies them
	// in a successful ACK. Either can be empty.
	MessageID, MessageUID string
	// FallbackAttempted reports whether [Incoming.Reply] attempted a direct
	// send after a rejection. It remains true even if that send failed.
	FallbackAttempted bool
}

// Outcome reports the result of this request's last write attempt. Use it
// before inspecting the error chain, which may also describe a session failure.
func (r DeliveryResult) Outcome() DeliveryOutcome {
	switch {
	case r.AckCode != nil && *r.AckCode == 0:
		return Accepted
	case r.AckCode != nil:
		return Rejected
	case r.RequestID != "":
		return Unknown
	default:
		return NotAttempted
	}
}

func (r DeliveryResult) acknowledged(f wire.Frame) (DeliveryResult, error) {
	r.AckCode = f.Code
	if err := ackError(r.Command, f); err != nil {
		return r, err
	}
	// Only expose known message identifiers. Never retain raw headers or body.
	var body wire.Delivery
	if len(f.Body) > 0 && json.Unmarshal(f.Body, &body) == nil {
		r.MessageID, r.MessageUID = string(body.MsgID), string(body.MsgUID)
	}
	return r, nil
}

// Send sends one message to a chat and returns its request and acknowledgment
// details. It never splits or retries the message automatically.
//
// Send returns [ErrNotStarted] before startup. Once started, it waits for
// authentication until ctx is done or the client stops.
// If Send returns [ErrDeliveryUnknown], the message may
// have been delivered. The result retains the request ID in that case.
func (c *Client) Send(ctx context.Context, to Chat, content Content) (DeliveryResult, error) {
	if err := to.validate(); err != nil {
		return DeliveryResult{}, err
	}
	body, err := outbound(content)
	if err != nil {
		return DeliveryResult{}, err
	}
	return c.send(ctx, to, body)
}

func (c *Client) send(ctx context.Context, to Chat, body wire.Outbound) (DeliveryResult, error) {
	body.ChatID, body.ChatType = to.ID, string(to.Type)
	return c.request(ctx, wire.CmdSend, wire.NewRequestID(wire.CmdSend), body)
}

func outbound(content Content) (wire.Outbound, error) {
	if nilArgument(content) {
		return wire.Outbound{}, errors.New("youdubot: content is nil")
	}
	return content.outbound()
}
