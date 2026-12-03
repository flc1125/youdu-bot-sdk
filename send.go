package youdubot

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/coder/websocket/wsjson"
)

var (
	// ErrReplyExpired 表示消息不属于当前已认证的连接。
	ErrReplyExpired = errors.New("youdubot: message cannot be replied to on this connection")
	// ErrReplyInFlight 表示该回调已有一条回复正在等待 ACK。
	ErrReplyInFlight = errors.New("youdubot: a reply for this message is already in flight")
	// ErrDeliveryUnknown 表示写入已尝试，但未取得有效 ACK，消息可能已经投递。
	ErrDeliveryUnknown = errors.New("youdubot: delivery outcome is unknown")

	errConnectionClosed = errors.New("connection closed while awaiting ACK")
)

// SendText 向指定单聊或群聊主动发送文本，收到有度的成功 ACK 后返回。
func (c *Client) SendText(ctx context.Context, chat Chat, text string) error {
	if strings.TrimSpace(chat.ID) == "" || (chat.Type != ChatSingle && chat.Type != ChatGroup) {
		return errors.New("youdubot: chat ID and single or group chat type are required")
	}
	active, err := c.currentSession()
	if err != nil {
		return err
	}
	reqID, err := newRequestID(cmd_send)
	if err != nil {
		return err
	}
	return c.send(ctx, active, cmd_send, reqID, textBody{
		ChatID: chat.ID, ChatType: chat.Type, MsgType: "text", Text: textContent{Content: text},
	})
}

// ReplyText 回复当前连接收到的消息。对同一消息多次回复时，逐条等待 ACK。
func (c *Client) ReplyText(ctx context.Context, message Message, text string) error {
	active, err := c.currentSession()
	if err != nil {
		return err
	}
	if message.session != active || message.requestID == "" {
		return ErrReplyExpired
	}
	return c.send(ctx, active, cmd_respond, message.requestID, textBody{
		MsgType: "text", Text: textContent{Content: text},
	})
}

func (c *Client) send(ctx context.Context, active *session, command, reqID string, body textBody) error {
	if strings.TrimSpace(body.Text.Content) == "" {
		return errors.New("youdubot: text is required")
	}
	ctx, cancel := context.WithTimeout(ctx, c.config.AckTimeout)
	defer cancel()
	if err := ctx.Err(); err != nil {
		return err
	}
	pending, err := active.register(reqID)
	if err != nil {
		return err
	}
	defer active.unregister(reqID)

	request := requestFrame{command, frameHeaders{RequestID: reqID, Token: active.auth.Token}, body}
	if err := wsjson.Write(ctx, active.conn, request); err != nil {
		err = unknownDelivery(command, err)
		active.cancel(err)
		return err
	}

	var waitErr error
	select {
	case ack := <-pending:
		return ack.ackError(command)
	case <-ctx.Done():
		waitErr = ctx.Err()
	case <-active.ctx.Done():
		waitErr = errConnectionClosed
	}
	// ACK 和连接结束可能同时就绪，例如服务端返回 1102 后立即重连。
	select {
	case ack := <-pending:
		return ack.ackError(command)
	default:
	}
	err = unknownDelivery(command, waitErr)
	if command == cmd_respond {
		// 回复复用回调 reqId，断开旧连接可避免迟到 ACK 被下一条回复消费。
		active.cancel(err)
	}
	return err
}

func unknownDelivery(command string, err error) error {
	return fmt.Errorf("%w: %s: %w", ErrDeliveryUnknown, command, err)
}

func (s *session) register(reqID string) (chan responseFrame, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.ctx.Err() != nil {
		return nil, ErrNotReady
	}
	if _, exists := s.pending[reqID]; exists {
		return nil, ErrReplyInFlight
	}
	pending := make(chan responseFrame, 1)
	s.pending[reqID] = pending
	return pending, nil
}

func (s *session) unregister(reqID string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.pending, reqID)
}

func (s *session) deliverACK(f responseFrame) {
	s.mu.Lock()
	defer s.mu.Unlock()
	select {
	case s.pending[f.Headers.RequestID] <- f:
	default:
	}
}
