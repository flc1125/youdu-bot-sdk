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

func TestSendTextParts(t *testing.T) {
	t.Parallel()
	for _, name := range []string{"send", "reply", "reject", "timeout", "cancel"} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			checkTextParts(t, name)
		})
	}
}

func checkTextParts(t *testing.T, name string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	failedID := make(chan string, 1)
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
					cancel()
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
	var progress youdubot.TextPartsResult
	var err error
	if name == "send" {
		progress, err = h.client.SendTextParts(ctx, in.Message.Chat, "😀  ab", 2)
	} else {
		progress, err = in.ReplyTextParts(ctx, "😀  ab", 2)
	}
	switch name {
	case "send", "reply":
		require.NoError(t, err)
		assert.Equal(t, youdubot.TextPartsResult{Confirmed: 3}, progress)
	case "reject":
		perr, ok := errors.AsType[*youdubot.ProtocolError](err)
		require.True(t, ok)
		assert.Equal(t, 403, perr.Code)
	case "timeout":
		assert.Equal(t, youdubot.Unknown, progress.FailedDelivery.Outcome())
		assert.ErrorIs(t, err, context.DeadlineExceeded)
		assert.ErrorIs(t, err, youdubot.ErrDeliveryUnknown)
	case "cancel":
		assert.ErrorIs(t, err, context.Canceled)
		assert.ErrorIs(t, err, youdubot.ErrDeliveryUnknown)
	}
	if err != nil {
		failed := youdubot.DeliveryResult{Command: "send_msg", RequestID: receive(t, h.ctx, failedID)}
		if name == "reject" {
			failed.AckCode = new(403)
		}
		assert.Equal(t, youdubot.TextPartsResult{Confirmed: 1, FailedPart: 2, FailedDelivery: failed}, progress)
	}
	h.sendBarrier(t)
}

func TestTextPartsFirstPartRejected(t *testing.T) {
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
	progress, err := h.client.SendTextParts(h.ctx, in.Message.Chat, "ab", 1)
	require.Error(t, err)
	assert.Equal(t, youdubot.TextPartsResult{
		FailedPart: 1,
		FailedDelivery: youdubot.DeliveryResult{
			Command: "send_msg", RequestID: receive(t, h.ctx, sentID), AckCode: new(403),
		},
	}, progress)
	progress, err = in.ReplyTextParts(h.ctx, "ab", 1)
	require.Error(t, err)
	assert.Equal(t, youdubot.TextPartsResult{
		FailedPart: 1,
		FailedDelivery: youdubot.DeliveryResult{
			Command: "respond_msg", RequestID: "cb", AckCode: new(youdubot.CodeContextMissing),
		},
	}, progress)
	h.sendBarrier(t)
}

func TestReplyTextPartsRequiresRouteOnlyForMultipleParts(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name string
		body string
		edit bool
	}{
		{"missing chat ID", `{"chatType":"single","from":{"userId":"42"}}`, false},
		{"missing chat type", `{"chatId":"42"}`, false},
		{"changed chat", textMessage, true},
		{"missing sender", `{"chatType":"single","chatId":"42"}`, false},
		{"conflicting sender", `{"chatType":"single","chatId":"42","from":{"userId":43}}`, false},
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
			if tc.edit {
				in.Message.Chat = youdubot.SingleChat("elsewhere")
			}
			// Reject the whole sequence before the first write.
			progress, err := in.ReplyTextParts(h.ctx, "😀x", 2)
			require.Error(t, err)
			assert.Zero(t, progress)
			// The same callback can still reply without a direct send.
			progress, err = in.ReplyTextParts(h.ctx, "😀", 2)
			require.NoError(t, err)
			assert.Equal(t, youdubot.TextPartsResult{Confirmed: 1}, progress)
		})
	}
}

func TestTextPartsPreflight(t *testing.T) {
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
	if a.Message.Chat.Type == youdubot.ChatGroup {
		a, b = b, a
	}
	result, err := a.ReplyTextParts(h.ctx, "abc", 2)
	require.Error(t, err)
	assert.Empty(t, result)
	result, err = b.ReplyTextParts(h.ctx, "ab😀", 1)
	require.Error(t, err)
	assert.Empty(t, result)
	result, err = (*youdubot.Incoming)(nil).ReplyTextParts(h.ctx, "ok", 1)
	require.ErrorIs(t, err, youdubot.ErrNotReplyable)
	assert.Empty(t, result)
	result, err = h.client.SendTextParts(h.ctx, a.Message.Chat, "abc", 1)
	require.Error(t, err)
	assert.Empty(t, result)
	result, err = h.client.SendTextParts(h.ctx, b.Message.Chat, "   ", 1)
	require.Error(t, err)
	assert.Empty(t, result)
	result, err = h.client.SendTextParts(h.ctx, b.Message.Chat, "ok\xff", 1)
	require.ErrorContains(t, err, "invalid UTF-8")
	assert.Zero(t, result)
	result, err = b.ReplyTextParts(h.ctx, "ok\xff", 1)
	require.ErrorContains(t, err, "invalid UTF-8")
	assert.Zero(t, result)
	canceled, cancel := context.WithCancel(h.ctx)
	cancel()
	result, err = h.client.SendTextParts(canceled, b.Message.Chat, "abc", 2)
	require.ErrorIs(t, err, context.Canceled)
	assert.Empty(t, result)
	result, err = b.ReplyTextParts(canceled, "abc", 2)
	require.ErrorIs(t, err, context.Canceled)
	assert.Empty(t, result)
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
	_, err := h.client.Send(h.ctx, in.Message.Chat, youdubot.Text(long))
	require.NoError(t, err)
	_, err = in.Reply(h.ctx, youdubot.Text(long))
	require.NoError(t, err)
	h.sendBarrier(t)
}

func TestReplyPartsHoldReplyLock(t *testing.T) {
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
		_, err := in.ReplyTextParts(h.ctx, "ab", 1)
		done <- err
	}()
	receive(t, h.ctx, second)
	ctx, cancel := context.WithTimeout(h.ctx, 100*time.Millisecond)
	defer cancel()
	// The first reply ACK arrived, but the continuation is still pending.
	copied := *in
	result, err := copied.ReplyTextParts(ctx, "cd", 1)
	require.ErrorIs(t, err, context.DeadlineExceeded)
	assert.NotErrorIs(t, err, youdubot.ErrDeliveryUnknown)
	assert.Empty(t, result)
	unblock()
	require.NoError(t, receive(t, h.ctx, done))
	h.sendBarrier(t)
}
