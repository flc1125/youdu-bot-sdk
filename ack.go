package youdubot

import (
	"sync"

	"github.com/flc1125/youdu-bot-sdk/internal/wire"
)

// ackRouter permits one outstanding write per request ID on this socket.
// A nil entry absorbs a late ACK and prevents reuse until then.
type ackRouter struct {
	mu      sync.Mutex
	waiting map[string]*ackWaiter
}

type ackWaiter struct {
	reqID    string
	ack      chan wire.Frame
	released chan struct{} // allocated only on contention, under the router lock
}

// register returns a new waiter, a signal to retry, or two nils if the
// connection must be replaced because a late ACK could match the new write.
func (r *ackRouter) register(reqID string) (*ackWaiter, <-chan struct{}) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if w, ok := r.waiting[reqID]; ok {
		if w == nil {
			return nil, nil
		}
		if w.released == nil {
			w.released = make(chan struct{})
		}
		return nil, w.released
	}
	if r.waiting == nil {
		r.waiting = make(map[string]*ackWaiter)
	}
	w := &ackWaiter{reqID: reqID, ack: make(chan wire.Frame, 1)}
	r.waiting[reqID] = w
	return w, nil
}

func (r *ackRouter) deliver(f wire.Frame) {
	r.mu.Lock()
	defer r.mu.Unlock()
	id := f.Headers.ReqID
	w := r.waiting[id]
	delete(r.waiting, id)
	if w != nil {
		w.ack <- f
		w.release()
	}
}

func (w *ackWaiter) release() {
	if w.released != nil {
		close(w.released)
	}
}

// abandon stops waiting and returns an ACK that won the race with
// cancellation, if any. A tombstone keeps the ID reserved for a late ACK.
func (r *ackRouter) abandon(w *ackWaiter, tombstone bool) *wire.Frame {
	r.mu.Lock()
	defer r.mu.Unlock()
	select {
	case f := <-w.ack:
		return &f
	default:
	}
	w.release()
	if tombstone {
		r.waiting[w.reqID] = nil
	} else {
		delete(r.waiting, w.reqID)
	}
	return nil
}
