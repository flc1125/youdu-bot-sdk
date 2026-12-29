package youdubot

import (
	"strconv"
	"time"
)

// SetBackoff replaces the reconnect backoff policy before the client starts.
func SetBackoff(c *Client, backoff func(attempt int) time.Duration) {
	c.backoff = backoff
}

// expect reserves an uncontended ID for tests that do not need to wait.
func (r *ackRouter) expect(id string) *ackWaiter {
	w, _ := r.register(id)
	return w
}

// ReserveLateACKs leaves a small number of slots on the current connection
// so a reconnect test can exercise the real limit with just a few frames.
func ReserveLateACKs(c *Client, remaining int) {
	c.mu.Lock()
	cn := c.conn
	c.mu.Unlock()
	for i := range maxLateReplyACKs - remaining {
		w := cn.acks.expect("reserved-" + strconv.Itoa(i))
		cn.acks.abandon(w, true)
	}
}
