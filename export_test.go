package youdubot

import "time"

// SetBackoff replaces the reconnect backoff policy before the client starts.
func SetBackoff(c *Client, backoff func(attempt int) time.Duration) {
	c.backoff = backoff
}
