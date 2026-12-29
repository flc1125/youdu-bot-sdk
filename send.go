package youdubot

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/flc1125/youdu-bot-sdk/internal/wire"
)

// DeliveryOutcome classifies a failed send or reply.
type DeliveryOutcome uint8

const (
	// OutcomeNotAttempted means no write was attempted.
	OutcomeNotAttempted DeliveryOutcome = iota
	// OutcomeUnknown means a write was attempted without a conclusive ACK.
	// The message may have been delivered.
	OutcomeUnknown
	// OutcomeRejected means the server explicitly rejected the message.
	OutcomeRejected
)

// String returns a stable label for logging a delivery outcome.
func (o DeliveryOutcome) String() string {
	switch o {
	case OutcomeNotAttempted:
		return "not_attempted"
	case OutcomeUnknown:
		return "unknown"
	case OutcomeRejected:
		return "rejected"
	default:
		return fmt.Sprintf("DeliveryOutcome(%d)", o)
	}
}

// DeliveryError is returned by every failed [Client.Send] and [Incoming.Reply].
// Check Outcome before retrying: resending an [OutcomeUnknown] message can duplicate it.
type DeliveryError struct {
	// Outcome tells whether the message could have been delivered.
	Outcome DeliveryOutcome
	// RequestID identifies the failed write, or is empty if there was none.
	// Replies reuse the callback's request ID, so it is not an idempotency key.
	RequestID string
	// Part is the one-based part that failed when using [WithSplit]. Earlier
	// parts were delivered and later ones were not sent. It is 1 without splitting.
	Part int
	// Err is the cause. If a [WithFallback] send also failed, it wraps that
	// error first and then the original rejection.
	Err error
}

// Error returns the cause, and the part number after the first part.
func (e *DeliveryError) Error() string {
	if e.Part > 1 {
		return fmt.Sprintf("youdubot: part %d: %v", e.Part, e.Err)
	}
	return e.Err.Error()
}

// Unwrap returns the cause.
func (e *DeliveryError) Unwrap() error { return e.Err }

func notAttempted(err error) *DeliveryError { return &DeliveryError{Part: 1, Err: err} }

// Receipt identifies one message accepted by the server. Acceptance does not
// mean that the message was read.
type Receipt struct {
	// RequestID identifies the accepted write.
	RequestID string
	// MessageID and MessageUID are empty if the server does not supply them.
	MessageID, MessageUID string
}

// ReplyOption configures one [Incoming.Reply].
type ReplyOption interface {
	applyDelivery(*deliveryOptions)
}

// SendOption configures one [Client.Send] or [Incoming.Reply].
type SendOption interface {
	ReplyOption
	sendOption()
}

type deliveryOptions struct {
	fallback    bool
	split       bool
	limit       int
	keep        bool
	receiptsDst *[]Receipt
}

type replyOption func(*deliveryOptions)

func (f replyOption) applyDelivery(o *deliveryOptions) { f(o) }

type sendOption struct{ replyOption }

func (sendOption) sendOption() {}

var errNilDeliveryOption = errors.New("youdubot: delivery option is nil")

// WithFallback lets a reply make one direct send to the chat after an explicit
// [CodeContextMissing] rejection. The server must have identified the group, or
// the direct chat and its sender. Timeouts, disconnects and other rejections
// never trigger a direct send.
func WithFallback() ReplyOption {
	return replyOption(func(o *deliveryOptions) { o.fallback = true })
}

// WithSplit sends long [Text] as several messages, using [SplitText]. Zero
// selects [DefaultTextLimit]. Each part waits for the previous one to be accepted.
// A reply uses the callback for the first part and direct sends for the rest,
// so a reply that needs several parts requires the same explicit chat as
// [WithFallback]. It has no effect on [Media].
func WithSplit(limit int) SendOption {
	return sendOption{func(o *deliveryOptions) { o.split, o.limit = true, limit }}
}

// WithReceipts appends a [Receipt] to dst for each accepted message, including
// the parts accepted before an error. The caller must not access dst concurrently.
func WithReceipts(dst *[]Receipt) SendOption {
	return sendOption{func(o *deliveryOptions) { o.keep, o.receiptsDst = true, dst }}
}

// Send sends content to a chat. It returns nil once the server accepts it and
// a [*DeliveryError] otherwise. It never retries, and splits only with [WithSplit].
//
// Before startup the error wraps [ErrNotStarted]. Once started, Send waits for
// authentication until ctx is done or the client stops. If the error wraps
// [ErrDeliveryUnknown], the message may have been delivered.
func (c *Client) Send(ctx context.Context, to Chat, content Content, opts ...SendOption) error {
	var options deliveryOptions
	for _, opt := range opts {
		if nilArgument(opt) {
			return notAttempted(errNilDeliveryOption)
		}
		opt.applyDelivery(&options)
	}
	if err := to.validate(); err != nil {
		return notAttempted(err)
	}
	return c.deliver(ctx, nil, to, content, options)
}

// deliver sends the first part as a reply if in is non-nil, and the rest to
// the chat. It returns the error interface so that success is an untyped nil.
func (c *Client) deliver(ctx context.Context, in *Incoming, to Chat, content Content, opts deliveryOptions) error {
	bodies, err := opts.bodies(content)
	if err != nil {
		return notAttempted(err)
	}
	if in != nil {
		if len(bodies) > 1 && to.validate() != nil {
			return notAttempted(errors.New("youdubot: a reply in several parts requires the original chat ID and type"))
		}
		if err := in.lockReply(ctx); err != nil {
			return notAttempted(err)
		}
		defer in.unlockReply()
	}
	for i, body := range bodies {
		var receipt Receipt
		var failure *DeliveryError
		if in != nil && i == 0 {
			receipt, failure = in.respond(ctx, body, opts.fallback)
		} else {
			receipt, failure = c.send(ctx, to, body)
		}
		if failure != nil {
			failure.Part = i + 1
			return failure
		}
		if opts.keep {
			*opts.receiptsDst = append(*opts.receiptsDst, receipt)
		}
	}
	return nil
}

func (o deliveryOptions) bodies(content Content) ([]wire.Outbound, error) {
	if o.keep && o.receiptsDst == nil {
		return nil, errors.New("youdubot: receipts destination is nil")
	}
	if nilArgument(content) {
		return nil, errors.New("youdubot: content is nil")
	}
	// Validate the text as a whole. A single part can be only whitespace.
	body, err := content.outbound()
	if err != nil {
		return nil, err
	}
	if !o.split || body.Text == nil {
		return []wire.Outbound{body}, nil
	}
	parts, err := splitValidText(body.Text.Content, o.limit)
	if err != nil {
		return nil, err
	}
	bodies := make([]wire.Outbound, len(parts))
	for i, part := range parts {
		bodies[i] = body
		bodies[i].Text = &wire.Text{Content: part}
	}
	return bodies, nil
}

func (c *Client) send(ctx context.Context, to Chat, body wire.Outbound) (Receipt, *DeliveryError) {
	body.ChatID, body.ChatType = to.ID, string(to.Type)
	return c.request(ctx, wire.CmdSend, wire.NewRequestID(wire.CmdSend), body)
}

func acknowledged(cmd, reqID string, f wire.Frame) (Receipt, *DeliveryError) {
	if err := ackError(cmd, f); err != nil {
		return Receipt{}, &DeliveryError{Outcome: OutcomeRejected, RequestID: reqID, Part: 1, Err: err}
	}
	receipt := Receipt{RequestID: reqID}
	// Only expose known message identifiers. Never retain raw headers or body.
	var body wire.Delivery
	if len(f.Body) > 0 && json.Unmarshal(f.Body, &body) == nil {
		receipt.MessageID, receipt.MessageUID = string(body.MsgID), string(body.MsgUID)
	}
	return receipt, nil
}
