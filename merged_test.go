package youdubot_test

import (
	"encoding/base64"
	"slices"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/text/encoding/simplifiedchinese"

	youdubot "github.com/flc1125/youdu-bot-sdk"
)

func TestMergedMessage(t *testing.T) {
	t.Parallel()
	m := replayFixture(t, "msgtype12-merged")
	require.NotNil(t, m.Merged)
	assert.Equal(t, "方案讨论", m.Merged.Title)
	assert.False(t, m.Merged.Truncated)
	require.Len(t, m.Merged.Items, 2)
	text, file := m.Merged.Items[0], m.Merged.Items[1]
	assert.Equal(t, youdubot.Sender{UserID: "1002", Name: "Bob"}, text.Sender)
	assert.Equal(t, int64(1759999990000), text.Time.UnixMilli())
	assert.Equal(t, "第一条：先做缓存", text.Text)
	assert.False(t, file.Invalid)
	assert.Equal(t, []youdubot.Media{{Kind: youdubot.MediaFile, ID: "media-fixture-file", Name: "方案.txt", Size: 12}}, file.Media)
	assert.Empty(t, m.Media)
}

func encodedItem(content string) string {
	return `{"sender":9007199254740993,"content":"` + base64.StdEncoding.EncodeToString([]byte(content)) + `"}`
}

func mergedBody(entries ...string) string {
	return `{"chatId":"g","msgType":"raw","raw":{"decoded":{"msgType":12,"list":[` + strings.Join(entries, ",") + `]}}}`
}

func TestMergedRevocations(t *testing.T) {
	t.Parallel()

	revoked := func(kind string) string {
		content := `{"msgType":` + kind + `,"text":[{"txt":"stale"},{"img":{"id":"old"}}],
			"file":{"id":"private"},"reference":{"text":[{"txt":"quoted"}]},"list":[{}]}`
		return `{"sender":42,"senderName":"Alice","sendTime":1759999990000,"content":"` +
			base64.StdEncoding.EncodeToString([]byte(content)) + `"}`
	}
	nested := encodedItem(`{"msgType":12,"list":[` + revoked(`"31"`) + `,` + revoked(`"revoke"`) + `]}`)
	m := replayMessage(t, mergedBody(
		encodedItem(`{"msgType":0,"text":[{"txt":"first"}]}`), revoked("20"), nested,
		encodedItem(`{"msgType":0,"text":[{"txt":"last"}]}`),
	))
	require.NotNil(t, m.Merged)
	assert.False(t, m.Merged.Truncated)
	items := m.Merged.Items
	require.Len(t, items, 4)
	assert.Equal(t, "first", items[0].Text)
	assert.Equal(t, "last", items[3].Text)
	assert.False(t, items[0].Revoked)
	assert.False(t, items[2].Revoked)
	assert.False(t, items[3].Revoked)
	require.NotNil(t, items[2].Merged)
	inner := items[2].Merged.Items
	require.Len(t, inner, 2)
	for _, item := range []youdubot.MergedItem{items[1], inner[0], inner[1]} {
		assert.Equal(t, youdubot.Sender{UserID: "42", Name: "Alice"}, item.Sender)
		assert.Equal(t, int64(1759999990000), item.Time.UnixMilli())
		assert.True(t, item.Revoked)
		assert.False(t, item.Invalid)
		assert.Empty(t, item.Text)
		assert.Empty(t, item.Media)
		assert.Nil(t, item.Quote)
		assert.Nil(t, item.Merged)
	}
}

func TestMalformedMergedItem(t *testing.T) {
	t.Parallel()
	body := mergedBody(encodedItem(`{"msgType":0,"text":[{"txt":"first"}]}`),
		`{"content":"%%"}`, encodedItem("not JSON"), encodedItem("null"),
		encodedItem(`{"msgType":3,"id":"last","name":"doc.txt","size":"32"}`))
	server := newFakeServer(t, func(s fakeSocket) {
		if _, ok := s.accept(map[string]any{"token": "session"}); ok && s.message("bad", body) &&
			s.message("ok", `{"chatId":"g","text":{"content":"next"}}`) {
			s.drain()
		}
	}, nil)
	rec := newRecorder()
	h := start(t, server, rec.handlers())
	m := receive(t, h.ctx, rec.messages).Message
	require.Equal(t, body, string(m.Raw))
	require.NotNil(t, m.Merged)
	require.Len(t, m.Merged.Items, 5)
	items := m.Merged.Items
	assert.Equal(t, "first", items[0].Text)
	assert.Equal(t, "9007199254740993", items[0].Sender.UserID)
	for _, entry := range items[1:4] {
		assert.True(t, entry.Invalid)
	}
	require.Len(t, items[4].Media, 1)
	assert.Equal(t, "doc.txt", items[4].Media[0].Name)
	assert.Equal(t, "next", receive(t, h.ctx, rec.messages).Text)
}

func TestMergedEntryEncodings(t *testing.T) {
	t.Parallel()
	content, err := simplifiedchinese.GB18030.NewEncoder().String(`{"msgType":0,"text":[{"txt":"方案😀"}]}`)
	require.NoError(t, err)
	require.False(t, utf8.ValidString(content))
	m := replayMessage(t, mergedBody(encodedItem(content), encodedItem("{\"text\":\"\xff\xff\"}"), encodedItem(`{"msgType":0,"text":[{"txt":"方案"}]}`)))
	require.NotNil(t, m.Merged)
	require.Len(t, m.Merged.Items, 3)
	assert.Equal(t, "方案😀", m.Merged.Items[0].Text)
	assert.True(t, m.Merged.Items[1].Invalid, "neither UTF-8 nor GB18030")
	assert.Equal(t, "方案", m.Merged.Items[2].Text)
}

func TestMergedLimits(t *testing.T) {
	t.Parallel()
	const leaf = `{"msgType":0,"text":[{"txt":"ok"}]}`
	for _, n := range []int{10_000, 10_001} {
		m := replayMessage(t, mergedBody(slices.Repeat([]string{encodedItem(leaf)}, n)...))
		require.NotNil(t, m.Merged)
		assert.Len(t, m.Merged.Items, 10_000)
		assert.Equal(t, n > 10_000, m.Merged.Truncated)
	}
	for _, depth := range []int{3, 4} {
		node := leaf
		for i := 1; i < depth; i++ {
			node = `{"msgType":12,"list":[` + encodedItem(node) + `]}`
		}
		m := replayMessage(t, mergedBody(encodedItem(node)))
		require.NotNil(t, m.Merged)
		assert.Equal(t, depth > 3, m.Merged.Truncated)
		chain := m.Merged
		for range 2 {
			require.Len(t, chain.Items, 1)
			chain = chain.Items[0].Merged
			require.NotNil(t, chain)
		}
		require.Len(t, chain.Items, 1)
		assert.Nil(t, chain.Items[0].Merged)
		if depth == 3 {
			assert.Equal(t, "ok", chain.Items[0].Text)
		}
	}
}

func TestMergedEntryContent(t *testing.T) {
	t.Parallel()
	m := replayMessage(t, mergedBody(
		encodedItem(`{"msgType":10,"reference":{"text":[{"txt":"original"}]},"text":[{"txt":"reply"}]}`),
		encodedItem(`{"msgType":12,"list":false}`),
		`false`,
		encodedItem(`{"msgType":0,"text":[{"txt":"ok"},{"img":{"id":"pic","name":"cat.png"}}]}`),
	))
	require.NotNil(t, m.Merged)
	require.Len(t, m.Merged.Items, 4)
	items := m.Merged.Items
	require.NotNil(t, items[0].Quote)
	assert.Equal(t, "original", items[0].Quote.Text)
	assert.Equal(t, "reply", items[0].Text)
	assert.True(t, items[1].Invalid)
	assert.True(t, items[2].Invalid)
	assert.Equal(t, "ok", items[3].Text)
	assert.Equal(t, []youdubot.Media{{Kind: youdubot.MediaImage, ID: "pic", Name: "cat.png"}}, items[3].Media)
}

func TestMergedSharesBudget(t *testing.T) {
	t.Parallel()
	leaf := encodedItem(`{"msgType":0,"text":[{"txt":"ok"}]}`)
	nested := encodedItem(`{"msgType":12,"list":[` + strings.Join(slices.Repeat([]string{leaf}, 10_000), ",") + `]}`)
	m := replayMessage(t, mergedBody(nested))
	require.NotNil(t, m.Merged)
	require.Len(t, m.Merged.Items, 1)
	require.NotNil(t, m.Merged.Items[0].Merged)
	assert.Len(t, m.Merged.Items[0].Merged.Items, 9_999)
	assert.True(t, m.Merged.Truncated)
}

func TestLongMergedEntry(t *testing.T) {
	t.Parallel()
	text := strings.Repeat("x", 1<<20)
	m := replayMessage(t, mergedBody(encodedItem(`{"msgType":0,"text":[{"txt":"`+text+`"}]}`)))
	require.NotNil(t, m.Merged)
	assert.False(t, m.Merged.Truncated)
	require.Len(t, m.Merged.Items, 1)
	assert.Len(t, m.Merged.Items[0].Text, len(text))
}
