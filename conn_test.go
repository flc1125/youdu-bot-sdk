package youdubot

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/coder/websocket"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/flc1125/youdu-bot-sdk/internal/wire"
)

func TestSessionErrorOmitsServerMetadata(t *testing.T) {
	t.Parallel()

	code := wire.CodeTokenInvalid
	for _, cmd := range []string{"", "private-command"} {
		frame := wire.Frame{
			Cmd: cmd, Headers: wire.Headers{ReqID: "private-id"},
			Code: &code, Msg: "private detail",
		}
		err := new(Client).handle(new(conn), frame, nil)
		var rejected *ProtocolError
		require.ErrorAs(t, err, &rejected)
		assert.Equal(t, "session", rejected.Command)
		assert.Equal(t, code, rejected.Code)
		assert.Equal(t, frame.Msg, rejected.Message)
		assert.NotContains(t, err.Error(), "private")
		assert.NotContains(t, mustJSON(t, rejected), "private")
	}
}

func TestOperationsDuringConnectionChanges(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		c, err := New("localhost", "test-bot", "secret")
		require.NoError(t, err)
		c.started = true
		to := SingleChat("42")
		ops := []func(context.Context) error{
			c.WaitReady,
			func(ctx context.Context) error {
				return c.Send(ctx, to, Text("hello"))
			},
			func(ctx context.Context) error {
				return c.Send(ctx, to, Text("ab"), WithSplit(1))
			},
			func(ctx context.Context) error {
				_, err := c.Upload(ctx, MediaFile, "file", http.NoBody)
				return err
			},
			func(ctx context.Context) error {
				body, err := c.Download(ctx, Media{ID: "file"})
				if body != nil {
					_ = body.Close()
				}
				return err
			},
		}
		for _, state := range []ConnectionState{StateConnecting, StateRetryWait} {
			if state == StateRetryWait {
				c.status.NextRetryAt = time.Now().Add(time.Minute)
			}
			require.Equal(t, state, c.Status().State)
			ctx, cancel := context.WithCancel(t.Context())
			done := make(chan error, len(ops))
			for _, op := range ops {
				go func() { done <- op(ctx) }()
			}
			synctest.Wait()
			assert.Empty(t, done, "operations must wait in %s", state)
			cancel()
			for range ops {
				assert.ErrorIs(t, <-done, context.Canceled)
			}
		}
		c.stop(context.DeadlineExceeded)
		require.Equal(t, StateStopped, c.Status().State)
		for _, op := range ops {
			err := op(t.Context())
			assert.ErrorIs(t, err, ErrClosed)
			assert.ErrorIs(t, err, context.DeadlineExceeded)
		}
	})
}

func TestLegacyCallbackOrder(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		d := newDispatcher(t.Context(), 6, 6)
		release := make(chan struct{})
		seen := make(chan string, 6)
		c, cn := new(Client), new(conn)
		onMessage := func(_ context.Context, in *Incoming) error {
			if in.ID == "first" {
				<-release
			}
			seen <- in.ID
			return nil
		}
		c.OnMessage(onMessage)
		c.OnAmbient(onMessage)
		c.OnSession(func(_ context.Context, e *SessionEvent) error { seen <- e.Title; return nil })
		for _, f := range []wire.Frame{
			callback(`{"msgId":"first","chatType":"single","from":{"userId":42}}`),
			callback(`{"msgId":"no-type","chatId":"42","from":{"userId":42}}`),
			callback(`{"msgId":"no-chat","from":{"userId":42}}`),
			{Cmd: wire.CmdEvent, Body: []byte(`{"sessionId":"42","data":{"title":"event"}}`)},
			callback(`{"msgId":"complete","chatType":"single","chatId":"42","from":{"userId":42}}`),
			callback(`{"msgId":"other","chatType":"single","from":{"userId":43}}`),
		} {
			assert.NoError(t, c.handle(cn, f, d))
		}
		// Only sender 43 can make progress while the first callback is blocked.
		synctest.Wait()
		assert.Len(t, seen, 1)
		close(release)
		d.wait()
		close(seen)
		for _, want := range []string{"other", "first", "no-type", "no-chat", "event", "complete"} {
			assert.Equal(t, want, <-seen)
		}
	})
}

func TestFallbackBeforeWrite(t *testing.T) {
	t.Parallel()

	// The client stopped between receiving the reply ACK and acquiring
	// a connection for the direct send.
	in := &Incoming{client: &Client{exitErr: context.Canceled}, route: SingleChat("42")}
	rejection := &ProtocolError{Command: wire.CmdRespond, Code: CodeContextMissing}
	receipt, failure := in.sendFallback(t.Context(), wire.Outbound{}, &DeliveryError{Outcome: OutcomeRejected, RequestID: "cb", Err: rejection})
	assert.Zero(t, receipt)
	require.NotNil(t, failure)
	assert.Equal(t, OutcomeRejected, failure.Outcome)
	assert.Equal(t, "cb", failure.RequestID)
	assert.ErrorIs(t, failure, rejection)
	assert.ErrorIs(t, failure, ErrClosed)
}

func TestCanceledBeforeWriteReleasesWaiter(t *testing.T) {
	t.Parallel()
	cn := new(conn)
	w := cn.acks.expect("callback")
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	_, failure := cn.roundTrip(ctx, wire.CmdRespond, w, wire.Outbound{}, time.Second)
	require.ErrorIs(t, failure, context.Canceled)
	assert.Equal(t, OutcomeNotAttempted, failure.Outcome)
	assert.Empty(t, cn.acks.waiting)
	assert.Zero(t, cn.acks.late)
	assert.NotNil(t, cn.acks.expect("callback"))
}

func TestWriteFailureMarksDeliveryUnknown(t *testing.T) {
	t.Parallel()

	var handlers sync.WaitGroup
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		handlers.Add(1)
		defer handlers.Done()
		ws, err := websocket.Accept(w, r, nil)
		if assert.NoError(t, err) {
			<-ws.CloseRead(r.Context()).Done()
		}
	}))
	t.Cleanup(func() {
		server.Close()
		handlers.Wait()
	})
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	ws, _, err := websocket.Dial(ctx, server.URL, nil) //nolint:bodyclose // Dial manages the handshake response body.
	require.NoError(t, err)
	require.NoError(t, ws.CloseNow())

	connCtx, cancelConn := context.WithCancelCause(ctx)
	defer cancelConn(nil)
	cn := &conn{ws: ws, ctx: connCtx, cancel: cancelConn}
	_, failure := cn.roundTrip(ctx, wire.CmdSend, cn.acks.expect("request-1"), wire.Outbound{}, time.Second)
	require.ErrorIs(t, failure, ErrDeliveryUnknown)
	assert.Equal(t, "request-1", failure.RequestID)
	assert.Equal(t, OutcomeUnknown, failure.Outcome)
	assert.ErrorIs(t, context.Cause(cn.ctx), failure.Err)
	assert.Empty(t, cn.acks.waiting)
}
