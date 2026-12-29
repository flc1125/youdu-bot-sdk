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

func TestInvalidMessageContent(t *testing.T) {
	t.Parallel()

	server := newFakeServer(t, func(s fakeSocket) {
		if _, ok := s.accept(map[string]any{"token": "session"}); ok && s.message("cb", textMessage) {
			s.confirmBarrier()
		}
	}, nil)
	rec := newRecorder()
	h := start(t, server, rec.handlers())
	in := receive(t, h.ctx, rec.messages)

	for _, tc := range []struct {
		name    string
		content youdubot.Content
		want    string
	}{
		{"invalid UTF-8", youdubot.Text("ok\xff"), "invalid UTF-8"},
		{"nil text", (*youdubot.Text)(nil), "content is nil"},
		{"nil media", (*youdubot.Media)(nil), "content is nil"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			sent, err := h.client.Send(h.ctx, in.Message.Chat, tc.content)
			require.ErrorContains(t, err, tc.want)
			assert.Zero(t, sent)
			reply, err := in.Reply(h.ctx, tc.content, youdubot.WithFallback())
			require.ErrorContains(t, err, tc.want)
			assert.Zero(t, reply)
		})
	}
	reply, err := in.Reply(h.ctx, youdubot.Text("ignored"), youdubot.WithFallback(), nil)
	require.ErrorContains(t, err, "option is nil")
	assert.Zero(t, reply)
	valid := youdubot.Text("valid \uFFFD")
	_, err = h.client.Send(h.ctx, youdubot.SingleChat("barrier"), &valid)
	require.NoError(t, err)
}

func TestDeliveryLabels(t *testing.T) {
	t.Parallel()
	for i, label := range []string{"not_attempted", "unknown", "rejected", "accepted", "DeliveryOutcome(4)"} {
		assert.Equal(t, label, youdubot.DeliveryOutcome(i).String())
	}
}

func TestDeliveryOutcome(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		result youdubot.DeliveryResult
		want   youdubot.DeliveryOutcome
	}{
		{youdubot.DeliveryResult{}, youdubot.NotAttempted},
		{youdubot.DeliveryResult{RequestID: "a"}, youdubot.Unknown},
		{youdubot.DeliveryResult{RequestID: "b", AckCode: new(403)}, youdubot.Rejected},
		{youdubot.DeliveryResult{RequestID: "c", AckCode: new(0)}, youdubot.Accepted},
	} {
		assert.Equal(t, tc.want, tc.result.Outcome())
	}
}

func TestConcurrentDeliveryOutcome(t *testing.T) {
	t.Parallel()
	firstID, secondID := make(chan string, 1), make(chan string, 1)
	server := newFakeServer(t, func(s fakeSocket) {
		if _, ok := s.accept(map[string]any{"token": "session"}); !ok {
			return
		}
		first, ok := s.read()
		if !ok {
			return
		}
		firstID <- first.Headers.ReqID
		second, ok := s.read()
		if !ok {
			return
		}
		secondID <- second.Headers.ReqID
		// Only the second request was rejected. The session closes with the
		// first request still in flight.
		if s.ack(second, youdubot.CodeTokenInvalid, nil) {
			_, _, err := s.conn.Read(s.ctx)
			assert.Error(t, err, "unexpected third frame")
		}
	}, nil)
	client := newClient(t, server)
	youdubot.SetBackoff(client, func(int) time.Duration { return time.Hour })
	h := run(t, client, youdubot.Handlers{})
	type delivery struct {
		result youdubot.DeliveryResult
		err    error
	}
	done := make(chan delivery, 1)
	to := youdubot.SingleChat("42")
	go func() {
		result, err := client.Send(h.ctx, to, youdubot.Text("first"))
		done <- delivery{result, err}
	}()
	id := receive(t, h.ctx, firstID)
	b, err := client.Send(h.ctx, to, youdubot.Text("second"))
	a := receive(t, h.ctx, done)

	assert.Equal(t, id, a.result.RequestID)
	assert.Equal(t, receive(t, h.ctx, secondID), b.RequestID)
	assert.NotEqual(t, a.result.RequestID, b.RequestID)
	require.Equal(t, youdubot.Unknown, a.result.Outcome())
	assert.Nil(t, a.result.AckCode)
	assert.ErrorIs(t, a.err, youdubot.ErrDeliveryUnknown)
	session, ok := errors.AsType[*youdubot.ProtocolError](a.err)
	require.True(t, ok)
	assert.Equal(t, "session", session.Command)
	require.Equal(t, youdubot.Rejected, b.Outcome())
	assert.Equal(t, new(youdubot.CodeTokenInvalid), b.AckCode)
	assert.NotErrorIs(t, err, youdubot.ErrDeliveryUnknown)
	rejected, ok := errors.AsType[*youdubot.ProtocolError](err)
	require.True(t, ok)
	assert.Equal(t, "send_msg", rejected.Command)
	t.Logf("A %s unacknowledged, B %s ACK %d", a.result.RequestID, b.RequestID, rejected.Code)
}

func TestDeliveryResult(t *testing.T) {
	t.Parallel()
	t.Run("acknowledged", testAcknowledged)
	t.Run("late ACK and disconnect", testUnknownDelivery)
}

func testAcknowledged(t *testing.T) {
	server := newFakeServer(t, func(s fakeSocket) {
		if _, ok := s.accept(map[string]any{"token": "session"}); !ok || !s.message("callback", textMessage) {
			return
		}
		reply, ok := s.read()
		if !ok || !s.write(map[string]any{
			"headers": map[string]string{"reqId": reply.Headers.ReqID, "token": "private"},
			"errCode": 0, "body": json.RawMessage(`{"msgId":9007199254740993,"msgUid":"uid","secret":"private","data":{"token":"private"}}`),
		}) {
			return
		}
		for _, code := range []int{0, 403} {
			f, ok := s.read()
			if !ok || !s.ack(f, code, nil) {
				return
			}
		}
		s.drain()
	}, nil)
	rec := newRecorder()
	h := start(t, server, rec.handlers())
	in := receive(t, h.ctx, rec.messages)
	reply, err := in.Reply(h.ctx, youdubot.Text("hello"))
	require.NoError(t, err)
	assert.Equal(t, "respond_msg", reply.Command)
	assert.Equal(t, youdubot.Accepted, reply.Outcome())
	assert.Equal(t, "callback", reply.RequestID)
	require.NotNil(t, reply.AckCode)
	assert.Zero(t, *reply.AckCode)
	assert.Equal(t, "9007199254740993", reply.MessageID)
	assert.Equal(t, "uid", reply.MessageUID)
	encoded, err := json.Marshal(reply)
	require.NoError(t, err)
	assert.NotContains(t, string(encoded), "private")
	assert.NotContains(t, string(encoded), "session")

	sent, err := h.client.Send(h.ctx, in.Message.Chat, youdubot.Text("ok"))
	require.NoError(t, err)
	assert.False(t, sent.FallbackAttempted)
	assert.Equal(t, "send_msg", sent.Command)
	assert.Regexp(t, `^send_msg_`, sent.RequestID)
	require.NotNil(t, sent.AckCode)
	assert.Zero(t, *sent.AckCode)
	assert.Empty(t, sent.MessageID)
	assert.Empty(t, sent.MessageUID)

	rejected, err := h.client.Send(h.ctx, in.Message.Chat, youdubot.Text("no"))
	perr, ok := errors.AsType[*youdubot.ProtocolError](err)
	require.True(t, ok)
	assert.Equal(t, 403, perr.Code)
	require.NotNil(t, rejected.AckCode)
	assert.Equal(t, 403, *rejected.AckCode)
	assert.NotErrorIs(t, err, youdubot.ErrDeliveryUnknown)

	ctx, cancel := context.WithCancel(h.ctx)
	cancel()
	unsent, err := h.client.Send(ctx, in.Message.Chat, youdubot.Text("canceled"))
	assert.ErrorIs(t, err, context.Canceled)
	assert.NotErrorIs(t, err, youdubot.ErrDeliveryUnknown)
	assert.Empty(t, unsent)
	assert.Equal(t, youdubot.NotAttempted, unsent.Outcome())
}

func testUnknownDelivery(t *testing.T) {
	server := newFakeServer(t, func(s fakeSocket) {
		if _, ok := s.accept(map[string]any{"token": "session"}); !ok || !s.message("cb", textMessage) {
			return
		}
		late, ok := s.read()
		if !ok {
			return
		}
		// Wait for a new send before releasing the late success. The second
		// request must still see its own rejection.
		next, ok := s.read()
		if !ok || !s.ack(late, 0, map[string]string{"msgId": "late"}) || !s.ack(next, 403, nil) {
			return
		}
		if f, ok := s.read(); ok {
			assert.Equal(t, "cb", f.Headers.ReqID)
		}
		// Close before confirming the reply.
	}, nil)
	rec := newRecorder()
	client := newClient(t, server, youdubot.WithAckTimeout(250*time.Millisecond))
	youdubot.SetBackoff(client, func(int) time.Duration { return time.Hour })
	h := run(t, client, rec.handlers())
	in := receive(t, h.ctx, rec.messages)
	first, err := client.Send(h.ctx, in.Message.Chat, youdubot.Text("timeout"))
	require.ErrorIs(t, err, youdubot.ErrDeliveryUnknown)
	require.ErrorIs(t, err, context.DeadlineExceeded)
	assert.Nil(t, first.AckCode)
	assert.Equal(t, youdubot.Unknown, first.Outcome())
	assert.NotEmpty(t, first.RequestID)
	second, err := client.Send(h.ctx, in.Message.Chat, youdubot.Text("rejected"))
	require.Error(t, err)
	assert.NotEqual(t, first.RequestID, second.RequestID)
	require.NotNil(t, second.AckCode)
	assert.Equal(t, 403, *second.AckCode)
	assert.Empty(t, second.MessageID)
	last, err := in.Reply(h.ctx, youdubot.Text("disconnect"))
	require.ErrorIs(t, err, youdubot.ErrDeliveryUnknown)
	assert.NotErrorIs(t, err, context.DeadlineExceeded)
	assert.Equal(t, youdubot.Unknown, last.Outcome())
	assert.Equal(t, youdubot.DeliveryResult{Command: "respond_msg", RequestID: "cb"}, last)
}
