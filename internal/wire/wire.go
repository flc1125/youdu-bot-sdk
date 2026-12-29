// Package wire defines the Youdu digital employee WebSocket, media and V5 query formats.
package wire

import (
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"
)

const (
	// CmdSubscribe starts a session using bot credentials.
	CmdSubscribe = "subscribe"
	// CmdReconnect resumes a session using an existing token.
	CmdReconnect = "reconnect"
	// CmdMessage delivers an incoming message callback.
	CmdMessage = "msg_callback"
	// CmdEvent delivers an incoming session event callback.
	CmdEvent = "event_callback"
	// CmdRespond replies to a message callback.
	CmdRespond = "respond_msg"
	// CmdSend sends a new message to a chat.
	CmdSend = "send_msg"
)

const (
	// CodeOK indicates a successful acknowledgment.
	CodeOK = 0
	// CodeAuthFailed indicates rejected bot credentials.
	CodeAuthFailed = 1101
	// CodeTokenInvalid indicates a rejected session token.
	CodeTokenInvalid = 1102
	// CodeContextMissing means the server no longer has the reply context.
	CodeContextMissing = 1202
)

// Headers are shared by all frames.
type Headers struct {
	ReqID string `json:"reqId"`
	Token string `json:"token,omitempty"`
}

// Request is a frame sent by the client.
type Request struct {
	Cmd     string  `json:"cmd"`
	Headers Headers `json:"headers"`
	Body    any     `json:"body"`
}

// Frame is a frame sent by the server: either a callback or the ACK of a request.
type Frame struct {
	Cmd     string          `json:"cmd"`
	Headers Headers         `json:"headers"`
	Body    json.RawMessage `json:"body"`
	Code    *int            `json:"errCode"`
	Msg     string          `json:"errMsg"`
}

// Device holds the host attributes reported during authentication.
type Device struct {
	DisplayName     string `json:"displayName,omitempty"`
	Platform        string `json:"platform,omitempty"`
	DeviceFamily    string `json:"deviceFamily,omitempty"`
	ModelIdentifier string `json:"modelIdentifier,omitempty"`
	Version         string `json:"version,omitempty"`
}

// Subscribe is the body of the first authentication.
type Subscribe struct {
	BotID  string `json:"botId"`
	Secret string `json:"secret"`
	Device
}

// Reconnect is the body that resumes a session with a token.
type Reconnect struct {
	Token string `json:"token"`
	Device
}

// Auth is the body of an authentication ACK.
type Auth struct {
	Token    string     `json:"token"`
	GID      ID         `json:"gid"`
	OwnerGID OptionalID `json:"ownerGid"`
}

// Delivery carries optional message identifiers from a successful send or reply ACK.
type Delivery struct {
	MsgID  OptionalID `json:"msgId"`
	MsgUID OptionalID `json:"msgUid"`
}

// Message is the body of a [CmdMessage] callback.
type Message struct {
	MsgUID     OptionalID      `json:"msgUid"`
	MsgID      ID              `json:"msgId"`
	ChatID     ID              `json:"chatId"`
	ChatType   json.RawMessage `json:"chatType"`
	MsgType    ID              `json:"msgType"`
	CreateTime Int             `json:"createTime"`
	From       struct {
		UserID  ID     `json:"userId"`
		Account string `json:"account"`
		Name    string `json:"name"`
	} `json:"from"`
	Text  *Text           `json:"text"`
	Image json.RawMessage `json:"image"`
	File  json.RawMessage `json:"file"`
	Audio json.RawMessage `json:"audio"`
	Video json.RawMessage `json:"video"`
	Media Nodes           `json:"media"`
	Raw   struct {
		Decoded Decoded         `json:"decoded"`
		Push    json.RawMessage `json:"push"`
	} `json:"raw"`
}

// Event is the body of a [CmdEvent] callback. It accepts camel-case and
// snake-case field names.
type Event struct {
	Version         Int        `json:"version"`
	CreateTime      Int        `json:"createTime"`
	CreateTimeSnake Int        `json:"create_time"`
	EventType       string     `json:"eventType"`
	EventTypeSnake  string     `json:"event_type"`
	SessionID       ID         `json:"sessionId"`
	SessionIDSnake  ID         `json:"session_id"`
	Data            *EventData `json:"data"`
}

// EventData is the session snapshot carried by a session event.
type EventData struct {
	Type            string        `json:"type"`
	Title           string        `json:"title"`
	OldSession      *EventSession `json:"oldSession"`
	OldSessionSnake *EventSession `json:"old_session"`
}

// EventSession is the session snapshot from before a change.
type EventSession struct {
	Title string `json:"title"`
}

// Text is a text node.
type Text struct {
	Content string `json:"content"`
}

// Media is a media node, shared by inbound callbacks, outbound messages and upload results.
type Media struct {
	Kind        string `json:"kind,omitempty"`
	MediaID     ID     `json:"mediaId"`
	Name        string `json:"name,omitempty"`
	Size        Int    `json:"size,omitempty"`
	Width       Int    `json:"width,omitempty"`
	Height      Int    `json:"height,omitempty"`
	Duration    Int    `json:"duration,omitempty"`
	ContentType string `json:"contentType,omitempty"`
}

// Outbound is the body of [CmdSend] and [CmdRespond] requests. Replies omit
// the chat fields.
type Outbound struct {
	ChatID   string `json:"chatId,omitempty"`
	ChatType string `json:"chatType,omitempty"`
	MsgType  string `json:"msgType"`
	Text     *Text  `json:"text,omitempty"`
	Image    *Media `json:"image,omitempty"`
	File     *Media `json:"file,omitempty"`
	Audio    *Media `json:"audio,omitempty"`
	Video    *Media `json:"video,omitempty"`
}

// Upload is the response of the upload API. Older servers nest the fields under data.
type Upload struct {
	Media
	Data *Media `json:"data"`
	Code *int   `json:"errCode"`
	Msg  string `json:"errMsg"`
}

// ID accepts a string or integer identifier. Integers keep their original literal so no precision is lost through float64.
type ID string

// UnmarshalJSON implements [json.Unmarshaler].
func (id *ID) UnmarshalJSON(data []byte) error {
	switch {
	case bytes.Equal(data, []byte("null")):
		*id = ""
		return nil
	case len(data) > 0 && data[0] == '"':
		var s string
		if err := json.Unmarshal(data, &s); err != nil {
			return err
		}
		*id = ID(s)
		return nil
	}
	var n json.Number
	if err := json.Unmarshal(data, &n); err != nil {
		return errors.New("wire: ID must be a string or number")
	}
	*id = ID(n)
	return nil
}

// Int accepts an int64. An empty string and null decode as 0. Decimal and
// exponent notation must give an exact integer with magnitude below 2^53.
type Int int64

// UnmarshalJSON implements [json.Unmarshaler].
func (n *Int) UnmarshalJSON(data []byte) error {
	var id ID
	if err := id.UnmarshalJSON(data); err != nil {
		return err
	}
	if id == "" {
		*n = 0
		return nil
	}
	if v, err := strconv.ParseInt(string(id), 10, 64); err == nil {
		*n = Int(v)
		return nil
	}
	v, ok := decimalInt(string(id))
	if !ok {
		return errors.New("wire: expected an integer")
	}
	*n = Int(v)
	return nil
}

// decimalInt shifts the decimal point using digits so a fraction cannot
// round to an integer or underflow to zero.
func decimalInt(s string) (int64, bool) {
	var exponent int64
	if i := strings.IndexAny(s, "eE"); i >= 0 {
		var err error
		exponent, err = strconv.ParseInt(s[i+1:], 10, 32)
		if err != nil {
			return 0, false
		}
		s = s[:i]
	}
	negative := strings.HasPrefix(s, "-")
	if negative || strings.HasPrefix(s, "+") {
		s = s[1:]
	}
	whole, fraction, _ := strings.Cut(s, ".")
	digits := whole + fraction
	if digits == "" || strings.Trim(digits, "0123456789") != "" {
		return 0, false
	}
	digits = strings.TrimLeft(digits, "0")
	if digits == "" {
		return 0, true
	}
	width := int64(len(digits)-len(fraction)) + exponent
	digits = strings.TrimRight(digits, "0")
	// Every significant digit must be left of the point. Bound the width
	// before padding, even when the input has a very large exponent.
	if width < int64(len(digits)) || width > 16 {
		return 0, false
	}
	v, err := strconv.ParseInt(digits+strings.Repeat("0", int(width)-len(digits)), 10, 64)
	if negative {
		v = -v
	}
	return v, err == nil && v > -(1<<53) && v < 1<<53
}

// NewRequestID returns a request ID in the official plugin's format: <prefix>_<unix millis>_<random hex>.
func NewRequestID(prefix string) string {
	var suffix [4]byte
	_, _ = rand.Read(suffix[:]) // crypto/rand.Read never returns an error.
	return fmt.Sprintf("%s_%d_%s", prefix, time.Now().UnixMilli(), hex.EncodeToString(suffix[:]))
}
