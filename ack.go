package youdubot

import (
	"slices"
	"sync"

	"github.com/flc1125/youdu-bot-sdk/internal/wire"
)

// ackRouter delivers ACKs to waiters. Waiters for the same reqId queue in request order and claim ACKs in
// arrival order, because the server offers no other way to tell apart replies that reuse a reqId.
type ackRouter struct {
	mu      sync.Mutex
	waiting map[string][]*ackWaiter
}

type ackWaiter struct {
	reqID     string
	ack       chan wire.Frame // capacity 1
	abandoned bool
}

func (r *ackRouter) expect(reqID string) *ackWaiter {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.waiting == nil {
		r.waiting = make(map[string][]*ackWaiter)
	}
	w := &ackWaiter{reqID: reqID, ack: make(chan wire.Frame, 1)}
	r.waiting[reqID] = append(r.waiting[reqID], w)
	return w
}

func (r *ackRouter) deliver(f wire.Frame) {
	r.mu.Lock()
	defer r.mu.Unlock()
	queue := r.waiting[f.Headers.ReqID]
	if len(queue) == 0 {
		return
	}
	w := queue[0]
	r.set(w.reqID, queue[1:])
	if !w.abandoned {
		w.ack <- f
	}
}

// abandon is called when a waiter gives up. If the ACK has just arrived, abandon returns it.
// With tombstone set, the waiter stays queued so that a late ACK is discarded instead of reaching a later
// request with the same reqId.
func (r *ackRouter) abandon(w *ackWaiter, tombstone bool) (wire.Frame, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	select {
	case f := <-w.ack:
		return f, true
	default:
	}
	if tombstone {
		w.abandoned = true
	} else {
		r.set(w.reqID, slices.DeleteFunc(r.waiting[w.reqID], func(x *ackWaiter) bool { return x == w }))
	}
	return wire.Frame{}, false
}

func (r *ackRouter) set(reqID string, queue []*ackWaiter) {
	if len(queue) == 0 {
		delete(r.waiting, reqID)
	} else {
		r.waiting[reqID] = queue
	}
}
