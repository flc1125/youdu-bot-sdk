package youdubot

import (
	"context"
	"errors"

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

// CanReply reports whether this callback has a local reply context.
// The server may still reject an expired context.
func (in *Incoming) CanReply() bool {
	return in.bound() && in.reqID != ""
}

// DirectPeer returns the sender ID only when the original callback explicitly
// identifies a single chat with that sender. Missing or edited identities,
// unbound callbacks and replaced messages return an empty ID and false.
func (in *Incoming) DirectPeer() (string, bool) {
	if !in.bound() || in.replyChat.Type != ChatSingle || !in.hasReplyChat() {
		return "", false
	}
	return in.senderID, true
}

// Never authorize a follow-up send from an incomplete or edited chat.
func (in *Incoming) hasReplyChat() bool {
	chat := in.replyChat
	if chat != in.Message.Chat || chat.validate() != nil {
		return false
	}
	return chat.Type == ChatGroup || (chat.ID == in.senderID && in.Message.Sender.UserID == in.senderID)
}

// ReplyOption configures one call to [Incoming.Reply].
type ReplyOption func(*replyOptions)

type replyOptions struct {
	fallback bool
}

// WithFallback allows one direct send after an explicit [CodeContextMissing]
// rejection. The callback must identify an unchanged group or a verified
// [Incoming.DirectPeer].
// Timeouts, disconnects and other rejections never trigger a direct send.
func WithFallback() ReplyOption {
	return func(o *replyOptions) { o.fallback = true }
}

// Reply makes one attempt by default and returns the last attempted write's
// request and acknowledgment details. [WithFallback] allows one follow-up
// send. If that send fails before the direct write, the result retains the
// original rejection. If both operations fail, a [*FallbackError] holds both
// errors. Check [DeliveryResult.Outcome] before deciding whether to retry.
//
// Concurrent replies to one callback are serialized. Across callbacks with
// the same request ID, the client waits for the active write to finish.
// If that write times out with an ACK still pending, the client reconnects
// before reusing the ID. It also reconnects when too many replies await late ACKs.
// A missing callback or request ID returns [ErrNotReplyable].
func (in *Incoming) Reply(ctx context.Context, content Content, opts ...ReplyOption) (DeliveryResult, error) {
	if !in.CanReply() {
		return DeliveryResult{}, ErrNotReplyable
	}
	var options replyOptions
	for _, opt := range opts {
		if opt == nil {
			return DeliveryResult{}, errors.New("youdubot: reply option is nil")
		}
		opt(&options)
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
	if !options.fallback || !ok || rejected.Code != CodeContextMissing || !in.hasReplyChat() || ctx.Err() != nil {
		return result, err
	}
	return in.sendFallback(ctx, body, result, rejected)
}

func (in *Incoming) sendFallback(ctx context.Context, body wire.Outbound, reply DeliveryResult, rejected *ProtocolError) (DeliveryResult, error) {
	sent, err := in.client.send(ctx, in.replyChat, body)
	if err != nil {
		err = &FallbackError{Reply: rejected, Send: err}
	}
	if sent.Outcome() == NotAttempted {
		return reply, err
	}
	sent.FallbackAttempted = true
	return sent, err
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
	return in.client.request(ctx, wire.CmdRespond, in.reqID, body)
}
