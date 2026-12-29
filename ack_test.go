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

func TestLateAckBudget(t *testing.T) {
	t.Parallel()
	var r ackRouter
	// Active requests do not consume the late ACK budget.
	waiters := make([]*ackWaiter, 10_000)
	for i := range waiters {
		waiters[i] = r.expect(strconv.Itoa(i))
		require.NotNil(t, waiters[i])
	}
	assert.Zero(t, r.late)
	for i, w := range waiters {
		f, overflow := r.abandon(w, true)
		require.Nil(t, f)
		require.LessOrEqual(t, r.late, maxLateReplyACKs)
		require.Equal(t, i == maxLateReplyACKs, overflow)
		if i < maxLateReplyACKs {
			require.Equal(t, i+1, r.late)
			marker, ok := r.waiting[w.reqID]
			require.True(t, ok)
			require.Nil(t, marker, "the marker must release the waiter and its channel")
		}
	}
	assert.Empty(t, r.waiting)
	assert.Zero(t, r.late)
	assert.Nil(t, r.expect("new"))
	r.deliver(ack("1", 0))
	assert.Nil(t, r.expect("1"), "a late ACK cannot reopen a retired connection")
}

func TestLateAckFreesSlot(t *testing.T) {
	t.Parallel()
	var r ackRouter
	for i := range maxLateReplyACKs {
		r.abandon(r.expect(strconv.Itoa(i)), true)
	}
	r.deliver(ack("0", 500))
	r.deliver(ack("0", 0))
	r.deliver(ack("unknown", 0))
	require.Equal(t, maxLateReplyACKs-1, r.late)
	w := r.expect("0")
	require.NotNil(t, w)
	_, overflow := r.abandon(w, true)
	assert.False(t, overflow)
	assert.Equal(t, maxLateReplyACKs, r.late)
}

func TestLateAckConcurrentOverflow(t *testing.T) {
	t.Parallel()
	var r ackRouter
	var wg sync.WaitGroup
	var overflows atomic.Int32
	start := make(chan struct{})
	for i := range maxLateReplyACKs + 32 {
		w := r.expect(strconv.Itoa(i))
		require.NotNil(t, w)
		if i < maxLateReplyACKs {
			_, overflow := r.abandon(w, true)
			require.False(t, overflow)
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
	assert.Nil(t, r.expect("new"))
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
	assert.Equal(t, 1, r.late)
	r.deliver(ack("req", 500))
	assert.Zero(t, r.late)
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
	require.NotNil(t, f)
	require.False(t, overflow)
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
