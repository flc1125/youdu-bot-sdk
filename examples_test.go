package youdubot_test

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	youdubot "github.com/flc1125/youdu-bot-sdk"
)

// Exercise the example functions against the fake server. The Go examples
// themselves use environment credentials and are only compiled by go test.
func TestExampleReply(t *testing.T) {
	t.Parallel()
	server := newFakeServer(t, func(s fakeSocket) {
		if _, ok := s.accept(map[string]any{"token": "session", "gid": "71"}); !ok ||
			!s.message("ignored", `{"chatType":"group","chatId":"{group}","text":{"content":"hello"}}`) ||
			!s.message("mention", textMessage) ||
			!s.message("revoked", `{"chatType":"single","chatId":"42","from":{"userId":42},"msgType":"revoke"}`) ||
			!s.message("ambiguous", `{"from":{"userId":42},"text":{"content":"hello"}}`) ||
			!s.message("unmatched", `{"chatType":"single","chatId":"42","from":{"userId":43}}`) ||
			!s.message("direct", `{"chatType":"single","chatId":"42","from":{"userId":42},"text":{"content":"hello"}}`) {
			return
		}
		ids := make([]string, 0, 2)
		for range 2 {
			f, ok := s.read()
			if !ok || !s.ack(f, 0, nil) {
				return
			}
			assert.Equal(t, "respond_msg", f.Cmd)
			assert.Equal(t, map[string]any{"content": "Got it"}, f.Body["text"])
			ids = append(ids, f.Headers.ReqID)
		}
		assert.ElementsMatch(t, []string{"mention", "direct"}, ids)
		s.confirmBarrier()
	}, nil)
	rec := newRecorder()
	h := start(t, server, rec.handlers())
	for range 6 {
		onMessage(h.ctx, receive(t, h.ctx, rec.messages))
	}
	h.sendBarrier(t)
}

func TestExampleNotify(t *testing.T) {
	t.Parallel()
	for _, code := range []int{0, 403} {
		server := newFakeServer(t, func(s fakeSocket) {
			if _, ok := s.accept(map[string]any{"token": "session"}); !ok {
				return
			}
			if f, ok := s.read(); ok && s.ack(f, code, nil) {
				assert.Equal(t, "send_msg", f.Cmd)
				assert.Equal(t, "single", f.Body["chatType"])
				assert.Equal(t, "42", f.Body["chatId"])
				assert.Equal(t, map[string]any{"content": "Task complete"}, f.Body["text"])
				s.drain()
			}
		}, nil)
		client := newClient(t, server, youdubot.WithStartupTimeout(5*time.Second))
		err := notify(t.Context(), client, youdubot.SingleChat("42"))
		if code == 0 {
			require.NoError(t, err)
		} else {
			var rejected *youdubot.ProtocolError
			require.ErrorAs(t, err, &rejected)
			assert.Equal(t, code, rejected.Code)
		}
		assert.Equal(t, youdubot.StateStopped, client.Status().State)
	}
}

func TestExampleNotifyUnknown(t *testing.T) {
	t.Parallel()
	sent := make(chan string, 1)
	server := newFakeServer(t, func(s fakeSocket) {
		if _, ok := s.accept(map[string]any{"token": "session"}); ok {
			if f, ok := s.read(); ok {
				sent <- f.Headers.ReqID // Disconnect without acknowledging the notification.
			}
		}
	}, nil)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	err := notify(ctx, newClient(t, server), youdubot.SingleChat("42"))
	require.ErrorIs(t, err, youdubot.ErrDeliveryUnknown)
	assert.ErrorContains(t, err, receive(t, ctx, sent))
}

func TestExampleEventsOnly(t *testing.T) {
	t.Parallel()
	var output bytes.Buffer
	handlers := sessionEvents(slog.New(slog.NewJSONHandler(&output, nil)))
	require.Nil(t, handlers.Message)
	require.NotNil(t, handlers.Event)
	e := &youdubot.Event{Type: youdubot.EventSessionCreate, Chat: youdubot.GroupChat("room"), Title: "private"}
	handlers.Event(t.Context(), e)
	assert.Empty(t, output.String())
	e.Type = youdubot.EventSessionUpdate
	e.Version = 7
	handlers.Event(t.Context(), e)
	var record map[string]any
	require.NoError(t, json.Unmarshal(output.Bytes(), &record))
	assert.Equal(t, "room", record["chat_id"])
	assert.EqualValues(t, 7, record["version"])
	assert.NotContains(t, output.String(), "private")
}

func TestExampleDocumentPages(t *testing.T) {
	t.Parallel()
	var calls atomic.Int32
	h, reader := startKB(t, func(w http.ResponseWriter, r *http.Request) {
		switch calls.Add(1) {
		case 1, 2:
			assertRequest(t, r, `{"gids":[9007199254740993],"limit":500,"flat":true}`)
			queryReply(t, w, 200, 0, `{"records":[{"docId":"guide","title":"Guide"}],"nextCursor":"more"}`)
		case 3:
			assertRequest(t, r, `{"gids":[9007199254740993],"limit":500,"flat":true,"cursor":"more"}`)
			queryReply(t, w, 429, 70006, `{}`)
		case 4:
			queryReply(t, w, 200, 0, `{"records":[],"nextCursor":""}`)
		default:
			t.Error("unexpected document request")
		}
	})
	title, found, err := findDocumentTitle(h.ctx, reader, "w", "guide")
	require.NoError(t, err)
	assert.True(t, found)
	assert.Equal(t, "Guide", title)
	require.EqualValues(t, 1, calls.Load())

	title, found, err = findDocumentTitle(h.ctx, reader, "w", "other")
	var failure *youdubot.QueryError
	require.ErrorAs(t, err, &failure)
	assert.Equal(t, 70006, failure.Code)
	assert.False(t, found)
	assert.Empty(t, title)
	require.EqualValues(t, 3, calls.Load())

	title, found, err = findDocumentTitle(h.ctx, reader, "w", "other")
	require.NoError(t, err)
	assert.False(t, found)
	assert.Empty(t, title)
	assert.EqualValues(t, 4, calls.Load())
}

func TestHandbookWithoutRequestID(t *testing.T) {
	t.Parallel()
	server := newFakeServer(t, func(s fakeSocket) {
		if _, ok := s.accept(map[string]any{"token": "session"}); ok && s.message("", `{"chatType":"single","chatId":"42","from":{"userId":"42"},"text":{"content":"/handbook"}}`) {
			s.confirmBarrier()
		}
	}, func(http.ResponseWriter, *http.Request) { t.Error("unexpected query without reply context") })
	rec := newRecorder()
	h := start(t, server, rec.handlers())
	require.NoError(t, replyWithHandbookTitle(h.ctx, receive(t, h.ctx, rec.messages), "guide"))
	h.sendBarrier(t)
}

func TestExampleKnowledgeBaseEdited(t *testing.T) {
	t.Parallel()
	const direct = `{"chatType":"single","chatId":"42","from":{"userId":42},"text":{"content":"/handbook"}}`
	server := newFakeServer(t, func(s fakeSocket) {
		if _, ok := s.accept(map[string]any{"token": "session"}); ok && s.message("cb", direct) {
			s.confirmBarrier()
		}
	}, func(http.ResponseWriter, *http.Request) { t.Error("unexpected query for edited callback") })
	rec := newRecorder()
	h := start(t, server, rec.handlers())
	in := receive(t, h.ctx, rec.messages)
	in.Message.Chat.ID = "43"
	require.NoError(t, replyWithHandbookTitle(h.ctx, in, "guide"))
	in.Message.Sender.UserID = "43"
	require.NoError(t, replyWithHandbookTitle(h.ctx, in, "guide"))
	in.Message.Chat.ID = "42"
	require.NoError(t, replyWithHandbookTitle(h.ctx, in, "guide"))
	h.sendBarrier(t)
}

func TestExampleKnowledgeBase(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, body string
		lookup     bool
		denied     bool
	}{
		{"direct", `{"chatType":"single","chatId":"42","from":{"userId":42},"text":{"content":"/handbook"}}`, true, false},
		{"denied", `{"chatType":"single","chatId":"42","from":{"userId":42},"text":{"content":"/handbook"}}`, true, true},
		{"group", `{"chatType":"group","chatId":"room","from":{"userId":42},"text":{"content":"/handbook"}}`, false, false},
		{"ambiguous legacy chat", `{"chatId":"room","from":{"userId":42},"text":{"content":"/handbook"}}`, false, false},
		{"missing type", `{"chatId":"42","from":{"userId":42},"text":{"content":"/handbook"}}`, false, false},
		{"missing id", `{"chatType":"single","from":{"userId":42},"text":{"content":"/handbook"}}`, false, false},
		{"missing both", `{"from":{"userId":42},"text":{"content":"/handbook"}}`, false, false},
		{"unknown type", `{"chatType":"channel","chatId":"42","from":{"userId":42},"text":{"content":"/handbook"}}`, false, false},
		{"different sender", `{"chatType":"single","chatId":"43","from":{"userId":42},"text":{"content":"/handbook"}}`, false, false},
		{"revoked", `{"chatType":"single","chatId":"42","from":{"userId":42},"msgType":"revoke","text":{"content":"/handbook"}}`, false, false},
		{"other command", `{"chatType":"single","chatId":"42","from":{"userId":42},"text":{"content":"/help"}}`, false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			var queries atomic.Int32
			server := newFakeServer(t, func(s fakeSocket) {
				if _, ok := s.accept(map[string]any{"token": "session", "ownerGid": 88}); !ok || !s.message("cb", tc.body) {
					return
				}
				if tc.lookup && !tc.denied {
					f, ok := s.read()
					if !ok || !s.ack(f, 0, nil) {
						return
					}
					assert.Equal(t, "respond_msg", f.Cmd)
					assert.Equal(t, "cb", f.Headers.ReqID)
					assert.Equal(t, map[string]any{"content": "Handbook"}, f.Body["text"])
				}
				s.confirmBarrier()
			}, queryHandler(t, func(w http.ResponseWriter, r *http.Request) {
				queries.Add(1)
				assert.Equal(t, "/cgi/v5/kb/docs/guide/content", r.URL.Path)
				assertRequest(t, r, `{"gids":[42],"format":"markdown"}`)
				if tc.denied {
					queryReply(t, w, 200, 70004, `{"title":"private"}`)
					return
				}
				queryReply(t, w, 200, 0, `{"docId":"guide","title":"Handbook","content":"private body"}`)
			}))
			rec := newRecorder()
			h := start(t, server, rec.handlers())
			err := replyWithHandbookTitle(h.ctx, receive(t, h.ctx, rec.messages), "guide")
			if tc.denied {
				var denied *youdubot.QueryError
				require.ErrorAs(t, err, &denied)
				assert.Equal(t, 70004, denied.Code)
			} else {
				require.NoError(t, err)
			}
			if tc.lookup {
				assert.EqualValues(t, 1, queries.Load())
			} else {
				assert.Zero(t, queries.Load())
			}
			h.sendBarrier(t)
		})
	}
}
