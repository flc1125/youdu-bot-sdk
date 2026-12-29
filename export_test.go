package youdubot

import "time"

// SetBackoff replaces the reconnect backoff policy before the client starts.
func SetBackoff(c *Client, backoff func(attempt int) time.Duration) {
	c.backoff = backoff
}

// expect reserves an uncontended ID for tests that do not need to wait.
func (r *ackRouter) expect(id string) *ackWaiter {
	w, _ := r.register(id)
	return w
}
