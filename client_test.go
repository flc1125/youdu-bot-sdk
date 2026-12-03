package youdubot_test

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/flc1125/youdu-bot-sdk"

	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestTextRoundTrip(t *testing.T) {
	t.Parallel()

	ping := make(chan struct{}, 1)
	server := mockServer(t, &websocket.AcceptOptions{
		OnPingReceived: func(context.Context, []byte) bool {
			select {
			case ping <- struct{}{}:
			default:
			}
			return true
		},
	}, func(s mockSocket) {
		auth, ok := s.read()
		if !ok {
			return
		}
		assert.Equal(t, "subscribe", auth.Command)
		assert.Equal(t, map[string]any{"botId": "test-bot", "secret": "secret"}, auth.Body)
		if !s.message("callback-1") ||
			!s.ack(auth, 0, map[string]any{"token": "session", "gid": 71}) {
			return
		}
		requests := make(map[string]clientFrame, 2)
		for range 2 {
			f, ok := s.read()
			if !ok {
				return
			}
			assert.Equal(t, "session", f.Headers.Token)
			requests[f.Command] = f
		}
		reply, send := requests["respond_msg"], requests["send_msg"]
		assert.Equal(t, "callback-1", reply.Headers.RequestID)
		assert.Equal(t, map[string]any{"msgType": "text", "text": map[string]any{"content": "收到"}}, reply.Body)
		assert.True(t, strings.HasPrefix(send.Headers.RequestID, "send_msg_"))
		assert.Equal(t, map[string]any{
			"chatId": "{group}", "chatType": "group",
			"msgType": "text", "text": map[string]any{"content": "主动通知"},
		}, send.Body)
		if s.ack(send, 0, nil) {
			s.ack(reply, 0, nil)
		}
		if f, ok := s.read(); ok {
			s.ack(f, 403, nil)
		}
		s.drain()
	})
	client, ctx, _ := runClient(t, server, func(cfg *youdubot.Config) {
		cfg.HeartbeatInterval = 10 * time.Millisecond
	})
	gid, err := client.WaitReady(ctx)
	require.NoError(t, err)
	require.Equal(t, "71", gid)

	message := nextMessage(t, ctx, client)
	assert.Equal(t, "m-1", message.ID)
	assert.Equal(t, youdubot.Chat{ID: "{group}", Type: youdubot.ChatGroup}, message.Chat)
	assert.Equal(t, youdubot.Sender{UserID: "9007199254740993", Account: "demo", Name: "测试用户"}, message.Sender)
	assert.Equal(t, "你好", message.Text)
	assert.True(t, message.Mentioned)

	replyResult := make(chan error, 1)
	go func() {
		replyResult <- client.ReplyText(ctx, message, "收到")
	}()
	require.NoError(t, client.SendText(ctx, message.Chat, "主动通知"))
	require.NoError(t, <-replyResult)
	err = client.SendText(ctx, message.Chat, "测试拒绝")
	var rejected *youdubot.ProtocolError
	require.ErrorAs(t, err, &rejected)
	assert.Equal(t, 403, rejected.Code)
	assert.NotErrorIs(t, err, youdubot.ErrDeliveryUnknown)
	select {
	case <-ping:
	case <-ctx.Done():
		require.NoError(t, ctx.Err())
	}
}

func TestReconnectRefreshesTokenWithoutResending(t *testing.T) {
	t.Parallel()

	var connects atomic.Int32
	server := mockServer(t, nil, func(s mockSocket) {
		auth, ok := s.read()
		if !ok {
			return
		}
		switch connects.Add(1) {
		case 1:
			assert.Equal(t, "subscribe", auth.Command)
			if s.ack(auth, 0, map[string]any{"token": "old", "gid": "71"}) {
				f, ok := s.read()
				if ok {
					assert.Equal(t, "old", f.Headers.Token)
				}
			}
			// 关闭连接，模拟服务端收到了消息但 ACK 丢失。
		case 2:
			assert.Equal(t, "reconnect", auth.Command)
			assert.Equal(t, map[string]any{"token": "old"}, auth.Body)
			s.ack(auth, 1102, nil)
		case 3:
			assert.Equal(t, "subscribe", auth.Command)
			if s.ack(auth, 0, map[string]any{"token": "new"}) {
				f, ok := s.read()
				if ok {
					assert.Equal(t, "new", f.Headers.Token)
					assert.Equal(t, map[string]any{"content": "第二条"}, f.Body["text"])
					s.ack(f, 0, nil)
				}
				s.drain()
			}
		default:
			t.Error("unexpected additional connection")
		}
	})
	client, ctx, _ := runClient(t, server, nil)
	chat := youdubot.Chat{ID: "42", Type: youdubot.ChatSingle}
	_, err := client.WaitReady(ctx)
	require.NoError(t, err)
	require.ErrorIs(t, client.SendText(ctx, chat, "第一条"), youdubot.ErrDeliveryUnknown)

	gid, err := client.WaitReady(ctx)
	require.NoError(t, err)
	assert.Equal(t, "71", gid)
	require.NoError(t, client.SendText(ctx, chat, "第二条"))
	assert.EqualValues(t, 3, connects.Load())
}

func TestCanceledReplyIsolatesReusedRequestID(t *testing.T) {
	t.Parallel()

	var connects atomic.Int32
	firstReply := make(chan struct{})
	server := mockServer(t, nil, func(s mockSocket) {
		auth, ok := s.read()
		if !ok || !s.ack(auth, 0, map[string]any{"token": "session"}) || !s.message("same-req-id") {
			return
		}
		attempt := connects.Add(1)
		reply, ok := s.read()
		if !ok {
			return
		}
		assert.Equal(t, "same-req-id", reply.Headers.RequestID)
		if attempt == 1 {
			close(firstReply)
		} else {
			assert.Equal(t, map[string]any{"content": "新一轮回复"}, reply.Body["text"])
			s.ack(reply, 0, nil)
		}
		s.drain()
	})
	client, ctx, _ := runClient(t, server, nil)
	old := nextMessage(t, ctx, client)
	replyCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	replyResult := make(chan error, 1)
	go func() {
		replyResult <- client.ReplyText(replyCtx, old, "旧回复")
	}()
	select {
	case <-firstReply:
	case <-ctx.Done():
		require.NoError(t, ctx.Err())
	}
	assert.ErrorIs(t, client.ReplyText(ctx, old, "并发回复"), youdubot.ErrReplyInFlight)
	cancel()
	err := <-replyResult
	assert.ErrorIs(t, err, youdubot.ErrDeliveryUnknown)
	assert.ErrorIs(t, err, context.Canceled)

	fresh := nextMessage(t, ctx, client)
	require.ErrorIs(t, client.ReplyText(ctx, old, "旧会话"), youdubot.ErrReplyExpired)
	require.NoError(t, client.ReplyText(ctx, fresh, "新一轮回复"))
}

func TestAuthRejectionStopsRun(t *testing.T) {
	t.Parallel()

	server := mockServer(t, nil, func(s mockSocket) {
		auth, ok := s.read()
		if ok {
			s.ack(auth, 1101, nil)
		}
	})
	client, ctx, result := runClient(t, server, nil)
	_, readyErr := client.WaitReady(ctx)
	for _, err := range []error{readyErr, <-result} {
		var rejected *youdubot.ProtocolError
		require.ErrorAs(t, err, &rejected)
		assert.Equal(t, 1101, rejected.Code)
	}
	_, open := <-client.Messages()
	require.False(t, open)
	require.ErrorIs(t, client.Run(ctx), youdubot.ErrAlreadyRun)
}

type clientFrame struct {
	Command string `json:"cmd"`
	Headers struct {
		RequestID string `json:"reqId"`
		Token     string `json:"token"`
	} `json:"headers"`
	Body map[string]any `json:"body"`
}

type mockSocket struct {
	t    *testing.T
	ctx  context.Context
	conn *websocket.Conn
}

func mockServer(t *testing.T, opts *websocket.AcceptOptions, handle func(mockSocket)) *httptest.Server {
	t.Helper()
	var handlers sync.WaitGroup
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		handlers.Add(1)
		defer handlers.Done()
		if !assert.Equal(t, "/cgi/bot/wss", r.URL.Path) {
			http.NotFound(w, r)
			return
		}
		conn, err := websocket.Accept(w, r, opts)
		if !assert.NoError(t, err) {
			return
		}
		defer func() {
			if err := conn.CloseNow(); !errors.Is(err, net.ErrClosed) {
				assert.NoError(t, err)
			}
		}()
		ctx, cancel := context.WithTimeout(r.Context(), 8*time.Second)
		defer cancel()
		handle(mockSocket{t: t, ctx: ctx, conn: conn})
	}))
	t.Cleanup(func() {
		server.Close()
		handlers.Wait()
	})
	return server
}

func (s mockSocket) read() (clientFrame, bool) {
	s.t.Helper()
	var f clientFrame
	err := wsjson.Read(s.ctx, s.conn, &f)
	return f, assert.NoError(s.t, err) && assert.NotEmpty(s.t, f.Headers.RequestID)
}

func (s mockSocket) ack(f clientFrame, code int, body any) bool {
	s.t.Helper()
	return assert.NoError(s.t, wsjson.Write(s.ctx, s.conn, map[string]any{
		"headers": map[string]string{"reqId": f.Headers.RequestID}, "errCode": code, "body": body,
	}))
}

func (s mockSocket) message(reqID string) bool {
	s.t.Helper()
	return assert.NoError(s.t, s.conn.Write(s.ctx, websocket.MessageText, []byte(`{
		"cmd":"msg_callback","headers":{"reqId":"`+reqID+`"},
		"body":{"msgId":"m-1","chatType":"group","chatId":"{group}",
		"from":{"userId":9007199254740993,"account":"demo","name":"测试用户"},
		"msgType":"text","text":{"content":"你好"},"raw":{"decoded":{"atUser":["71"]}}}
	}`)))
}

func (s mockSocket) drain() {
	<-s.conn.CloseRead(s.ctx).Done()
}

func runClient(t *testing.T, server *httptest.Server, tune func(*youdubot.Config)) (*youdubot.Client, context.Context, <-chan error) {
	t.Helper()
	roots := x509.NewCertPool()
	roots.AddCert(server.Certificate())
	cfg := youdubot.Config{
		Host: strings.TrimPrefix(server.URL, "https://"), BotID: "test-bot", Secret: "secret",
		TLSConfig: &tls.Config{RootCAs: roots},
	}
	if tune != nil {
		tune(&cfg)
	}
	client, err := youdubot.NewClient(cfg)
	require.NoError(t, err)
	ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
	result := make(chan error, 1)
	done := make(chan struct{})
	go func() {
		defer close(done)
		result <- client.Run(ctx)
	}()
	t.Cleanup(func() {
		cancel()
		<-done
	})
	return client, ctx, result
}

func nextMessage(t *testing.T, ctx context.Context, client *youdubot.Client) youdubot.Message {
	t.Helper()
	select {
	case m, open := <-client.Messages():
		require.True(t, open)
		return m
	case <-ctx.Done():
		t.Fatal(ctx.Err())
		return youdubot.Message{}
	}
}
