package youdubot

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"sync"
	"time"

	"github.com/flc1125/youdu-bot-sdk/internal/wire"
)

const connectTimeout = 30 * time.Second

// Client maintains the connection for one Youdu digital employee.
// It handles authentication, heartbeats, reconnects, and acknowledgments.
// Create a Client with [New]. Its methods are safe for concurrent use, and each
// Client can be started once with [Client.Run].
type Client struct {
	cfg     config
	http    *http.Client
	log     *slog.Logger
	backoff func(attempt int) time.Duration

	mu      sync.Mutex
	started bool
	exitErr error // non-nil after Run returns
	conn    *conn // the current authenticated connection
	status  Status
	changed chan struct{} // closed and replaced on every state change
}

// Status is a snapshot of the client state.
type Status struct {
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
// [Client.Run] establishes the network connection.
func New(baseURL, botID, secret string, opts ...Option) (*Client, error) {
	cfg, err := newConfig(baseURL, botID, secret, opts)
	if err != nil {
		return nil, err
	}
	transport := &http.Transport{
		Proxy:               http.ProxyFromEnvironment,
		TLSClientConfig:     clientTLSConfig(cfg.tls, cfg.ep.host),
		TLSHandshakeTimeout: connectTimeout,
	}
	return &Client{
		cfg: cfg,
		http: &http.Client{
			Transport: transport,
			// The media API authenticates with x-token, which net/http does not strip when following redirects.
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		},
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
	if h == nil {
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
		if err := sleep(ctx, delay); err != nil {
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
	if s.Ready {
		s.OwnerGID = c.conn.ownerGID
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

func sleep(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}
