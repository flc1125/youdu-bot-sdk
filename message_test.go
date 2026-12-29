package youdubot

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/flc1125/youdu-bot-sdk/internal/wire"
	"github.com/flc1125/youdu-bot-sdk/kb"
)

func callback(body string) wire.Frame {
	return wire.Frame{Cmd: wire.CmdMessage, Headers: wire.Headers{ReqID: "cb-1"}, Body: json.RawMessage(body)}
}

func FuzzCallbackMetadata(f *testing.F) {
	f.Add(`{"decoded":{"msgType":31,"atUser":[71]}}`)
	f.Add(`{"decoded":{"msgType":10,"reference":{"text":[null,{}]}}}`)
	f.Add(`{"push":{"Msg":{"msgType":20}}}`)
	f.Add(`{"decoded":{"msgType":12,"list":[null]}}`)
	f.Fuzz(func(t *testing.T, raw string) {
		if !json.Valid([]byte(raw)) {
			return
		}
		body := `{"chatType":"group","chatId":"g","text":{"content":"sample"},"raw":` + raw + `}`
		m, _, err := parseMessage(callback(body), "71")
		if err != nil {
			return
		}
		require.Equal(t, GroupChat("g"), m.Chat)
		if m.Type == messageRevoke {
			require.Empty(t, m.Text)
			require.Empty(t, m.Media)
			require.Nil(t, m.Quote)
			require.Nil(t, m.Merged)
			require.False(t, m.Mentioned)
		}
	})
}

func TestParseTextMessage(t *testing.T) {
	t.Parallel()

	m, dispatchKey, err := parseMessage(callback(`{
		"msgId":"m-1","chatType":"group","chatId":"{g}","msgType":"text","createTime":1760000000000,
		"from":{"userId":9007199254740993,"account":"demo","name":"Test User"},
		"text":{"content":"hello"},"raw":{"decoded":{"atUser":[71]}}}`), "71")
	require.NoError(t, err)
	assert.Equal(t, "m-1", m.ID)
	assert.Equal(t, MessageText, m.Type)
	assert.Equal(t, GroupChat("{g}"), m.Chat)
	assert.Equal(t, Sender{UserID: "9007199254740993", Account: "demo", Name: "Test User"}, m.Sender)
	assert.Equal(t, "hello", m.Text)
	assert.True(t, m.Mentioned)
	assert.Equal(t, time.UnixMilli(1760000000000), m.Time)
	assert.Equal(t, m.Chat, dispatchKey)
}

func TestParseMediaMessage(t *testing.T) {
	t.Parallel()

	m, dispatchKey, err := parseMessage(callback(`{
		"msgId":"m-2","chatType":"single","msgType":"image","from":{"userId":"42"},
		"media":[{"mediaId":"img-1","name":"a.png","size":"2048","width":10,"height":20},{"name":"no-id"}]}`), "")
	require.NoError(t, err)
	assert.Equal(t, MessageImage, m.Type)
	assert.Equal(t, Chat{Type: ChatSingle}, m.Chat, "a sender ID must not replace a missing chat ID")
	assert.Equal(t, SingleChat("42"), dispatchKey, "only callback ordering retains the legacy default")
	assert.Equal(t, []Media{{Kind: MediaImage, ID: "img-1", Name: "a.png", Size: 2048, Width: 10, Height: 20}}, m.Media)

	m, _, err = parseMessage(callback(`{"chatId":"42","file":{"mediaId":"f-1","name":"r.pdf"}}`), "")
	require.NoError(t, err)
	assert.Equal(t, MessageFile, m.Type, "msgType is inferred from the attachments when missing")
	assert.Equal(t, []Media{{Kind: MediaFile, ID: "f-1", Name: "r.pdf"}}, m.Media)

	m, _, err = parseMessage(callback(`{"chatId":"42","msgType":"Sticker","media":[{"mediaId":"x"}]}`), "")
	require.NoError(t, err)
	assert.Equal(t, MessageType("sticker"), m.Type, "unknown types are kept as is")
	assert.Equal(t, MediaFile, m.Media[0].Kind)
}

func TestGroupMentionFailsClosedWithoutGID(t *testing.T) {
	t.Parallel()

	m, _, err := parseMessage(callback(`{"chatType":"group","chatId":"g","raw":{"decoded":{"atUser":[""]}}}`), "")
	require.NoError(t, err)
	assert.False(t, m.Mentioned)

	m, _, err = parseMessage(callback(`{"chatType":"single","chatId":"71","raw":{"decoded":{"atUser":[71]}}}`), "71")
	require.NoError(t, err)
	assert.False(t, m.Mentioned, "only group messages can mention the bot")
}

func TestOutboundContent(t *testing.T) {
	t.Parallel()

	body, err := Text("hi").outbound()
	require.NoError(t, err)
	assert.JSONEq(t, `{"msgType":"text","text":{"content":"hi"}}`, mustJSON(t, body))

	body, err = Media{Kind: MediaVideo, ID: "v-1", Name: "a.mp4", Size: 9, Duration: 3}.outbound()
	require.NoError(t, err)
	assert.JSONEq(t, `{"msgType":"video","video":{"mediaId":"v-1","name":"a.mp4","size":9,"duration":3}}`, mustJSON(t, body))

	for _, kind := range []MediaKind{MediaFile, MediaAudio} {
		body, err := Media{Kind: kind, ID: "media-1"}.outbound()
		require.NoError(t, err)
		assert.JSONEq(t, `{"msgType":"`+string(kind)+`","`+string(kind)+`":{"mediaId":"media-1"}}`, mustJSON(t, body))
	}

	for _, bad := range []Content{Text(" \n"), Media{Kind: MediaImage}, Media{Kind: "sticker", ID: "x"}} {
		_, err := bad.outbound()
		assert.Error(t, err)
	}
}

func TestCallbackValidation(t *testing.T) {
	t.Parallel()
	_, _, err := parseMessage(callback("null"), "")
	require.Error(t, err)
	_, err = parseEvent(callback("null"))
	require.Error(t, err)
	e, err := parseEvent(callback(`{"sessionId":"g","eventType":"sessionDestroyed"}`))
	require.NoError(t, err)
	assert.Equal(t, Chat{ID: "g"}, e.Chat)
	for _, body := range []string{`{"msgId":{"note":"private-marker"}}`, `{"createTime":"private-marker"}`} {
		_, _, err = parseMessage(callback(body), "")
		require.Error(t, err)
		assert.NotContains(t, err.Error(), "private-marker")
	}
	for _, id := range []string{"0", " 42", "42 ", "x\xff", "ab\nc"} {
		assert.Error(t, SingleChat(id).validate())
		assert.Error(t, GroupChat(id).validate())
	}
}

func TestParseEvent(t *testing.T) {
	t.Parallel()

	e, err := parseEvent(wire.Frame{Body: json.RawMessage(
		`{"eventType":"sessionUpdated","sessionId":"{g}","data":{"type":"group","title":"","oldSession":{"title":"Old Name"}}}`,
	)})
	require.NoError(t, err)
	assert.Equal(t, &SessionEvent{Type: EventSessionUpdate, Chat: GroupChat("{g}"), Title: "Old Name", Raw: e.Raw}, e)

	e, err = parseEvent(wire.Frame{Body: json.RawMessage(`{"event_type":"session_create","session_id":"8","data":{"title":"t"}}`)})
	require.NoError(t, err)
	assert.Equal(t, EventSessionCreate, e.Type)
	assert.Equal(t, Chat{ID: "8"}, e.Chat)

	for input, want := range map[string]EventType{
		"session_destroy": EventSessionDestroy, "SessionDestroyed": EventSessionDestroy,
		"session-create": EventSessionCreate, "memberJoined": "member_joined",
		"SESSION_UPDATE": EventSessionUpdate, "Session_Updated": EventSessionUpdate,
	} {
		assert.Equal(t, want, normalizeEventType(input), input)
	}
}

func TestChatTypeSpellings(t *testing.T) {
	t.Parallel()
	for input, want := range map[string]ChatType{
		"single": ChatSingle, "Direct": ChatSingle, "GROUP": ChatGroup, "groupChat": ChatGroup, "channel": "channel", "": ChatUnknown,
	} {
		m, _, err := parseMessage(callback(`{"chatId":"42","chatType":"`+input+`"}`), "")
		require.NoError(t, err)
		assert.Equal(t, want, m.Chat.Type, input)
		e, err := parseEvent(callback(`{"eventType":"sessionCreated","sessionId":"42","data":{"type":"` + input + `"}}`))
		require.NoError(t, err)
		assert.Equal(t, want, e.Chat.Type, input)
	}
}

func TestJSONOmitsRawData(t *testing.T) {
	t.Parallel()

	raw := json.RawMessage(`{"extra":"private"}`)
	for _, v := range []any{
		Message{Text: "visible", Raw: raw},
		SessionEvent{Title: "visible", Raw: raw},
		Revocation{ID: "visible", Raw: raw},
		kb.Wiki{Name: "visible", Raw: raw},
		kb.Document{Title: "visible", Raw: raw},
		kb.Version{ID: "visible", Raw: raw},
		kb.ReadResult{Document: kb.Content{Markdown: "visible", Raw: raw}},
	} {
		data := mustJSON(t, v)
		assert.Contains(t, data, "visible", "%T", v)
		assert.NotContains(t, data, `"Raw"`, "%T", v)
		assert.NotContains(t, data, "private", "%T", v)
	}
}

func TestJSONIgnoresArchivedDiagnostics(t *testing.T) {
	t.Parallel()

	var m Message
	require.NoError(t, json.Unmarshal([]byte(`{"ID":"m","Type":"revoke","Raw":{"text":"stale"}}`), &m))
	assert.Equal(t, "m", m.ID)
	assert.Equal(t, messageRevoke, m.Type)
	assert.Nil(t, m.Raw)

	var rejected ProtocolError
	require.NoError(t, json.Unmarshal([]byte(`{"Command":"send_msg","Code":403,"Message":"private"}`), &rejected))
	assert.Equal(t, ProtocolError{Command: "send_msg", Code: 403}, rejected)
}

func mustJSON(t *testing.T, v any) string {
	t.Helper()
	data, err := json.Marshal(v)
	require.NoError(t, err)
	return string(data)
}
