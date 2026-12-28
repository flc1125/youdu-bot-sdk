package youdubot

import (
	"context"
	"errors"
	"strings"

	"github.com/flc1125/youdu-bot-sdk/internal/wire"
)

// Incoming is a message callback bound to its receiving client, even across
// reconnects. Keep only [Incoming.Message] for long-term storage. Constructing
// or decoding an Incoming does not grant reply or knowledge base access.
type Incoming struct {
	// Message is the received data. Treat it as read-only. Replacing the
	// pointer invalidates this callback's reply and knowledge base methods.
	Message *Message

	client    *Client
	original  *Message
	reqID     string
	senderID  string
	replyChat Chat
	// Copies share the lock because replies reuse the same request ID.
	replying chan struct{}
}

func (in *Incoming) bound() bool {
	return in != nil && in.client != nil && in.Message != nil && in.Message == in.original
}

func (in *Incoming) canReply() bool {
	return in.bound() && in.reqID != ""
}

// Never authorize a follow-up send from a legacy default or an edited chat.
func (in *Incoming) hasReplyChat() bool {
	chat := in.replyChat
	return chat == in.Message.Chat && chat.validate() == nil && chat.ID != "0" && strings.TrimSpace(chat.ID) == chat.ID
}

// Reply replies once and returns the request and acknowledgment details.
// It never sends a follow-up on failure. As with [Client.Send], an
// [ErrDeliveryUnknown] outcome means the message may have been delivered.
//
// Concurrent replies to one callback are serialized. If a previous reply
// still has an outstanding acknowledgment, the client reconnects before
// sending. A missing callback or request ID returns [ErrNotReplyable].
func (in *Incoming) Reply(ctx context.Context, content Content) (DeliveryResult, error) {
	return in.reply(ctx, content, false)
}

// ReplyWithFallback replies once. Only an explicit [CodeContextMissing] ACK
// permits one direct send to the original, unchanged chat. The callback must
// supply both the chat ID and type. The result describes the last attempt.
// If both attempts fail, the error is a [*FallbackError].
func (in *Incoming) ReplyWithFallback(ctx context.Context, content Content) (DeliveryResult, error) {
	return in.reply(ctx, content, true)
}

func (in *Incoming) reply(ctx context.Context, content Content, fallback bool) (DeliveryResult, error) {
	if !in.canReply() {
		return DeliveryResult{}, ErrNotReplyable
	}
	body, err := outbound(content)
	if err != nil {
		return DeliveryResult{}, err
	}
	if err := in.lockReply(ctx); err != nil {
		return DeliveryResult{}, err
	}
	defer in.unlockReply()
	result, err := in.respond(ctx, body)
	rejected, ok := err.(*ProtocolError)
	if !fallback || !ok || rejected.Code != CodeContextMissing || !in.hasReplyChat() || ctx.Err() != nil {
		return result, err
	}
	sent, err := in.client.send(ctx, in.replyChat, body)
	if err != nil {
		return sent, &FallbackError{Reply: rejected, Send: err}
	}
	return sent, nil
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
func (in *Incoming) respond(ctx context.Context, body wire.Outbound) (DeliveryResult, error) {
	for {
		cn, err := in.client.acquire(ctx)
		if err != nil {
			return DeliveryResult{}, err
		}
		if err := ctx.Err(); err != nil {
			return DeliveryResult{}, err
		}
		if !cn.acks.awaitingLateAck(in.reqID) {
			return cn.roundTrip(ctx, wire.CmdRespond, in.reqID, body, in.client.cfg.ackTimeout)
		}
		cn.close(errors.New("youdubot: previous reply ACK is still pending"))
	}
}
