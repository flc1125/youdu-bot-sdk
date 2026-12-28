package youdubot_test

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	youdubot "github.com/flc1125/youdu-bot-sdk"
)

func TestConnectionStateChanges(t *testing.T) {
	t.Parallel()
	var attempts atomic.Int32
	authenticating := make(chan int, 1)
	advance := make(chan struct{}, 1)
	server := newFakeServer(t, func(s fakeSocket) {
		n := int(attempts.Add(1))
		auth, ok := s.read()
		if !ok {
			return
		}
		authenticating <- n
		select {
		case <-advance:
		case <-s.ctx.Done():
			return
		}
		// Fail the first reconnect during authentication.
		if n == 2 || !s.ack(auth, 0, map[string]any{"token": "session", "ownerGid": 41}) {
			return
		}
		if n == 3 {
			f, ok := s.read()
			if !ok || !s.ack(f, 0, nil) {
				return
			}
		}
		select {
		case <-advance:
		case <-s.ctx.Done():
		}
	}, nil)
	client := newClient(t, server, youdubot.WithHeartbeat(10*time.Millisecond, time.Second))
	youdubot.SetBackoff(client, func(int) time.Duration { return 300 * time.Millisecond })
	assert.Equal(t, youdubot.StateIdle, client.Status().State)
	ctx, cancel := context.WithTimeout(t.Context(), 6*time.Second)
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- client.Run(ctx, youdubot.Handlers{}) }()

	for attempt := 1; attempt <= 3; attempt++ {
		assert.Equal(t, attempt, receive(t, ctx, authenticating))
		status := client.Status()
		assert.Equal(t, youdubot.StateConnecting, status.State)
		assert.False(t, status.Ready)
		assert.Equal(t, attempt-1, status.RetryCount)
		assert.True(t, status.NextRetryAt.IsZero())
		advance <- struct{}{}
		if attempt != 2 {
			require.NoError(t, client.WaitReady(ctx))
			status = client.Status()
			assert.Equal(t, youdubot.StateReady, status.State)
			assert.True(t, status.Ready)
			assert.Zero(t, status.RetryCount)
			assert.True(t, status.NextRetryAt.IsZero())
			assert.NoError(t, status.LastError)
			assert.Equal(t, "41", status.OwnerGID)
			if attempt == 3 {
				// A snapshot can be held indefinitely without stalling the socket.
				receive(t, ctx, server.pings)
				_, err := client.Send(ctx, youdubot.SingleChat("peer"), youdubot.Text("ok"))
				require.NoError(t, err)
			}
			advance <- struct{}{}
		}
		require.Eventually(t, func() bool { return client.Status().State == youdubot.StateRetryWait }, time.Second, time.Millisecond)
		status = client.Status()
		assert.False(t, status.Ready)
		assert.Empty(t, status.OwnerGID)
		assert.Error(t, status.LastError)
		assert.True(t, status.NextRetryAt.After(time.Now()))
		if attempt == 2 {
			assert.Equal(t, 2, status.RetryCount)
		} else {
			assert.Equal(t, 1, status.RetryCount)
		}
	}
	cancel()
	select {
	case err := <-done:
		require.ErrorIs(t, err, context.Canceled)
	case <-time.After(time.Second):
		t.Fatal("Run did not stop during retry wait")
	}
	stopped := client.Status()
	assert.Equal(t, youdubot.StateStopped, stopped.State)
	assert.False(t, stopped.Ready)
	assert.True(t, stopped.NextRetryAt.IsZero())
	assert.Zero(t, stopped.RetryCount)
}
