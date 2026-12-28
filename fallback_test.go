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
				{name: "missing type", code: 1202, raw: `{"chatId":"42"}`},
				{name: "missing id", code: 1202, raw: `{"chatType":"single","from":{"userId":"42"}}`},
				{name: "zero id", code: 1202, raw: `{"chatType":"group","chatId":0}`},
				{name: "padded id", code: 1202, raw: `{"chatType":"single","chatId":" 42 "}`},
				{name: "changed chat", code: 1202, changeChat: true},
				{name: "timeout", timeout: true},
				{name: "cancel", cancel: true},
				{name: "disconnect", disconnect: true},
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
	if !tc.timeout && !tc.cancel && !s.ack(reply, tc.code, nil) {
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
		if tc.disconnect || !s.ack(send, tc.sendCode, map[string]string{"msgId": "sent"}) {
			return
		}
	}
	s.confirmBarrier()
}

func checkFallback(t *testing.T, chat youdubot.Chat, tc fallbackCase) {
	t.Helper()
	data, err := json.Marshal(map[string]any{"chatType": chat.Type, "chatId": chat.ID})
	require.NoError(t, err)
	if tc.raw == "" {
		tc.raw = string(data)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	server := newFakeServer(t, func(s fakeSocket) { tc.serve(s, chat, cancel) }, nil)
	rec := newRecorder()
	h := start(t, server, rec, youdubot.WithAckTimeout(250*time.Millisecond))
	m := receive(t, h.ctx, rec.messages)
	if tc.changeChat {
		m.Chat = youdubot.SingleChat("elsewhere")
	}
	content := youdubot.Media{Kind: youdubot.MediaImage, ID: "picture"}
	var result youdubot.DeliveryResult
	if tc.disabled {
		err = h.client.Reply(ctx, m, content)
	} else {
		result, err = h.client.ReplyWithFallback(ctx, m, content)
	}
	if tc.fallback {
		assert.Equal(t, "send_msg", result.Command)
		assert.NotEqual(t, "cb", result.RequestID)
	} else if !tc.disabled {
		assert.Equal(t, "respond_msg", result.Command)
		assert.Equal(t, "cb", result.RequestID)
	}
	if tc.fallback && err != nil {
		var failed *youdubot.FallbackError
		require.ErrorAs(t, err, &failed)
		assert.Equal(t, youdubot.CodeContextMissing, failed.Reply.Code)
		assert.ErrorContains(t, err, "fallback failed")
	}
	switch {
	case tc.timeout || tc.cancel || tc.disconnect:
		require.ErrorIs(t, err, youdubot.ErrDeliveryUnknown)
		assert.Nil(t, result.AckCode)
		if tc.cancel {
			assert.ErrorIs(t, err, context.Canceled)
		}
	case tc.sendCode != 0:
		perr, ok := errors.AsType[*youdubot.ProtocolError](err)
		require.True(t, ok)
		assert.Equal(t, tc.sendCode, perr.Code)
		assert.Empty(t, result.MessageID)
	case tc.code != 0 && !tc.fallback:
		perr, ok := errors.AsType[*youdubot.ProtocolError](err)
		require.True(t, ok)
		assert.Equal(t, tc.code, perr.Code)
	default:
		require.NoError(t, err)
		if tc.fallback {
			assert.Equal(t, "sent", result.MessageID)
		}
	}
	require.NoError(t, h.client.Send(h.ctx, youdubot.SingleChat("barrier"), youdubot.Text("done")))
}
