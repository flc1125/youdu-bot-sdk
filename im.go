package youdubot

import (
	"context"
	"errors"
	"iter"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/flc1125/youdu-bot-sdk/im"
	"github.com/flc1125/youdu-bot-sdk/internal/wire"
)

// ListSessions returns one page of sessions visible to the bot. It does not
// establish whether the current message sender may view these sessions.
// A null entry invalidates the whole page and returns [ErrInvalidQueryResponse].
func (c *Client) ListSessions(ctx context.Context, q im.SessionQuery) (im.SessionPage, error) {
	if q.Limit == 0 {
		q.Limit = 50
	}
	if !utf8.ValidString(q.Cursor) {
		return im.SessionPage{}, errors.New("youdubot: invalid session cursor")
	}
	if q.Limit < 1 || q.Limit > 100 {
		return im.SessionPage{}, errors.New("youdubot: invalid session limit")
	}
	var reply wire.Sessions
	if err := c.query(ctx, "/im/sessions", q, &reply); err != nil {
		return im.SessionPage{}, err
	}
	if reply.HasMore == nil || reply.Sessions == nil || slices.Contains(reply.Sessions, nil) {
		return im.SessionPage{}, ErrInvalidQueryResponse
	}
	page := im.SessionPage{HasMore: *reply.HasMore, NextCursor: reply.NextCursor, Sessions: make([]im.Session, 0, len(reply.Sessions))}
	for _, s := range reply.Sessions {
		page.Sessions = append(page.Sessions, im.Session{
			ID: string(s.ID), Type: s.Type, Title: s.Title, PeerGID: string(s.PeerGID),
			MemberCount: s.MemberCount, External: s.External, LastActiveTime: fromMillis(s.LastActiveTime),
		})
	}
	return page, nil
}

// SessionPages follows opaque cursors, including across empty pages.
// Continuing beyond 10,000 pages or 32 MiB of request cursors reports
// [ErrPaginationLimit]. Resume with the last valid page's NextCursor.
// Stop iteration to avoid requesting another page.
func (c *Client) SessionPages(ctx context.Context, q im.SessionQuery) iter.Seq2[im.SessionPage, error] {
	return func(yield func(im.SessionPage, error) bool) {
		next := q
		seen := make(map[string]bool)
		remaining := maxQueryBytes
		for range 10_000 {
			if len(next.Cursor) > remaining {
				break
			}
			remaining -= len(next.Cursor)
			seen[next.Cursor] = true
			page, err := c.ListSessions(ctx, next)
			if err == nil && page.HasMore && (page.NextCursor == "" || seen[page.NextCursor]) {
				page, err = im.SessionPage{}, ErrInvalidCursor
			}
			if !yield(page, err) || err != nil || !page.HasMore {
				return
			}
			next.Cursor = page.NextCursor
		}
		yield(im.SessionPage{}, ErrPaginationLimit)
	}
}

// ListMessages reads a single page of bot-visible V5 messages for a session.
// The caller must check the requester's permissions before sharing any history.
// A null entry invalidates the whole page and returns [ErrInvalidQueryResponse].
func (c *Client) ListMessages(ctx context.Context, q im.MessageQuery) (im.MessagePage, error) {
	if strings.TrimSpace(q.SessionID) == "" || !utf8.ValidString(q.SessionID) || q.Before < 0 || q.Limit < 0 || q.Limit > 200 {
		return im.MessagePage{}, errors.New("youdubot: invalid message query")
	}
	if q.Limit == 0 {
		q.Limit = 50
	}
	var reply wire.Messages
	if err := c.query(ctx, "/im/messages", q, &reply); err != nil {
		return im.MessagePage{}, err
	}
	if reply.HasMore == nil || reply.Messages == nil || slices.Contains(reply.Messages, nil) {
		return im.MessagePage{}, ErrInvalidQueryResponse
	}
	page := im.MessagePage{HasMore: *reply.HasMore, NextBefore: reply.NextBefore, Messages: make([]im.Message, 0, len(reply.Messages))}
	for _, m := range reply.Messages {
		page.Messages = append(page.Messages, im.Message{
			SyncID: m.SyncID, UID: string(m.UID), SenderGID: string(m.Sender),
			SendTime: fromMillis(m.Time), Type: m.Type, Content: m.Content,
		})
	}
	return page, nil
}

// MessagePages walks toward older messages, stopping on cancellation,
// a non-decreasing cursor, or the first page with HasMore false.
func (c *Client) MessagePages(ctx context.Context, q im.MessageQuery) iter.Seq2[im.MessagePage, error] {
	return func(yield func(im.MessagePage, error) bool) {
		next := q
		for {
			page, err := c.ListMessages(ctx, next)
			if err == nil && page.HasMore && (page.NextBefore <= 0 || next.Before != 0 && page.NextBefore >= next.Before) {
				page, err = im.MessagePage{}, ErrInvalidCursor
			}
			if !yield(page, err) || err != nil || !page.HasMore {
				return
			}
			next.Before = page.NextBefore
		}
	}
}
