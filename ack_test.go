package youdubot

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/flc1125/youdu-bot-sdk/internal/wire"
)

func ack(reqID string, code int) wire.Frame {
	return wire.Frame{Headers: wire.Headers{ReqID: reqID}, Code: &code}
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
	f := r.abandon(first, false)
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
	f := r.abandon(w, true)
	require.NotNil(t, f)
	assert.Equal(t, 0, *f.Code)
	assert.Empty(t, r.waiting)
}

func TestAckRouterRemovesUniqueWaiter(t *testing.T) {
	t.Parallel()

	var r ackRouter
	w := r.expect("send")
	require.Nil(t, r.abandon(w, false))
	assert.Empty(t, r.waiting)
	r.deliver(ack("send", 0))
	r.deliver(ack("unknown", 0))
}
