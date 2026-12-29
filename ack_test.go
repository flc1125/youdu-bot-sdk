package youdubot

import (
	"strconv"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/flc1125/youdu-bot-sdk/internal/wire"
)

func ack(reqID string, code int) wire.Frame {
	return wire.Frame{Headers: wire.Headers{ReqID: reqID}, Code: &code}
}

func TestLateAckLimit(t *testing.T) {
	t.Parallel()
	var r ackRouter
	active := r.expect("active")
	for i := range maxLateReplyACKs {
		w := r.expect(strconv.Itoa(i))
		require.NotNil(t, w)
		r.abandon(w, true)
	}
	// Live requests do not count against the limit. A late ACK frees one
	// slot, even if the server sends it twice.
	r.deliver(ack("active", 0))
	require.Equal(t, 0, *(<-active.ack).Code)
	r.deliver(ack("0", 500))
	r.deliver(ack("0", 0))
	r.deliver(ack("unknown", 0))
	w := r.expect("0")
	require.NotNil(t, w)
	_, overflow := r.abandon(w, true)
	require.False(t, overflow)
	w = r.expect("overflow")
	require.NotNil(t, w)
	_, overflow = r.abandon(w, true)
	require.True(t, overflow)
	require.Nil(t, r.expect("new"), "overflow must retire the connection")
	r.deliver(ack("1", 0))
	assert.Nil(t, r.expect("1"), "a late ACK cannot reopen the connection")
	assert.Empty(t, r.waiting)
}

func TestConcurrentLateAckOverflow(t *testing.T) {
	t.Parallel()
	var r ackRouter
	var wg sync.WaitGroup
	var overflows atomic.Int32
	start := make(chan struct{})
	for i := range maxLateReplyACKs + 32 {
		w := r.expect(strconv.Itoa(i))
		require.NotNil(t, w)
		if i < maxLateReplyACKs {
			r.abandon(w, true)
			continue
		}
		wg.Go(func() {
			<-start
			if _, overflow := r.abandon(w, true); overflow {
				overflows.Add(1)
			}
		})
	}
	close(start)
	wg.Wait()
	assert.EqualValues(t, 1, overflows.Load())
	require.Nil(t, r.expect("new"))
	assert.Empty(t, r.waiting)
}

func TestAckRouterPendingID(t *testing.T) {
	t.Parallel()
	var r ackRouter
	first := r.expect("req")
	w, ready := r.register("req")
	require.Nil(t, w)
	require.NotNil(t, ready)
	_, also := r.register("req")
	require.Equal(t, ready, also)
	r.deliver(ack("req", 0))
	select {
	case <-ready:
	default:
		t.Fatal("waiters not released")
	}
	second := r.expect("req")
	require.NotNil(t, second)
	f, _ := r.abandon(first, false)
	require.NotNil(t, f)
	assert.Equal(t, 0, *f.Code)
	r.deliver(ack("req", 403))
	assert.Equal(t, 403, *(<-second.ack).Code)
	assert.Empty(t, r.waiting)
}

func TestAckRouterTombstoneAbsorbsLateAck(t *testing.T) {
	t.Parallel()
	var r ackRouter
	first := r.expect("req")
	_, ready := r.register("req")
	r.abandon(first, true)
	select {
	case <-ready:
	default:
		t.Fatal("waiters not released")
	}
	w, ready := r.register("req")
	assert.Nil(t, w)
	assert.Nil(t, ready, "a pending late ACK requires a new connection")
	r.deliver(ack("req", 500))
	assert.Empty(t, r.waiting)
	second := r.expect("req")
	require.NotNil(t, second)
	r.deliver(ack("req", 0))
	assert.Equal(t, 0, *(<-second.ack).Code)
	assert.Empty(t, r.waiting)
}

func TestAckRouterAbandonReturnsArrivedAck(t *testing.T) {
	t.Parallel()

	var r ackRouter
	w := r.expect("req")
	r.deliver(ack("req", 0))
	f, overflow := r.abandon(w, true)
	require.False(t, overflow)
	require.NotNil(t, f)
	assert.Equal(t, 0, *f.Code)
	assert.Empty(t, r.waiting)
}

func TestAckRouterRemovesUniqueWaiter(t *testing.T) {
	t.Parallel()

	var r ackRouter
	w := r.expect("send")
	f, overflow := r.abandon(w, false)
	require.Nil(t, f)
	require.False(t, overflow)
	assert.Empty(t, r.waiting)
	r.deliver(ack("send", 0))
	r.deliver(ack("unknown", 0))
}
