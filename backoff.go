package youdubot

import (
	"math/rand/v2"
	"time"
)

const (
	// For the first fastRetries attempts, back off exponentially over 1, 2, 4 ... 30 seconds; after that,
	// retry every 4 to 6 minutes.
	fastRetries = 10
	// stableSession is how long a connection must last to count as stable. Backoff restarts only after a stable
	// connection drops, which avoids a tight reconnect loop when the server disconnects right after authentication.
	stableSession = time.Minute
)

func retryDelay(attempt int) time.Duration {
	if attempt >= fastRetries {
		return 4*time.Minute + rand.N(2*time.Minute)
	}
	delay := min(30*time.Second, time.Second<<attempt)
	jitter := delay / 5
	return delay - jitter + rand.N(jitter)
}
