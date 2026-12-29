package youdubot_test

import (
	"context"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	youdubot "github.com/flc1125/youdu-bot-sdk"
)

type pausedLog struct {
	entered chan struct{}
	release chan struct{}
	once    sync.Once
}

func (p *pausedLog) Write(data []byte) (int, error) {
	if strings.Contains(string(data), "queue is full") {
		p.once.Do(func() { close(p.entered) })
		<-p.release
	}
	return len(data), nil
}

type diagnosticWriter chan string

func (w diagnosticWriter) Write(data []byte) (int, error) {
	w <- string(data)
	return len(data), nil
}

func TestMalformedCallbackLog(t *testing.T) {
	t.Parallel()
	logs := make(diagnosticWriter, 4)
	server := newFakeServer(t, func(s fakeSocket) {
		if _, ok := s.accept(map[string]any{"token": "session"}); ok && s.message("bad", `{"msgId":{"detail":"private-marker"}}`) && s.raw(`{"cmd":"event_callback","body":null}`) && s.raw("invalid-json") {
			s.drain()
		}
	}, nil)
	handlers := youdubot.Handlers{
		Message: func(context.Context, *youdubot.Incoming) { t.Error("unexpected message") },
		Event:   func(context.Context, *youdubot.Event) { t.Error("unexpected event") },
	}
	logger := slog.New(slog.NewTextHandler(logs, &slog.HandlerOptions{Level: slog.LevelWarn}))
	h := start(t, server, handlers, youdubot.WithLogger(logger))
	for range 3 {
		line := receive(t, h.ctx, logs)
		assert.Contains(t, line, "malformed")
		assert.NotContains(t, line, "private-marker")
	}
}

func TestSlowLoggerDoesNotBlockACKs(t *testing.T) {
	t.Parallel()
	p := &pausedLog{entered: make(chan struct{}), release: make(chan struct{})}
	server := newFakeServer(t, func(s fakeSocket) {
		if _, ok := s.accept(map[string]any{"token": "session"}); !ok {
			return
		}
		for range 100 {
			if !s.message("cb", textMessage) {
				return
			}
		}
		if f, ok := s.read(); ok && s.ack(f, 0, nil) {
			s.drain()
		}
	}, nil)
	c := newClient(t, server, youdubot.WithLogger(slog.New(slog.NewTextHandler(p, nil))),
		youdubot.WithQueueSize(1), youdubot.WithAckTimeout(time.Second), youdubot.WithHeartbeat(50*time.Millisecond, 2*time.Second))
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	run, err := c.Start(ctx, youdubot.Handlers{Message: func(ctx context.Context, _ *youdubot.Incoming) { <-ctx.Done() }})
	require.NoError(t, err)
	defer run.Close()
	defer close(p.release)
	receive(t, ctx, p.entered)
	result, err := c.Send(ctx, youdubot.SingleChat("42"), youdubot.Text("independent"))
	require.NoError(t, err)
	assert.Equal(t, youdubot.Accepted, result.Outcome())
	assert.EqualValues(t, 99, c.Status().Dropped)
	receive(t, ctx, server.pings)
	run.Stop()
	stopped := make(chan error, 1)
	go func() { stopped <- run.Wait() }()
	require.ErrorIs(t, receive(t, ctx, stopped), context.Canceled)
}
