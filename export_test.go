package youdubot

import "time"

// SetBackoff replaces the reconnect backoff policy. It must be called before Run.
func SetBackoff(c *Client, backoff func(attempt int) time.Duration) {
	c.backoff = backoff
}
