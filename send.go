package youdubot

import (
	"context"
	"errors"

	"github.com/flc1125/youdu-bot-sdk/internal/wire"
)

// Send sends content to a chat and returns nil when the server acknowledges it.
//
// Send waits for an authenticated connection until ctx is done or
// [Client.Run] stops. If Send returns [ErrDeliveryUnknown], the message may
// have been delivered. Consider the impact of a duplicate before resending.
func (c *Client) Send(ctx context.Context, to Chat, content Content) error {
	if err := to.validate(); err != nil {
		return err
	}
	body, err := outbound(content)
	if err != nil {
		return err
	}
	body.ChatID, body.ChatType = to.ID, string(to.Type)
	cn, err := c.acquire(ctx)
	if err != nil {
		return err
	}
	return cn.roundTrip(ctx, wire.CmdSend, wire.NewRequestID(wire.CmdSend), body, c.cfg.ackTimeout)
}

// Reply replies to a received message and waits for an acknowledgment as
// [Client.Send] does.
//
// Reply can use the current connection to reply to a message received before
// a reconnect. Concurrent replies to the same message are serialized. If a
// previous reply still has an outstanding acknowledgment, Reply reconnects
// before sending. Reply returns [ErrNotReplyable] if m has no callback reference.
func (c *Client) Reply(ctx context.Context, m *Message, content Content) error {
	if m == nil || m.reqID == "" {
		return ErrNotReplyable
	}
	body, err := outbound(content)
	if err != nil {
		return err
	}
	select {
	case m.replying <- struct{}{}:
		defer func() { <-m.replying }()
	case <-ctx.Done():
		return ctx.Err()
	}
	for {
		cn, err := c.acquire(ctx)
		if err != nil {
			return err
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		if !cn.acks.awaitingLateAck(m.reqID) {
			return cn.roundTrip(ctx, wire.CmdRespond, m.reqID, body, c.cfg.ackTimeout)
		}
		cn.close(errors.New("youdubot: previous reply ACK is still pending"))
	}
}

func outbound(content Content) (wire.Outbound, error) {
	if content == nil {
		return wire.Outbound{}, errors.New("youdubot: content is nil")
	}
	return content.outbound()
}
