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

func TestAckRouterTombstoneAbsorbsLateAck(t *testing.T) {
	t.Parallel()

	var r ackRouter
	first := r.expect("req")
	_, ok := r.abandon(first, true)
	require.False(t, ok)
	assert.True(t, r.awaitingLateAck("req"))

	second := r.expect("req")
	r.deliver(ack("req", 500)) // the late ACK of the first request
	assert.False(t, r.awaitingLateAck("req"))
	select {
	case f := <-second.ack:
		t.Fatalf("late ACK reached the next request: %+v", f)
	default:
	}
	r.deliver(ack("req", 0))
	assert.Equal(t, 0, *(<-second.ack).Code)
	assert.Empty(t, r.waiting)
}

func TestAckRouterAbandonReturnsArrivedAck(t *testing.T) {
	t.Parallel()

	var r ackRouter
	w := r.expect("req")
	r.deliver(ack("req", 0))
	f, ok := r.abandon(w, true)
	require.True(t, ok)
	assert.Equal(t, 0, *f.Code)
	assert.Empty(t, r.waiting)
}

func TestAckRouterRemovesUniqueWaiter(t *testing.T) {
	t.Parallel()

	var r ackRouter
	w := r.expect("send")
	_, ok := r.abandon(w, false)
	require.False(t, ok)
	assert.Empty(t, r.waiting)
	r.deliver(ack("send", 0))
	r.deliver(ack("unknown", 0))
}
