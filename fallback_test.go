package youdubot_test

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	youdubot "github.com/flc1125/youdu-bot-sdk"
)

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
	// Repeating the option still allows only one fallback attempt, even on another 1202.
	err := in.Reply(h.ctx, youdubot.Text("first"), youdubot.WithFallback(), youdubot.WithFallback())
	require.ErrorContains(t, err, "fallback failed")
	first := deliveryFailure(t, err)
	assert.Equal(t, youdubot.OutcomeRejected, first.Outcome)
	assert.NotEqual(t, "cb", first.RequestID)

	err = in.Reply(h.ctx, youdubot.Text("second"))
	rejected, ok := errors.AsType[*youdubot.ProtocolError](err)
	require.True(t, ok)
	assert.Equal(t, youdubot.CodeContextMissing, rejected.Code)
	assert.Equal(t, "cb", deliveryFailure(t, err).RequestID)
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
				{name: "edited chat", code: 1202, fallback: true, editChat: true},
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
	editChat   bool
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
	if tc.editChat { // Replies still go to the chat that the server supplied.
		in.Chat = youdubot.SingleChat("elsewhere")
	}
	content := youdubot.Media{Kind: youdubot.MediaImage, ID: "picture"}
	var receipts []youdubot.Receipt
	opts := []youdubot.ReplyOption{youdubot.WithReceipts(&receipts)}
	if !tc.disabled {
		opts = append(opts, youdubot.WithFallback())
	}
	err = in.Reply(ctx, content, opts...)
	if err == nil {
		require.False(t, tc.timeout || tc.cancel || tc.disconnect || tc.sendCode != 0 || tc.code != 0 && !tc.fallback)
		receipt := only(t, receipts)
		assert.Equal(t, tc.fallback, receipt.RequestID != "cb")
		if tc.fallback {
			assert.Equal(t, "sent", receipt.MessageID)
		}
		h.sendBarrier(t)
		return
	}
	assert.Empty(t, receipts)
	failure := deliveryFailure(t, err)
	assert.Equal(t, 1, failure.Part)
	assert.Equal(t, tc.fallback, failure.RequestID != "cb")
	if tc.fallback {
		assert.ErrorContains(t, err, "fallback failed")
		assert.ErrorContains(t, err, "1202")
	}
	if tc.timeout || tc.cancel || tc.disconnect {
		assert.Equal(t, youdubot.OutcomeUnknown, failure.Outcome)
		require.ErrorIs(t, err, youdubot.ErrDeliveryUnknown)
		assert.Equal(t, tc.cancel, errors.Is(err, context.Canceled))
		assert.Equal(t, tc.timeout, errors.Is(err, context.DeadlineExceeded))
	} else {
		assert.Equal(t, youdubot.OutcomeRejected, failure.Outcome)
		assert.NotErrorIs(t, err, youdubot.ErrDeliveryUnknown)
		// The first protocol error is the one that ended the delivery.
		rejected, ok := errors.AsType[*youdubot.ProtocolError](err)
		require.True(t, ok)
		assert.Equal(t, cmp.Or(tc.sendCode, tc.code), rejected.Code)
	}
	h.sendBarrier(t)
}
