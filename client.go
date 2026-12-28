package youdubot

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"reflect"
	"sync"
	"time"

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
// Client can be started once with [Client.Run].
type Client struct {
	cfg     config
	http    *http.Client
	origin  *callbackOrigin
	queries queryAuth
	log     *slog.Logger
	backoff func(attempt int) time.Duration

	mu      sync.Mutex
	started bool
	exitErr error // non-nil after Run returns
	conn    *conn // the current authenticated connection
	status  Status
	changed chan struct{} // wakes callers when the connection changes or Run stops
}

// ConnectionState describes the current phase of [Client.Run].
type ConnectionState string

const (
	// StateIdle means Run has not started.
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
	// Ready reports whether the client currently has an authenticated connection.
	Ready bool
	// BotGID is the bot's user ID in the organization, from the most recent authentication.
	BotGID string
	// OwnerGID is the user ID of the current bot owner. It is empty when
	// disconnected or when the current authentication supplied no owner.
	OwnerGID string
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
// [Client.Run] opens the WebSocket. V5 queries authenticate independently
// over HTTPS on first use.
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
	return &Client{
		cfg: cfg,
		http: &http.Client{
			Transport: transport,
			// Never forward media or V5 credentials to a redirect target.
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		},
		origin:  new(callbackOrigin),
		queries: queryAuth{gate: make(chan struct{}, 1)},
		log:     cfg.logger,
		backoff: retryDelay,
		changed: make(chan struct{}),
	}, nil
}

// Run connects to Youdu, dispatches callbacks to h, and reconnects after disconnects.
//
// Callbacks from the same chat run one at a time in arrival order. Different
// chats can run concurrently, up to the limit set by [WithMaxConcurrency].
//
// Run stops when ctx is done or the server rejects the credentials with
// [CodeAuthFailed]. During shutdown, Run cancels the callback context and
// waits for active callbacks to return. A second start returns [ErrAlreadyStarted].
func (c *Client) Run(ctx context.Context, h Handler) (runErr error) {
	if nilArgument(h) {
		return errors.New("youdubot: Run requires a Handler")
	}
	c.mu.Lock()
	if c.started {
		c.mu.Unlock()
		return ErrAlreadyStarted
	}
	c.started = true
	c.mu.Unlock()

	handlerCtx, cancelHandlers := context.WithCancel(ctx)
	d := newDispatcher(handlerCtx, c.cfg.maxConcurrency, c.cfg.queueSize, c.log)
	defer func() {
		c.mu.Lock()
		c.conn, c.exitErr = nil, runErr
		c.status.RetryCount = 0
		c.notifyLocked()
		c.mu.Unlock()
		cancelHandlers()
		d.wait()
		c.http.CloseIdleConnections()
	}()

	var session identity
	for attempt := 0; ; {
		cn, early, err := c.connect(ctx, session)
		if err == nil {
			session = cn.identity
			c.setConn(cn, nil)
			c.log.Info("youdubot: authenticated", "bot_gid", cn.gid)
			connectedAt := time.Now()
			err = c.serve(cn, early, d, h)
			if time.Since(connectedAt) >= stableSession {
				attempt = 0
			}
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		c.setConn(nil, err)
		if perr, ok := errors.AsType[*ProtocolError](err); ok {
			if perr.Code == CodeAuthFailed {
				return err
			}
			if cn == nil || perr.Code == CodeTokenInvalid {
				session.token = ""
			}
		}
		delay := c.backoff(attempt)
		attempt = min(attempt+1, fastRetries)
		c.log.Warn("youdubot: disconnected", "error", err, "retry_in", delay)
		if err := c.waitRetry(ctx, delay); err != nil {
			return err
		}
	}
}

// WaitReady waits for an authenticated connection or until ctx is done.
// After [Client.Run] stops, WaitReady returns [ErrClosed] wrapping the exit error.
func (c *Client) WaitReady(ctx context.Context) error {
	_, err := c.acquire(ctx)
	return err
}

// Status returns a snapshot of the current state.
func (c *Client) Status() Status {
	c.mu.Lock()
	defer c.mu.Unlock()
	s := c.status
	s.Ready = c.conn != nil && c.conn.ctx.Err() == nil
	switch {
	case !c.started:
		s.State = StateIdle
	case c.exitErr != nil:
		s.State = StateStopped
	case s.Ready:
		s.State = StateReady
		s.OwnerGID = c.conn.ownerGID
	case !s.NextRetryAt.IsZero():
		s.State = StateRetryWait
	default:
		s.State = StateConnecting
	}
	return s
}

// acquire returns the current authenticated connection, waiting until ctx is done if none is ready.
func (c *Client) acquire(ctx context.Context) (*conn, error) {
	for {
		c.mu.Lock()
		cn, exitErr, changed := c.conn, c.exitErr, c.changed
		c.mu.Unlock()
		if exitErr != nil {
			return nil, fmt.Errorf("%w: %w", ErrClosed, exitErr)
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
		c.status.BotGID = string(cn.gid)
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
	c.log.Warn("youdubot: inbound queue is full, callback dropped", "cmd", cmd)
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
