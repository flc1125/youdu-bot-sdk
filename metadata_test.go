package youdubot_test

import (
	"encoding/json"
	"fmt"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	youdubot "github.com/flc1125/youdu-bot-sdk"
)

func TestMessageUID(t *testing.T) {
	t.Parallel()
	server := newFakeServer(t, func(s fakeSocket) {
		if _, ok := s.accept(map[string]any{"token": "session"}); !ok {
			return
		}
		const first = `{"msgId":"42","chatId":"c","msgUid":9007199254740993,"raw":{"push":{"Msg":{"msgUid":"other"}}}}`
		const second = `{"msgId":"42","chatId":"c","raw":{"push":{"Msg":{"msgUid":"9007199254740993"}}}}`
		if s.message("cb1", first) && s.message("cb2", second) && s.message("cb3", `{"chatId":"c","msgId":0}`) {
			s.drain()
		}
	}, nil)
	rec := newRecorder()
	h := start(t, server, rec.handlers())
	for range 2 {
		m := receive(t, h.ctx, rec.messages).Message
		assert.Equal(t, "42", m.ID)
		assert.Equal(t, "9007199254740993", m.UID)
	}
	m := receive(t, h.ctx, rec.messages).Message
	assert.Equal(t, "0", m.ID)
	assert.Empty(t, m.UID)
}

func ExampleMessage_deduplication() {
	// This batch belongs to one bot and one conversation.
	batch := []youdubot.Message{{UID: "a", ID: "7"}, {UID: "a", ID: "7"}, {ID: "8"}, {ID: "8"}, {ID: "0"}, {}}
	seen := make(map[string]bool)
	for _, m := range batch {
		var key string
		switch {
		case m.UID != "" && m.UID != "0":
			key = "uid:" + m.UID
		case m.ID != "" && m.ID != "0":
			key = "id:" + m.ID
		}
		if key != "" {
			if seen[key] {
				continue
			}
			seen[key] = true
		}
		fmt.Printf("handle %q\n", m.ID)
	}
	// Output:
	// handle "7"
	// handle "8"
	// handle "0"
	// handle ""
}

func TestOwnerGID(t *testing.T) {
	t.Parallel()
	replies := []map[string]any{
		{"token": "session", "gid": 71, "ownerGid": "1001"},
		{"ownerGid": 9007199254740993},
		{},
		{"ownerGid": "1002"},
		{"ownerGid": "0"},
	}
	var connections atomic.Int32
	// Wait before each new auth ACK so the observer can check the offline state.
	reconnecting := make(chan struct{})
	proceed := make(chan struct{})
	server := newFakeServer(t, func(s fakeSocket) {
		n := int(connections.Add(1)) - 1
		auth, ok := s.read()
		if !ok || !assert.Less(t, n, len(replies)) {
			return
		}
		if n > 0 {
			assert.Equal(t, "reconnect", auth.Cmd)
			select {
			case reconnecting <- struct{}{}:
			case <-s.ctx.Done():
				return
			}
			select {
			case <-proceed:
			case <-s.ctx.Done():
				return
			}
		}
		if !s.ack(auth, 0, replies[n]) {
			return
		}
		if n == len(replies)-1 {
			s.drain()
			return
		}
		select {
		case <-proceed:
		case <-s.ctx.Done():
		}
	}, nil)
	h := start(t, server, handlers{})
	for i, want := range []string{"1001", "9007199254740993", "", "1002", ""} {
		if i > 0 {
			select {
			case proceed <- struct{}{}:
			case <-h.ctx.Done():
				t.Fatal(h.ctx.Err())
			}
			receive(t, h.ctx, reconnecting)
			status := h.client.Status()
			assert.NotEqual(t, youdubot.StateReady, status.State)
			assert.Empty(t, status.OwnerUserID)
			select {
			case proceed <- struct{}{}:
			case <-h.ctx.Done():
				t.Fatal(h.ctx.Err())
			}
		}
		require.NoError(t, h.client.WaitReady(h.ctx))
		status := h.client.Status()
		assert.Equal(t, want, status.OwnerUserID)
		assert.Equal(t, "71", status.BotUserID)
	}
}

func TestSessionEventMetadata(t *testing.T) {
	t.Parallel()
	bodies := []string{
		`{"eventType":"sessionUpdated","sessionId":"g","version":"9007199254740993","createTime":1760000000200,"data":{"type":"group","title":"New"}}`,
		`{"event_type":"session_update","sessionid":"g","version":2,"create_time":"1760000000100","data":{"type":"group","old_session":{"title":"Old"}}}`,
		`{"eventType":"sessionUpdated","session_id":"g","data":{"type":"channel"}}`,
	}
	server := newFakeServer(t, func(s fakeSocket) {
		if _, ok := s.accept(map[string]any{"token": "session"}); !ok {
			return
		}
		for _, body := range bodies {
			if !s.raw(`{"cmd":"event_callback","body":` + body + `}`) {
				return
			}
		}
		s.drain()
	}, nil)
	rec := newRecorder()
	h := start(t, server, rec.handlers())
	// A different conversation may be dispatched concurrently.
	var updates []*youdubot.SessionEvent
	for range bodies {
		e := receive(t, h.ctx, rec.events)
		if e.Chat.Type == youdubot.ChatGroup {
			updates = append(updates, e)
		} else {
			assert.Equal(t, youdubot.ChatType("channel"), e.Chat.Type)
		}
	}
	require.Len(t, updates, 2)
	newest, older := updates[0], updates[1]
	assert.Equal(t, json.RawMessage(bodies[0]), newest.Raw)
	assert.Equal(t, youdubot.GroupChat("g"), older.Chat)
	assert.Equal(t, "New", newest.Title)
	assert.Equal(t, "Old", older.Title)
	assert.Equal(t, int64(9007199254740993), newest.Version)
	assert.Equal(t, int64(2), older.Version)
	assert.Equal(t, int64(1760000000200), newest.Time.UnixMilli())
	assert.Equal(t, int64(1760000000100), older.Time.UnixMilli())
}
