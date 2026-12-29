package youdubot

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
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

// SessionEvent is a session change delivered to [Client.OnSession].
type SessionEvent struct {
	// Type identifies the kind of event.
	Type EventType
	// Chat identifies the affected conversation.
	Chat Chat
	// Title is the session title. If the callback omits the new title, it can
	// contain the previous title.
	Title string
	// Version is the server's session revision, or zero if unavailable.
	Version int64
	// Time is the event creation time, or zero if unavailable.
	Time time.Time
	// Raw is the original callback body. The encoding/json package ignores this field.
	Raw json.RawMessage `json:"-"`
}

func parseEvent(f wire.Frame) (*SessionEvent, error) {
	var body *wire.Event
	if err := json.Unmarshal(f.Body, &body); err != nil {
		return nil, fmt.Errorf("youdubot: decode event callback: %w", err)
	}
	if body == nil {
		return nil, errors.New("youdubot: null event callback")
	}
	e := &SessionEvent{
		Version: int64(body.Version),
		Time:    fromMillis(cmp.Or(body.CreateTime, body.CreateTimeSnake)),
		Type:    normalizeEventType(cmp.Or(body.EventType, body.EventTypeSnake)),
		Chat:    Chat{ID: string(cmp.Or(body.SessionID, body.SessionIDSnake))},
		Raw:     f.Body,
	}
	if data := body.Data; data != nil {
		e.Chat.Type = normalizeChatType(data.Type)
		e.Title = data.Title
		if old := cmp.Or(data.OldSession, data.OldSessionSnake); e.Title == "" && old != nil {
			e.Title = old.Title
		}
	}
	return e, nil
}

// Keep legacy ordering separate from the event's reported chat type.
func (e *SessionEvent) dispatchKey() Chat {
	if e.Chat.Type == ChatUnknown {
		return SingleChat(e.Chat.ID)
	}
	return e.Chat
}

// normalizeEventType rewrites spellings such as sessionUpdated, session-update
// and SESSION_UPDATE as session_update.
func normalizeEventType(s string) EventType {
	var b strings.Builder
	var prev rune
	for _, r := range strings.TrimSpace(s) {
		if r == '-' || unicode.IsSpace(r) {
			r = '_'
		}
		wordStart := unicode.IsUpper(r) && (unicode.IsLower(prev) || unicode.IsDigit(prev))
		if wordStart {
			b.WriteByte('_')
		}
		if r != '_' || prev != '_' {
			b.WriteRune(unicode.ToLower(r))
		}
		prev = r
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
