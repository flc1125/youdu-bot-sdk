package youdubot_test

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"net"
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
)

// clientFrame is a client frame received by the fake server.
type clientFrame struct {
	Cmd     string `json:"cmd"`
	Headers struct {
		ReqID string `json:"reqId"`
		Token string `json:"token"`
	} `json:"headers"`
	Body map[string]any `json:"body"`
}

// fakeSocket is a WebSocket connection on the fake server. Its methods return false when an assertion fails,
// in which case the caller should return.
type fakeSocket struct {
	t    *testing.T
	ctx  context.Context
	conn *websocket.Conn
}

func (s fakeSocket) read() (clientFrame, bool) {
	s.t.Helper()
	var f clientFrame
	err := wsjson.Read(s.ctx, s.conn, &f)
	return f, assert.NoError(s.t, err) && assert.NotEmpty(s.t, f.Headers.ReqID)
}

func (s fakeSocket) ack(f clientFrame, code int, body any) bool {
	s.t.Helper()
	return s.write(map[string]any{"headers": map[string]string{"reqId": f.Headers.ReqID}, "errCode": code, "body": body})
}

// accept reads the authentication request and responds with a successful ACK.
func (s fakeSocket) accept(body any) (clientFrame, bool) {
	s.t.Helper()
	auth, ok := s.read()
	return auth, ok && s.ack(auth, 0, body)
}

func (s fakeSocket) message(reqID, body string) bool {
	s.t.Helper()
	return s.raw(`{"cmd":"msg_callback","headers":{"reqId":"` + reqID + `"},"body":` + body + `}`)
}

func (s fakeSocket) write(v any) bool {
	s.t.Helper()
	return assert.NoError(s.t, wsjson.Write(s.ctx, s.conn, v))
}

func (s fakeSocket) raw(frame string) bool {
	s.t.Helper()
	return assert.NoError(s.t, s.conn.Write(s.ctx, websocket.MessageText, []byte(frame)))
}

// drain keeps the connection open until the client disconnects.
func (s fakeSocket) drain() {
	<-s.conn.CloseRead(s.ctx).Done()
}

// confirmBarrier checks that the next frame is the test's final send.
// An unexpected retry or continuation would arrive in its place.
func (s fakeSocket) confirmBarrier() {
	s.t.Helper()
	if last, ok := s.read(); ok && s.ack(last, 0, nil) {
		assert.Equal(s.t, "send_msg", last.Cmd)
		assert.Equal(s.t, "barrier", last.Body["chatId"])
		s.drain()
	}
}

const textMessage = `{"msgId":"m-1","chatType":"group","chatId":"{group}","msgType":"text",
	"from":{"userId":9007199254740993,"account":"demo","name":"Test User"},
	"text":{"content":"hello"},"raw":{"decoded":{"atUser":["71"]}}}`

type fakeServer struct {
	*httptest.Server
	// pings becomes readable when a WebSocket Ping arrives.
	pings chan struct{}
}

// newFakeServer starts a fake Youdu server. socket handles each WebSocket connection; media handles other HTTP requests.
func newFakeServer(t *testing.T, socket func(fakeSocket), media http.HandlerFunc) *fakeServer {
	t.Helper()
	fs := &fakeServer{pings: make(chan struct{}, 1)}
	accept := &websocket.AcceptOptions{OnPingReceived: func(context.Context, []byte) bool {
		select {
		case fs.pings <- struct{}{}:
		default:
		}
		return true
	}}
	var handlers sync.WaitGroup
	fs.Server = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		handlers.Add(1)
		defer handlers.Done()
		if r.URL.Path != "/cgi/bot/wss" {
			if media == nil {
				http.NotFound(w, r)
				return
			}
			media(w, r)
			return
		}
		conn, err := websocket.Accept(w, r, accept)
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
		socket(fakeSocket{t: t, ctx: ctx, conn: conn})
	}))
	t.Cleanup(func() {
		fs.Close()
		handlers.Wait()
	})
	return fs
}

// recorder forwards callbacks to channels.
type recorder struct {
	messages chan *youdubot.Incoming
	events   chan *youdubot.Event
}

func newRecorder() recorder {
	return recorder{messages: make(chan *youdubot.Incoming, 16), events: make(chan *youdubot.Event, 16)}
}

func (r recorder) handlers() youdubot.Handlers {
	return youdubot.Handlers{
		Message: func(_ context.Context, in *youdubot.Incoming) { r.messages <- in },
		Event:   func(_ context.Context, e *youdubot.Event) { r.events <- e },
	}
}

func receive[T any](t *testing.T, ctx context.Context, ch <-chan T) T {
	t.Helper()
	select {
	case v := <-ch:
		return v
	case <-ctx.Done():
		t.Fatal(ctx.Err())
		panic("unreachable")
	}
}

type harness struct {
	client *youdubot.Client
	ctx    context.Context
	result <-chan error
}

// sendBarrier pairs with fakeSocket.confirmBarrier after the operation under test.
func (h harness) sendBarrier(t *testing.T) {
	t.Helper()
	_, err := h.client.Send(h.ctx, youdubot.SingleChat("barrier"), youdubot.Text("done"))
	require.NoError(t, err)
}

// start creates a client and runs it in the background until the test ends.
func start(t *testing.T, server *fakeServer, h youdubot.Handlers, opts ...youdubot.Option) harness {
	t.Helper()
	return run(t, newClient(t, server, opts...), h)
}

// newClient creates a client for server, with the reconnect backoff shortened to milliseconds.
func newClient(t *testing.T, server *fakeServer, opts ...youdubot.Option) *youdubot.Client {
	t.Helper()
	roots := x509.NewCertPool()
	roots.AddCert(server.Certificate())
	client, err := youdubot.New(server.URL, "test-bot", "secret", append([]youdubot.Option{
		youdubot.WithTLSConfig(&tls.Config{RootCAs: roots}),
		youdubot.WithDevice(youdubot.Device{DisplayName: "test-host", Version: "v0.0.0-test"}),
	}, opts...)...)
	require.NoError(t, err)
	youdubot.SetBackoff(client, func(int) time.Duration { return 10 * time.Millisecond })
	return client
}

func run(t *testing.T, client *youdubot.Client, h youdubot.Handlers) harness {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
	result := make(chan error, 1)
	done := make(chan struct{})
	go func() {
		defer close(done)
		result <- client.Run(ctx, h)
	}()
	t.Cleanup(func() {
		cancel()
		<-done
	})
	// Let operations wait for authentication without racing Run's startup.
	require.Eventually(t, func() bool { return client.Status().State != youdubot.StateIdle }, 5*time.Second, time.Millisecond)
	return harness{client: client, ctx: ctx, result: result}
}
