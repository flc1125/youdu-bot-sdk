package youdubot_test

import (
	"bytes"
	"context"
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

func TestRunRejectsNilHandlersBeforeStarting(t *testing.T) {
	t.Parallel()

	client, err := youdubot.New("localhost", "test-bot", "secret")
	require.NoError(t, err)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	for _, h := range []youdubot.Handler{nil, youdubot.HandlerFunc(nil), (*recorder)(nil)} {
		assert.ErrorContains(t, client.Run(ctx, h), "Handler", "%T", h)
		assert.Equal(t, youdubot.StateIdle, client.Status().State)
	}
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
	h := start(t, server, rec, youdubot.WithHeartbeat(10*time.Millisecond, time.Second))

	m := receive(t, h.ctx, rec.messages)
	assert.Equal(t, youdubot.GroupChat("{group}"), m.Chat)
	assert.Equal(t, "hello", m.Text)
	assert.True(t, m.Mentioned)
	status := h.client.Status()
	assert.True(t, status.Ready)
	assert.Equal(t, "71", status.BotGID)

	require.ErrorContains(t, h.client.Send(h.ctx, m.Chat, nil), "content is nil")
	require.ErrorContains(t, h.client.Reply(h.ctx, m, youdubot.Text(" ")), "text is empty")
	canceled, cancel := context.WithCancel(h.ctx)
	cancel()
	require.ErrorIs(t, h.client.Send(canceled, m.Chat, youdubot.Text("Canceled send")), context.Canceled)

	require.NoError(t, h.client.Reply(h.ctx, m, youdubot.Text("Got it")))
	require.NoError(t, h.client.Send(h.ctx, m.Chat, youdubot.Text("Notification")))
	err := h.client.Send(h.ctx, m.Chat, youdubot.Text("Rejected"))
	rejected, ok := errors.AsType[*youdubot.ProtocolError](err)
	require.True(t, ok, "got %v", err)
	assert.Equal(t, 403, rejected.Code)
	assert.NotErrorIs(t, err, youdubot.ErrDeliveryUnknown)
	receive(t, h.ctx, server.pings)

	assert.Error(t, h.client.Send(h.ctx, youdubot.Chat{ID: "{group}"}, youdubot.Text("Missing type")))
	assert.ErrorIs(t, h.client.Reply(h.ctx, &youdubot.Message{}, youdubot.Text("x")), youdubot.ErrNotReplyable)
}

func TestRepliesRequireReceivingClient(t *testing.T) {
	t.Parallel()

	// Both clients use the same credentials and receive identical callbacks.
	// The first write on each connection must be a reply to its own callback.
	server := newFakeServer(t, func(s fakeSocket) {
		if _, ok := s.accept(map[string]any{"token": "session"}); !ok || !s.message("cb", textMessage) {
			return
		}
		if reply, ok := s.read(); ok && s.ack(reply, 0, nil) {
			assert.Equal(t, "respond_msg", reply.Cmd)
			assert.Equal(t, "cb", reply.Headers.ReqID)
			assert.Equal(t, map[string]any{"content": "own"}, reply.Body["text"])
			s.drain()
		}
	}, nil)
	a, b := newRecorder(), newRecorder()
	first := start(t, server, a)
	second := start(t, server, b)
	m := receive(t, first.ctx, a.messages)
	own := receive(t, second.ctx, b.messages)

	const content = youdubot.Text("foreign")
	require.ErrorIs(t, second.client.Reply(second.ctx, m, content), youdubot.ErrNotReplyable)
	result, err := second.client.ReplyWithResult(second.ctx, m, content)
	require.ErrorIs(t, err, youdubot.ErrNotReplyable)
	assert.Zero(t, result)
	result, err = second.client.ReplyWithFallback(second.ctx, m, content)
	require.ErrorIs(t, err, youdubot.ErrNotReplyable)
	assert.Zero(t, result)
	progress, err := second.client.ReplyTextParts(second.ctx, m, "foreign", 3)
	require.ErrorIs(t, err, youdubot.ErrNotReplyable)
	assert.Zero(t, progress)

	require.NoError(t, first.client.Reply(first.ctx, m, youdubot.Text("own")))
	require.NoError(t, second.client.Reply(second.ctx, own, youdubot.Text("own")))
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
	h := start(t, server, rec)

	m := receive(t, h.ctx, rec.messages)
	receive(t, h.ctx, reconnected)
	require.NoError(t, h.client.Reply(h.ctx, m, youdubot.Text("Late reply")))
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
	h := start(t, server, rec)

	m := receive(t, h.ctx, rec.messages)
	var wg sync.WaitGroup
	for _, text := range []youdubot.Text{"one", "two"} {
		wg.Go(func() { assert.NoError(t, h.client.Reply(h.ctx, m, text)) })
	}
	wg.Wait()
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
	h := start(t, server, rec)

	m := receive(t, h.ctx, rec.messages)
	firstResult := make(chan error, 1)
	go func() { firstResult <- h.client.Reply(h.ctx, m, youdubot.Text("First reply")) }()
	receive(t, h.ctx, firstReceived)
	canceled, cancel := context.WithCancel(h.ctx)
	cancel()
	require.ErrorIs(t, h.client.Reply(canceled, m, youdubot.Text("Canceled reply")), context.Canceled)

	releaseACK()
	require.NoError(t, receive(t, h.ctx, firstResult))
	require.NoError(t, h.client.Send(h.ctx, m.Chat, youdubot.Text("Following send")))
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
	h := start(t, server, rec, youdubot.WithAckTimeout(200*time.Millisecond))

	m := receive(t, h.ctx, rec.messages)
	err := h.client.Reply(h.ctx, m, youdubot.Text("Times out"))
	assert.ErrorIs(t, err, youdubot.ErrDeliveryUnknown)
	assert.ErrorIs(t, err, context.DeadlineExceeded)
	require.NoError(t, h.client.Send(h.ctx, m.Chat, youdubot.Text("Uses the current connection")))
	require.NoError(t, h.client.Reply(h.ctx, m, youdubot.Text("Succeeds")))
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
	h := start(t, server, rec, youdubot.WithAckTimeout(300*time.Millisecond))

	m := receive(t, h.ctx, rec.messages)
	require.ErrorIs(t, h.client.Reply(h.ctx, m, youdubot.Text("ACK is lost")), youdubot.ErrDeliveryUnknown)
	assert.EqualValues(t, 1, connections.Load())
	require.NoError(t, h.client.Reply(h.ctx, m, youdubot.Text("Succeeds")))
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
	h := start(t, server, newRecorder())

	chat := youdubot.SingleChat("42")
	require.ErrorIs(t, h.client.Send(h.ctx, chat, youdubot.Text("First")), youdubot.ErrDeliveryUnknown)
	require.NoError(t, h.client.Send(h.ctx, chat, youdubot.Text("Second")), "Send should wait for the reconnect")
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
	h := start(t, server, newRecorder())

	chat := youdubot.SingleChat("42")
	err := h.client.Send(h.ctx, chat, youdubot.Text("First"))
	var rejected *youdubot.ProtocolError
	require.ErrorAs(t, err, &rejected)
	assert.Equal(t, youdubot.CodeTokenInvalid, rejected.Code)
	assert.Equal(t, "send_msg", rejected.Command)
	receive(t, h.ctx, reauthenticating)
	require.NoError(t, h.client.Send(h.ctx, chat, youdubot.Text("Second")))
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
	h := run(t, client, newRecorder())

	for _, want := range []string{"subscribe ACK has no token", "decode subscribe ACK", "await subscribe ACK"} {
		status := receive(t, h.ctx, failures)
		assert.False(t, status.Ready)
		assert.Empty(t, status.BotGID)
		assert.ErrorContains(t, status.LastError, want)
	}
	require.NoError(t, client.WaitReady(h.ctx))
	assert.Equal(t, youdubot.Status{State: youdubot.StateReady, Ready: true, BotGID: "72"}, client.Status())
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
	h := start(t, server, rec, youdubot.WithQueueSize(1))

	m := receive(t, h.ctx, rec.messages)
	assert.True(t, m.Mentioned)
	assert.EqualValues(t, 1, h.client.Status().Dropped)
	require.NoError(t, h.client.Reply(h.ctx, m, youdubot.Text("Got it")))
}

func TestAuthRejectionStopsRun(t *testing.T) {
	t.Parallel()

	server := newFakeServer(t, func(s fakeSocket) {
		if auth, ok := s.read(); ok {
			s.ack(auth, youdubot.CodeAuthFailed, nil)
		}
	}, nil)
	h := start(t, server, newRecorder())

	runErr := receive(t, h.ctx, h.result)
	rejected, ok := errors.AsType[*youdubot.ProtocolError](runErr)
	require.True(t, ok, "got %v", runErr)
	assert.Equal(t, youdubot.CodeAuthFailed, rejected.Code)

	err := h.client.WaitReady(h.ctx)
	assert.ErrorIs(t, err, youdubot.ErrClosed)
	assert.ErrorAs(t, err, &rejected)
	assert.ErrorIs(t, h.client.Send(h.ctx, youdubot.SingleChat("1"), youdubot.Text("x")), youdubot.ErrClosed)
	assert.ErrorIs(t, h.client.Run(h.ctx, newRecorder()), youdubot.ErrAlreadyStarted)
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
	h := start(t, server, youdubot.HandlerFunc(rec.HandleMessage))

	m := receive(t, h.ctx, rec.messages)
	assert.Equal(t, "hello", m.Text)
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
	handleMessage := youdubot.HandlerFunc(func(ctx context.Context, m *youdubot.Message) {
		select {
		case <-release:
		case <-ctx.Done():
		}
		handled <- m.Text
	})
	h := start(t, server, messageAndEventHandler{
		Handler: handleMessage,
		onEvent: func(context.Context, *youdubot.Event) { t.Error("received event after queue overflow") },
	}, youdubot.WithQueueSize(1))

	require.NoError(t, h.client.Send(h.ctx, youdubot.SingleChat("42"), youdubot.Text("ACKs are not blocked by the backlog")))
	assert.EqualValues(t, 2, h.client.Status().Dropped)
	close(release)
	assert.Equal(t, "hello", receive(t, h.ctx, handled))
}

type messageAndEventHandler struct {
	youdubot.Handler
	onEvent func(context.Context, *youdubot.Event)
}

func (h messageAndEventHandler) HandleEvent(ctx context.Context, event *youdubot.Event) {
	h.onEvent(ctx, event)
}

func TestEventsReachEventHandler(t *testing.T) {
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
	h := start(t, server, rec)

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
	h := start(t, server, newRecorder())

	media, err := h.client.Upload(h.ctx, youdubot.MediaImage, "chart.png", bytes.NewReader(content))
	require.NoError(t, err)
	assert.Equal(t, youdubot.Media{
		Kind: youdubot.MediaImage, ID: "img-1", Name: "chart.png", Size: int64(len(content)), ContentType: "image/png",
	}, media)
	require.NoError(t, h.client.Send(h.ctx, youdubot.SingleChat("42"), media))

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
	h := start(t, server, newRecorder())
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
	h := start(t, server, newRecorder())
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
	h := run(t, client, newRecorder())

	for want := range 3 {
		assert.Equal(t, want, receive(t, h.ctx, attempts), "a connection that drops right after authentication must not reset the backoff")
	}
}
