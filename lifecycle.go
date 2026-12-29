package youdubot

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"
)

// Run starts the client and blocks until it stops. It is equivalent to
// [Client.Start] followed by [Client.Wait].
func (c *Client) Run(ctx context.Context) error {
	if err := c.Start(ctx); err != nil {
		return err
	}
	return c.Wait()
}

// Start waits for the first authenticated connection, then returns while the
// client dispatches callbacks and reconnects in the background. The context
// controls the entire lifetime. [WithStartupTimeout] limits only the first
// authentication, including retries.
//
// A callback can run before Start returns. To stop the client from a callback,
// cancel ctx. A [CodeAuthFailed] rejection also stops it. If startup fails,
// Start returns the error after cleanup. Each client can start only once,
// even after failure.
func (c *Client) Start(ctx context.Context) error {
	c.mu.Lock()
	if c.started {
		c.mu.Unlock()
		return ErrAlreadyStarted
	}
	ctx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	c.started, c.cancel, c.done = true, cancel, done
	c.mu.Unlock()

	// A successful first authentication sends one value. Closing the channel
	// without a value reports startup failure only after shutdown is complete.
	ready := make(chan struct{}, 1)
	go func() {
		c.log = startLogging(ctx, c.cfg.logger)
		d := newDispatcher(ctx, c.cfg.maxConcurrency, c.cfg.queueSize, c.alert)
		c.stop(c.loop(ctx, d, ready))
		cancel()
		d.wait()
		c.log = nil
		c.http.CloseIdleConnections()
		close(done)
		close(ready)
	}()
	if _, ok := <-ready; !ok {
		return c.Wait()
	}
	return nil
}

// Wait blocks until the client has stopped, including active callbacks, and
// returns the reason. That is [context.Canceled] after [Client.Close] or
// cancellation of the context passed to [Client.Start]. Before startup it returns
// [ErrNotStarted]. Do not call it from a callback, which would wait for itself.
func (c *Client) Wait() error {
	c.mu.Lock()
	done := c.done
	c.mu.Unlock()
	if done == nil {
		return ErrNotStarted
	}
	<-done
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.exitErr
}

// Close stops the client and waits for cleanup, including active callbacks.
// It returns nil after a requested stop, or the error that had already stopped
// the client. It does nothing before startup. Repeated calls are safe. Do not
// call it from a callback, which would wait for itself. Cancel the context
// passed to [Client.Start] there.
func (c *Client) Close() error {
	c.mu.Lock()
	cancel := c.cancel
	c.mu.Unlock()
	if cancel == nil {
		return nil
	}
	cancel()
	if err := c.Wait(); !errors.Is(err, context.Canceled) {
		return err
	}
	return nil
}

// Publish the exit error before waiting for callbacks. A handler may itself
// be waiting for a connection to become available.
func (c *Client) stop(err error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.conn, c.exitErr = nil, err
	c.status.RetryCount = 0
	c.notifyLocked()
}

func (c *Client) loop(ctx context.Context, d *dispatcher, ready chan<- struct{}) (runErr error) {
	connectCtx := ctx
	var stopTimeout context.CancelFunc
	if c.cfg.startupTimeout > 0 {
		connectCtx, stopTimeout = context.WithTimeout(ctx, c.cfg.startupTimeout)
		defer stopTimeout()
	}
	defer func() {
		if ready != nil && runErr == context.DeadlineExceeded && ctx.Err() == nil {
			runErr = fmt.Errorf("youdubot: startup: %w", runErr)
			if last := c.Status().LastError; last != nil {
				runErr = fmt.Errorf("%w (last connection error: %w)", runErr, last)
			}
		}
	}()

	var session identity
	var warned bool
	for attempt := 0; ; {
		cn, early, err := c.connect(connectCtx, session)
		if connectCtx.Err() != nil {
			if cn != nil {
				_ = cn.ws.CloseNow()
			}
			return connectCtx.Err()
		}
		if err == nil {
			// The authenticated socket outlives the startup deadline.
			cn.ctx, cn.cancel = context.WithCancelCause(ctx)
			session = cn.identity
			c.setConn(cn, nil)
			if ready != nil {
				if stopTimeout != nil {
					stopTimeout()
				}
				connectCtx = ctx
				ready <- struct{}{}
				ready = nil
			}
			c.log.write(slog.LevelInfo, "youdubot: authenticated", "bot_gid", cn.gid)
			if cn.gid == "" && c.handlers.message != nil && !warned {
				warned = true
				c.alert(slog.LevelWarn, "youdubot: server supplied no bot user ID, so group mentions go to OnAmbient instead of OnMessage")
			}
			connectedAt := time.Now()
			err = c.serve(cn, early, d)
			if time.Since(connectedAt) >= stableSession {
				attempt = 0
			}
			if ctx.Err() != nil {
				return ctx.Err()
			}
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
		c.log.write(slog.LevelWarn, "youdubot: disconnected", "error", err, "retry_in", delay)
		if err := c.waitRetry(connectCtx, delay); err != nil {
			return err
		}
	}
}
