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

func outbound(content Content) (wire.Outbound, error) {
	if nilArgument(content) {
		return wire.Outbound{}, errors.New("youdubot: content is nil")
	}
	return content.outbound()
}
