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
			err := h.client.Send(h.ctx, in.Chat, tc.content)
			require.ErrorContains(t, err, tc.want)
			requireNotAttempted(t, err)
			err = in.Reply(h.ctx, tc.content, youdubot.WithFallback())
			require.ErrorContains(t, err, tc.want)
			requireNotAttempted(t, err)
		})
	}
	err := in.Reply(h.ctx, youdubot.Text("ignored"), youdubot.WithFallback(), nil)
	require.ErrorContains(t, err, "option is nil")
	requireNotAttempted(t, err)
	err = h.client.Send(h.ctx, in.Chat, youdubot.Text("ignored"), youdubot.WithReceipts(nil))
	require.ErrorContains(t, err, "receipts destination is nil")
	requireNotAttempted(t, err)
	valid := youdubot.Text("valid \uFFFD")
	err = h.client.Send(h.ctx, youdubot.SingleChat("barrier"), &valid)
	require.NoError(t, err)
}

func TestDeliveryLabels(t *testing.T) {
	t.Parallel()
	for i, label := range []string{"not_attempted", "unknown", "rejected", "DeliveryOutcome(3)"} {
		assert.Equal(t, label, youdubot.DeliveryOutcome(i).String())
	}
}

func TestDeliveryErrorOmitsServerMessages(t *testing.T) {
	t.Parallel()
	cause := &youdubot.ProtocolError{Command: "send_msg", Code: 403, Message: "private detail"}
	err := &youdubot.DeliveryError{Outcome: youdubot.OutcomeRejected, RequestID: "id", Part: 2, Err: cause}
	assert.ErrorIs(t, err, cause)
	assert.ErrorContains(t, err, "part 2")
	assert.ErrorContains(t, err, "403")
	assert.NotContains(t, err.Error(), "private")
	data, marshalErr := json.Marshal(err)
	require.NoError(t, marshalErr)
	assert.NotContains(t, string(data), "private")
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
	h := run(t, client, handlers{})
	done := make(chan error, 1)
	to := youdubot.SingleChat("42")
	go func() { done <- client.Send(h.ctx, to, youdubot.Text("first")) }()
	id := receive(t, h.ctx, firstID)
	secondErr := client.Send(h.ctx, to, youdubot.Text("second"))
	firstErr := receive(t, h.ctx, done)
	first, second := deliveryFailure(t, firstErr), deliveryFailure(t, secondErr)

	assert.Equal(t, id, first.RequestID)
	assert.Equal(t, receive(t, h.ctx, secondID), second.RequestID)
	assert.NotEqual(t, first.RequestID, second.RequestID)
	assert.Equal(t, youdubot.OutcomeUnknown, first.Outcome)
	assert.ErrorIs(t, firstErr, youdubot.ErrDeliveryUnknown)
	session, ok := errors.AsType[*youdubot.ProtocolError](firstErr)
	require.True(t, ok)
	assert.Equal(t, "session", session.Command)
	assert.Equal(t, youdubot.OutcomeRejected, second.Outcome)
	assert.NotErrorIs(t, secondErr, youdubot.ErrDeliveryUnknown)
	rejected, ok := errors.AsType[*youdubot.ProtocolError](secondErr)
	require.True(t, ok)
	assert.Equal(t, "send_msg", rejected.Command)
	assert.Equal(t, youdubot.CodeTokenInvalid, rejected.Code)
}

func TestDelivery(t *testing.T) {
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
	// Receipts accumulate across calls that share a destination.
	var receipts []youdubot.Receipt
	keep := youdubot.WithReceipts(&receipts)
	require.NoError(t, in.Reply(h.ctx, youdubot.Text("hello"), keep))
	assert.Equal(t, youdubot.Receipt{RequestID: "callback", MessageID: "9007199254740993", MessageUID: "uid"}, only(t, receipts))
	require.NoError(t, h.client.Send(h.ctx, in.Chat, youdubot.Text("ok"), keep))
	require.Len(t, receipts, 2)
	assert.Regexp(t, `^send_msg_`, receipts[1].RequestID)
	assert.Empty(t, receipts[1].MessageID)
	assert.Empty(t, receipts[1].MessageUID)

	err := h.client.Send(h.ctx, in.Chat, youdubot.Text("no"), keep)
	perr, ok := errors.AsType[*youdubot.ProtocolError](err)
	require.True(t, ok)
	assert.Equal(t, 403, perr.Code)
	assert.Equal(t, youdubot.OutcomeRejected, deliveryFailure(t, err).Outcome)
	assert.NotErrorIs(t, err, youdubot.ErrDeliveryUnknown)

	ctx, cancel := context.WithCancel(h.ctx)
	cancel()
	err = h.client.Send(ctx, in.Chat, youdubot.Text("canceled"), keep)
	assert.ErrorIs(t, err, context.Canceled)
	requireNotAttempted(t, err)
	assert.Len(t, receipts, 2, "a failed send leaves no receipt")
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
	err := client.Send(h.ctx, in.Chat, youdubot.Text("timeout"))
	require.ErrorIs(t, err, youdubot.ErrDeliveryUnknown)
	require.ErrorIs(t, err, context.DeadlineExceeded)
	first := deliveryFailure(t, err)
	assert.Equal(t, youdubot.OutcomeUnknown, first.Outcome)
	assert.NotEmpty(t, first.RequestID)
	second := deliveryFailure(t, client.Send(h.ctx, in.Chat, youdubot.Text("rejected")))
	assert.Equal(t, youdubot.OutcomeRejected, second.Outcome)
	assert.NotEqual(t, first.RequestID, second.RequestID)
	err = in.Reply(h.ctx, youdubot.Text("disconnect"))
	require.ErrorIs(t, err, youdubot.ErrDeliveryUnknown)
	assert.NotErrorIs(t, err, context.DeadlineExceeded)
	last := deliveryFailure(t, err)
	assert.Equal(t, youdubot.OutcomeUnknown, last.Outcome)
	assert.Equal(t, "cb", last.RequestID)
}
