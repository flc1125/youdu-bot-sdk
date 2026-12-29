package youdubot

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"

	"github.com/flc1125/youdu-bot-sdk/internal/wire"
)

const maxFrameBytes = 1 << 20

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
func (c *Client) request(ctx context.Context, cmd, reqID string, body wire.Outbound) (DeliveryResult, error) {
	for {
		cn, err := c.acquire(ctx)
		if err != nil {
			return DeliveryResult{}, err
		}
		if err := ctx.Err(); err != nil {
			return DeliveryResult{}, err
		}
		w, busy := cn.acks.register(reqID)
		if busy != nil {
			select {
			case <-ctx.Done():
				return DeliveryResult{}, ctx.Err()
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
func (cn *conn) roundTrip(ctx context.Context, cmd string, w *ackWaiter, body wire.Outbound, timeout time.Duration) (DeliveryResult, error) {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	if err := ctx.Err(); err != nil {
		cn.acks.abandon(w, false)
		return DeliveryResult{}, err
	}
	result := DeliveryResult{Command: cmd, RequestID: w.reqID}
	req := wire.Request{Cmd: cmd, Headers: wire.Headers{ReqID: w.reqID, Token: cn.token}, Body: body}
	if err := wsjson.Write(ctx, cn.ws, req); err != nil {
		err = deliveryUnknown(cmd, err)
		cn.close(err)
		f, _ := cn.acks.abandon(w, false)
		if f != nil {
			return result.acknowledged(*f)
		}
		return result, err
	}
	var cause error
	select {
	case f := <-w.ack:
		return result.acknowledged(f)
	case <-ctx.Done():
		cause = ctx.Err()
	case <-cn.ctx.Done():
		cause = fmt.Errorf("connection closed: %w", context.Cause(cn.ctx))
	}
	// Replies reuse the callback's reqId. Keep track of the pending ACK before allowing reuse.
	f, overflow := cn.acks.abandon(w, cmd == wire.CmdRespond && cn.ctx.Err() == nil)
	if f != nil {
		return result.acknowledged(*f)
	}
	if overflow {
		cn.close(errors.New("youdubot: too many pending reply ACKs"))
	}
	return result, deliveryUnknown(cmd, cause)
}

func (c *Client) connect(ctx context.Context, prev identity, h Handlers) (*conn, []wire.Frame, error) {
	dialCtx, cancelDial := context.WithTimeout(ctx, connectTimeout)
	ws, _, err := websocket.Dial(dialCtx, c.cfg.ep.socket, &websocket.DialOptions{HTTPClient: c.http}) //nolint:bodyclose // Dial manages the handshake response body.
	cancelDial()
	if err != nil {
		return nil, nil, fmt.Errorf("youdubot: connect: %w", err)
	}
	ws.SetReadLimit(maxFrameBytes)

	authCtx, cancelAuth := context.WithTimeout(ctx, connectTimeout)
	defer cancelAuth()
	id, early, err := c.authenticate(authCtx, ws, prev, h)
	if err != nil {
		_ = ws.CloseNow()
		return nil, nil, err
	}
	return &conn{identity: id, ws: ws}, early, nil
}

// authenticate sends subscribe or reconnect and waits for the ACK. Callbacks that arrive earlier are held back,
// because telling whether a group message mentions the bot requires the gid from the ACK.
func (c *Client) authenticate(ctx context.Context, ws *websocket.Conn, prev identity, h Handlers) (identity, []wire.Frame, error) {
	device := c.cfg.device.wire()
	cmd, body := wire.CmdSubscribe, any(wire.Subscribe{BotID: c.cfg.botID, Secret: c.cfg.secret, Device: device})
	if prev.token != "" {
		cmd, body = wire.CmdReconnect, wire.Reconnect{Token: prev.token, Device: device}
	}
	reqID := wire.NewRequestID(cmd)
	if err := wsjson.Write(ctx, ws, wire.Request{Cmd: cmd, Headers: wire.Headers{ReqID: reqID}, Body: body}); err != nil {
		return identity{}, nil, fmt.Errorf("youdubot: send %s: %w", cmd, err)
	}
	var early []wire.Frame
	for {
		f, err := c.readFrame(ctx, ws, h)
		if err != nil {
			return identity{}, nil, fmt.Errorf("youdubot: await %s ACK: %w", cmd, err)
		}
		switch {
		case f.Cmd == wire.CmdMessage || f.Cmd == wire.CmdEvent:
			if len(early) < c.cfg.queueSize {
				early = append(early, f)
			} else {
				c.dropped(f.Cmd)
			}
		case f.Headers.ReqID == reqID:
			id, err := parseAuth(cmd, f, prev)
			return id, early, err
		}
	}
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
func (c *Client) serve(cn *conn, early []wire.Frame, d *dispatcher, h Handlers) error {
	var wg sync.WaitGroup
	wg.Go(func() { c.heartbeat(cn) })
	cn.close(c.receive(cn, early, d, h))
	wg.Wait()
	return context.Cause(cn.ctx)
}

func (c *Client) receive(cn *conn, early []wire.Frame, d *dispatcher, h Handlers) error {
	for _, f := range early {
		if err := c.handle(cn, f, d, h); err != nil {
			return err
		}
	}
	for {
		f, err := c.readFrame(cn.ctx, cn.ws, h)
		if err != nil {
			return fmt.Errorf("youdubot: read: %w", err)
		}
		if err := c.handle(cn, f, d, h); err != nil {
			return err
		}
	}
}

// handle must not block: the read loop also processes ACKs and Pongs, so callbacks are handed to the dispatcher.
func (c *Client) handle(cn *conn, f wire.Frame, d *dispatcher, h Handlers) error {
	switch f.Cmd {
	case wire.CmdMessage:
		m, dispatchKey, err := parseMessage(f, cn.gid)
		if err != nil {
			c.log.write(slog.LevelWarn, "youdubot: ignored malformed callback", "cmd", f.Cmd)
			return nil
		}
		in := &Incoming{
			Message: m, original: m, client: c, reqID: f.Headers.ReqID,
			senderID: m.Sender.UserID, replyChat: m.Chat, replying: make(chan struct{}, 1),
		}
		if !d.submit(dispatchKey, func(ctx context.Context) { h.Message(ctx, in) }) {
			c.dropped(f.Cmd)
		}
	case wire.CmdEvent:
		e, err := parseEvent(f)
		if err != nil {
			c.log.write(slog.LevelWarn, "youdubot: ignored malformed callback", "cmd", f.Cmd)
			return nil
		}
		if !d.submit(e.dispatchKey(), func(ctx context.Context) { h.Event(ctx, e) }) {
			c.dropped(f.Cmd)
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
func (c *Client) readFrame(ctx context.Context, ws *websocket.Conn, h Handlers) (wire.Frame, error) {
	for {
		_, data, err := ws.Read(ctx)
		if err != nil {
			return wire.Frame{}, err
		}
		var f wire.Frame
		if err := json.Unmarshal(data, &f); err != nil {
			c.log.write(slog.LevelWarn, "youdubot: ignored malformed frame")
			continue
		}
		// Ignore unregistered callbacks before they can fill either queue,
		// including the one used while waiting for authentication.
		if (f.Cmd == wire.CmdMessage && h.Message == nil) || (f.Cmd == wire.CmdEvent && h.Event == nil) {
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
