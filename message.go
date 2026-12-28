package youdubot

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/flc1125/youdu-bot-sdk/internal/wire"
)

// ChatType identifies whether a chat is a single chat or a group chat.
type ChatType string

const (
	// ChatSingle identifies a one-to-one chat.
	ChatSingle ChatType = "single"
	// ChatGroup identifies a group chat.
	ChatGroup ChatType = "group"
)

// Chat identifies a conversation. Use [SingleChat] or [GroupChat] to construct
// a destination for [Client.Send].
type Chat struct {
	// ID is the peer's user ID for a single chat or the session ID for a group chat.
	ID string
	// Type is the kind of conversation.
	Type ChatType
}

// SingleChat returns the chat with the user identified by userID.
func SingleChat(userID string) Chat { return Chat{ID: userID, Type: ChatSingle} }

// GroupChat returns the group chat with the given session ID.
func GroupChat(id string) Chat { return Chat{ID: id, Type: ChatGroup} }

// The server delivers to a group only when chatType is group. Without a type, a group ID is treated as a user ID,
// so the type must be explicit.
func (c Chat) validate() error {
	if strings.TrimSpace(c.ID) == "" {
		return errors.New("youdubot: chat ID is required")
	}
	if c.Type != ChatSingle && c.Type != ChatGroup {
		return fmt.Errorf("youdubot: chat type must be %q or %q", ChatSingle, ChatGroup)
	}
	return nil
}

// Sender identifies the sender of an incoming [Message].
type Sender struct {
	// UserID is the sender's Youdu user ID.
	UserID string
	// Account is the sender's Youdu account name.
	Account string
	// Name is the sender's display name.
	Name string
}

// MessageType identifies the kind of an incoming message.
// Unrecognized types from the server are returned in lowercase.
type MessageType string

const (
	// MessageText identifies a text message.
	MessageText MessageType = "text"
	// MessageImage identifies an image message.
	MessageImage MessageType = "image"
	// MessageFile identifies a file message.
	MessageFile MessageType = "file"
	// MessageAudio identifies an audio message.
	MessageAudio MessageType = "audio"
	// MessageVideo identifies a video message.
	MessageVideo MessageType = "video"
	// MessageRevoke identifies a revocation notice. Only Raw may contain stale content.
	MessageRevoke MessageType = "revoke"
)

// Quote describes a message referenced by the current sender.
type Quote struct {
	// ID and ChatID identify the original message and its conversation.
	ID, ChatID string
	// Sender is the author of the original message.
	Sender Sender
	// Time is the original creation time, or zero if unknown.
	Time time.Time
	// Text is the quoted text, including native emoji codes.
	Text string
	// Media contains only attachments in the quoted content.
	Media []Media
}

// Message is an incoming message delivered to [Handler.HandleMessage].
// Pass the received Message to [Client.Reply] to reply to it.
type Message struct {
	// ID is the message identifier supplied by Youdu.
	ID string
	// UID is Youdu's msgUid, if available. It can help identify redeliveries.
	UID string
	// Type identifies the message kind.
	Type MessageType
	// Chat is the conversation that received the message.
	Chat Chat
	// Sender identifies the sender.
	Sender Sender
	// Text is the message text, or the empty string if the callback has no text.
	Text string
	// Media lists attachments available through [Client.Download].
	Media []Media
	// Quote holds the original message, if supplied in a quoted reply.
	Quote *Quote
	// Merged holds a forwarded conversation when one is present.
	Merged *MergedMessage
	// MentionedUserIDs lists distinct users directly mentioned in this group message.
	MentionedUserIDs []string
	// MentionedAll reports whether the group message addresses everyone.
	MentionedAll bool
	// Mentioned reports whether a group message's native @ list includes the bot.
	// It is false when the server has not returned the bot's user ID.
	Mentioned bool
	// Time is the server's message creation time, or the zero time if unavailable.
	Time time.Time
	// Raw is the original callback body. It may include revoked content.
	// The encoding/json package ignores this field.
	Raw json.RawMessage `json:"-"`

	reqID string
	// Preserve callback provenance separately from the editable public fields.
	origin   *callbackOrigin
	senderID string
	// replyChat retains the original explicit route for follow-up sends.
	replyChat Chat
	// replying serializes replies to this message: replies reuse the callback's reqId, so ACKs can only be
	// matched in send order.
	replying chan struct{}
}

// A unique, non-zero-sized marker ties a callback to its receiving client
// without keeping the client and its credentials alive in stored messages.
type callbackOrigin byte

// Only a route supplied by the callback can authorize a follow-up send.
// Legacy defaults and edits to the exported Chat must not redirect it.
func (m *Message) hasReplyChat() bool {
	chat := m.replyChat
	return chat == m.Chat && chat.validate() == nil && chat.ID != "0" && strings.TrimSpace(chat.ID) == chat.ID
}

func parseMessage(f wire.Frame, botGID wire.ID) (*Message, error) {
	var body wire.Message
	if err := json.Unmarshal(f.Body, &body); err != nil {
		return nil, fmt.Errorf("youdubot: decode message callback: %w", err)
	}
	chat := Chat{ID: string(body.ChatID)}
	// Legacy callbacks can omit the type. Never guess a destination for an
	// explicitly provided, unrecognized chat type.
	if len(body.ChatType) == 0 {
		chat.Type = ChatSingle
	} else if err := json.Unmarshal(body.ChatType, &chat.Type); err != nil {
		chat.Type = ""
	}
	pushed := body.Pushed()
	m := &Message{
		ID:   string(body.MsgID),
		UID:  string(cmp.Or(body.MsgUID, pushed.MsgUID)),
		Chat: chat,
		Sender: Sender{
			UserID:  string(body.From.UserID),
			Account: body.From.Account,
			Name:    body.From.Name,
		},
		Time:     fromMillis(body.CreateTime),
		Raw:      f.Body,
		reqID:    f.Headers.ReqID,
		replying: make(chan struct{}, 1),
	}
	if len(body.ChatType) != 0 {
		m.replyChat = chat
	}
	if chat.ID == "" && chat.Type == ChatSingle {
		m.Chat.ID = m.Sender.UserID
	}
	decoded := &body.Raw.Decoded
	if wire.IsRevoke(body.MsgType) || wire.IsRevoke(decoded.MsgType) || wire.IsRevoke(pushed.MsgType) {
		m.Type = MessageRevoke
		return m, nil
	}
	if chat.Type == ChatGroup {
		m.MentionedUserIDs, m.MentionedAll = decoded.Mentions()
		m.Mentioned = slices.Contains(m.MentionedUserIDs, string(botGID))
	}
	switch decoded.MsgType {
	case "10":
		m.Quote = parseQuote(decoded.Reference)
	case "12":
		var budget mergeBudget
		m.Merged = budget.parse(decoded, 1)
	}
	m.Text, m.Media = inboundContent(&body, m.Quote)
	m.Type = MessageType(strings.ToLower(string(body.MsgType)))
	if m.Type == "" {
		switch {
		case m.Text != "":
			m.Type = MessageText
		case len(m.Media) > 0:
			m.Type = MessageType(m.Media[0].Kind)
		}
	}
	return m, nil
}

func fromMillis(ms wire.Int) time.Time {
	if ms <= 0 {
		return time.Time{}
	}
	return time.UnixMilli(int64(ms))
}
