package youdubot

import (
	"cmp"
	"encoding/json"
	"fmt"
	"strings"
	"unicode"

	"github.com/flc1125/youdu-bot-sdk/internal/wire"
)

// EventType identifies the kind of a session event.
// The SDK normalizes server event names to snake case.
type EventType string

const (
	// EventSessionCreate identifies a session creation event.
	EventSessionCreate EventType = "session_create"
	// EventSessionUpdate identifies a session update such as a rename.
	EventSessionUpdate EventType = "session_update"
	// EventSessionDestroy identifies a session removal event.
	EventSessionDestroy EventType = "session_destroy"
)

// Event is a session event delivered to [EventHandler.HandleEvent].
type Event struct {
	// Type identifies the kind of event.
	Type EventType
	// Chat identifies the affected conversation.
	Chat Chat
	// Title is the session title. If the callback omits the new title, it can
	// contain the previous title.
	Title string
	// Raw is the original callback body as JSON.
	Raw json.RawMessage
}

func parseEvent(f wire.Frame) (*Event, error) {
	var body wire.Event
	if err := json.Unmarshal(f.Body, &body); err != nil {
		return nil, fmt.Errorf("youdubot: decode event callback: %w", err)
	}
	e := &Event{
		Type: normalizeEventType(cmp.Or(body.EventType, body.EventTypeSnake)),
		Chat: Chat{ID: string(cmp.Or(body.SessionID, body.SessionIDSnake)), Type: ChatSingle},
		Raw:  f.Body,
	}
	if data := body.Data; data != nil {
		if strings.EqualFold(data.Type, string(ChatGroup)) {
			e.Chat.Type = ChatGroup
		}
		e.Title = data.Title
		if old := cmp.Or(data.OldSession, data.OldSessionSnake); e.Title == "" && old != nil {
			e.Title = old.Title
		}
	}
	return e, nil
}

// normalizeEventType rewrites spellings such as sessionUpdated and session-update as session_update.
func normalizeEventType(s string) EventType {
	var b strings.Builder
	for i, r := range strings.TrimSpace(s) {
		switch {
		case r == '-' || unicode.IsSpace(r):
			b.WriteByte('_')
		case unicode.IsUpper(r):
			if i > 0 {
				b.WriteByte('_')
			}
			b.WriteRune(unicode.ToLower(r))
		default:
			b.WriteRune(r)
		}
	}
	t := EventType(b.String())
	switch t {
	case "session_created":
		return EventSessionCreate
	case "session_updated":
		return EventSessionUpdate
	case "session_destroyed":
		return EventSessionDestroy
	}
	return t
}
