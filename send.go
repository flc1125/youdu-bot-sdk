package youdubot

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/flc1125/youdu-bot-sdk/internal/wire"
)

// DeliveryResult describes one send or reply attempt. The zero value means
// no write was attempted. A successful ACK confirms server acceptance only.
type DeliveryResult struct {
	// Command is send_msg or respond_msg.
	Command string
	// RequestID correlates the ACK. Replies reuse the callback request ID.
	RequestID string
	// AckCode is nil without an ACK, zero on success and nonzero on rejection.
	AckCode *int
	// MessageID and MessageUID are set only when the server supplies them
	// in a successful ACK. Either can be empty.
	MessageID, MessageUID string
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

// Send sends content to a chat and returns nil when the server acknowledges it.
//
// Send waits for an authenticated connection until ctx is done or
// [Client.Run] stops. If Send returns [ErrDeliveryUnknown], the message may
// have been delivered. Consider the impact of a duplicate before resending.
func (c *Client) Send(ctx context.Context, to Chat, content Content) error {
	_, err := c.SendWithResult(ctx, to, content)
	return err
}

// SendWithResult sends one message like [Client.Send] and returns the request
// and acknowledgment details, including the request ID on an unknown outcome.
func (c *Client) SendWithResult(ctx context.Context, to Chat, content Content) (DeliveryResult, error) {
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
	cn, err := c.acquire(ctx)
	if err != nil {
		return DeliveryResult{}, err
	}
	return cn.roundTrip(ctx, wire.CmdSend, wire.NewRequestID(wire.CmdSend), body, c.cfg.ackTimeout)
}

// Reply replies to a received message and waits for an acknowledgment as
// [Client.Send] does.
//
// Reply can use the current connection to reply to a message received before
// a reconnect. Concurrent replies to the same message are serialized. If a
// previous reply still has an outstanding acknowledgment, Reply reconnects
// before sending. Reply returns [ErrNotReplyable] if m lacks a callback request
// ID or was received by another client.
func (c *Client) Reply(ctx context.Context, m *Message, content Content) error {
	_, err := c.ReplyWithResult(ctx, m, content)
	return err
}

// ReplyWithResult replies once like [Client.Reply] and returns the request
// and acknowledgment details. It never sends a follow-up on failure.
func (c *Client) ReplyWithResult(ctx context.Context, m *Message, content Content) (DeliveryResult, error) {
	return c.reply(ctx, m, content, false)
}

// ReplyWithFallback replies once. Only an explicit [CodeContextMissing] ACK
// permits one direct send to the original, unchanged chat. The callback must
// supply both the chat ID and type. The result describes the last attempt.
// If both attempts fail, the error is a [*FallbackError].
func (c *Client) ReplyWithFallback(ctx context.Context, m *Message, content Content) (DeliveryResult, error) {
	return c.reply(ctx, m, content, true)
}

// A callback belongs to the receiving client across reconnects.
func (c *Client) canReply(m *Message) bool {
	return m != nil && m.reqID != "" && m.origin != nil && m.origin == c.origin
}

func (c *Client) reply(ctx context.Context, m *Message, content Content, fallback bool) (DeliveryResult, error) {
	if !c.canReply(m) {
		return DeliveryResult{}, ErrNotReplyable
	}
	body, err := outbound(content)
	if err != nil {
		return DeliveryResult{}, err
	}
	if err := m.lockReply(ctx); err != nil {
		return DeliveryResult{}, err
	}
	defer m.unlockReply()
	result, err := c.respond(ctx, m, body)
	rejected, ok := err.(*ProtocolError)
	if !fallback || !ok || rejected.Code != CodeContextMissing || !m.hasReplyChat() || ctx.Err() != nil {
		return result, err
	}
	sent, err := c.send(ctx, m.replyChat, body)
	if err != nil {
		return sent, &FallbackError{Reply: rejected, Send: err}
	}
	return sent, nil
}

func (m *Message) lockReply(ctx context.Context) error {
	select {
	case m.replying <- struct{}{}:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (m *Message) unlockReply() { <-m.replying }

// respond requires the caller to hold the reply lock across all attempts.
func (c *Client) respond(ctx context.Context, m *Message, body wire.Outbound) (DeliveryResult, error) {
	for {
		cn, err := c.acquire(ctx)
		if err != nil {
			return DeliveryResult{}, err
		}
		if err := ctx.Err(); err != nil {
			return DeliveryResult{}, err
		}
		if !cn.acks.awaitingLateAck(m.reqID) {
			return cn.roundTrip(ctx, wire.CmdRespond, m.reqID, body, c.cfg.ackTimeout)
		}
		cn.close(errors.New("youdubot: previous reply ACK is still pending"))
	}
}

func outbound(content Content) (wire.Outbound, error) {
	if nilArgument(content) {
		return wire.Outbound{}, errors.New("youdubot: content is nil")
	}
	return content.outbound()
}
