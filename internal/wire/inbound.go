package wire

import (
	"encoding/json"
	"strings"
)

// OptionalID ignores malformed metadata so a bad UID cannot hide a
// revocation or prevent the rest of a callback from reaching the handler.
type OptionalID string

// UnmarshalJSON implements [json.Unmarshaler].
func (id *OptionalID) UnmarshalJSON(data []byte) error {
	var value ID
	if err := value.UnmarshalJSON(data); err != nil {
		*id = ""
		return nil
	}
	*id = OptionalID(strings.TrimSpace(string(value)))
	return nil
}

// PushMessage contains the original envelope's metadata, when available.
type PushMessage struct {
	MsgType ID         `json:"msgType"`
	MsgUID  OptionalID `json:"msgUid"`
}

// Pushed reads raw.push.Msg independently of the normalized callback.
func (m *Message) Pushed() PushMessage {
	var push struct {
		Msg PushMessage `json:"Msg"`
	}
	if len(m.Raw.Push) == 0 || json.Unmarshal(m.Raw.Push, &push) != nil {
		return PushMessage{}
	}
	return push.Msg
}

// IsRevoke recognizes both native revocation codes and the normalized name.
func IsRevoke(kind ID) bool {
	return kind == "20" || kind == "31" || strings.EqualFold(string(kind), "revoke")
}

// Nodes keeps optional arrays as individual JSON values. Malformed elements
// are handled independently, and a non-array does not discard the callback.
type Nodes []json.RawMessage

// UnmarshalJSON implements [json.Unmarshaler].
func (n *Nodes) UnmarshalJSON(data []byte) error {
	if len(data) == 0 || data[0] != '[' {
		*n = nil
		return nil
	}
	return json.Unmarshal(data, (*[]json.RawMessage)(n))
}

// Decoded is the native message inside raw.decoded.
type Decoded struct {
	MsgType   ID              `json:"msgType"`
	AtUser    Nodes           `json:"atUser"`
	Text      Nodes           `json:"text"`
	Reference json.RawMessage `json:"reference"`
	Title     string          `json:"title"`
	List      json.RawMessage `json:"list"`
	File      json.RawMessage `json:"file"`
}

// MergedEntry carries a Base64-encoded native message in a forwarded record.
type MergedEntry struct {
	Sender     ID     `json:"sender"`
	SenderName string `json:"senderName"`
	SendTime   Int    `json:"sendTime"`
	Content    string `json:"content"`
}

// Reference describes the original message in a type 10 callback.
type Reference struct {
	MsgID      ID     `json:"msgId"`
	SessionID  ID     `json:"sessionId"`
	Sender     ID     `json:"sender"`
	SenderName string `json:"senderName"`
	Time       Int    `json:"time"`
	Text       Nodes  `json:"text"`
}

// Mentions returns distinct native user IDs in order, and the @all flag.
func (d *Decoded) Mentions() (users []string, all bool) {
	seen := make(map[string]bool)
	for _, raw := range d.AtUser {
		var user ID
		if json.Unmarshal(raw, &user) != nil {
			continue
		}
		id := strings.TrimSpace(string(user))
		switch {
		case id == "1":
			all = true
		case id != "" && !seen[id]:
			seen[id] = true
			users = append(users, id)
		}
	}
	return users, all
}

// Element is one inline text, emoji or attachment.
type Element struct {
	Text  string          `json:"txt"`
	Emoji string          `json:"em"`
	Image json.RawMessage `json:"img"`
	File  json.RawMessage `json:"file"`
	Audio json.RawMessage `json:"audio"`
	Video json.RawMessage `json:"video"`
}

// Attachment accepts both the native id and the normalized mediaId.
type Attachment struct {
	Media
	ID ID `json:"id"`
}
