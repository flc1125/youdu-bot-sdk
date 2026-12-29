package youdubot

import (
	"context"
	"errors"
	"fmt"

	"github.com/flc1125/youdu-bot-sdk/internal/wire"
	"github.com/flc1125/youdu-bot-sdk/kb"
)

// Incoming is a received message bound to its client, even across reconnects.
// Editing the message fields does not change where a reply goes or whose
// knowledge base access is used. Keep only the [Message] for long-term storage.
// An Incoming that was constructed or decoded cannot reply.
type Incoming struct {
	Message

	client   *Client
	reqID    string
	senderID string
	route    Chat // zero unless the server identified the chat explicitly
	// Copies share the lock because replies reuse the same request ID.
	replying chan struct{}
}

// Reply sends content as a reply to this message. It returns nil once the
// server accepts it and a [*DeliveryError] otherwise. By default it makes one
// attempt. See [WithFallback] and [WithSplit].
//
// The client sends replies with the same request ID one at a time. After a
// timeout, it reconnects if the previous ACK is still missing when the next
// reply needs that ID. If the late ACK arrives first, it can reuse the connection.
// It also reconnects if more than 1,024 replies on one connection await late ACKs.
//
// If the message lacks a callback or request ID, the returned [*DeliveryError]
// wraps [ErrNotReplyable]. Use [errors.Is] to check for it.
func (in *Incoming) Reply(ctx context.Context, content Content, opts ...ReplyOption) error {
	if in == nil || in.client == nil || in.reqID == "" {
		return notAttempted(ErrNotReplyable)
	}
	var options deliveryOptions
	for _, opt := range opts {
		if nilArgument(opt) {
			return notAttempted(errNilDeliveryOption)
		}
		opt.applyDelivery(&options)
	}
	return in.client.deliver(ctx, in, in.route, content, options)
}

// KB reads the knowledge base using the original sender's permissions.
// Use the reader only for that sender's request. If the sender's user ID is
// invalid according to [kb.AsUser], reads fail with [kb.ErrInvalidScope].
func (in *Incoming) KB() *kb.Reader {
	if in == nil || in.client == nil {
		return kb.NewReader(nil, kb.Scope{})
	}
	return in.client.KB(kb.AsUser(in.senderID))
}

func (in *Incoming) lockReply(ctx context.Context) error {
	select {
	case in.replying <- struct{}{}:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (in *Incoming) unlockReply() { <-in.replying }

// respond requires the caller to hold the reply lock across all attempts.
func (in *Incoming) respond(ctx context.Context, body wire.Outbound, fallback bool) (Receipt, *DeliveryError) {
	receipt, rejected := in.client.request(ctx, wire.CmdRespond, in.reqID, body)
	if rejected == nil || !fallback || !rejected.contextMissing() || in.route.validate() != nil || ctx.Err() != nil {
		return receipt, rejected
	}
	return in.sendFallback(ctx, body, rejected)
}

// sendFallback reports the original rejection if no fallback write was attempted.
func (in *Incoming) sendFallback(ctx context.Context, body wire.Outbound, rejected *DeliveryError) (Receipt, *DeliveryError) {
	receipt, failure := in.client.send(ctx, in.route, body)
	if failure == nil {
		return receipt, nil
	}
	err := fmt.Errorf("fallback failed: %w (after reply: %w)", failure.Err, rejected.Err)
	if failure.Outcome == OutcomeNotAttempted {
		failure = rejected
	}
	failure.Err = err
	return Receipt{}, failure
}

func (e *DeliveryError) contextMissing() bool {
	rejected, ok := errors.AsType[*ProtocolError](e.Err)
	return ok && e.Outcome == OutcomeRejected && rejected.Code == CodeContextMissing
}
