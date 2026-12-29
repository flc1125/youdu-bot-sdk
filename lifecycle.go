package youdubot

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"
)

// Run starts the client and blocks until it stops. It is equivalent to
// [Client.Start] followed by [Run.Wait].
func (c *Client) Run(ctx context.Context, h Handlers) error {
	run, err := c.Start(ctx, h)
	if err != nil {
		return err
	}
	return run.Wait()
}

// Run controls the lifetime of a client started with [Client.Start].
// Its methods are safe to call concurrently.
type Run struct {
	cancel context.CancelFunc
	done   chan struct{}
	err    error
}

// Stop requests shutdown without waiting for callbacks or cleanup. It is
// safe to call repeatedly, including from a callback. Use [Run.Wait] outside
// the callback to wait for cleanup and retrieve the exit error.
func (r *Run) Stop() { r.cancel() }

// Close calls [Run.Stop] and waits for cleanup, including active callbacks.
// Repeated calls are safe. Inside a callback, use [Run.Stop] and return.
func (r *Run) Close() {
	r.Stop()
	<-r.done
}

// Wait blocks until shutdown completes and returns the exit error, including
// [context.Canceled] when [Run.Stop] or [Run.Close] stops the client.
// A callback must return before Wait can finish.
func (r *Run) Wait() error {
	<-r.done
	return r.err
}

// Start waits for the first authenticated connection, then returns a handle
// while the client dispatches callbacks and reconnects in the background.
// The supplied context controls the entire lifetime. [WithStartupTimeout]
// limits only the first authentication, including retries.
//
// A callback can run before Start returns. To request shutdown from a
// callback, cancel ctx or call [Run.Stop] once the handle is available.
// Outside a callback, [Run.Close] also waits for cleanup. A [CodeAuthFailed]
// rejection also stops it. On startup failure Start waits for cleanup and
// returns a nil handle. Each client can start only once, even after failure.
func (c *Client) Start(ctx context.Context, h Handlers) (*Run, error) {
	c.mu.Lock()
	if c.started {
		c.mu.Unlock()
		return nil, ErrAlreadyStarted
	}
	c.started = true
	c.mu.Unlock()

	ctx, cancel := context.WithCancel(ctx)
	run := &Run{cancel: cancel, done: make(chan struct{})}
	// A successful first authentication sends one value. Closing the channel
	// without a value reports startup failure only after shutdown is complete.
	ready := make(chan struct{}, 1)
	go func() {
		c.log = startLogging(ctx, c.cfg.logger)
		d := newDispatcher(ctx, c.cfg.maxConcurrency, c.cfg.queueSize, c.log)
		run.err = c.loop(ctx, h, d, ready)
		c.stop(run.err)
		cancel()
		d.wait()
		c.log = nil
		c.http.CloseIdleConnections()
		close(run.done)
		close(ready)
	}()
	if _, ok := <-ready; !ok {
		return nil, run.err
	}
	return run, nil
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

func (c *Client) loop(ctx context.Context, h Handlers, d *dispatcher, ready chan<- struct{}) (runErr error) {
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
	for attempt := 0; ; {
		cn, early, err := c.connect(connectCtx, session, h)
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
			connectedAt := time.Now()
			err = c.serve(cn, early, d, h)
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
