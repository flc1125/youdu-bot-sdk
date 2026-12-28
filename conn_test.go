package youdubot

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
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
		err := new(Client).handle(new(conn), frame, nil, Handlers{})
		var rejected *ProtocolError
		require.ErrorAs(t, err, &rejected)
		assert.Equal(t, "session", rejected.Command)
		assert.Equal(t, code, rejected.Code)
		assert.Equal(t, frame.Msg, rejected.Message)
		assert.NotContains(t, err.Error(), "private")
		assert.NotContains(t, mustJSON(t, rejected), "private")
	}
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
	result, err := cn.roundTrip(ctx, wire.CmdSend, "request-1", wire.Outbound{}, time.Second)
	require.ErrorIs(t, err, ErrDeliveryUnknown)
	assert.Equal(t, DeliveryResult{Command: wire.CmdSend, RequestID: "request-1"}, result)
	assert.ErrorIs(t, context.Cause(cn.ctx), err)
	assert.Empty(t, cn.acks.waiting)
}
