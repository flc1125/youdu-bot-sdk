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

// FillLateACKs fills the current connection's late ACK slots for a reconnect test.
func FillLateACKs(c *Client) {
	c.mu.Lock()
	cn := c.conn
	c.mu.Unlock()
	for i := range maxLateReplyACKs {
		cn.acks.abandon(cn.acks.expect("reserved-"+strconv.Itoa(i)), true)
	}
}
