package youdubot_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coder/websocket/wsjson"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	youdubot "github.com/flc1125/youdu-bot-sdk"
)

func TestOperationsBeforeStart(t *testing.T) {
	t.Parallel()
	server := newFakeServer(t, func(fakeSocket) { t.Error("unexpected connection") }, nil)
	client := newClient(t, server, youdubot.WithStartupTimeout(time.Millisecond), youdubot.WithAckTimeout(time.Millisecond))
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
	defer cancel()
	to := youdubot.SingleChat("42")
	result, err := client.Send(ctx, to, youdubot.Text("hello"))
	require.ErrorIs(t, err, youdubot.ErrNotStarted)
	assert.Zero(t, result)
	parts, err := client.SendTextParts(ctx, to, "ab", 1)
	require.ErrorIs(t, err, youdubot.ErrNotStarted)
	assert.Zero(t, parts)
	assert.NoError(t, ctx.Err(), "idle operations must not wait for the caller's deadline")
	assert.Equal(t, youdubot.StateIdle, client.Status().State)

	_, err = client.Send(ctx, youdubot.Chat{}, youdubot.Text("hello"))
	assert.ErrorContains(t, err, "chat ID")
	_, err = client.SendTextParts(ctx, to, "invalid\xff", 1)
	assert.ErrorContains(t, err, "invalid UTF-8")
	cancel()
	_, err = client.Send(ctx, to, youdubot.Text("hello"))
	assert.ErrorIs(t, err, context.Canceled)
}

func TestRunWithoutCallbacks(t *testing.T) {
	t.Parallel()
	server := newFakeServer(t, func(s fakeSocket) {
		auth, ok := s.read()
		if !ok || !s.message("early", textMessage) || !s.message("second", textMessage) ||
			!s.ack(auth, 0, map[string]any{"token": "session"}) || !s.message("after", textMessage) {
			return
		}
		s.confirmBarrier()
	}, nil)
	h := start(t, server, youdubot.Handlers{}, youdubot.WithQueueSize(1))
	h.sendBarrier(t)
	assert.Zero(t, h.client.Status().Dropped)
}

func TestReplyAndSend(t *testing.T) {
	t.Parallel()

	server := newFakeServer(t, func(s fakeSocket) {
		auth, ok := s.read()
		if !ok {
			return
		}
		assert.Equal(t, "subscribe", auth.Cmd)
		assert.Equal(t, "test-bot", auth.Body["botId"])
		assert.Equal(t, "secret", auth.Body["secret"])
		assert.Equal(t, "test-host", auth.Body["displayName"])
		assert.Equal(t, "v0.0.0-test", auth.Body["version"])
		// Messages that arrive before the auth ACK must still detect @, because the gid comes with the ACK.
		if !s.message("callback-1", textMessage) || !s.ack(auth, 0, map[string]any{"token": "session", "gid": 71}) {
			return
		}

		reply, ok := s.read()
		if !ok || !s.ack(reply, 0, nil) {
			return
		}
		assert.Equal(t, "respond_msg", reply.Cmd)
		assert.Equal(t, "callback-1", reply.Headers.ReqID)
		assert.Equal(t, "session", reply.Headers.Token)
		assert.Equal(t, map[string]any{"msgType": "text", "text": map[string]any{"content": "Got it"}}, reply.Body)

		send, ok := s.read()
		if !ok || !s.ack(send, 0, nil) {
			return
		}
		assert.Equal(t, "send_msg", send.Cmd)
		assert.Regexp(t, `^send_msg_`, send.Headers.ReqID)
		assert.Equal(t, map[string]any{
			"chatId": "{group}", "chatType": "group", "msgType": "text", "text": map[string]any{"content": "Notification"},
		}, send.Body)

		if rejected, ok := s.read(); ok {
			s.ack(rejected, 403, nil)
		}
		s.drain()
	}, nil)
	rec := newRecorder()
	h := start(t, server, rec.handlers(), youdubot.WithHeartbeat(10*time.Millisecond, time.Second))

	in := receive(t, h.ctx, rec.messages)
	assert.Equal(t, youdubot.GroupChat("{group}"), in.Message.Chat)
	assert.Equal(t, "hello", in.Message.Text)
	assert.True(t, in.Message.Mentioned)
	status := h.client.Status()
	assert.True(t, status.Ready)
	assert.Equal(t, "71", status.BotGID)

	_, err := h.client.Send(h.ctx, in.Message.Chat, nil)
	require.ErrorContains(t, err, "content is nil")
	_, err = in.Reply(h.ctx, youdubot.Text(" "))
	require.ErrorContains(t, err, "text is empty")
	canceled, cancel := context.WithCancel(h.ctx)
	cancel()
	_, err = h.client.Send(canceled, in.Message.Chat, youdubot.Text("Canceled send"))
	require.ErrorIs(t, err, context.Canceled)

	_, err = in.Reply(h.ctx, youdubot.Text("Got it"))
	require.NoError(t, err)
	_, err = h.client.Send(h.ctx, in.Message.Chat, youdubot.Text("Notification"))
	require.NoError(t, err)
	_, err = h.client.Send(h.ctx, in.Message.Chat, youdubot.Text("Rejected"))
	rejected, ok := errors.AsType[*youdubot.ProtocolError](err)
	require.True(t, ok, "got %v", err)
	assert.Equal(t, 403, rejected.Code)
	assert.NotErrorIs(t, err, youdubot.ErrDeliveryUnknown)
	receive(t, h.ctx, server.pings)

	unsent, err := h.client.Send(h.ctx, youdubot.Chat{ID: "{group}"}, youdubot.Text("Missing type"))
	assert.Error(t, err)
	assert.Zero(t, unsent)
}

func TestRepliesRequireReceivingClient(t *testing.T) {
	t.Parallel()

	// Both clients use the same credentials and receive identical callbacks.
	// Even with matching IDs, swapping their public data must not grant access.
	receiveFrom := func(want string) *youdubot.Incoming {
		server := newFakeServer(t, func(s fakeSocket) {
			if _, ok := s.accept(map[string]any{"token": "session"}); !ok || !s.message("cb", textMessage) {
				return
			}
			if reply, ok := s.read(); ok && s.ack(reply, 0, nil) {
				assert.Equal(t, "respond_msg", reply.Cmd)
				assert.Equal(t, "cb", reply.Headers.ReqID)
				assert.Equal(t, map[string]any{"content": want}, reply.Body["text"])
				s.drain()
			}
		}, nil)
		rec := newRecorder()
		h := start(t, server, rec.handlers())
		return receive(t, h.ctx, rec.messages)
	}
	first, second := receiveFrom("first"), receiveFrom("second")
	swapped := *second
	swapped.Message = first.Message
	cleared := *second
	cleared.Message = nil
	encoded, err := json.Marshal(first)
	require.NoError(t, err)
	assert.NotContains(t, string(encoded), "secret")
	var restored youdubot.Incoming
	require.NoError(t, json.Unmarshal(encoded, &restored))
	require.NotNil(t, restored.Message)
	assert.Equal(t, first.Message.Text, restored.Message.Text)

	for _, in := range []*youdubot.Incoming{nil, {}, {Message: first.Message}, &swapped, &cleared, &restored} {
		requireNotReplyable(t, in)
		_, err := in.KnowledgeBase()
		require.ErrorIs(t, err, youdubot.ErrUntrustedSender)
	}
	_, err = first.Reply(t.Context(), youdubot.Text("first"))
	require.NoError(t, err)
	_, err = second.Reply(t.Context(), youdubot.Text("second"))
	require.NoError(t, err)
}

func requireNotReplyable(t *testing.T, in *youdubot.Incoming) {
	t.Helper()
	const content = youdubot.Text("ignored")
	result, err := in.Reply(t.Context(), content)
	require.ErrorIs(t, err, youdubot.ErrNotReplyable)
	assert.Zero(t, result)
	result, err = in.Reply(t.Context(), content, youdubot.WithFallback())
	require.ErrorIs(t, err, youdubot.ErrNotReplyable)
	assert.Zero(t, result)
	progress, err := in.ReplyTextParts(t.Context(), "ignored", 3)
	require.ErrorIs(t, err, youdubot.ErrNotReplyable)
	assert.Zero(t, progress)
}

func TestDirectPeer(t *testing.T) {
	t.Parallel()
	check := func(in *youdubot.Incoming, want string) {
		t.Helper()
		peer, ok := in.DirectPeer()
		assert.Equal(t, want, peer)
		assert.Equal(t, want != "", ok)
	}
	in := replayIncoming(t, `{"chatType":"single","chatId":9007199254740993,"from":{"userId":"9007199254740993"}}`)
	check(in, "9007199254740993")
	assert.True(t, in.CanReply())
	assert.False(t, (*youdubot.Incoming)(nil).CanReply())
	check(nil, "")
	check(&youdubot.Incoming{Message: in.Message}, "")
	swapped := *in
	copyOfMessage := *in.Message
	swapped.Message = &copyOfMessage
	check(&swapped, "")
	assert.False(t, swapped.CanReply())

	in.Message.Chat.ID = "other"
	check(in, "")
	in.Message.Sender.UserID = "other"
	check(in, "") // Edited fields agree with each other but not the original callback.
	in.Message.Chat.ID = "9007199254740993"
	check(in, "")
	// Editing an originally mismatched sender to match the peer cannot establish identity.
	in = replayIncoming(t, `{"chatType":"single","chatId":"42","from":{"userId":43}}`)
	in.Message.Sender.UserID = "42"
	check(in, "")

	for name, body := range map[string]string{
		"no route":  `{"from":{"userId":"42"}}`,
		"no type":   `{"chatId":"42","from":{"userId":"42"}}`,
		"no id":     `{"chatType":"single","from":{"userId":"42"}}`,
		"no sender": `{"chatType":"single","chatId":"42"}`,
		"mismatch":  `{"chatType":"single","chatId":"42","from":{"userId":43}}`,
		"group":     `{"chatType":"group","chatId":"42","from":{"userId":42}}`,
		"unknown":   `{"chatType":"channel","chatId":"42","from":{"userId":42}}`,
		"zero":      `{"chatType":"single","chatId":"0","from":{"userId":0}}`,
		"padded":    `{"chatType":"single","chatId":" 42 ","from":{"userId":" 42 "}}`,
		"empty":     `{"chatType":"single","chatId":"","from":{"userId":""}}`,
	} {
		t.Run(name, func(t *testing.T) {
			peer, ok := replayIncoming(t, body).DirectPeer()
			assert.Empty(t, peer)
			assert.False(t, ok)
		})
	}
}

func TestIncomingWithoutRequestID(t *testing.T) {
	t.Parallel()
	server := newFakeServer(t, func(s fakeSocket) {
		if _, ok := s.accept(map[string]any{"token": "session"}); ok && s.message("", textMessage) {
			s.confirmBarrier()
		}
	}, nil)
	rec := newRecorder()
	h := start(t, server, rec.handlers())
	in := receive(t, h.ctx, rec.messages)
	requireNotReplyable(t, in)
	assert.False(t, in.CanReply())
	// The sender is still known even when the server omitted the reply ID.
	reader, err := in.KnowledgeBase()
	require.NoError(t, err)
	require.NotNil(t, reader)
	h.sendBarrier(t)
}

func TestReplyAfterReconnect(t *testing.T) {
	t.Parallel()

	var connections atomic.Int32
	reconnected := make(chan struct{})
	server := newFakeServer(t, func(s fakeSocket) {
		switch connections.Add(1) {
		case 1:
			if _, ok := s.accept(map[string]any{"token": "t1", "gid": "71"}); ok {
				s.message("callback-1", textMessage)
			}
		case 2:
			auth, ok := s.accept(map[string]any{"token": "t2"})
			if !ok {
				return
			}
			assert.Equal(t, "reconnect", auth.Cmd)
			assert.Equal(t, "t1", auth.Body["token"])
			close(reconnected)
			if reply, ok := s.read(); ok && s.ack(reply, 0, nil) {
				assert.Equal(t, "callback-1", reply.Headers.ReqID)
				assert.Equal(t, "t2", reply.Headers.Token)
			}
			s.drain()
		}
	}, nil)
	rec := newRecorder()
	h := start(t, server, rec.handlers())

	in := receive(t, h.ctx, rec.messages)
	receive(t, h.ctx, reconnected)
	_, err := in.Reply(h.ctx, youdubot.Text("Late reply"))
	require.NoError(t, err)
	assert.Equal(t, "71", h.client.Status().BotGID, "a reconnect ACK without gid keeps the previous value")
}

func TestRepliesToOneMessageAreSerialized(t *testing.T) {
	t.Parallel()

	server := newFakeServer(t, func(s fakeSocket) {
		if _, ok := s.accept(map[string]any{"token": "session"}); !ok || !s.message("callback-1", textMessage) {
			return
		}
		frames := make(chan clientFrame, 2)
		go func() {
			defer close(frames)
			for {
				var f clientFrame
				if wsjson.Read(s.ctx, s.conn, &f) != nil {
					return
				}
				frames <- f
			}
		}()
		texts := map[any]bool{}
		for range 2 {
			reply := <-frames
			texts[reply.Body["text"].(map[string]any)["content"]] = true
			time.Sleep(100 * time.Millisecond)
			select {
			case early := <-frames:
				t.Errorf("reply sent before the previous ACK: %+v", early)
			default:
			}
			s.ack(reply, 0, nil)
		}
		assert.Equal(t, map[any]bool{"one": true, "two": true}, texts)
		for range frames {
		}
	}, nil)
	rec := newRecorder()
	h := start(t, server, rec.handlers())

	in := receive(t, h.ctx, rec.messages)
	var wg sync.WaitGroup
	for _, text := range []youdubot.Text{"one", "two"} {
		wg.Go(func() {
			_, err := in.Reply(h.ctx, text)
			assert.NoError(t, err)
		})
	}
	wg.Wait()
}

func TestIndependentCallbacksShareRequestID(t *testing.T) {
	t.Parallel()
	firstRead := make(chan struct{})
	server := newFakeServer(t, func(s fakeSocket) {
		if _, ok := s.accept(map[string]any{"token": "session"}); !ok || !s.message("same", textMessage) || !s.message("same", textMessage) {
			return
		}
		first, ok := s.read()
		if !ok {
			return
		}
		close(firstRead)
		next, ok := s.read()
		if !ok {
			return
		}
		if !assert.Equal(t, "send_msg", next.Cmd, "no duplicate writes while the first reply is outstanding") {
			return
		}
		if !s.ack(next, 0, nil) || !s.ack(first, 0, map[string]string{"msgId": "first"}) {
			return
		}
		last, ok := s.read()
		if ok && s.ack(last, 0, map[string]string{"msgId": "last"}) {
			s.drain()
		}
	}, nil)
	rec := newRecorder()
	h := start(t, server, rec.handlers())
	a, b := receive(t, h.ctx, rec.messages), receive(t, h.ctx, rec.messages)
	first := make(chan youdubot.DeliveryResult, 1)
	go func() { r, err := a.Reply(h.ctx, youdubot.Text("a")); assert.NoError(t, err); first <- r }()
	receive(t, h.ctx, firstRead)
	ctx, cancel := context.WithTimeout(h.ctx, 80*time.Millisecond)
	defer cancel()
	r, err := b.Reply(ctx, youdubot.Text("cancel while waiting"))
	require.ErrorIs(t, err, context.DeadlineExceeded)
	require.Equal(t, youdubot.NotAttempted, r.Outcome())
	h.sendBarrier(t)
	assert.Equal(t, "first", receive(t, h.ctx, first).MessageID)
	last, err := b.Reply(h.ctx, youdubot.Text("b"))
	require.NoError(t, err)
	assert.Equal(t, "last", last.MessageID)
}

func TestWaitingDuplicateReconnectsAfterTimeout(t *testing.T) {
	t.Parallel()
	firstRead := make(chan struct{})
	var connections atomic.Int32
	server := newFakeServer(t, func(s fakeSocket) {
		switch connections.Add(1) {
		case 1:
			if _, ok := s.accept(map[string]any{"token": "one"}); !ok || !s.message("same", textMessage) || !s.message("same", textMessage) {
				return
			}
			if _, ok := s.read(); ok {
				close(firstRead)
				_, _, err := s.conn.Read(s.ctx)
				assert.Error(t, err, "a timed-out ID cannot be reused on the original connection")
			}
		case 2:
			if _, ok := s.accept(map[string]any{"token": "two"}); !ok {
				return
			}
			f, ok := s.read()
			if ok && s.ack(f, 0, map[string]string{"msgId": "second"}) {
				assert.Equal(t, "same", f.Headers.ReqID)
				assert.Equal(t, "two", f.Headers.Token)
				s.drain()
			}
		default:
			t.Error("unexpected connection")
		}
	}, nil)
	rec := newRecorder()
	h := start(t, server, rec.handlers(), youdubot.WithAckTimeout(300*time.Millisecond))
	a, b := receive(t, h.ctx, rec.messages), receive(t, h.ctx, rec.messages)
	first := make(chan error, 1)
	go func() { _, err := a.Reply(h.ctx, youdubot.Text("first")); first <- err }()
	receive(t, h.ctx, firstRead)
	result, err := b.Reply(h.ctx, youdubot.Text("second"))
	require.NoError(t, err)
	require.ErrorIs(t, receive(t, h.ctx, first), youdubot.ErrDeliveryUnknown)
	assert.Equal(t, "second", result.MessageID)
	assert.EqualValues(t, 2, connections.Load())
}

func TestCanceledReplyDoesNotReusePendingRequestID(t *testing.T) {
	t.Parallel()

	firstReceived := make(chan struct{})
	allowACK, releaseACK := context.WithCancel(t.Context())
	defer releaseACK()
	server := newFakeServer(t, func(s fakeSocket) {
		if _, ok := s.accept(map[string]any{"token": "session"}); !ok || !s.message("callback-1", textMessage) {
			return
		}
		first, ok := s.read()
		if !ok {
			return
		}
		assert.Equal(t, "callback-1", first.Headers.ReqID)
		close(firstReceived)
		<-allowACK.Done()
		if !s.ack(first, 0, nil) {
			return
		}
		if next, ok := s.read(); ok && s.ack(next, 0, nil) {
			assert.Equal(t, "send_msg", next.Cmd)
			s.drain()
		}
	}, nil)
	rec := newRecorder()
	h := start(t, server, rec.handlers())

	in := receive(t, h.ctx, rec.messages)
	firstResult := make(chan error, 1)
	go func() {
		_, err := in.Reply(h.ctx, youdubot.Text("First reply"))
		firstResult <- err
	}()
	receive(t, h.ctx, firstReceived)
	canceled, cancel := context.WithCancel(h.ctx)
	cancel()
	_, err := in.Reply(canceled, youdubot.Text("Canceled reply"))
	require.ErrorIs(t, err, context.Canceled)

	releaseACK()
	require.NoError(t, receive(t, h.ctx, firstResult))
	_, err = h.client.Send(h.ctx, in.Message.Chat, youdubot.Text("Following send"))
	require.NoError(t, err)
}

func TestLateAckReconnect(t *testing.T) {
	t.Parallel()
	var connections atomic.Int32
	written := make(chan clientFrame, 3)
	server := newFakeServer(t, func(s fakeSocket) {
		switch connections.Add(1) {
		case 1:
			if _, ok := s.accept(map[string]any{"token": "session"}); !ok ||
				!s.message("first", textMessage) || !s.message("second", textMessage) {
				return
			}
			for range 3 {
				f, ok := s.read()
				if !ok {
					return
				}
				written <- f
				if f.Cmd == "respond_msg" {
					barrier, ok := s.read()
					if !ok || !s.ack(barrier, 0, nil) {
						return
					}
					assert.Equal(t, "send_msg", barrier.Cmd)
					assert.Equal(t, "barrier", barrier.Body["chatId"])
				}
			}
			_, _, err := s.conn.Read(s.ctx)
			assert.Error(t, err, "unexpected resend on the retiring connection")
		case 2:
			auth, ok := s.accept(map[string]any{"token": "new-session"})
			if !ok {
				return
			}
			assert.Equal(t, "reconnect", auth.Cmd)
			s.confirmBarrier() // Only the caller's next send may reach this connection.
		default:
			t.Error("unexpected additional reconnect")
		}
	}, nil)
	rec := newRecorder()
	h := start(t, server, rec.handlers())
	first := receive(t, h.ctx, rec.messages)
	second := receive(t, h.ctx, rec.messages)
	youdubot.ReserveLateACKs(h.client, 1)
	abandon := func(in *youdubot.Incoming, id string) {
		t.Helper()
		ctx, cancel := context.WithCancel(h.ctx)
		defer cancel()
		done := make(chan error, 1)
		go func() {
			result, err := in.Reply(ctx, youdubot.Text("reply"))
			assert.Equal(t, youdubot.Unknown, result.Outcome())
			done <- err
		}()
		f := receive(t, h.ctx, written)
		require.Equal(t, "respond_msg", f.Cmd)
		require.Equal(t, id, f.Headers.ReqID)
		// A subsequent write on the same socket must finish before we
		// cancel. Canceling during the reply write could close it directly.
		h.sendBarrier(t)
		cancel()
		err := receive(t, h.ctx, done)
		require.ErrorIs(t, err, context.Canceled)
		require.ErrorIs(t, err, youdubot.ErrDeliveryUnknown)
	}
	abandon(first, "first")
	assert.EqualValues(t, 1, connections.Load())
	pending := make(chan youdubot.DeliveryResult, 1)
	go func() {
		result, err := h.client.Send(h.ctx, youdubot.SingleChat("42"), youdubot.Text("in flight"))
		assert.ErrorIs(t, err, youdubot.ErrDeliveryUnknown)
		assert.ErrorContains(t, err, "too many pending reply ACKs")
		assert.NotErrorIs(t, err, context.DeadlineExceeded)
		pending <- result
	}()
	sent := receive(t, h.ctx, written)
	require.Equal(t, "send_msg", sent.Cmd)
	abandon(second, "second")
	result := receive(t, h.ctx, pending)
	assert.Equal(t, sent.Headers.ReqID, result.RequestID)
	assert.Equal(t, youdubot.Unknown, result.Outcome())
	assert.Nil(t, result.AckCode)
	h.sendBarrier(t)
	assert.EqualValues(t, 2, connections.Load())
}

func TestTimedOutReplyKeepsConnection(t *testing.T) {
	t.Parallel()

	var connections atomic.Int32
	server := newFakeServer(t, func(s fakeSocket) {
		connections.Add(1)
		if _, ok := s.accept(map[string]any{"token": "session"}); !ok || !s.message("callback-1", textMessage) {
			return
		}
		first, ok1 := s.read()
		other, ok2 := s.read()
		if !ok1 || !ok2 || !s.ack(first, 500, nil) || !s.ack(other, 0, nil) {
			return
		}
		assert.Equal(t, "send_msg", other.Cmd)
		// The late ACK was processed before the new reply reused its reqId.
		if second, ok := s.read(); ok && s.ack(second, 0, nil) {
			s.drain()
		}
	}, nil)
	rec := newRecorder()
	h := start(t, server, rec.handlers(), youdubot.WithAckTimeout(200*time.Millisecond))

	in := receive(t, h.ctx, rec.messages)
	_, err := in.Reply(h.ctx, youdubot.Text("Times out"))
	assert.ErrorIs(t, err, youdubot.ErrDeliveryUnknown)
	assert.ErrorIs(t, err, context.DeadlineExceeded)
	_, err = h.client.Send(h.ctx, in.Message.Chat, youdubot.Text("Uses the current connection"))
	require.NoError(t, err)
	_, err = in.Reply(h.ctx, youdubot.Text("Succeeds"))
	require.NoError(t, err)
	assert.EqualValues(t, 1, connections.Load())
}

func TestReplyReconnectsBeforeReusingUnacknowledgedRequestID(t *testing.T) {
	t.Parallel()

	var connections atomic.Int32
	server := newFakeServer(t, func(s fakeSocket) {
		switch connections.Add(1) {
		case 1:
			if _, ok := s.accept(map[string]any{"token": "session"}); !ok || !s.message("callback-1", textMessage) {
				return
			}
			if reply, ok := s.read(); ok {
				assert.Equal(t, "callback-1", reply.Headers.ReqID)
				s.drain()
			}
		case 2:
			auth, ok := s.accept(map[string]any{"token": "new-session"})
			if !ok {
				return
			}
			assert.Equal(t, "reconnect", auth.Cmd)
			if reply, ok := s.read(); ok && s.ack(reply, 0, nil) {
				assert.Equal(t, "callback-1", reply.Headers.ReqID)
				assert.Equal(t, "new-session", reply.Headers.Token)
				s.drain()
			}
		default:
			t.Error("unexpected connection")
		}
	}, nil)
	rec := newRecorder()
	h := start(t, server, rec.handlers(), youdubot.WithAckTimeout(300*time.Millisecond))

	in := receive(t, h.ctx, rec.messages)
	_, err := in.Reply(h.ctx, youdubot.Text("ACK is lost"))
	require.ErrorIs(t, err, youdubot.ErrDeliveryUnknown)
	assert.EqualValues(t, 1, connections.Load())
	_, err = in.Reply(h.ctx, youdubot.Text("Succeeds"))
	require.NoError(t, err)
	assert.EqualValues(t, 2, connections.Load())
}

func TestTokenInvalidFallsBackToSubscribe(t *testing.T) {
	t.Parallel()

	var connections atomic.Int32
	server := newFakeServer(t, func(s fakeSocket) {
		switch connections.Add(1) {
		case 1:
			if _, ok := s.accept(map[string]any{"token": "old", "gid": "71"}); ok {
				// Disconnect right after reading the request, as if the server received it but the ACK was lost.
				f, ok := s.read()
				assert.True(t, ok && f.Headers.Token == "old")
			}
		case 2:
			if auth, ok := s.read(); ok {
				assert.Equal(t, "reconnect", auth.Cmd)
				s.ack(auth, youdubot.CodeTokenInvalid, nil)
			}
		case 3:
			auth, ok := s.accept(map[string]any{"token": "new"})
			if !ok {
				return
			}
			assert.Equal(t, "subscribe", auth.Cmd)
			if f, ok := s.read(); ok && s.ack(f, 0, nil) {
				assert.Equal(t, "new", f.Headers.Token)
			}
			s.drain()
		default:
			t.Error("unexpected connection")
		}
	}, nil)
	h := start(t, server, youdubot.Handlers{})

	chat := youdubot.SingleChat("42")
	_, err := h.client.Send(h.ctx, chat, youdubot.Text("First"))
	require.ErrorIs(t, err, youdubot.ErrDeliveryUnknown)
	_, err = h.client.Send(h.ctx, chat, youdubot.Text("Second"))
	require.NoError(t, err, "Send should wait for the reconnect")
	assert.EqualValues(t, 3, connections.Load())
	assert.Equal(t, "71", h.client.Status().BotGID)
}

func TestTokenInvalidDuringSessionForcesSubscribe(t *testing.T) {
	t.Parallel()

	var connections atomic.Int32
	reauthenticating := make(chan struct{})
	server := newFakeServer(t, func(s fakeSocket) {
		switch connections.Add(1) {
		case 1:
			if _, ok := s.accept(map[string]any{"token": "old"}); !ok {
				return
			}
			if f, ok := s.read(); ok && s.ack(f, youdubot.CodeTokenInvalid, nil) {
				s.drain()
			}
		case 2:
			auth, ok := s.read()
			if !ok || !assert.Equal(t, "subscribe", auth.Cmd) {
				return
			}
			close(reauthenticating)
			if !s.ack(auth, 0, map[string]any{"token": "new"}) {
				return
			}
			if f, ok := s.read(); ok && s.ack(f, 0, nil) {
				assert.Equal(t, "new", f.Headers.Token)
				s.drain()
			}
		default:
			t.Error("unexpected connection")
		}
	}, nil)
	h := start(t, server, youdubot.Handlers{})

	chat := youdubot.SingleChat("42")
	_, err := h.client.Send(h.ctx, chat, youdubot.Text("First"))
	var rejected *youdubot.ProtocolError
	require.ErrorAs(t, err, &rejected)
	assert.Equal(t, youdubot.CodeTokenInvalid, rejected.Code)
	assert.Equal(t, "send_msg", rejected.Command)
	receive(t, h.ctx, reauthenticating)
	_, err = h.client.Send(h.ctx, chat, youdubot.Text("Second"))
	require.NoError(t, err)
}

func TestAuthenticationRetriesInvalidACKs(t *testing.T) {
	t.Parallel()

	var connections atomic.Int32
	server := newFakeServer(t, func(s fakeSocket) {
		switch connections.Add(1) {
		case 1:
			_, _ = s.accept(map[string]any{"gid": "71"})
		case 2:
			_, _ = s.accept(map[string]any{"token": 42})
		case 3:
			_, _ = s.read() // Disconnect without an ACK.
		case 4:
			if _, ok := s.accept(map[string]any{"token": "session", "gid": "72"}); ok {
				s.drain()
			}
		default:
			t.Error("unexpected connection")
		}
	}, nil)
	client := newClient(t, server)
	failures := make(chan youdubot.Status, 3)
	youdubot.SetBackoff(client, func(int) time.Duration {
		select {
		case failures <- client.Status():
		default:
		}
		return 0
	})
	h := run(t, client, youdubot.Handlers{})

	for _, want := range []string{"subscribe ACK has no token", "decode subscribe ACK", "await subscribe ACK"} {
		status := receive(t, h.ctx, failures)
		assert.False(t, status.Ready)
		assert.Empty(t, status.BotGID)
		assert.ErrorContains(t, status.LastError, want)
	}
	require.NoError(t, client.WaitReady(h.ctx))
	assert.Equal(t, youdubot.Status{State: youdubot.StateReady, Ready: true, BotGID: "72"}, client.Status())
}

func TestUnregisteredCallbacksDoNotFillStartupQueue(t *testing.T) {
	t.Parallel()

	server := newFakeServer(t, func(s fakeSocket) {
		auth, ok := s.read()
		if !ok || !s.raw(`{"cmd":"event_callback","body":{"eventType":"sessionCreated","sessionId":"g"}}`) ||
			!s.message("kept", textMessage) || !s.ack(auth, 0, map[string]any{"token": "session"}) {
			return
		}
		s.drain()
	}, nil)
	rec := newRecorder()
	h := start(t, server, youdubot.Handlers{Message: rec.handlers().Message}, youdubot.WithQueueSize(1))
	require.NoError(t, h.client.WaitReady(h.ctx))
	require.Zero(t, h.client.Status().Dropped)
	assert.Equal(t, "hello", receive(t, h.ctx, rec.messages).Message.Text)
}

func TestAuthenticationBuffersCallbacksUpToQueueLimit(t *testing.T) {
	t.Parallel()

	server := newFakeServer(t, func(s fakeSocket) {
		auth, ok := s.read()
		if !ok || !s.message("kept", textMessage) || !s.message("dropped", textMessage) {
			return
		}
		if !s.ack(auth, 0, map[string]any{"token": "session", "gid": "71"}) {
			return
		}
		if reply, ok := s.read(); ok {
			assert.Equal(t, "kept", reply.Headers.ReqID)
			if s.ack(reply, 0, nil) {
				s.drain()
			}
		}
	}, nil)
	rec := newRecorder()
	h := start(t, server, rec.handlers(), youdubot.WithQueueSize(1))

	in := receive(t, h.ctx, rec.messages)
	assert.True(t, in.Message.Mentioned)
	assert.EqualValues(t, 1, h.client.Status().Dropped)
	_, err := in.Reply(h.ctx, youdubot.Text("Got it"))
	require.NoError(t, err)
}

func TestAuthRejectionStopsRun(t *testing.T) {
	t.Parallel()

	server := newFakeServer(t, func(s fakeSocket) {
		if auth, ok := s.read(); ok {
			s.ack(auth, youdubot.CodeAuthFailed, nil)
		}
	}, nil)
	h := start(t, server, youdubot.Handlers{})

	runErr := receive(t, h.ctx, h.result)
	rejected, ok := errors.AsType[*youdubot.ProtocolError](runErr)
	require.True(t, ok, "got %v", runErr)
	assert.Equal(t, youdubot.CodeAuthFailed, rejected.Code)

	err := h.client.WaitReady(h.ctx)
	assert.ErrorIs(t, err, youdubot.ErrClosed)
	assert.ErrorAs(t, err, &rejected)
	result, err := h.client.Send(h.ctx, youdubot.SingleChat("1"), youdubot.Text("x"))
	assert.ErrorIs(t, err, youdubot.ErrClosed)
	assert.Zero(t, result)
	assert.ErrorIs(t, h.client.Run(h.ctx, youdubot.Handlers{}), youdubot.ErrAlreadyStarted)
}

func TestMalformedFramesAreSkipped(t *testing.T) {
	t.Parallel()

	var connections atomic.Int32
	server := newFakeServer(t, func(s fakeSocket) {
		connections.Add(1)
		if _, ok := s.accept(map[string]any{"token": "session"}); !ok {
			return
		}
		if s.raw(`not json`) && s.raw(`{"cmd":"unknown"}`) && s.message("bad", `"not an object"`) &&
			s.raw(`{"cmd":"event_callback","body":{"eventType":"sessionCreated","sessionId":"{group}"}}`) &&
			s.message("good", textMessage) {
			s.drain()
		}
	}, nil)
	rec := newRecorder()
	h := start(t, server, youdubot.Handlers{Message: rec.handlers().Message})

	in := receive(t, h.ctx, rec.messages)
	assert.Equal(t, "hello", in.Message.Text)
	assert.EqualValues(t, 1, connections.Load())
}

func TestFullQueueDropsWithoutBlockingACKs(t *testing.T) {
	t.Parallel()

	server := newFakeServer(t, func(s fakeSocket) {
		if _, ok := s.accept(map[string]any{"token": "session"}); !ok {
			return
		}
		if !s.message("kept", textMessage) || !s.message("dropped", textMessage) ||
			!s.raw(`{"cmd":"event_callback","body":{"eventType":"sessionCreated","sessionId":"{group}"}}`) {
			return
		}
		if f, ok := s.read(); ok && s.ack(f, 0, nil) {
			s.drain()
		}
	}, nil)
	release := make(chan struct{})
	handled := make(chan string, 2)
	handleMessage := func(ctx context.Context, in *youdubot.Incoming) {
		select {
		case <-release:
		case <-ctx.Done():
		}
		handled <- in.Message.Text
	}
	h := start(t, server, youdubot.Handlers{
		Message: handleMessage,
		Event:   func(context.Context, *youdubot.Event) { t.Error("received event after queue overflow") },
	}, youdubot.WithQueueSize(1))

	_, err := h.client.Send(h.ctx, youdubot.SingleChat("42"), youdubot.Text("ACKs are not blocked by the backlog"))
	require.NoError(t, err)
	assert.EqualValues(t, 2, h.client.Status().Dropped)
	close(release)
	assert.Equal(t, "hello", receive(t, h.ctx, handled))
}

func TestHandlersOrderMessagesAndEvents(t *testing.T) {
	t.Parallel()

	server := newFakeServer(t, func(s fakeSocket) {
		auth, ok := s.read()
		if !ok || !s.message("before", textMessage) ||
			!s.raw(`{"cmd":"event_callback","body":{"eventType":"sessionUpdated",
				"sessionId":"{group}","data":{"type":"group","title":"renamed"}}}`) ||
			!s.ack(auth, 0, map[string]any{"token": "session"}) ||
			!s.message("after", `{"chatId":"{group}","chatType":"group","msgType":"text","text":{"content":"after"}}`) {
			return
		}
		s.drain()
	}, nil)
	order := make(chan string, 3)
	h := start(t, server, youdubot.Handlers{
		Message: func(_ context.Context, in *youdubot.Incoming) { order <- in.Message.Text },
		Event:   func(_ context.Context, e *youdubot.Event) { order <- e.Title },
	})
	for _, want := range []string{"hello", "renamed", "after"} {
		assert.Equal(t, want, receive(t, h.ctx, order))
	}
}

func TestEventOnlyHandler(t *testing.T) {
	t.Parallel()

	server := newFakeServer(t, func(s fakeSocket) {
		if _, ok := s.accept(map[string]any{"token": "session"}); !ok {
			return
		}
		if !s.raw(`{"cmd":"event_callback","headers":{"reqId":"bad"},"body":"not an object"}`) {
			return
		}
		if s.raw(`{"cmd":"event_callback","headers":{"reqId":"e-1"},"body":{"eventType":"sessionCreated",
			"sessionId":"{group}","data":{"type":"group","title":"Project Team"}}}`) {
			s.drain()
		}
	}, nil)
	rec := newRecorder()
	h := start(t, server, youdubot.Handlers{Event: rec.handlers().Event})

	e := receive(t, h.ctx, rec.events)
	assert.Equal(t, youdubot.EventSessionCreate, e.Type)
	assert.Equal(t, youdubot.GroupChat("{group}"), e.Chat)
	assert.Equal(t, "Project Team", e.Title)
}

func TestUploadSendAndDownload(t *testing.T) {
	t.Parallel()

	content := []byte("\x89PNG fake image")
	server := newFakeServer(t, func(s fakeSocket) {
		if _, ok := s.accept(map[string]any{"token": "session"}); !ok {
			return
		}
		if f, ok := s.read(); ok && s.ack(f, 0, nil) {
			assert.Equal(t, map[string]any{
				"chatId": "42", "chatType": "single", "msgType": "image",
				"image": map[string]any{
					"mediaId": "img-1", "name": "chart.png", "size": float64(len(content)), "contentType": "image/png",
				},
			}, f.Body)
		}
		s.drain()
	}, func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "session", r.Header.Get("X-Token"))
		assert.Equal(t, "image", r.URL.Query().Get("kind"))
		switch r.URL.Path {
		case "/cgi/bot/file/upload":
			assert.Positive(t, r.ContentLength)
			file, header, err := r.FormFile("file")
			if !assert.NoError(t, err) {
				return
			}
			defer func() { assert.NoError(t, file.Close()) }()
			data, _ := io.ReadAll(file)
			assert.Equal(t, content, data)
			assert.Equal(t, "chart.png", header.Filename)
			assert.Equal(t, "image/png", header.Header.Get("Content-Type"))
			_, _ = io.WriteString(w, `{"data":{"mediaId":"img-1"}}`)
		case "/cgi/bot/file/download":
			if r.URL.Query().Get("mediaId") != "img-1" {
				http.Error(w, "no such media", http.StatusNotFound)
				return
			}
			w.Header().Set("Content-Length", strconv.Itoa(len(content)))
			_, _ = w.Write(content)
		}
	})
	h := start(t, server, youdubot.Handlers{})

	media, err := h.client.Upload(h.ctx, youdubot.MediaImage, "chart.png", bytes.NewReader(content))
	require.NoError(t, err)
	assert.Equal(t, youdubot.Media{
		Kind: youdubot.MediaImage, ID: "img-1", Name: "chart.png", Size: int64(len(content)), ContentType: "image/png",
	}, media)
	_, err = h.client.Send(h.ctx, youdubot.SingleChat("42"), media)
	require.NoError(t, err)

	body, err := h.client.Download(h.ctx, media)
	require.NoError(t, err)
	data, err := io.ReadAll(body)
	require.NoError(t, body.Close())
	require.NoError(t, err)
	assert.Equal(t, content, data)

	_, err = h.client.Download(h.ctx, youdubot.Media{Kind: youdubot.MediaImage, ID: "missing"})
	assert.ErrorContains(t, err, "404")
}

type uploadReaderFunc func([]byte) (int, error)

func (f uploadReaderFunc) Read(p []byte) (int, error) { return f(p) }

func TestUploadChecksCancellationBeforeAndBetweenReads(t *testing.T) {
	t.Parallel()

	server := newFakeServer(t, func(s fakeSocket) {
		if _, ok := s.accept(map[string]any{"token": "session"}); ok {
			s.drain()
		}
	}, nil)
	h := start(t, server, youdubot.Handlers{})
	require.NoError(t, h.client.WaitReady(h.ctx))

	t.Run("before reading", func(t *testing.T) {
		ctx, cancel := context.WithCancel(h.ctx)
		cancel()
		reader := uploadReaderFunc(func([]byte) (int, error) {
			t.Error("read from a canceled upload")
			return 0, io.EOF
		})
		_, err := h.client.Upload(ctx, youdubot.MediaFile, "file.txt", reader)
		require.ErrorIs(t, err, context.Canceled)
	})

	t.Run("while buffering", func(t *testing.T) {
		ctx, cancel := context.WithCancel(h.ctx)
		defer cancel()
		var reads int
		reader := uploadReaderFunc(func(p []byte) (int, error) {
			reads++
			if reads == 1 {
				cancel()
				return copy(p, "file content"), nil
			}
			return 0, io.EOF
		})
		_, err := h.client.Upload(ctx, youdubot.MediaFile, "file.txt", reader)
		require.ErrorIs(t, err, context.Canceled)
		assert.Equal(t, 1, reads)
	})
}

func TestUploadWaitsForAuthenticationBeforeReading(t *testing.T) {
	t.Parallel()

	server := newFakeServer(t, func(s fakeSocket) {
		if auth, ok := s.read(); ok {
			s.ack(auth, youdubot.CodeAuthFailed, nil)
		}
	}, nil)
	h := start(t, server, youdubot.Handlers{})
	reader := uploadReaderFunc(func([]byte) (int, error) {
		t.Error("read from an upload before authentication")
		return 0, io.EOF
	})
	_, err := h.client.Upload(h.ctx, youdubot.MediaFile, "file.txt", reader)
	require.ErrorIs(t, err, youdubot.ErrClosed)
}

func TestShortSessionsKeepBackingOff(t *testing.T) {
	t.Parallel()

	server := newFakeServer(t, func(s fakeSocket) {
		s.accept(map[string]any{"token": "session"})
	}, nil)
	client := newClient(t, server)
	attempts := make(chan int, 8)
	youdubot.SetBackoff(client, func(attempt int) time.Duration {
		attempts <- attempt
		return time.Millisecond
	})
	h := run(t, client, youdubot.Handlers{})

	for want := range 3 {
		assert.Equal(t, want, receive(t, h.ctx, attempts), "a connection that drops right after authentication must not reset the backoff")
	}
}
