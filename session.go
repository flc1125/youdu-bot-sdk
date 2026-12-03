package youdubot

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"
)

type session struct {
	conn   *websocket.Conn
	auth   authentication
	ctx    context.Context
	cancel context.CancelCauseFunc

	mu      sync.Mutex
	pending map[string]chan responseFrame
}

func (c *Client) connect(ctx context.Context, previous authentication) (*session, []responseFrame, error) {
	dialCtx, cancelDial := context.WithTimeout(ctx, connect_timeout)
	// websocket.Dial 管理握手响应的 Body。连接成功后，由会话负责关闭连接。
	conn, _, err := websocket.Dial(dialCtx, c.endpoint, &websocket.DialOptions{HTTPClient: c.http})
	cancelDial()
	if err != nil {
		return nil, nil, fmt.Errorf("youdubot: connect: %w", err)
	}
	conn.SetReadLimit(max_frame_bytes)

	authCtx, cancelAuth := context.WithTimeout(ctx, connect_timeout)
	defer cancelAuth()
	auth, early, err := c.authenticate(authCtx, conn, previous)
	if err != nil {
		return nil, nil, errors.Join(err, closeSocket(conn))
	}
	sessionCtx, cancel := context.WithCancelCause(ctx)
	return &session{
		conn: conn, auth: auth, ctx: sessionCtx, cancel: cancel,
		pending: make(map[string]chan responseFrame),
	}, early, nil
}

func (c *Client) authenticate(ctx context.Context, conn *websocket.Conn, previous authentication) (authentication, []responseFrame, error) {
	command := cmd_subscribe
	body := map[string]string{"botId": c.config.BotID, "secret": c.config.Secret}
	if previous.Token != "" {
		command = cmd_reconnect
		body = map[string]string{"token": previous.Token}
	}
	reqID, err := newRequestID(command)
	if err != nil {
		return authentication{}, nil, err
	}
	if err := wsjson.Write(ctx, conn, requestFrame{command, frameHeaders{RequestID: reqID}, body}); err != nil {
		return authentication{}, nil, fmt.Errorf("youdubot: write %s: %w", command, err)
	}

	var early []responseFrame
	for {
		var f responseFrame
		if err := wsjson.Read(ctx, conn, &f); err != nil {
			return authentication{}, nil, fmt.Errorf("youdubot: wait for %s ACK: %w", command, err)
		}
		switch {
		case f.Command == cmd_message:
			if len(early) == cap(c.messages) {
				return authentication{}, nil, ErrMessageBufferFull
			}
			early = append(early, f)
		case f.Command != cmd_event && f.Headers.RequestID == reqID:
			auth, err := readAuthentication(command, f, previous)
			return auth, early, err
		}
	}
}

func readAuthentication(command string, f responseFrame, previous authentication) (authentication, error) {
	if err := f.ackError(command); err != nil {
		return authentication{}, err
	}
	var auth authentication
	if len(f.Body) > 0 {
		if err := json.Unmarshal(f.Body, &auth); err != nil {
			return authentication{}, fmt.Errorf("youdubot: decode %s ACK: %w", command, err)
		}
	}
	if auth.GID == "" {
		auth.GID = previous.GID
	}
	if auth.Token == "" {
		auth.Token = previous.Token
	}
	if auth.Token == "" {
		return authentication{}, fmt.Errorf("youdubot: %s ACK has no token", command)
	}
	return auth, nil
}

func (c *Client) runSession(active *session, early []responseFrame) error {
	heartbeatDone := make(chan struct{})
	go func() {
		defer close(heartbeatDone)
		c.heartbeat(active)
	}()
	readErr := c.readMessages(active, early)
	active.cancel(readErr)
	closeErr := closeSocket(active.conn)
	<-heartbeatDone
	return errors.Join(context.Cause(active.ctx), closeErr)
}

func (c *Client) readMessages(active *session, early []responseFrame) error {
	for _, f := range early {
		if err := c.publish(active, f); err != nil {
			return err
		}
	}
	for {
		var f responseFrame
		if err := wsjson.Read(active.ctx, active.conn, &f); err != nil {
			return fmt.Errorf("youdubot: read frame: %w", err)
		}
		switch {
		case f.Command == cmd_message:
			if err := c.publish(active, f); err != nil {
				return err
			}
		case f.Command != cmd_event && f.Code != nil:
			active.deliverACK(f)
			if *f.Code == code_token_invalid {
				return f.ackError(f.Command)
			}
		}
	}
}

func (c *Client) publish(active *session, f responseFrame) error {
	message, err := f.textMessage(active)
	if err != nil || message.requestID == "" {
		return err
	}
	select {
	case <-active.ctx.Done():
		return active.ctx.Err()
	case c.messages <- message:
		return nil
	default:
		// 读取协程还负责 ACK 和 Pong，不能等待业务侧消费消息。
		return ErrMessageBufferFull
	}
}

func (c *Client) heartbeat(active *session) {
	ticker := time.NewTicker(c.config.HeartbeatInterval)
	defer ticker.Stop()
	for {
		select {
		case <-active.ctx.Done():
			return
		case <-ticker.C:
			ctx, cancel := context.WithTimeout(active.ctx, c.config.PongTimeout)
			err := active.conn.Ping(ctx)
			cancel()
			if err != nil {
				active.cancel(fmt.Errorf("youdubot: wait for Pong: %w", err))
				return
			}
		}
	}
}
