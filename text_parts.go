package youdubot

import (
	"cmp"
	"context"
	"errors"
	"unicode"
	"unicode/utf16"
	"unicode/utf8"
)

// DefaultTextLimit is the reference plugin's chunk size in UTF-16 code units.
// The actual server limit can vary by deployment.
const DefaultTextLimit = 4000

// SplitText splits UTF-8 text into parts of at most limit UTF-16 code units.
// Zero selects [DefaultTextLimit]. It preserves whitespace and rune boundaries.
// A negative limit, invalid UTF-8 or a rune too large for one part returns an error.
func SplitText(text string, limit int) ([]string, error) {
	if !utf8.ValidString(text) {
		return nil, errInvalidUTF8
	}
	return splitValidText(text, limit)
}

func splitValidText(text string, limit int) ([]string, error) {
	if limit < 0 {
		return nil, errors.New("youdubot: negative text limit")
	}
	limit = cmp.Or(limit, DefaultTextLimit)
	var parts []string
	for len(text) > limit {
		end := textBreak(text, limit)
		if end == 0 {
			return nil, errors.New("youdubot: text limit cannot fit a character")
		}
		if end == len(text) {
			break
		}
		parts = append(parts, text[:end])
		text = text[end:]
	}
	return append(parts, text), nil
}

// Prefer paragraphs, lines and spaces in the last 40% of a full window.
// Track UTF-16 lengths for the limit and byte positions for the actual split.
func textBreak(text string, limit int) int {
	earliest := limit * 3 / 5
	var units, paragraph, line, space int
	for i, r := range text {
		n := utf16.RuneLen(r)
		if units+n > limit {
			return cmp.Or(paragraph, line, space, i)
		}
		if units >= earliest && unicode.IsSpace(r) {
			space = i + utf8.RuneLen(r)
			if r == '\n' {
				if i > 0 && text[i-1] == '\n' {
					paragraph = space
				}
				line = space
			}
		}
		units += n
	}
	return len(text)
}

// TextPartsResult records the progress of one sequential text delivery.
type TextPartsResult struct {
	// Confirmed counts parts acknowledged successfully before the first error.
	Confirmed int
	// FailedPart is the one-based index of the first unsuccessful part.
	// It is zero on success or when the operation stops before the sequence starts.
	FailedPart int
	// FailedDelivery describes the failed part's request and ACK. It is
	// zero on success or when no write was attempted for that part.
	FailedDelivery DeliveryResult
}

// SendTextParts uses [SplitText] to send a long message to a chat.
// Before startup it returns a zero result and [ErrNotStarted].
// It waits for each ACK before continuing and stops at the first error.
// Zero selects [DefaultTextLimit]. No part is retried automatically.
func (c *Client) SendTextParts(ctx context.Context, to Chat, text string, limit int) (TextPartsResult, error) {
	if err := to.validate(); err != nil {
		return TextPartsResult{}, err
	}
	return c.sendParts(ctx, to, nil, text, limit)
}

// ReplyTextParts replies with the first part, then sends the remaining parts
// directly to the original chat. Only multi-part replies require an explicit,
// unchanged chat ID and type. It never falls back or retries a part.
// The limit has the same meaning as in [SplitText].
func (in *Incoming) ReplyTextParts(ctx context.Context, text string, limit int) (TextPartsResult, error) {
	if !in.canReply() {
		return TextPartsResult{}, ErrNotReplyable
	}
	return in.client.sendParts(ctx, in.replyChat, in, text, limit)
}

func (c *Client) sendParts(ctx context.Context, to Chat, in *Incoming, text string, limit int) (TextPartsResult, error) {
	var progress TextPartsResult
	if err := ctx.Err(); err != nil {
		return progress, err
	}
	// Validate once. A single part can consist of only whitespace.
	body, err := Text(text).outbound()
	if err != nil {
		return progress, err
	}
	parts, err := splitValidText(text, limit)
	if err != nil {
		return progress, err
	}
	if in != nil {
		if len(parts) > 1 && !in.hasReplyChat() {
			return progress, errors.New("youdubot: reply parts require the original chat ID and type")
		}
		if err := in.lockReply(ctx); err != nil {
			return progress, err
		}
		defer in.unlockReply()
	}
	for i, part := range parts {
		body.Text.Content = part
		var delivery DeliveryResult
		if i == 0 && in != nil {
			delivery, err = in.respond(ctx, body)
		} else {
			delivery, err = c.send(ctx, to, body)
		}
		if err != nil {
			if err == ErrNotStarted {
				return progress, err
			}
			progress.FailedPart = i + 1
			progress.FailedDelivery = delivery
			return progress, err
		}
		progress.Confirmed++
	}
	return progress, nil
}
