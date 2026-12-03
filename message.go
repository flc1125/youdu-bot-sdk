package youdubot

import (
	"encoding/json"
	"errors"
	"fmt"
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
)

// Message is an incoming message delivered to [Handler.HandleMessage].
// Pass the received Message to [Client.Reply] to reply to it.
type Message struct {
	// ID is the message identifier supplied by Youdu.
	ID string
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
	// Mentioned reports whether a group message's native @ list includes the bot.
	// It is false when the server has not returned the bot's user ID.
	Mentioned bool
	// Time is the server's message creation time, or the zero time if unavailable.
	Time time.Time
	// Raw is the original callback body as JSON.
	Raw json.RawMessage

	reqID string
	// replying serializes replies to this message: replies reuse the callback's reqId, so ACKs can only be
	// matched in send order.
	replying chan struct{}
}

func parseMessage(f wire.Frame, botGID wire.ID) (*Message, error) {
	var body wire.Message
	if err := json.Unmarshal(f.Body, &body); err != nil {
		return nil, fmt.Errorf("youdubot: decode message callback: %w", err)
	}
	chat := Chat{ID: string(body.ChatID), Type: ChatSingle}
	if body.ChatType == string(ChatGroup) {
		chat.Type = ChatGroup
	}
	if chat.ID == "" && chat.Type == ChatSingle {
		chat.ID = string(body.From.UserID)
	}
	m := &Message{
		ID:   string(body.MsgID),
		Chat: chat,
		Sender: Sender{
			UserID:  string(body.From.UserID),
			Account: body.From.Account,
			Name:    body.From.Name,
		},
		Media:     inboundMedia(&body),
		Mentioned: chat.Type == ChatGroup && body.Mentions(botGID),
		Raw:       f.Body,
		reqID:     f.Headers.ReqID,
		replying:  make(chan struct{}, 1),
	}
	if body.Text != nil {
		m.Text = body.Text.Content
	}
	if body.CreateTime > 0 {
		m.Time = time.UnixMilli(int64(body.CreateTime))
	}
	m.Type = MessageType(strings.ToLower(body.MsgType))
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

// inboundMedia accepts both callback formats: a media list, or a single node named after its kind.
func inboundMedia(body *wire.Message) []Media {
	fallback := MediaKind(strings.ToLower(body.MsgType))
	var media []Media
	for _, node := range body.Media {
		kind := MediaKind(strings.ToLower(node.Kind))
		if kind == "" {
			kind = fallback
		}
		if node.MediaID != "" {
			media = append(media, mediaFromWire(node, kind))
		}
	}
	if len(media) > 0 {
		return media
	}
	for _, named := range []struct {
		kind MediaKind
		node *wire.Media
	}{
		{MediaImage, body.Image}, {MediaFile, body.File}, {MediaAudio, body.Audio}, {MediaVideo, body.Video},
	} {
		if named.node != nil && named.node.MediaID != "" {
			media = append(media, mediaFromWire(*named.node, named.kind))
		}
	}
	return media
}
