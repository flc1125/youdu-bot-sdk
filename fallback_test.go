package youdubot_test

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	youdubot "github.com/flc1125/youdu-bot-sdk"
)

func TestFallbackErrorOmitsServerMessages(t *testing.T) {
	t.Parallel()
	reply := &youdubot.ProtocolError{Command: "respond_msg", Code: 1202, Message: "private reply detail"}
	send := &youdubot.ProtocolError{Command: "send_msg", Code: 403, Message: "private send detail"}
	err := &youdubot.FallbackError{Reply: reply, Send: send}
	assert.ErrorIs(t, err, send)
	assert.Contains(t, err.Error(), "respond_msg")
	assert.Contains(t, err.Error(), "1202")
	assert.Contains(t, err.Error(), "send_msg")
	assert.Contains(t, err.Error(), "403")
	assert.NotContains(t, err.Error(), "private")
	data, marshalErr := json.Marshal(err)
	require.NoError(t, marshalErr)
	assert.NotContains(t, string(data), "private")
	assert.NotContains(t, string(data), `"Message"`)
}

func TestReplyFallbackIsPerCall(t *testing.T) {
	t.Parallel()
	server := newFakeServer(t, func(s fakeSocket) {
		if _, ok := s.accept(map[string]any{"token": "session"}); !ok || !s.message("cb", textMessage) {
			return
		}
		for _, cmd := range []string{"respond_msg", "send_msg", "respond_msg"} {
			f, ok := s.read()
			if !ok || !s.ack(f, youdubot.CodeContextMissing, nil) {
				return
			}
			assert.Equal(t, cmd, f.Cmd)
		}
		s.confirmBarrier()
	}, nil)
	rec := newRecorder()
	h := start(t, server, rec.handlers())
	in := receive(t, h.ctx, rec.messages)
	// Repeating the option still allows only one direct send, even on another 1202.
	first, err := in.Reply(h.ctx, youdubot.Text("first"), youdubot.WithFallback(), youdubot.WithFallback())
	failed, ok := errors.AsType[*youdubot.FallbackError](err)
	require.True(t, ok)
	assert.Equal(t, youdubot.CodeContextMissing, failed.Reply.Code)
	assert.True(t, first.FallbackAttempted)
	assert.Equal(t, new(youdubot.CodeContextMissing), first.AckCode)

	second, err := in.Reply(h.ctx, youdubot.Text("second"))
	rejected, ok := errors.AsType[*youdubot.ProtocolError](err)
	require.True(t, ok)
	assert.Equal(t, youdubot.CodeContextMissing, rejected.Code)
	assert.False(t, second.FallbackAttempted)
	assert.Equal(t, "cb", second.RequestID)
	h.sendBarrier(t)
}

func TestReplyFallback(t *testing.T) {
	t.Parallel()
	for _, chat := range []youdubot.Chat{youdubot.SingleChat("peer"), youdubot.GroupChat("room")} {
		t.Run(string(chat.Type), func(t *testing.T) {
			t.Parallel()
			for _, tc := range []fallbackCase{
				{name: "success"},
				{name: "opt out", code: 1202, disabled: true},
				{name: "missing context", code: 1202, fallback: true},
				{name: "fallback rejected", code: 1202, fallback: true, sendCode: 403},
				{name: "permission", code: 403},
				{name: "other", code: 1500},
				{name: "unknown chat", code: 1202, raw: `{"chatType":"channel","chatId":"42"}`},
				{name: "no single sender", code: 1202, raw: `{"chatType":"single","chatId":"42"}`},
				{name: "conflicting peer", code: 1202, raw: `{"chatType":"single","chatId":"42","from":{"userId":"43"}}`},
				{name: "missing type", code: 1202, raw: `{"chatId":"42"}`},
				{name: "missing id", code: 1202, raw: `{"chatType":"single","from":{"userId":"42"}}`},
				{name: "zero id", code: 1202, raw: `{"chatType":"group","chatId":0}`},
				{name: "padded id", code: 1202, raw: `{"chatType":"single","chatId":" 42 "}`},
				{name: "changed chat", code: 1202, changeChat: true},
				{name: "timeout", timeout: true},
				{name: "cancel", cancel: true},
				{name: "disconnect", disconnect: true},
				{name: "timeout during fallback", code: 1202, fallback: true, timeout: true},
				{name: "disconnect during fallback", code: 1202, fallback: true, disconnect: true},
			} {
				t.Run(tc.name, func(t *testing.T) { checkFallback(t, chat, tc) })
			}
		})
	}
}

type fallbackCase struct {
	name       string
	code       int
	disabled   bool
	fallback   bool
	sendCode   int
	raw        string
	changeChat bool
	timeout    bool
	cancel     bool
	disconnect bool
}

func (tc fallbackCase) serve(s fakeSocket, chat youdubot.Chat, cancel context.CancelFunc) {
	auth, ok := s.accept(map[string]any{"token": "session"})
	if !ok {
		return
	}
	if auth.Cmd == "reconnect" {
		s.confirmBarrier()
		return
	}
	if !s.message("cb", tc.raw) {
		return
	}
	reply, ok := s.read()
	if !ok {
		return
	}
	assert.Equal(s.t, "respond_msg", reply.Cmd)
	assert.Equal(s.t, "cb", reply.Headers.ReqID)
	assert.NotContains(s.t, reply.Body, "chatId")
	assert.NotContains(s.t, reply.Body, "chatType")
	if tc.cancel {
		cancel()
	}
	if tc.disconnect && !tc.fallback {
		return
	}
	if !tc.cancel && (!tc.timeout || tc.fallback) && !s.ack(reply, tc.code, nil) {
		return
	}
	if tc.fallback {
		send, ok := s.read()
		if !ok {
			return
		}
		assert.Equal(s.t, "send_msg", send.Cmd)
		assert.Regexp(s.t, `^send_msg_`, send.Headers.ReqID)
		want := reply.Body
		want["chatId"], want["chatType"] = chat.ID, string(chat.Type)
		assert.Equal(s.t, want, send.Body)
		if tc.disconnect || (!tc.timeout && !s.ack(send, tc.sendCode, map[string]string{"msgId": "sent"})) {
			return
		}
	}
	s.confirmBarrier()
}

func checkFallback(t *testing.T, chat youdubot.Chat, tc fallbackCase) {
	t.Helper()
	data, err := json.Marshal(map[string]any{"chatType": chat.Type, "chatId": chat.ID, "from": map[string]string{"userId": chat.ID}})
	require.NoError(t, err)
	if tc.raw == "" {
		tc.raw = string(data)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	server := newFakeServer(t, func(s fakeSocket) { tc.serve(s, chat, cancel) }, nil)
	rec := newRecorder()
	h := start(t, server, rec.handlers(), youdubot.WithAckTimeout(250*time.Millisecond))
	in := receive(t, h.ctx, rec.messages)
	if tc.changeChat {
		in.Message.Chat = youdubot.SingleChat("elsewhere")
	}
	content := youdubot.Media{Kind: youdubot.MediaImage, ID: "picture"}
	var result youdubot.DeliveryResult
	if tc.disabled {
		result, err = in.Reply(ctx, content)
	} else {
		result, err = in.Reply(ctx, content, youdubot.WithFallback())
	}
	assert.Equal(t, tc.fallback, result.FallbackAttempted)
	if tc.fallback {
		assert.Equal(t, "send_msg", result.Command)
		assert.NotEqual(t, "cb", result.RequestID)
	} else {
		assert.Equal(t, "respond_msg", result.Command)
		assert.Equal(t, "cb", result.RequestID)
	}
	if tc.fallback && err != nil {
		var failed *youdubot.FallbackError
		require.ErrorAs(t, err, &failed)
		assert.Equal(t, youdubot.CodeContextMissing, failed.Reply.Code)
		assert.ErrorIs(t, err, failed.Send)
		assert.ErrorContains(t, err, "fallback failed")
	}
	switch {
	case tc.timeout || tc.cancel || tc.disconnect:
		assert.Equal(t, youdubot.Unknown, result.Outcome())
		require.ErrorIs(t, err, youdubot.ErrDeliveryUnknown)
		assert.Nil(t, result.AckCode)
		if tc.cancel {
			assert.ErrorIs(t, err, context.Canceled)
		}
		if tc.timeout {
			assert.ErrorIs(t, err, context.DeadlineExceeded)
		}
	case tc.sendCode != 0:
		assert.Equal(t, youdubot.Rejected, result.Outcome())
		perr, ok := errors.AsType[*youdubot.ProtocolError](err)
		require.True(t, ok)
		assert.Equal(t, tc.sendCode, perr.Code)
		assert.Equal(t, &tc.sendCode, result.AckCode)
		assert.Empty(t, result.MessageID)
	case tc.code != 0 && !tc.fallback:
		assert.Equal(t, youdubot.Rejected, result.Outcome())
		perr, ok := errors.AsType[*youdubot.ProtocolError](err)
		require.True(t, ok)
		assert.Equal(t, tc.code, perr.Code)
		assert.Equal(t, &tc.code, result.AckCode)
	default:
		require.NoError(t, err)
		assert.Equal(t, youdubot.Accepted, result.Outcome())
		assert.Equal(t, new(0), result.AckCode)
		if tc.fallback {
			assert.Equal(t, "sent", result.MessageID)
		}
	}
	h.sendBarrier(t)
}
