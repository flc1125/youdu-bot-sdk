package youdubot_test

import (
	"encoding/json"
	"os"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	youdubot "github.com/flc1125/youdu-bot-sdk"
)

// The four JSON bodies come from the synthetic Youdu Agent Bridge fixtures.
func replayFixture(t *testing.T, name string) *youdubot.Message {
	t.Helper()
	data, err := os.ReadFile("testdata/" + name + ".json")
	require.NoError(t, err)
	return replayMessage(t, strings.TrimSpace(string(data)))
}

func replayMessage(t *testing.T, body string) *youdubot.Message {
	t.Helper()
	return &replayIncoming(t, body).Message
}

func replayIncoming(t *testing.T, body string) *youdubot.Incoming {
	t.Helper()
	rec, h := replay(t, body)
	in := receive(t, h.ctx, rec.messages)
	require.Equal(t, body, string(in.Raw))
	return in
}

func replayRevocation(t *testing.T, body string) *youdubot.Revocation {
	t.Helper()
	rec, h := replay(t, body)
	return receive(t, h.ctx, rec.revocations)
}

func replay(t *testing.T, body string) (recorder, harness) {
	t.Helper()
	require.True(t, json.Valid([]byte(body)))
	server := newFakeServer(t, func(s fakeSocket) {
		if _, ok := s.accept(map[string]any{"token": "session", "gid": 6463898}); ok && s.message("cb", body) {
			s.drain()
		}
	}, nil)
	rec := newRecorder()
	return rec, start(t, server, rec.handlers())
}

func TestMixedMedia(t *testing.T) {
	t.Parallel()
	m := replayFixture(t, "msgtype0-embedded-media")
	assert.Equal(t, "看这张图和文件", m.Text)
	assert.Equal(t, []youdubot.Media{
		{Kind: youdubot.MediaImage, ID: "media-fixture-image", Name: "图.png"},
		{Kind: youdubot.MediaFile, ID: "media-fixture-file", Name: "方案.txt", Size: 12},
	}, m.Media)

	m = replayMessage(t, `{"msgType":"text","media":[{"mediaId":"a","kind":"video","name":"best"},{"mediaId":"b"},{"mediaId":"b"}],
        "image":{"mediaId":"a","name":"other","width":10},
        "raw":{"decoded":{"text":[{"video":{"id":"a","height":12}},{"audio":{"id":"b","duration":5}}]}}}`)
	assert.Equal(t, []youdubot.Media{
		{Kind: youdubot.MediaVideo, ID: "a", Name: "best", Width: 10, Height: 12},
		{Kind: youdubot.MediaAudio, ID: "b", Duration: 5},
	}, m.Media)
}

func TestInlineMedia(t *testing.T) {
	t.Parallel()
	m := replayMessage(t, `{"msgType":"text","media":[false,{"mediaId":{}}],"raw":{"decoded":{"text":[
        {"txt":"前"},{"img":{"id":9007199254740993,"name":"a.png"}},{"em":"/:ok"},false,null,{"txt":false},
        {"file":{"id":"x","name":"same"}},{"file":{"id":"y","name":"same"}},{"file":{"id":"x"}},
        {"img":{"id":{}}},{"audio":{"mediaId":"s"}},{"video":{"id":"v","duration":"10"}},{"txt":"后"}]}}}`)
	assert.Equal(t, "前/:ok后", m.Text)
	assert.Equal(t, []youdubot.Media{
		{Kind: youdubot.MediaImage, ID: "9007199254740993", Name: "a.png"},
		{Kind: youdubot.MediaFile, ID: "x", Name: "same"},
		{Kind: youdubot.MediaFile, ID: "y", Name: "same"},
		{Kind: youdubot.MediaAudio, ID: "s"},
		{Kind: youdubot.MediaVideo, ID: "v", Duration: 10},
	}, m.Media)
}

func TestQuotedMessage(t *testing.T) {
	t.Parallel()
	m := replayFixture(t, "msgtype10-at-reference")
	assert.Equal(t, "Alice", m.Sender.Name)
	assert.Equal(t, "请总结上面的方案", m.Text)
	assert.True(t, m.Mentioned)
	assert.True(t, m.MentionedAll)
	assert.Equal(t, []string{"6463898"}, m.MentionedUserIDs)
	require.NotNil(t, m.Quote)
	assert.Equal(t, "fixture-ref-1", m.Quote.ID)
	assert.Equal(t, m.Chat.ID, m.Quote.ChatID)
	assert.Equal(t, youdubot.Sender{UserID: "1002", Name: "Bob"}, m.Quote.Sender)
	assert.Equal(t, "方案 A 先做缓存", m.Quote.Text)
	assert.Equal(t, int64(1759999990000), m.Quote.Time.UnixMilli())

	m = replayMessage(t, `{"text":{"content":"stale"},"raw":{"decoded":{"msgType":"10",
        "text":[{"txt":"current"},{"img":{"id":"new"}}],
        "reference":{"msgId":9007199254740993,"sender":9007199254740995,"sessionId":"g",
            "text":[{"txt":"old"},{"em":"/:ok"},{"img":{"id":"previous"}},false]}}}}`)
	assert.Equal(t, "current", m.Text)
	assert.Equal(t, []youdubot.Media{{Kind: youdubot.MediaImage, ID: "new"}}, m.Media)
	require.NotNil(t, m.Quote)
	assert.Equal(t, "9007199254740993", m.Quote.ID)
	assert.Equal(t, "9007199254740995", m.Quote.Sender.UserID)
	assert.Equal(t, "old/:ok", m.Quote.Text)
	assert.Equal(t, []youdubot.Media{{Kind: youdubot.MediaImage, ID: "previous"}}, m.Quote.Media)

	// A normalized media list can contain both sets of images.
	m = replayMessage(t, `{"media":[{"mediaId":"previous"},{"mediaId":"new"}],
		"raw":{"decoded":{"msgType":10,"text":[{"img":{"id":"new"}}],
		"reference":{"text":[{"img":{"id":"previous"}}]}}}}`)
	require.NotNil(t, m.Quote)
	assert.Equal(t, []youdubot.Media{{Kind: youdubot.MediaImage, ID: "new"}}, m.Media)
	assert.Equal(t, []youdubot.Media{{Kind: youdubot.MediaImage, ID: "previous"}}, m.Quote.Media)

	for _, decoded := range []string{`{}`, `{"msgType":10}`, `{"msgType":10,"reference":false}`, `{"msgType":10,"reference":{"sender":{}}}`} {
		m = replayMessage(t, `{"text":{"content":"fallback"},"raw":{"decoded":`+decoded+`}}`)
		assert.Equal(t, "fallback", m.Text)
		assert.Nil(t, m.Quote)
	}
}

func TestMentionList(t *testing.T) {
	t.Parallel()
	m := replayMessage(t, `{"chatType":"group","raw":{"decoded":{"atUser":[false, {},null,"",42," 42 ",1,"1",6463898,9007199254740993]}}}`)
	assert.True(t, m.Mentioned)
	assert.True(t, m.MentionedAll)
	assert.Equal(t, []string{"42", "6463898", "9007199254740993"}, m.MentionedUserIDs)

	m = replayMessage(t, `{"chatType":"group","text":{"content":"@6463898"},"raw":{"decoded":{"atUser":[1]}}}`)
	assert.True(t, m.MentionedAll)
	assert.False(t, m.Mentioned)
	assert.Empty(t, m.MentionedUserIDs)
	m = replayMessage(t, `{"chatType":"single","raw":{"decoded":{"atUser":[1,6463898]}}}`)
	assert.False(t, m.MentionedAll)
	assert.False(t, m.Mentioned)
	assert.Empty(t, m.MentionedUserIDs)
}

func TestRevokeCallback(t *testing.T) {
	t.Parallel()
	data, err := os.ReadFile("testdata/msgtype20-revoke.json")
	require.NoError(t, err)
	r := replayRevocation(t, strings.TrimSpace(string(data)))
	assert.Equal(t, "fixture-msg-20", r.ID)
	assert.Equal(t, "Erin", r.Sender.Name)
	assert.Contains(t, string(r.Raw), "这条原消息可能被保留")
	encoded, err := json.Marshal(r)
	require.NoError(t, err)
	assert.Contains(t, string(encoded), "fixture-msg-20")
	assert.NotContains(t, string(encoded), "这条原消息可能被保留")
	assert.NotContains(t, string(encoded), `"Raw"`)
	for _, fields := range []string{
		`"msgType":"revoke"`,
		`"msgType":"text","raw":{"decoded":{"msgType":20}}`,
		`"msgType":"raw","raw":{"decoded":{"msgType":"31"}}`,
		`"raw":{"decoded":{"msgType":10,"atUser":[1,6463898],"reference":{"sender":71}},"push":{"Msg":{"msgType":"20"}}}`,
		`"raw":{"decoded":{"msgType":12,"list":[]},"push":{"Msg":{"msgType":31}}}`,
	} {
		r = replayRevocation(t, `{"chatId":"g","chatType":"group","text":{"content":"stale"},"image":{"mediaId":"i"},`+fields+`}`)
		assert.Equal(t, youdubot.GroupChat("g"), r.Chat)
	}
}

func TestUnknownChatType(t *testing.T) {
	t.Parallel()
	server := newFakeServer(t, func(s fakeSocket) {
		if _, ok := s.accept(map[string]any{"token": "session"}); !ok {
			return
		}
		if !s.message("first", `{"chatType":"channel","chatId":"42","msgType":"Sticker"}`) {
			return
		}
		// The next frame must be the known destination sent as a barrier.
		frame, ok := s.read()
		if !ok {
			return
		}
		assert.Equal(t, "known", frame.Body["chatId"])
		if s.ack(frame, 0, nil) {
			s.drain()
		}
	}, nil)
	rec := newRecorder()
	h := start(t, server, rec.handlers())
	m := &receive(t, h.ctx, rec.messages).Message
	require.Equal(t, youdubot.ChatType("channel"), m.Chat.Type)
	assert.Equal(t, youdubot.MessageType("sticker"), m.Type)
	err := h.client.Send(h.ctx, m.Chat, youdubot.Text("skip"))
	require.ErrorContains(t, err, "chat type")
	err = h.client.Send(h.ctx, youdubot.GroupChat("known"), youdubot.Text("ok"))
	require.NoError(t, err)
	m = replayMessage(t, `{"from":{"userId":"42"},"text":{"content":"legacy"}}`)
	assert.Equal(t, youdubot.Chat{}, m.Chat)
	m = replayMessage(t, `{"chatId":"42","from":{"userId":42}}`)
	assert.Equal(t, youdubot.Chat{ID: "42", Type: youdubot.ChatUnknown}, m.Chat)
	m = replayMessage(t, `{"chatType":"","chatId":"42"}`)
	assert.Empty(t, m.Chat.Type)
	m = replayMessage(t, `{"chatType":null,"chatId":"42"}`)
	assert.Empty(t, m.Chat.Type)
	m = replayMessage(t, `{"chatType":2,"chatId":"42"}`)
	assert.Empty(t, m.Chat.Type)
}
