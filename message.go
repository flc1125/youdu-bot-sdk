package youdubot

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/flc1125/youdu-bot-sdk/internal/wire"
)

// ChatType identifies the kind of conversation, such as a direct or group chat.
type ChatType string

const (
	// ChatUnknown means the message supplied no usable chat type.
	ChatUnknown ChatType = ""
	// ChatSingle identifies a direct chat.
	ChatSingle ChatType = "single"
	// ChatGroup identifies a group chat.
	ChatGroup ChatType = "group"
)

// Chat identifies a conversation. Use [SingleChat] or [GroupChat] to construct
// a destination for [Client.Send].
type Chat struct {
	// ID is the peer's user ID for a direct chat or the session ID for a group chat.
	ID string
	// Type is the kind of conversation.
	Type ChatType
}

// SingleChat returns the direct chat with the user identified by userID.
func SingleChat(userID string) Chat { return Chat{ID: userID, Type: ChatSingle} }

// GroupChat returns the group chat with the given session ID.
func GroupChat(id string) Chat { return Chat{ID: id, Type: ChatGroup} }

// The server delivers to a group only when chatType is group. Without a type, a group ID is treated as a user ID,
// so the type must be explicit.
func (c Chat) validate() error {
	if strings.TrimSpace(c.ID) == "" {
		return errors.New("youdubot: chat ID is required")
	}
	if c.ID == "0" || strings.TrimSpace(c.ID) != c.ID || !utf8.ValidString(c.ID) || strings.ContainsFunc(c.ID, unicode.IsControl) {
		return errors.New("youdubot: invalid chat ID")
	}
	if c.Type != ChatSingle && c.Type != ChatGroup {
		return fmt.Errorf("youdubot: chat type must be %q or %q", ChatSingle, ChatGroup)
	}
	return nil
}

// normalizeChatType accepts the spellings used across server versions for both
// messages and events. It preserves unfamiliar values.
func normalizeChatType(s string) ChatType {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "single", "direct":
		return ChatSingle
	case "group", "groupchat":
		return ChatGroup
	default:
		return ChatType(s)
	}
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

	// messageRevoke marks a callback to deliver as a Revocation.
	messageRevoke MessageType = "revoke"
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

// Message contains the data of a received message. It can be retained
// independently of the [Incoming] callback and its client.
type Message struct {
	// ID is the message identifier supplied by Youdu.
	ID string
	// UID is Youdu's msgUid, if available. It can help identify redeliveries.
	UID string
	// Type identifies the message kind.
	Type MessageType
	// Chat preserves the callback's chat ID and type. Missing fields have
	// their zero values. In [Client.OnMessage], a [ChatSingle] type means that
	// the server explicitly identified a direct chat with the sender.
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
	// Raw is the original callback body. A forwarded conversation in it may
	// include revoked content. The encoding/json package ignores this field.
	Raw json.RawMessage `json:"-"`
}

// Revocation is a notice that a message was revoked.
type Revocation struct {
	// ID and UID identify the notice as reported by Youdu. UID can be empty.
	ID, UID string
	// Chat and Sender are as reported. Missing fields have their zero values.
	Chat   Chat
	Sender Sender
	// Time is the creation time, or zero if unavailable.
	Time time.Time
	// Raw is the original callback body. It may include the revoked content.
	// The encoding/json package ignores this field.
	Raw json.RawMessage `json:"-"`
}

// parseMessage returns the message and a separate key for callback ordering.
// The key may use legacy defaults and must never be used as a destination.
func parseMessage(f wire.Frame, botGID wire.ID) (*Message, Chat, error) {
	var body *wire.Message
	if err := json.Unmarshal(f.Body, &body); err != nil {
		return nil, Chat{}, fmt.Errorf("youdubot: decode message callback: %w", err)
	}
	if body == nil {
		return nil, Chat{}, errors.New("youdubot: null message callback")
	}
	chat := Chat{ID: string(body.ChatID)}
	// Preserve unfamiliar strings, but never infer a route from the sender.
	var chatType string
	if len(body.ChatType) > 0 && json.Unmarshal(body.ChatType, &chatType) == nil {
		chat.Type = normalizeChatType(chatType)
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
		Time: fromMillis(body.CreateTime),
		Raw:  f.Body,
	}
	dispatchKey := chat
	if len(body.ChatType) == 0 || chat.Type == ChatSingle {
		dispatchKey = SingleChat(cmp.Or(chat.ID, m.Sender.UserID))
	}
	decoded := &body.Raw.Decoded
	if wire.IsRevoke(body.MsgType) || wire.IsRevoke(decoded.MsgType) || wire.IsRevoke(pushed.MsgType) {
		m.Type = messageRevoke
		return m, dispatchKey, nil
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
	m.Text, m.Media = inboundContent(body, m.Quote)
	m.Type = MessageType(strings.ToLower(string(body.MsgType)))
	if m.Type == "" {
		switch {
		case m.Text != "":
			m.Type = MessageText
		case len(m.Media) > 0:
			m.Type = MessageType(m.Media[0].Kind)
		}
	}
	return m, dispatchKey, nil
}

func fromMillis(ms wire.Int) time.Time {
	if ms <= 0 {
		return time.Time{}
	}
	return time.UnixMilli(int64(ms))
}
