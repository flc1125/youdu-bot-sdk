package main

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"io"
	"log"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	youdubot "github.com/flc1125/youdu-bot-sdk"
	"github.com/flc1125/youdu-bot-sdk/internal/wire"
)

func TestRunReportsMissingCredentials(t *testing.T) {
	t.Setenv("YOUDU_HOST", "https://localhost")
	t.Setenv("YOUDU_BOT_ID", "")
	t.Setenv("YOUDU_BOT_SECRET", "fixture-secret")

	err := run(t.Context(), slog.New(slog.DiscardHandler))
	require.ErrorContains(t, err, "bot ID and secret are required")
}

func TestServeReportsStartupConnectionError(t *testing.T) {
	t.Parallel()

	server := httptest.NewUnstartedServer(http.NotFoundHandler())
	server.Config.ErrorLog = log.New(io.Discard, "", 0)
	server.StartTLS()
	t.Cleanup(server.Close)
	client, err := youdubot.New(server.URL, "fixture-bot", "fixture-secret", youdubot.WithStartupTimeout(2*time.Second))
	require.NoError(t, err)

	err = serve(t.Context(), client)
	require.ErrorIs(t, err, context.DeadlineExceeded)
	var authorityError x509.UnknownAuthorityError
	require.ErrorAs(t, err, &authorityError)
	require.ErrorIs(t, client.WaitReady(t.Context()), youdubot.ErrClosed)
}

func TestServeReportsAuthRejection(t *testing.T) {
	t.Parallel()

	client := newEchoClient(t, func(ctx context.Context, ws *websocket.Conn) {
		var auth wire.Request
		if assert.NoError(t, wsjson.Read(ctx, ws, &auth)) {
			assert.NoError(t, wsjson.Write(ctx, ws, echoACK(auth, youdubot.CodeAuthFailed, nil)))
		}
	})

	err := serve(t.Context(), client)
	require.ErrorContains(t, err, "waiting for Youdu authentication")
	var protocol *youdubot.ProtocolError
	require.ErrorAs(t, err, &protocol)
	assert.Equal(t, youdubot.CodeAuthFailed, protocol.Code)
}

func TestServeEchoesDirectAndMentionedMessages(t *testing.T) {
	// The example logs through slog.Default, so this test runs serially.
	logs := make(chan slog.Record, 4)
	previous := slog.Default()
	slog.SetDefault(slog.New(echoLogHandler{slog.DiscardHandler, logs}))
	t.Cleanup(func() { slog.SetDefault(previous) })

	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	ready := make(chan struct{})
	client := newEchoClient(t, func(socketCtx context.Context, ws *websocket.Conn) {
		var auth wire.Request
		if !assert.NoError(t, wsjson.Read(socketCtx, ws, &auth)) ||
			!assert.Equal(t, wire.CmdSubscribe, auth.Cmd) ||
			!assert.NoError(t, wsjson.Write(socketCtx, ws, echoACK(auth, 0, json.RawMessage(`{"token":"session","gid":"71"}`)))) {
			return
		}
		select {
		case <-ready:
		case <-ctx.Done():
			return
		}

		for _, message := range []struct {
			id, body, reply string
			code            int
		}{
			{id: "ignored", body: `{"chatType":"group","chatId":"g","text":{"content":"skip"}}`},
			{id: "revoked", body: `{"chatType":"group","chatId":"g","msgType":"revoke","raw":{"decoded":{"atUser":[71]}}}`},
			{id: "mentioned", body: `{"chatType":"group","chatId":"g","text":{"content":"hello"},"raw":{"decoded":{"atUser":["71"]}}}`, reply: "Got it: hello"},
			{id: "direct-revoke", body: `{"chatType":"single","chatId":"u","from":{"userId":"u"},"text":{"content":"skip"},"raw":{"decoded":{"msgType":31}}}`},
			{id: "missing-chat", body: `{"from":{"userId":"u"},"text":{"content":"skip"}}`},
			{id: "unmatched", body: `{"chatType":"single","chatId":"u","from":{"userId":"other"}}`},
			{id: "direct", body: `{"msgId":"m-1","chatType":"single","chatId":"u","from":{"userId":"u"},"file":{"mediaId":"f-1"}}`, reply: "Got it", code: 403},
		} {
			frame := wire.Request{Cmd: wire.CmdMessage, Headers: wire.Headers{ReqID: message.id}, Body: json.RawMessage(message.body)}
			if !assert.NoError(t, wsjson.Write(socketCtx, ws, frame)) {
				return
			}
			if message.reply == "" {
				continue
			}
			var response wire.Request
			if !assert.NoError(t, wsjson.Read(socketCtx, ws, &response)) || !assert.Equal(t, message.id, response.Headers.ReqID) {
				return
			}
			assert.Equal(t, wire.CmdRespond, response.Cmd)
			assert.Equal(t, map[string]any{"msgType": "text", "text": map[string]any{"content": message.reply}}, response.Body)
			if !assert.NoError(t, wsjson.Write(socketCtx, ws, echoACK(response, message.code, nil))) {
				return
			}
		}
		<-ws.CloseRead(socketCtx).Done()
	})

	var serveErr error
	done := make(chan struct{})
	go func() {
		defer close(done)
		serveErr = serve(ctx, client)
	}()
	defer func() {
		cancel()
		<-done
	}()

	select {
	case record := <-logs:
		require.Equal(t, "authenticated with Youdu", record.Message)
		close(ready)
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	select {
	case record := <-logs:
		assert.Equal(t, slog.LevelError, record.Level)
		assert.Equal(t, "youdubot: callback failed", record.Message)
		attrs := make(map[string]slog.Value)
		record.Attrs(func(attr slog.Attr) bool {
			attrs[attr.Key] = attr.Value
			return true
		})
		err, ok := attrs["error"].Any().(error)
		require.True(t, ok)
		assert.ErrorContains(t, err, "m-1")
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	cancel()
	<-done
	require.ErrorIs(t, serveErr, context.Canceled)
}

type echoLogHandler struct {
	slog.Handler
	records chan<- slog.Record
}

func (h echoLogHandler) Enabled(context.Context, slog.Level) bool { return true }

func (h echoLogHandler) Handle(_ context.Context, record slog.Record) error {
	select {
	case h.records <- record.Clone():
	default:
	}
	return nil
}

func echoACK(req wire.Request, code int, body json.RawMessage) wire.Frame {
	return wire.Frame{Headers: req.Headers, Code: &code, Body: body}
}

func newEchoClient(t *testing.T, handle func(context.Context, *websocket.Conn)) *youdubot.Client {
	t.Helper()
	var handlers sync.WaitGroup
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		handlers.Add(1)
		defer handlers.Done()
		ws, err := websocket.Accept(w, r, nil)
		if !assert.NoError(t, err) {
			return
		}
		defer func() { _ = ws.CloseNow() }()
		ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
		defer cancel()
		handle(ctx, ws)
	}))
	t.Cleanup(func() {
		server.Close()
		handlers.Wait()
	})
	roots := x509.NewCertPool()
	roots.AddCert(server.Certificate())
	client, err := youdubot.New(server.URL, "fixture-bot", "fixture-secret",
		youdubot.WithTLSConfig(&tls.Config{RootCAs: roots}), youdubot.WithStartupTimeout(5*time.Second))
	require.NoError(t, err)
	return client
}
