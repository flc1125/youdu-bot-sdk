package youdubot_test

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	youdubot "github.com/flc1125/youdu-bot-sdk"
)

type diagnosticWriter chan string

func (w diagnosticWriter) Write(data []byte) (int, error) {
	w <- string(data)
	return len(data), nil
}

func TestMalformedCallbackLog(t *testing.T) {
	t.Parallel()
	logs := make(diagnosticWriter, 4)
	server := newFakeServer(t, func(s fakeSocket) {
		if _, ok := s.accept(map[string]any{"token": "session", "gid": 71}); ok && s.message("bad", `{"msgId":{"detail":"private-marker"}}`) && s.raw(`{"cmd":"event_callback","body":null}`) && s.raw("invalid-json") {
			s.drain()
		}
	}, nil)
	handlers := handlers{
		Message: func(context.Context, *youdubot.Incoming) { t.Error("unexpected message") },
		Event:   func(context.Context, *youdubot.SessionEvent) { t.Error("unexpected event") },
	}
	logger := slog.New(slog.NewTextHandler(logs, &slog.HandlerOptions{Level: slog.LevelWarn}))
	h := start(t, server, handlers, youdubot.WithLogger(logger))
	for range 3 {
		line := receive(t, h.ctx, logs)
		assert.Contains(t, line, "malformed")
		assert.NotContains(t, line, "private-marker")
	}
}

func TestLoggerReceivesEveryFailure(t *testing.T) {
	t.Parallel()
	const count = 100
	server := newFakeServer(t, func(s fakeSocket) {
		if _, ok := s.accept(map[string]any{"token": "session", "gid": 71}); !ok {
			return
		}
		for range count {
			if !s.message("cb", textMessage) {
				return
			}
		}
		s.drain()
	}, nil)
	var logs bytes.Buffer // The handler serializes writes. Read it only after shutdown.
	client := newClient(t, server, youdubot.WithLogger(slog.New(slog.NewTextHandler(&logs, nil))))
	var calls atomic.Int32
	finished := make(chan struct{})
	client.OnMessage(func(context.Context, *youdubot.Incoming) error {
		if calls.Add(1) == count {
			close(finished)
		}
		return errors.New("message failed")
	})
	ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
	defer cancel()
	require.NoError(t, client.Start(ctx))
	receive(t, ctx, finished)
	require.NoError(t, client.Close())
	assert.Equal(t, count, strings.Count(logs.String(), "message failed"), "neither load nor shutdown loses failures")
}
