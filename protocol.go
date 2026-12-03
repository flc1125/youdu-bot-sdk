package youdubot

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"time"
)

const (
	cmd_subscribe      = "subscribe"
	cmd_reconnect      = "reconnect"
	cmd_message        = "msg_callback"
	cmd_event          = "event_callback"
	cmd_respond        = "respond_msg"
	cmd_send           = "send_msg"
	code_auth_failed   = 1101
	code_token_invalid = 1102
)

// ChatType 是有度会话类型，主动发消息时必须明确指定。
type ChatType string

const (
	// ChatSingle 表示单聊。
	ChatSingle ChatType = "single"
	// ChatGroup 表示群聊。
	ChatGroup ChatType = "group"
)

// Chat 标识消息所属会话，单聊 ID 为用户 ID，群聊 ID 为群会话 ID。
type Chat struct {
	ID   string
	Type ChatType
}

// Sender 是有度回调中的发送者信息。
type Sender struct {
	UserID  string
	Account string
	Name    string
}

// Message 是数字员工收到的一条文本消息。
type Message struct {
	ID     string
	Chat   Chat
	Sender Sender
	Text   string
	// Mentioned 表示群消息的原生 @ 列表中包含机器人。
	Mentioned bool

	session   *session
	requestID string
}

// ProtocolError 表示有度用非零 errCode 明确拒绝请求。
type ProtocolError struct {
	Command string
	Code    int
	Message string
}

// Error 返回有度拒绝的命令及错误原因。
func (e *ProtocolError) Error() string {
	return fmt.Sprintf("youdubot: %s rejected (%d): %s", e.Command, e.Code, e.Message)
}

type wireID string

func (id *wireID) UnmarshalJSON(data []byte) error {
	if len(data) > 0 && data[0] == '"' {
		var value string
		if err := json.Unmarshal(data, &value); err != nil {
			return err
		}
		*id = wireID(value)
		return nil
	}
	// 保留整数 ID 的原始表示，避免转成 float64 时丢失精度。
	var number json.Number
	if err := json.Unmarshal(data, &number); err != nil {
		return err
	}
	*id = wireID(number)
	return nil
}

type authentication struct {
	Token string `json:"token"`
	GID   wireID `json:"gid"`
}

type frameHeaders struct {
	RequestID string `json:"reqId"`
	Token     string `json:"token,omitempty"`
}

type requestFrame struct {
	Command string       `json:"cmd"`
	Headers frameHeaders `json:"headers"`
	Body    any          `json:"body"`
}

type responseFrame struct {
	Command string          `json:"cmd"`
	Headers frameHeaders    `json:"headers"`
	Body    json.RawMessage `json:"body"`
	Code    *int            `json:"errCode"`
	Message string          `json:"errMsg"`
}

func (f responseFrame) ackError(command string) error {
	if f.Code == nil {
		return fmt.Errorf("youdubot: %s ACK has no errCode", command)
	}
	if *f.Code != 0 {
		return &ProtocolError{Command: command, Code: *f.Code, Message: f.Message}
	}
	return nil
}

type textContent struct {
	Content string `json:"content"`
}

type textBody struct {
	ChatID   string      `json:"chatId,omitempty"`
	ChatType ChatType    `json:"chatType,omitempty"`
	MsgType  string      `json:"msgType"`
	Text     textContent `json:"text"`
}

func (f responseFrame) textMessage(active *session) (Message, error) {
	var body struct {
		ID       wireID       `json:"msgId"`
		ChatID   wireID       `json:"chatId"`
		ChatType ChatType     `json:"chatType"`
		Text     *textContent `json:"text"`
		From     struct {
			UserID  wireID `json:"userId"`
			Account string `json:"account"`
			Name    string `json:"name"`
		} `json:"from"`
		Raw struct {
			Decoded struct {
				AtUser []json.RawMessage `json:"atUser"`
			} `json:"decoded"`
		} `json:"raw"`
	}
	if err := json.Unmarshal(f.Body, &body); err != nil {
		return Message{}, fmt.Errorf("youdubot: decode message callback: %w", err)
	}
	if body.Text == nil || body.Text.Content == "" {
		return Message{}, nil
	}
	if f.Headers.RequestID == "" {
		return Message{}, errors.New("youdubot: message callback has no reqId")
	}
	return Message{
		ID:        string(body.ID),
		Chat:      Chat{ID: string(body.ChatID), Type: body.ChatType},
		Sender:    Sender{UserID: string(body.From.UserID), Account: body.From.Account, Name: body.From.Name},
		Text:      body.Text.Content,
		Mentioned: body.ChatType == ChatGroup && includesUser(body.Raw.Decoded.AtUser, active.auth.GID),
		session:   active,
		requestID: f.Headers.RequestID,
	}, nil
}

func includesUser(mentions []json.RawMessage, gid wireID) bool {
	if gid == "" {
		return false
	}
	for _, mention := range mentions {
		var id wireID
		if err := json.Unmarshal(mention, &id); err == nil && id == gid {
			return true
		}
	}
	return false
}

func newRequestID(command string) (string, error) {
	var suffix [8]byte
	if _, err := rand.Read(suffix[:]); err != nil {
		return "", fmt.Errorf("youdubot: generate request ID: %w", err)
	}
	return fmt.Sprintf("%s_%d_%s", command, time.Now().UnixMilli(), hex.EncodeToString(suffix[:])), nil
}
