package youdubot_test

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"
	"unicode/utf16"
	"unicode/utf8"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	youdubot "github.com/flc1125/youdu-bot-sdk"
)

func FuzzSplitText(f *testing.F) {
	f.Add("前😀 \n\n后", uint8(2))
	f.Add("\xff", uint8(0))
	f.Add("😀", uint8(1))
	f.Add("", uint8(1))
	f.Fuzz(func(t *testing.T, text string, limit uint8) {
		parts, err := youdubot.SplitText(text, int(limit))
		tooSmall := limit == 1 && strings.IndexFunc(text, func(r rune) bool { return utf16.RuneLen(r) > 1 }) >= 0
		if !utf8.ValidString(text) || tooSmall {
			require.Error(t, err)
			assert.Nil(t, parts)
			return
		}
		require.NoError(t, err)
		require.Equal(t, text, strings.Join(parts, ""))
		maxUnits := int(limit)
		if maxUnits == 0 {
			maxUnits = youdubot.DefaultTextLimit
		}
		for _, part := range parts {
			require.True(t, utf8.ValidString(part))
			require.LessOrEqual(t, len(utf16.Encode([]rune(part))), maxUnits)
		}
	})
}

func TestSplitText(t *testing.T) {
	t.Parallel()
	full := strings.Repeat("汉", 4000)
	for _, tc := range []struct {
		input string
		limit int
		want  []string
	}{
		{"", 0, []string{""}},
		{full[3:], 0, []string{full[3:]}},
		{full, 0, []string{full}},
		{full + "字", 0, []string{full, "字"}},
		{full[3:] + "😀!", 0, []string{full[3:], "😀!"}},
		{"😀😀a", 2, []string{"😀", "😀", "a"}},
		{"abcdef\n\nA B", 10, []string{"abcdef\n\n", "A B"}},
		{"abcdef\nA B ", 10, []string{"abcdef\n", "A B "}},
		{"abcdef\txyz  ", 10, []string{"abcdef\t", "xyz  "}},
		{" a  b   ", 3, []string{" a ", " b ", "  "}},
		{"\n xyzabcdef", 10, []string{"\n xyzabcde", "f"}},
		{strings.Repeat(full, 8), 0, []string{full, full, full, full, full, full, full, full}},
	} {
		parts, err := youdubot.SplitText(tc.input, tc.limit)
		require.NoError(t, err)
		assert.Equal(t, tc.want, parts)
		assert.Equal(t, tc.input, strings.Join(parts, ""))
		limit := tc.limit
		if limit == 0 {
			limit = 4000
		}
		for _, part := range parts {
			assert.True(t, utf8.ValidString(part))
			assert.LessOrEqual(t, len(utf16.Encode([]rune(part))), limit)
		}
	}
	for _, tc := range []struct {
		input string
		limit int
	}{
		{"x", -1}, {"a😀", 1}, {"\xff", 5},
	} {
		parts, err := youdubot.SplitText(tc.input, tc.limit)
		require.Error(t, err)
		assert.Nil(t, parts)
	}
}

func TestSplitDelivery(t *testing.T) {
	t.Parallel()
	for _, name := range []string{"send", "reply", "reject", "timeout", "cancel"} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			checkSplit(t, name)
		})
	}
}

func checkSplit(t *testing.T, name string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	failedID := make(chan string, 1)
	secondRead := make(chan struct{})
	server := newFakeServer(t, func(s fakeSocket) {
		if _, ok := s.accept(map[string]any{"token": "session"}); !ok || !s.message("source", textMessage) {
			return
		}
		ids := map[string]bool{}
		for i, part := range []string{"😀", "  ", "ab"} {
			frame, ok := s.read()
			if !ok {
				return
			}
			assert.False(t, ids[frame.Headers.ReqID])
			ids[frame.Headers.ReqID] = true
			assert.Equal(t, map[string]any{"content": part}, frame.Body["text"])
			if i == 0 && name != "send" {
				assert.Equal(t, "respond_msg", frame.Cmd)
				assert.Equal(t, "source", frame.Headers.ReqID)
				assert.NotContains(t, frame.Body, "chatId")
				assert.NotContains(t, frame.Body, "chatType")
			} else {
				assert.Equal(t, "send_msg", frame.Cmd)
				assert.Regexp(t, `^send_msg_`, frame.Headers.ReqID)
				assert.Equal(t, "{group}", frame.Body["chatId"])
				assert.Equal(t, "group", frame.Body["chatType"])
			}
			if i == 1 && name != "send" && name != "reply" {
				failedID <- frame.Headers.ReqID
				switch name {
				case "reject":
					s.ack(frame, 403, nil)
				case "cancel":
					close(secondRead)
					if !s.ackBarrier() {
						return
					}
				}
				break
			}
			if !s.ack(frame, 0, nil) {
				return
			}
		}
		s.confirmBarrier()
	}, nil)
	rec := newRecorder()
	h := start(t, server, rec.handlers(), youdubot.WithAckTimeout(300*time.Millisecond))
	in := receive(t, h.ctx, rec.messages)
	var receipts []youdubot.Receipt
	const text = youdubot.Text("😀  ab")
	reply := func() error {
		return in.Reply(ctx, text, youdubot.WithSplit(2), youdubot.WithReceipts(&receipts))
	}
	var err error
	switch name {
	case "send":
		err = h.client.Send(ctx, in.Chat, text, youdubot.WithSplit(2), youdubot.WithReceipts(&receipts))
	case "cancel":
		done := make(chan error, 1)
		go func() { done <- reply() }()
		receive(t, h.ctx, secondRead)
		// Cancel while waiting for the ACK. Canceling before the second
		// write returns can close the WebSocket itself.
		h.sendBarrier(t)
		cancel()
		err = receive(t, h.ctx, done)
	default:
		err = reply()
	}
	if name == "send" || name == "reply" {
		require.NoError(t, err)
		assert.Len(t, receipts, 3)
		h.sendBarrier(t)
		return
	}
	assert.Len(t, receipts, 1)
	failure := deliveryFailure(t, err)
	assert.Equal(t, 2, failure.Part)
	assert.ErrorContains(t, err, "part 2")
	assert.Equal(t, receive(t, h.ctx, failedID), failure.RequestID)
	switch name {
	case "reject":
		assert.Equal(t, youdubot.OutcomeRejected, failure.Outcome)
		perr, ok := errors.AsType[*youdubot.ProtocolError](err)
		require.True(t, ok)
		assert.Equal(t, 403, perr.Code)
	case "timeout":
		assert.Equal(t, youdubot.OutcomeUnknown, failure.Outcome)
		assert.ErrorIs(t, err, context.DeadlineExceeded)
		assert.ErrorIs(t, err, youdubot.ErrDeliveryUnknown)
	case "cancel":
		assert.Equal(t, youdubot.OutcomeUnknown, failure.Outcome)
		assert.ErrorIs(t, err, context.Canceled)
		assert.ErrorIs(t, err, youdubot.ErrDeliveryUnknown)
	}
	h.sendBarrier(t)
}

func TestSplitReplyFallback(t *testing.T) {
	t.Parallel()
	server := newFakeServer(t, func(s fakeSocket) {
		if _, ok := s.accept(map[string]any{"token": "session"}); !ok || !s.message("cb", textMessage) {
			return
		}
		for _, want := range []struct {
			cmd, text string
			code      int
		}{{"respond_msg", "a", youdubot.CodeContextMissing}, {"send_msg", "a", 0}, {"send_msg", "b", 0}} {
			f, ok := s.read()
			if !ok || !s.ack(f, want.code, nil) {
				return
			}
			assert.Equal(t, want.cmd, f.Cmd)
			assert.Equal(t, map[string]any{"content": want.text}, f.Body["text"])
		}
		s.confirmBarrier()
	}, nil)
	rec := newRecorder()
	h := start(t, server, rec.handlers())
	in := receive(t, h.ctx, rec.messages)
	var receipts []youdubot.Receipt
	require.NoError(t, in.Reply(h.ctx, youdubot.Text("ab"), youdubot.WithSplit(1), youdubot.WithFallback(), youdubot.WithReceipts(&receipts)))
	assert.Len(t, receipts, 2)
	h.sendBarrier(t)
}

func TestSplitFirstPartRejected(t *testing.T) {
	t.Parallel()
	sentID := make(chan string, 1)
	server := newFakeServer(t, func(s fakeSocket) {
		if _, ok := s.accept(map[string]any{"token": "session"}); !ok || !s.message("cb", textMessage) {
			return
		}
		send, ok := s.read()
		if !ok || !s.ack(send, 403, nil) {
			return
		}
		assert.Equal(t, "send_msg", send.Cmd)
		sentID <- send.Headers.ReqID
		reply, ok := s.read()
		if !ok || !s.ack(reply, youdubot.CodeContextMissing, nil) {
			return
		}
		assert.Equal(t, "respond_msg", reply.Cmd)
		assert.Equal(t, "cb", reply.Headers.ReqID)
		s.confirmBarrier()
	}, nil)
	rec := newRecorder()
	h := start(t, server, rec.handlers())
	in := receive(t, h.ctx, rec.messages)
	failure := deliveryFailure(t, h.client.Send(h.ctx, in.Chat, youdubot.Text("ab"), youdubot.WithSplit(1)))
	assert.Equal(t, 1, failure.Part)
	assert.Equal(t, youdubot.OutcomeRejected, failure.Outcome)
	assert.Equal(t, receive(t, h.ctx, sentID), failure.RequestID)
	failure = deliveryFailure(t, in.Reply(h.ctx, youdubot.Text("ab"), youdubot.WithSplit(1)))
	assert.Equal(t, 1, failure.Part)
	assert.Equal(t, youdubot.OutcomeRejected, failure.Outcome)
	assert.Equal(t, "cb", failure.RequestID)
	h.sendBarrier(t)
}

func TestSplitReplyRequiresRouteOnlyForMultipleParts(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name string
		body string
	}{
		{"missing chat ID", `{"chatType":"single","from":{"userId":"42"}}`},
		{"missing chat type", `{"chatId":"42"}`},
		{"missing sender", `{"chatType":"single","chatId":"42"}`},
		{"conflicting sender", `{"chatType":"single","chatId":"42","from":{"userId":43}}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			server := newFakeServer(t, func(s fakeSocket) {
				if _, ok := s.accept(map[string]any{"token": "session"}); !ok || !s.message("source", tc.body) {
					return
				}
				if f, ok := s.read(); ok && s.ack(f, 0, nil) {
					assert.Equal(t, "respond_msg", f.Cmd)
					assert.Equal(t, "source", f.Headers.ReqID)
					assert.Equal(t, map[string]any{"content": "😀"}, f.Body["text"])
					assert.NotContains(t, f.Body, "chatId")
					assert.NotContains(t, f.Body, "chatType")
					s.drain()
				}
			}, nil)
			rec := newRecorder()
			h := start(t, server, rec.handlers())
			in := receive(t, h.ctx, rec.messages)
			// Reject the whole sequence before the first write.
			requireNotAttempted(t, in.Reply(h.ctx, youdubot.Text("😀x"), youdubot.WithSplit(2)))
			// A single-part reply needs only the callback's request ID.
			require.NoError(t, in.Reply(h.ctx, youdubot.Text("😀"), youdubot.WithSplit(2)))
		})
	}
}

func TestSplitPreflight(t *testing.T) {
	t.Parallel()
	server := newFakeServer(t, func(s fakeSocket) {
		if _, ok := s.accept(map[string]any{"token": "session"}); ok && s.message("cb", `{"chatType":"channel","chatId":"42"}`) && s.message("good", textMessage) {
			s.confirmBarrier()
		}
	}, nil)
	rec := newRecorder()
	h := start(t, server, rec.handlers())
	// Different chats may arrive in either order.
	a, b := receive(t, h.ctx, rec.messages), receive(t, h.ctx, rec.messages)
	if a.Chat.Type == youdubot.ChatGroup {
		a, b = b, a
	}
	canceled, cancel := context.WithCancel(h.ctx)
	cancel()
	for _, tc := range []struct {
		ctx   context.Context
		in    *youdubot.Incoming
		text  youdubot.Text
		limit int
	}{
		{h.ctx, a, "abc", 1},
		{h.ctx, b, "ab😀", 1},
		{h.ctx, b, "abc", -1},
		{h.ctx, b, "   ", 1},
		{h.ctx, b, "ok\xff", 1},
		{canceled, b, "abc", 2},
	} {
		requireNotAttempted(t, h.client.Send(tc.ctx, tc.in.Chat, tc.text, youdubot.WithSplit(tc.limit)))
		requireNotAttempted(t, tc.in.Reply(tc.ctx, tc.text, youdubot.WithSplit(tc.limit)))
	}
	h.sendBarrier(t)
}

func TestLongTextRemainsOptIn(t *testing.T) {
	t.Parallel()
	long := strings.Repeat("汉", 4001)
	server := newFakeServer(t, func(s fakeSocket) {
		if _, ok := s.accept(map[string]any{"token": "session"}); !ok || !s.message("cb", textMessage) {
			return
		}
		for _, cmd := range []string{"send_msg", "respond_msg"} {
			frame, ok := s.read()
			if !ok || !s.ack(frame, 0, nil) {
				return
			}
			assert.Equal(t, cmd, frame.Cmd)
			assert.Equal(t, map[string]any{"content": long}, frame.Body["text"])
		}
		s.confirmBarrier()
	}, nil)
	rec := newRecorder()
	h := start(t, server, rec.handlers())
	in := receive(t, h.ctx, rec.messages)
	err := h.client.Send(h.ctx, in.Chat, youdubot.Text(long))
	require.NoError(t, err)
	err = in.Reply(h.ctx, youdubot.Text(long))
	require.NoError(t, err)
	h.sendBarrier(t)
}

func TestSplitReplyHoldsReplyLock(t *testing.T) {
	t.Parallel()
	second := make(chan struct{})
	release, unblock := context.WithCancel(t.Context())
	defer unblock()
	server := newFakeServer(t, func(s fakeSocket) {
		if _, ok := s.accept(map[string]any{"token": "session"}); !ok || !s.message("cb", textMessage) {
			return
		}
		first, ok := s.read()
		if !ok || !s.ack(first, 0, nil) {
			return
		}
		next, ok := s.read()
		if !ok {
			return
		}
		close(second)
		<-release.Done()
		if s.ack(next, 0, nil) {
			s.confirmBarrier()
		}
	}, nil)
	rec := newRecorder()
	h := start(t, server, rec.handlers())
	in := receive(t, h.ctx, rec.messages)
	done := make(chan error, 1)
	go func() {
		done <- in.Reply(h.ctx, youdubot.Text("ab"), youdubot.WithSplit(1))
	}()
	receive(t, h.ctx, second)
	ctx, cancel := context.WithTimeout(h.ctx, 100*time.Millisecond)
	defer cancel()
	// The first reply ACK arrived, but the continuation is still pending.
	copied := *in
	err := copied.Reply(ctx, youdubot.Text("cd"), youdubot.WithSplit(1))
	require.ErrorIs(t, err, context.DeadlineExceeded)
	requireNotAttempted(t, err)
	unblock()
	require.NoError(t, receive(t, h.ctx, done))
	h.sendBarrier(t)
}
