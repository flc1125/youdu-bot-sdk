package youdubot_test

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	youdubot "github.com/flc1125/youdu-bot-sdk"
)

func TestWaitReadyBeforeStart(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		client, err := youdubot.New("localhost", "test-bot", "secret")
		require.NoError(t, err)
		ctx, cancel := context.WithTimeout(t.Context(), time.Second)
		defer cancel()
		require.ErrorIs(t, client.WaitReady(ctx), context.DeadlineExceeded)
		assert.Equal(t, youdubot.StateIdle, client.Status().State)
	})
}

func TestStartAuthenticatesBeforeReturning(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	var attempts atomic.Int32
	server := newFakeServer(t, func(s fakeSocket) {
		if attempts.Add(1) == 1 {
			_, _ = s.accept(map[string]any{"gid": "71"}) // Missing token, retry.
			return
		}
		if _, ok := s.accept(map[string]any{"token": "session", "gid": "71"}); ok {
			s.confirmBarrier()
		}
	}, nil)
	client := newClient(t, server, youdubot.WithStartupTimeout(2*time.Second))
	require.NoError(t, client.Start(ctx))
	defer func() { _ = client.Close() }()
	assert.EqualValues(t, 2, attempts.Load())
	assert.Equal(t, youdubot.Status{State: youdubot.StateReady, BotUserID: "71"}, client.Status())
	require.NoError(t, client.Send(ctx, youdubot.SingleChat("barrier"), youdubot.Text("done")))
	require.ErrorIs(t, client.Run(ctx), youdubot.ErrAlreadyStarted)
	require.NoError(t, client.Close())
	require.ErrorIs(t, client.Wait(), context.Canceled)
	assert.Equal(t, youdubot.StateStopped, client.Status().State)
	assert.ErrorIs(t, client.WaitReady(ctx), youdubot.ErrClosed)
	assert.NoError(t, ctx.Err())
	assert.ErrorIs(t, client.Start(ctx), youdubot.ErrAlreadyStarted)
}

func TestStartRejectsCredentials(t *testing.T) {
	t.Parallel()
	server := newFakeServer(t, func(s fakeSocket) {
		if auth, ok := s.read(); ok {
			s.ack(auth, youdubot.CodeAuthFailed, nil)
		}
	}, nil)
	client := newClient(t, server, youdubot.WithStartupTimeout(2*time.Second))
	err := client.Start(t.Context())
	rejected, ok := errors.AsType[*youdubot.ProtocolError](err)
	require.True(t, ok)
	assert.Equal(t, youdubot.CodeAuthFailed, rejected.Code)
	assert.NotErrorIs(t, err, context.DeadlineExceeded)
	assert.Equal(t, youdubot.StateStopped, client.Status().State)
	assert.ErrorIs(t, client.WaitReady(t.Context()), err)
	assert.ErrorIs(t, client.Run(t.Context()), youdubot.ErrAlreadyStarted)
}

func TestStartupTimeoutPreservesLastError(t *testing.T) {
	t.Parallel()
	server := newFakeServer(t, func(s fakeSocket) {
		if auth, ok := s.read(); ok {
			s.ack(auth, 503, nil)
		}
	}, nil)
	client := newClient(t, server, youdubot.WithStartupTimeout(500*time.Millisecond))
	youdubot.SetBackoff(client, func(int) time.Duration { return time.Hour })
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	err := client.Run(ctx)
	require.ErrorIs(t, err, context.DeadlineExceeded)
	require.NoError(t, ctx.Err())
	last, ok := errors.AsType[*youdubot.ProtocolError](err)
	require.True(t, ok)
	assert.Equal(t, 503, last.Code)
	status := client.Status()
	assert.Equal(t, youdubot.StateStopped, status.State)
	assert.ErrorIs(t, status.LastError, last)
	assert.Zero(t, status.NextRetryAt)
	assert.Zero(t, status.RetryCount)
	closed := client.WaitReady(ctx)
	assert.ErrorIs(t, closed, youdubot.ErrClosed)
	assert.ErrorIs(t, closed, last)
	assert.ErrorIs(t, closed, context.DeadlineExceeded)
}

func TestStartupTimeoutClosesPendingAuthentication(t *testing.T) {
	t.Parallel()
	disconnected := make(chan struct{})
	server := newFakeServer(t, func(s fakeSocket) {
		if _, ok := s.read(); ok {
			s.drain()
			close(disconnected)
		}
	}, nil)
	client := newClient(t, server, youdubot.WithStartupTimeout(500*time.Millisecond))
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	err := client.Start(ctx)
	require.ErrorIs(t, err, context.DeadlineExceeded)
	assert.NotErrorIs(t, err, context.Canceled)
	assert.Equal(t, youdubot.StateStopped, client.Status().State)
	receive(t, ctx, disconnected)
}

func TestStartupTimeoutDoesNotLimitReconnects(t *testing.T) {
	t.Parallel()
	const timeout = 400 * time.Millisecond
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	var connections atomic.Int32
	disconnect := make(chan struct{})
	reconnecting := make(chan struct{})
	server := newFakeServer(t, func(s fakeSocket) {
		switch connections.Add(1) {
		case 1:
			if _, ok := s.accept(map[string]any{"token": "session"}); !ok {
				return
			}
			select {
			case <-disconnect:
			case <-ctx.Done():
			}
		case 2:
			auth, ok := s.read()
			if !ok {
				return
			}
			assert.Equal(t, "reconnect", auth.Cmd)
			close(reconnecting)
			// A later authentication may take longer than the entire startup budget.
			select {
			case <-time.After(timeout + 50*time.Millisecond):
			case <-ctx.Done():
				return
			}
			if s.ack(auth, 0, map[string]any{"token": "second", "gid": "72"}) {
				s.confirmBarrier()
			}
		default:
			t.Error("unexpected connection")
		}
	}, nil)
	client := newClient(t, server, youdubot.WithStartupTimeout(timeout))
	require.NoError(t, client.Start(ctx))
	defer func() { _ = client.Close() }()
	close(disconnect)
	receive(t, ctx, reconnecting)
	require.NoError(t, client.Send(ctx, youdubot.SingleChat("barrier"), youdubot.Text("done")))
	assert.Equal(t, "72", client.Status().BotUserID)
}

func TestStartUsesParentUntilShutdown(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	server := newFakeServer(t, func(s fakeSocket) {
		if _, ok := s.accept(map[string]any{"token": "session"}); ok {
			s.drain()
		}
	}, nil)
	client := newClient(t, server, youdubot.WithStartupTimeout(0))
	lifetime, stop := context.WithCancel(ctx)
	defer stop()
	require.NoError(t, client.Start(lifetime))
	defer func() { _ = client.Close() }()
	stop()
	done := make(chan error, 1)
	go func() { done <- client.Wait() }()
	require.ErrorIs(t, receive(t, ctx, done), context.Canceled)
	assert.Equal(t, youdubot.StateStopped, client.Status().State)
	assert.ErrorIs(t, client.WaitReady(ctx), context.Canceled)
}

func TestStartWaitReportsBackgroundRejection(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	server := newFakeServer(t, func(s fakeSocket) {
		auth, ok := s.read()
		if !ok {
			return
		}
		if auth.Cmd == "subscribe" {
			s.ack(auth, 0, map[string]any{"token": "session"})
			return
		}
		s.ack(auth, youdubot.CodeAuthFailed, nil)
	}, nil)
	client := newClient(t, server)
	require.NoError(t, client.Start(ctx))
	rejected, ok := errors.AsType[*youdubot.ProtocolError](client.Wait())
	require.True(t, ok)
	assert.Equal(t, youdubot.CodeAuthFailed, rejected.Code)
	assert.ErrorIs(t, client.Close(), rejected, "Close reports why the client had already stopped")
	assert.ErrorIs(t, client.Wait(), rejected)
	assert.ErrorIs(t, client.WaitReady(ctx), rejected)
}

func TestStopFromCallback(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	server := newFakeServer(t, func(s fakeSocket) {
		if _, ok := s.accept(map[string]any{"token": "session", "gid": 71}); ok && s.message("cb", textMessage) {
			s.drain()
		}
	}, nil)
	client := newClient(t, server)
	lifetime, stop := context.WithCancel(ctx)
	defer stop()
	stopped := make(chan struct{})
	release := make(chan struct{})
	exited := make(chan struct{})
	client.OnMessage(func(callbackCtx context.Context, _ *youdubot.Incoming) error {
		defer close(exited)
		stop()
		<-callbackCtx.Done()
		close(stopped)
		select {
		case <-release:
		case <-ctx.Done():
		}
		return callbackCtx.Err()
	})
	client.OnError(func(_ context.Context, err error) { t.Errorf("shutdown reported as a failure: %v", err) })
	go func() { _ = client.Start(lifetime) }()
	receive(t, ctx, stopped)
	waited := make(chan error, 1)
	go func() { waited <- client.Wait() }()
	closed := make(chan struct{})
	go func() {
		assert.NoError(t, client.Close())
		close(closed)
	}()
	select {
	case <-closed:
		t.Fatal("Close returned before the callback finished")
	case err := <-waited:
		t.Fatalf("Wait returned before the callback finished: %v", err)
	case <-time.After(20 * time.Millisecond):
	}
	close(release)
	receive(t, ctx, closed)
	require.ErrorIs(t, receive(t, ctx, waited), context.Canceled)
	require.NoError(t, ctx.Err())
	select {
	case <-exited:
	default:
		t.Fatal("shutdown completed before the callback returned")
	}
	assert.Equal(t, youdubot.StateStopped, client.Status().State)
	assert.ErrorIs(t, client.Start(ctx), youdubot.ErrAlreadyStarted)
}

func TestStartCloseWaitsForCallbacks(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	entered := make(chan struct{})
	stopping := make(chan struct{})
	release := make(chan struct{})
	server := newFakeServer(t, func(s fakeSocket) {
		if _, ok := s.accept(map[string]any{"token": "session"}); ok && s.message("cb", textMessage) {
			s.drain()
		}
	}, nil)
	client := newClient(t, server)
	handlers{Message: func(handlerCtx context.Context, _ *youdubot.Incoming) {
		close(entered)
		<-handlerCtx.Done()
		close(stopping)
		select {
		case <-release:
		case <-ctx.Done():
		}
	}}.register(client)
	require.NoError(t, client.Start(ctx))
	receive(t, ctx, entered)
	closed := make(chan struct{}, 2)
	waited := make(chan error, 2)
	for range 2 {
		go func() { waited <- client.Wait() }()
		go func() {
			assert.NoError(t, client.Close())
			closed <- struct{}{}
		}()
	}
	receive(t, ctx, stopping)
	select {
	case <-closed:
		t.Fatal("Close returned before callback cleanup")
	case err := <-waited:
		t.Fatalf("Wait returned before callback cleanup: %v", err)
	default:
	}
	close(release)
	for range 2 {
		receive(t, ctx, closed)
		assert.ErrorIs(t, receive(t, ctx, waited), context.Canceled)
	}
	assert.NoError(t, ctx.Err())
}

func TestStartCancellationDuringAuthentication(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	authenticating := make(chan struct{})
	server := newFakeServer(t, func(s fakeSocket) {
		if _, ok := s.read(); ok {
			close(authenticating)
			s.drain()
		}
	}, nil)
	client := newClient(t, server, youdubot.WithStartupTimeout(time.Hour))
	ready := make(chan error, 1)
	go func() { ready <- client.WaitReady(ctx) }()
	lifetime, stop := context.WithCancel(ctx)
	defer stop()
	result := make(chan error, 1)
	go func() { result <- client.Start(lifetime) }()
	receive(t, ctx, authenticating)
	assert.ErrorIs(t, client.Run(ctx), youdubot.ErrAlreadyStarted)
	stop()
	require.ErrorIs(t, receive(t, ctx, result), context.Canceled)
	err := receive(t, ctx, ready)
	assert.ErrorIs(t, err, youdubot.ErrClosed)
	assert.ErrorIs(t, err, context.Canceled)
	assert.Equal(t, youdubot.StateStopped, client.Status().State)
}
