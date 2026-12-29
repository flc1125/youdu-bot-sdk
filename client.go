package youdubot

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"reflect"
	"sync"
	"time"

	v5 "github.com/flc1125/youdu-bot-sdk/internal/v5"
	"github.com/flc1125/youdu-bot-sdk/internal/wire"
)

const connectTimeout = 30 * time.Second

// An interface can hold a nil pointer or function even when the interface itself is non-nil.
func nilArgument(arg any) bool {
	if arg == nil {
		return true
	}
	v := reflect.ValueOf(arg)
	return (v.Kind() == reflect.Pointer || v.Kind() == reflect.Func) && v.IsNil()
}

// Client maintains the connection for one Youdu digital employee.
// It handles authentication, heartbeats, reconnects, and acknowledgments.
// Create a Client with [New]. Its methods are safe for concurrent use, and each
// Client can be started once with [Client.Run] or [Client.Start].
type Client struct {
	cfg      config
	http     *http.Client
	v5       *v5.Client
	handlers handlers
	backoff  func(attempt int) time.Duration

	mu      sync.Mutex
	started bool
	cancel  context.CancelFunc
	done    chan struct{} // nil before startup, closed after cleanup
	exitErr error         // non-nil when the connection loop stops
	conn    *conn         // the current authenticated connection
	status  Status
	changed chan struct{} // wakes callers when the connection changes or stops
}

// ConnectionState describes the current phase of a [Client].
type ConnectionState string

const (
	// StateIdle means the client has not started.
	StateIdle ConnectionState = "idle"
	// StateConnecting includes dialing and authenticating, including retries.
	StateConnecting ConnectionState = "connecting"
	// StateReady means the current connection is authenticated.
	StateReady ConnectionState = "ready"
	// StateRetryWait means the client is waiting before reconnecting.
	StateRetryWait ConnectionState = "retry_wait"
	// StateStopped means the connection loop has ended.
	StateStopped ConnectionState = "stopped"
)

// Status is a snapshot of the client state.
type Status struct {
	// State describes the current connection phase.
	State ConnectionState
	// RetryCount is the one-based number of the scheduled or active retry
	// since the last authentication. It is zero otherwise.
	RetryCount int
	// NextRetryAt is the scheduled reconnect time, or zero outside StateRetryWait.
	NextRetryAt time.Time
	// BotUserID is the bot's user ID in the organization, used to match group
	// mentions. It is separate from the Bot ID passed to [New]. The client
	// keeps the previous user ID if a reconnect response omits it.
	BotUserID string
	// OwnerUserID is the user ID of the current bot owner. It is empty when
	// disconnected or when the current authentication supplied no owner.
	OwnerUserID string
	// LastError is the most recent connection or disconnection error.
	// A successful authentication clears it.
	LastError error
	// Dropped counts callbacks discarded at the queue limit across reconnects.
	// See [WithQueueSize].
	Dropped uint64
}

// New creates a client for the digital employee identified by botID and secret.
// The baseURL argument accepts a Youdu server host name or IP address, such as
// "https://youdu.example.com:7443". The defaults are HTTPS and port 7443.
// [Client.Run] and [Client.Start] open the WebSocket. V5 queries authenticate
// independently over HTTPS on first use.
func New(baseURL, botID, secret string, opts ...Option) (*Client, error) {
	cfg, err := newConfig(baseURL, botID, secret, opts)
	if err != nil {
		return nil, err
	}
	transport := &http.Transport{
		Proxy:               http.ProxyFromEnvironment,
		TLSClientConfig:     clientTLSConfig(cfg.tls, cfg.ep.host),
		TLSHandshakeTimeout: connectTimeout,
		IdleConnTimeout:     90 * time.Second,
	}
	client := &http.Client{
		Transport: transport,
		// Never forward media or V5 credentials to a redirect target.
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	return &Client{
		cfg:     cfg,
		http:    client,
		v5:      v5.New(client, cfg.ep.http, botID, secret),
		backoff: retryDelay,
		changed: make(chan struct{}),
	}, nil
}

// WaitReady waits for an authenticated connection or until ctx is done.
// It can be called before startup or during reconnects. Once the client
// stops, WaitReady returns an error that wraps both [ErrClosed] and the
// reason the client stopped.
func (c *Client) WaitReady(ctx context.Context) error {
	_, err := c.waitConn(ctx, true)
	return err
}

// Status returns a snapshot of the current state.
func (c *Client) Status() Status {
	c.mu.Lock()
	defer c.mu.Unlock()
	s := c.status
	switch {
	case !c.started:
		s.State = StateIdle
	case c.exitErr != nil:
		s.State = StateStopped
	case c.conn != nil && c.conn.ctx.Err() == nil:
		s.State = StateReady
		s.OwnerUserID = c.conn.ownerGID
	case !s.NextRetryAt.IsZero():
		s.State = StateRetryWait
	default:
		s.State = StateConnecting
	}
	return s
}

// acquire waits for authentication only after the client has started.
func (c *Client) acquire(ctx context.Context) (*conn, error) {
	return c.waitConn(ctx, false)
}

func (c *Client) waitConn(ctx context.Context, waitForStart bool) (*conn, error) {
	for {
		c.mu.Lock()
		started, cn, exitErr, changed := c.started, c.conn, c.exitErr, c.changed
		c.mu.Unlock()
		if exitErr != nil {
			return nil, fmt.Errorf("%w: %w", ErrClosed, exitErr)
		}
		if !started && !waitForStart {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			return nil, ErrNotStarted
		}
		if cn != nil && cn.ctx.Err() == nil {
			return cn, nil
		}
		select {
		case <-changed:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
}

func (c *Client) setConn(cn *conn, err error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.conn = cn
	if cn != nil {
		c.status.BotUserID = string(cn.gid)
		c.status.RetryCount = 0
		c.status.LastError = nil
	} else if err != nil {
		c.status.LastError = err
	}
	c.notifyLocked()
}

func (c *Client) notifyLocked() {
	close(c.changed)
	c.changed = make(chan struct{})
}

func (c *Client) dropped(cmd string) {
	c.mu.Lock()
	c.status.Dropped++
	c.mu.Unlock()
	c.log(slog.LevelWarn, "youdubot: inbound queue is full, callback dropped", "cmd", cmd)
}

// identity is the authentication result kept across connections for reconnect.
type identity struct {
	token    string
	gid      wire.ID
	ownerGID string
}

func (c *Client) waitRetry(ctx context.Context, d time.Duration) error {
	deadline := time.Now().Add(d)
	c.mu.Lock()
	// Count retries since authentication independently of the capped backoff
	// index, which can span multiple short-lived sessions.
	c.status.RetryCount++
	c.status.NextRetryAt = deadline
	c.mu.Unlock()
	defer func() {
		c.mu.Lock()
		c.status.NextRetryAt = time.Time{}
		c.mu.Unlock()
	}()
	t := time.NewTimer(time.Until(deadline))
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}
