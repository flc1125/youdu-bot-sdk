package youdubot

import (
	"slices"
	"sync"

	"github.com/flc1125/youdu-bot-sdk/internal/wire"
)

// Bound only abandoned replies. Live requests can still receive their ACKs
// when the last available slot is occupied.
const maxLateReplyACKs = 1024

// ackRouter delivers ACKs to waiters. Waiters for the same reqId queue in request order and claim ACKs in
// arrival order, because the server offers no other way to tell apart replies that reuse a reqId.
type ackRouter struct {
	mu      sync.Mutex
	waiting map[string][]*ackWaiter // nil entries absorb one late ACK each
	late    int
	retired bool
}

type ackWaiter struct {
	reqID string
	ack   chan wire.Frame // capacity 1
}

// expect checks for pending late ACKs and registers the waiter atomically.
// A nil result requires a fresh connection before writing this request.
func (r *ackRouter) expect(reqID string) *ackWaiter {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.retired {
		return nil
	}
	if slices.Contains(r.waiting[reqID], nil) {
		r.retireLocked()
		return nil
	}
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
	reqID := f.Headers.ReqID
	queue := r.waiting[reqID]
	if len(queue) == 0 {
		return
	}
	w := queue[0]
	queue[0] = nil
	r.set(reqID, queue[1:])
	if w == nil {
		r.late--
		return
	}
	w.ack <- f
}

// abandon returns an ACK that won the race with cancellation. On overflow
// only the caller that retired the router must close the connection.
func (r *ackRouter) abandon(w *ackWaiter, tombstone bool) (arrived *wire.Frame, overflow bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	select {
	case f := <-w.ack:
		return &f, false
	default:
	}
	queue := r.waiting[w.reqID]
	i := slices.Index(queue, w)
	if i < 0 {
		return nil, false
	}
	switch {
	case !tombstone:
		r.set(w.reqID, slices.Delete(queue, i, i+1))
	case r.late >= maxLateReplyACKs:
		r.retireLocked()
		return nil, true
	default:
		queue[i] = nil
		r.late++
	}
	return nil, false
}

// Prevent registration and delivery before the socket is closed outside mu.
// In-flight callers still own their waiters and observe connection shutdown.
func (r *ackRouter) retireLocked() {
	r.retired = true
	r.waiting = nil
	r.late = 0
}

func (r *ackRouter) set(reqID string, queue []*ackWaiter) {
	if len(queue) == 0 {
		delete(r.waiting, reqID)
	} else {
		r.waiting[reqID] = queue
	}
}
