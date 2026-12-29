package youdubot

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"sync"
	"time"

	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"

	"github.com/flc1125/youdu-bot-sdk/internal/wire"
)

// conn is an authenticated WebSocket connection. Its ctx is canceled when the connection ends, with the disconnect reason as the cause.
type conn struct {
	identity
	ws        *websocket.Conn
	ctx       context.Context
	cancel    context.CancelCauseFunc
	acks      ackRouter
	closeOnce sync.Once
}

func (cn *conn) close(cause error) {
	cn.closeOnce.Do(func() {
		cn.cancel(cause)
		_ = cn.ws.CloseNow()
	})
}

// request may switch connections before a write. Once a write is attempted,
// its result is final, including when another request forces a reconnect.
func (c *Client) request(ctx context.Context, cmd, reqID string, body wire.Outbound) (Receipt, *DeliveryError) {
	for {
		cn, err := c.acquire(ctx)
		if err != nil {
			return Receipt{}, notAttempted(err)
		}
		if err := ctx.Err(); err != nil {
			return Receipt{}, notAttempted(err)
		}
		w, busy := cn.acks.register(reqID)
		if busy != nil {
			select {
			case <-ctx.Done():
				return Receipt{}, notAttempted(ctx.Err())
			case <-cn.ctx.Done():
			case <-busy:
			}
			continue
		}
		if w == nil {
			cn.close(errors.New("youdubot: pending reply ACKs require a new connection"))
			continue
		}
		return cn.roundTrip(ctx, cmd, w, body, c.cfg.ackTimeout)
	}
}

// roundTrip sends a request and waits for its ACK. timeout covers both the write and the wait.
func (cn *conn) roundTrip(ctx context.Context, cmd string, w *ackWaiter, body wire.Outbound, timeout time.Duration) (Receipt, *DeliveryError) {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	if err := ctx.Err(); err != nil {
		cn.acks.abandon(w, false)
		return Receipt{}, notAttempted(err)
	}
	unknown := func(cause error) *DeliveryError {
		return &DeliveryError{Outcome: OutcomeUnknown, RequestID: w.reqID, Part: 1, Err: deliveryUnknown(cmd, cause)}
	}
	req := wire.Request{Cmd: cmd, Headers: wire.Headers{ReqID: w.reqID, Token: cn.token}, Body: body}
	if err := wsjson.Write(ctx, cn.ws, req); err != nil {
		failure := unknown(err)
		cn.close(failure.Err)
		if f, _ := cn.acks.abandon(w, false); f != nil {
			return acknowledged(cmd, w.reqID, *f)
		}
		return Receipt{}, failure
	}
	var cause error
	select {
	case f := <-w.ack:
		return acknowledged(cmd, w.reqID, f)
	case <-ctx.Done():
		cause = ctx.Err()
	case <-cn.ctx.Done():
		cause = fmt.Errorf("connection closed: %w", context.Cause(cn.ctx))
	}
	// Replies reuse the callback's reqId. Keep track of the pending ACK before allowing reuse.
	f, overflow := cn.acks.abandon(w, cmd == wire.CmdRespond && cn.ctx.Err() == nil)
	if f != nil {
		return acknowledged(cmd, w.reqID, *f)
	}
	if overflow {
		cn.close(errors.New("youdubot: too many pending reply ACKs"))
	}
	return Receipt{}, unknown(cause)
}

func (c *Client) connect(ctx context.Context, prev identity) (*conn, []inboundCallback, error) {
	dialCtx, cancelDial := context.WithTimeout(ctx, connectTimeout)
	ws, _, err := websocket.Dial(dialCtx, c.cfg.ep.socket, &websocket.DialOptions{HTTPClient: c.http}) //nolint:bodyclose // Dial manages the handshake response body.
	cancelDial()
	if err != nil {
		return nil, nil, fmt.Errorf("youdubot: connect: %w", err)
	}
	ws.SetReadLimit(c.cfg.maxFrameSize)

	authCtx, cancelAuth := context.WithTimeout(ctx, connectTimeout)
	defer cancelAuth()
	id, early, err := c.authenticate(authCtx, ws, prev)
	if err != nil {
		_ = ws.CloseNow()
		return nil, nil, err
	}
	return &conn{identity: id, ws: ws}, early, nil
}

// authenticate sends subscribe or reconnect and waits for the ACK. Callbacks that arrive earlier are held back,
// because telling whether a group message mentions the bot requires the gid from the ACK.
func (c *Client) authenticate(ctx context.Context, ws *websocket.Conn, prev identity) (identity, []inboundCallback, error) {
	device := c.cfg.device.wire()
	cmd, body := wire.CmdSubscribe, any(wire.Subscribe{BotID: c.cfg.botID, Secret: c.cfg.secret, Device: device})
	if prev.token != "" {
		cmd, body = wire.CmdReconnect, wire.Reconnect{Token: prev.token, Device: device}
	}
	reqID := wire.NewRequestID(cmd)
	if err := wsjson.Write(ctx, ws, wire.Request{Cmd: cmd, Headers: wire.Headers{ReqID: reqID}, Body: body}); err != nil {
		return identity{}, nil, fmt.Errorf("youdubot: send %s: %w", cmd, err)
	}
	var early startupQueue
	for {
		f, err := c.readFrame(ctx, ws)
		if err != nil {
			return identity{}, nil, fmt.Errorf("youdubot: await %s ACK: %w", cmd, err)
		}
		switch {
		case f.Cmd == wire.CmdMessage || f.Cmd == wire.CmdEvent:
			early.add(c, f)
		case f.Headers.ReqID == reqID:
			id, err := parseAuth(cmd, f, prev)
			if err != nil {
				return identity{}, nil, err
			}
			return id, early.resolve(c, id.gid), nil
		}
	}
}

// startupQueue preserves arrival order while the bot's user ID is unknown.
// Only group mentions may need the authentication ACK to choose a handler.
type startupQueue struct {
	items      []inboundCallback
	confirmed  int
	extraBytes int64
}

func (q *startupQueue) add(c *Client, f wire.Frame) {
	cb, ok := c.decodeCallback(f, "")
	if !ok {
		return
	}
	h, m := &c.handlers, cb.msg
	if m != nil && len(m.MentionedUserIDs) > 0 && (h.message == nil) != (h.ambient == nil) {
		// Keep unresolved mentions separate from confirmed callbacks. Allow
		// one frame's worth of extra candidates for small callback queues.
		if len(q.items)-q.confirmed >= c.cfg.queueSize {
			size := int64(len(f.Body) + len(cb.reqID))
			if size > c.cfg.maxFrameSize-q.extraBytes {
				c.dropped(f.Cmd)
				return
			}
			q.extraBytes += size
		}
	} else {
		if !cb.hasHandler(h) {
			return
		}
		if q.confirmed >= c.cfg.queueSize {
			c.dropped(f.Cmd)
			return
		}
		q.confirmed++
	}
	q.items = append(q.items, cb)
}

func (q *startupQueue) resolve(c *Client, gid wire.ID) []inboundCallback {
	ready := q.items[:0]
	for _, cb := range q.items {
		cmd := wire.CmdEvent
		if m := cb.msg; m != nil {
			cmd = wire.CmdMessage
			if len(m.MentionedUserIDs) > 0 {
				m.Mentioned = slices.Contains(m.MentionedUserIDs, string(gid))
				if !cb.hasHandler(&c.handlers) {
					continue
				}
			}
		}
		if len(ready) == c.cfg.queueSize {
			c.dropped(cmd)
			continue
		}
		ready = append(ready, cb)
	}
	clear(q.items[len(ready):])
	return ready
}

func parseAuth(cmd string, f wire.Frame, prev identity) (identity, error) {
	if err := ackError(cmd, f); err != nil {
		return identity{}, err
	}
	var auth wire.Auth
	if len(f.Body) > 0 {
		if err := json.Unmarshal(f.Body, &auth); err != nil {
			return identity{}, fmt.Errorf("youdubot: decode %s ACK: %w", cmd, err)
		}
	}
	// A reconnect ACK may omit token and gid; keep the values from the previous authentication.
	id := identity{token: cmp.Or(auth.Token, prev.token), gid: cmp.Or(auth.GID, prev.gid)}
	// Owner privileges must come from this ACK, even on reconnect.
	if auth.OwnerGID != "0" {
		id.ownerGID = string(auth.OwnerGID)
	}
	if id.token == "" {
		return identity{}, fmt.Errorf("youdubot: %s ACK has no token", cmd)
	}
	return id, nil
}

// serve handles every frame on a connection until it closes, and returns the reason it closed.
func (c *Client) serve(cn *conn, early []inboundCallback, d *dispatcher) error {
	var wg sync.WaitGroup
	wg.Go(func() { c.heartbeat(cn) })
	cn.close(c.receive(cn, early, d))
	wg.Wait()
	return context.Cause(cn.ctx)
}

func (c *Client) receive(cn *conn, early []inboundCallback, d *dispatcher) error {
	for _, cb := range early {
		c.dispatch(d, cb)
	}
	for {
		f, err := c.readFrame(cn.ctx, cn.ws)
		if err != nil {
			return fmt.Errorf("youdubot: read: %w", err)
		}
		if err := c.handle(cn, f, d); err != nil {
			return err
		}
	}
}

// handle must not block: the read loop also processes ACKs and Pongs, so callbacks are handed to the dispatcher.
func (c *Client) handle(cn *conn, f wire.Frame, d *dispatcher) error {
	switch f.Cmd {
	case wire.CmdMessage, wire.CmdEvent:
		if cb, ok := c.decodeCallback(f, cn.gid); ok {
			c.dispatch(d, cb)
		}
	default:
		if f.Code == nil {
			return nil
		}
		cn.acks.deliver(f)
		if *f.Code == wire.CodeTokenInvalid {
			// The waiter knows its command. Keep server-supplied frame fields
			// out of the separate disconnect error logged by Run.
			return ackError("session", f)
		}
	}
	return nil
}

// readFrame reads the next decodable frame. A malformed frame is logged and skipped without affecting the connection.
func (c *Client) readFrame(ctx context.Context, ws *websocket.Conn) (wire.Frame, error) {
	for {
		_, data, err := ws.Read(ctx)
		if err != nil {
			return wire.Frame{}, err
		}
		var f wire.Frame
		if err := json.Unmarshal(data, &f); err != nil {
			c.log(slog.LevelWarn, "youdubot: ignored malformed frame")
			continue
		}
		// Ignore unregistered callbacks before they can fill either queue,
		// including the one used while waiting for authentication.
		if !c.handlers.wants(f.Cmd) {
			continue
		}
		return f, nil
	}
}

func (c *Client) heartbeat(cn *conn) {
	ticker := time.NewTicker(c.cfg.heartbeat)
	defer ticker.Stop()
	for {
		select {
		case <-cn.ctx.Done():
			return
		case <-ticker.C:
			ctx, cancel := context.WithTimeout(cn.ctx, c.cfg.pongTimeout)
			err := cn.ws.Ping(ctx)
			cancel()
			if err != nil {
				cn.close(fmt.Errorf("youdubot: await Pong: %w", err))
				return
			}
		}
	}
}
