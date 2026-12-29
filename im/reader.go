package im

import (
	"context"
	"errors"
	"iter"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	v5 "github.com/flc1125/youdu-bot-sdk/internal/v5"
	"github.com/flc1125/youdu-bot-sdk/internal/wire"
)

// Reader executes read-only IM queries as the bot. Obtain it from the IM
// method of the parent package's Client.
type Reader struct{ client *v5.Client }

// NewReader is for the parent package. Applications use Client.IM.
func NewReader(client *v5.Client) *Reader { return &Reader{client: client} }

// Sessions returns one page of sessions visible to the bot. It does not
// establish whether the current message sender may view these sessions.
// A null entry invalidates the whole page.
func (r *Reader) Sessions(ctx context.Context, q SessionQuery) (SessionPage, error) {
	if q.Limit == 0 {
		q.Limit = 50
	}
	if !utf8.ValidString(q.Cursor) {
		return SessionPage{}, errors.New("youdubot: invalid session cursor")
	}
	if q.Limit < 1 || q.Limit > 100 {
		return SessionPage{}, errors.New("youdubot: invalid session limit")
	}
	var reply wire.Sessions
	if err := r.client.Query(ctx, "/im/sessions", wire.SessionQuery{Cursor: q.Cursor, Limit: q.Limit}, &reply); err != nil {
		return SessionPage{}, err
	}
	if reply.HasMore == nil || reply.Sessions == nil || slices.Contains(reply.Sessions, nil) {
		return SessionPage{}, v5.ErrInvalidResponse
	}
	page := SessionPage{HasMore: *reply.HasMore, NextCursor: reply.NextCursor, Sessions: make([]Session, 0, len(reply.Sessions))}
	for _, s := range reply.Sessions {
		page.Sessions = append(page.Sessions, Session{
			ID: string(s.ID), Type: s.Type, Title: s.Title, PeerUserID: string(s.PeerGID),
			MemberCount: s.MemberCount, External: s.External, LastActiveTime: fromMillis(s.LastActiveTime),
		})
	}
	return page, nil
}

// AllSessions yields every session visible to the bot, following the server's
// cursors across empty pages. It stops after yielding an error. A listing is
// limited to 10,000 pages and 32 MiB of request cursors. Use [Reader.Sessions]
// to keep a cursor and resume later.
func (r *Reader) AllSessions(ctx context.Context) iter.Seq2[Session, error] {
	return func(yield func(Session, error) bool) {
		var q SessionQuery
		seen := map[string]bool{"": true}
		remaining := v5.MaxBytes
		for range 10_000 {
			page, err := r.Sessions(ctx, q)
			if err == nil && page.HasMore && seen[page.NextCursor] {
				err = v5.ErrInvalidCursor
			}
			if err != nil {
				yield(Session{}, err)
				return
			}
			for _, s := range page.Sessions {
				if !yield(s, nil) {
					return
				}
			}
			if !page.HasMore {
				return
			}
			q.Cursor = page.NextCursor
			seen[q.Cursor] = true
			if remaining -= len(q.Cursor); remaining < 0 {
				break
			}
		}
		yield(Session{}, v5.ErrPaginationLimit)
	}
}

// Messages returns one page of a session's history, visible to the bot.
// The caller must check the requester's permissions before sharing any history.
// A null entry invalidates the whole page.
func (r *Reader) Messages(ctx context.Context, q MessageQuery) (MessagePage, error) {
	if strings.TrimSpace(q.SessionID) == "" || !utf8.ValidString(q.SessionID) || q.Before < 0 || q.Limit < 0 || q.Limit > 200 {
		return MessagePage{}, errors.New("youdubot: invalid message query")
	}
	if q.Limit == 0 {
		q.Limit = 50
	}
	var reply wire.Messages
	if err := r.client.Query(ctx, "/im/messages", wire.MessageQuery{SessionID: q.SessionID, Before: q.Before, Limit: q.Limit}, &reply); err != nil {
		return MessagePage{}, err
	}
	if reply.HasMore == nil || reply.Messages == nil || slices.Contains(reply.Messages, nil) {
		return MessagePage{}, v5.ErrInvalidResponse
	}
	page := MessagePage{HasMore: *reply.HasMore, NextBefore: reply.NextBefore, Messages: make([]Message, 0, len(reply.Messages))}
	for _, m := range reply.Messages {
		page.Messages = append(page.Messages, Message{
			SyncID: m.SyncID, UID: string(m.UID), SenderUserID: string(m.Sender),
			SendTime: fromMillis(m.Time), Type: m.Type, Content: m.Content,
		})
	}
	return page, nil
}

// AllMessages yields a session's history from newest to oldest page. It stops
// after yielding an error, including when the server's cursor does not decrease.
func (r *Reader) AllMessages(ctx context.Context, sessionID string) iter.Seq2[Message, error] {
	return func(yield func(Message, error) bool) {
		q := MessageQuery{SessionID: sessionID}
		for {
			page, err := r.Messages(ctx, q)
			if err == nil && page.HasMore && (page.NextBefore <= 0 || q.Before != 0 && page.NextBefore >= q.Before) {
				err = v5.ErrInvalidCursor
			}
			if err != nil {
				yield(Message{}, err)
				return
			}
			for _, m := range page.Messages {
				if !yield(m, nil) {
					return
				}
			}
			if !page.HasMore {
				return
			}
			q.Before = page.NextBefore
		}
	}
}

func fromMillis(ms wire.Int) time.Time {
	if ms <= 0 {
		return time.Time{}
	}
	return time.UnixMilli(int64(ms))
}
