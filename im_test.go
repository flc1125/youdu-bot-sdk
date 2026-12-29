package youdubot_test

import (
	"context"
	"encoding/json"
	"net/http"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	youdubot "github.com/flc1125/youdu-bot-sdk"
	"github.com/flc1125/youdu-bot-sdk/im"
)

func TestNullIMRecords(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, records string
	}{
		{"first null", `[null]`},
		{"middle null", `[{},null,{}]`},
		{"null array", `null`},
		{"missing array", ""},
		{"empty array", `[]`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			client := newQueryClient(t, func(w http.ResponseWriter, r *http.Request) {
				body := `{"hasMore":false}`
				if tc.records != "" {
					field := "sessions"
					if r.URL.Path == "/cgi/v5/im/messages" {
						field = "messages"
					}
					body = `{"hasMore":false,"` + field + `":` + tc.records + `}`
				}
				queryReply(t, w, 200, 0, body)
			})
			sessions, sessionErr := client.ListSessions(t.Context(), im.SessionQuery{})
			messages, messageErr := client.ListMessages(t.Context(), im.MessageQuery{SessionID: "g"})
			if tc.records == "[]" {
				require.NoError(t, sessionErr)
				require.NoError(t, messageErr)
				assert.Equal(t, im.SessionPage{Sessions: []im.Session{}}, sessions)
				assert.Equal(t, im.MessagePage{Messages: []im.Message{}}, messages)
				return
			}
			assert.ErrorIs(t, sessionErr, youdubot.ErrInvalidQueryResponse)
			assert.ErrorIs(t, messageErr, youdubot.ErrInvalidQueryResponse)
			assert.Zero(t, sessions)
			assert.Zero(t, messages)
		})
	}

	t.Run("stop at invalid page", func(t *testing.T) {
		replies := []string{
			`{"sessions":[{},{"sessionId":9007199254740993}],"hasMore":true,"nextCursor":"a"}`,
			`{"sessions":[{},null],"hasMore":true,"nextCursor":"b"}`,
			`{"messages":[],"hasMore":true,"nextBefore":100}`,
			`{"messages":[{"msgType":0,"content":""}],"hasMore":true,"nextBefore":50}`,
			`{"messages":[null],"hasMore":true,"nextBefore":10}`,
		}
		var calls atomic.Int32
		client := newQueryClient(t, func(w http.ResponseWriter, r *http.Request) {
			i := int(calls.Add(1)) - 1
			if i >= len(replies) {
				t.Error("unexpected request after a bad page")
				return
			}
			queryReply(t, w, 200, 0, replies[i])
		})
		var sessionPages, messagePages int
		for page, err := range client.SessionPages(t.Context(), im.SessionQuery{}) {
			sessionPages++
			if sessionPages == 1 {
				require.NoError(t, err)
				assert.Equal(t, []im.Session{{}, {ID: "9007199254740993"}}, page.Sessions)
				continue
			}
			require.ErrorIs(t, err, youdubot.ErrInvalidQueryResponse)
			assert.Zero(t, page)
		}
		assert.Equal(t, 2, sessionPages)
		require.EqualValues(t, 2, calls.Load())
		for page, err := range client.MessagePages(t.Context(), im.MessageQuery{SessionID: "g"}) {
			messagePages++
			switch messagePages {
			case 1:
				require.NoError(t, err)
				assert.Empty(t, page.Messages)
			case 2:
				require.NoError(t, err)
				assert.Equal(t, []im.Message{{}}, page.Messages)
			default:
				require.ErrorIs(t, err, youdubot.ErrInvalidQueryResponse)
				assert.Zero(t, page)
			}
		}
		assert.Equal(t, 3, messagePages)
		assert.EqualValues(t, 5, calls.Load())
	})
}

func TestListSessions(t *testing.T) {
	t.Parallel()
	var calls atomic.Int32
	client := newQueryClient(t, func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "/cgi/v5/im/sessions", r.URL.Path)
		switch calls.Add(1) {
		case 1:
			assertRequest(t, r, `{"limit":50}`)
			queryReply(t, w, 200, 0, `{"sessions":[],"hasMore":true,"nextCursor":"opaque+/=="}`)
		case 2:
			assertRequest(t, r, `{"limit":50,"cursor":"opaque+/=="}`)
			queryReply(t, w, 200, 0, `{"sessions":[
				{"sessionId":"u1","type":"single","peerGid":9007199254740993,"title":"Alex","lastActiveTime":1700000000123},
				{"sessionId":"u2","type":"single","peerGid":42,"title":"Alex"},
				{"sessionId":"g","type":"group","title":"Team","memberCount":4,"external":true},
				{"sessionId":"other","type":"channel"}],"hasMore":false,"nextCursor":"unused"}`)
		default:
			t.Error("unexpected page")
		}
	})
	var sessions []im.Session
	for page, err := range client.SessionPages(t.Context(), im.SessionQuery{}) {
		require.NoError(t, err)
		sessions = append(sessions, page.Sessions...)
	}
	require.Len(t, sessions, 4)
	assert.EqualValues(t, 2, calls.Load())
	assert.Equal(t, "u1", sessions[0].ID)
	assert.Equal(t, "single", sessions[0].Type)
	assert.Equal(t, "9007199254740993", sessions[0].PeerGID)
	assert.Equal(t, int64(1700000000123), sessions[0].LastActiveTime.UnixMilli())
	assert.Equal(t, sessions[0].Title, sessions[1].Title)
	assert.NotEqual(t, sessions[0].PeerGID, sessions[1].PeerGID)
	assert.Equal(t, "group", sessions[2].Type)
	assert.True(t, sessions[2].External)
	assert.Equal(t, 4, sessions[2].MemberCount)
	assert.Equal(t, "channel", sessions[3].Type)
	assert.True(t, sessions[3].LastActiveTime.IsZero())

	_, err := client.ListSessions(t.Context(), im.SessionQuery{Limit: 101})
	require.Error(t, err)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	_, err = client.ListSessions(ctx, im.SessionQuery{})
	require.ErrorIs(t, err, context.Canceled)
}

func TestQueryAuthorization(t *testing.T) {
	t.Parallel()
	var tokens, reads atomic.Int32
	server := newFakeServer(t, nil, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/cgi/v5/token" {
			assertTokenRequest(t, r)
			if tokens.Add(1) == 1 {
				queryReply(t, w, 200, 0, `{"access_token":"first","expires_in":7200}`)
			} else {
				queryReply(t, w, 200, 0, `{"access_token":"new"}`)
			}
			return
		}
		assertRequest(t, r, `{"limit":1}`)
		if reads.Add(1) == 1 {
			assert.Equal(t, "Bearer first", r.Header.Get("xy-authorization"))
			queryReply(t, w, 401, 70003, `{"message":"expired"}`)
			return
		}
		assert.Equal(t, "Bearer new", r.Header.Get("xy-authorization"))
		queryReply(t, w, 401, 70004, `{"sessions":[{"title":"private"}],"message":"private"}`)
	})
	client := newClient(t, server)
	for range 2 {
		page, err := client.ListSessions(t.Context(), im.SessionQuery{Limit: 1})
		var denied *youdubot.QueryError
		require.ErrorAs(t, err, &denied)
		assert.Equal(t, 70004, denied.Code)
		assert.Equal(t, 401, denied.HTTPStatus)
		assert.NotContains(t, err.Error(), "private")
		assert.Empty(t, page)
	}
	assert.EqualValues(t, 2, tokens.Load())
	assert.EqualValues(t, 3, reads.Load())
}

func TestListMessages(t *testing.T) {
	t.Parallel()
	var calls atomic.Int32
	client := newQueryClient(t, func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "/cgi/v5/im/messages", r.URL.Path)
		switch calls.Add(1) {
		case 1:
			assertRequest(t, r, `{"sessionId":"g","before":0,"limit":50}`)
			queryReply(t, w, 200, 0, `{"messages":[{"syncId":9007199254740993,"msgUid":"uid","sender":9007199254740995,"sendTime":1700000000123,"msgType":1099511627776,"content":"eyJ0eXBlIjowfQ=="}],"hasMore":true,"nextBefore":9007199254740993}`)
		case 2:
			var q im.MessageQuery
			assert.NoError(t, json.NewDecoder(r.Body).Decode(&q))
			assert.Equal(t, im.MessageQuery{SessionID: "g", Before: 9007199254740993, Limit: 50}, q)
			queryReply(t, w, 200, 0, `{"messages":[{"syncId":21,"msgUid":"","sender":0,"msgType":-1,"content":""}],"hasMore":false,"nextBefore":21}`)
		default:
			t.Error("unexpected history query")
		}
	})
	for _, q := range []im.MessageQuery{{}, {SessionID: "g", Limit: 201}, {SessionID: "g", Before: -1}} {
		_, err := client.ListMessages(t.Context(), q)
		require.Error(t, err)
	}
	var messages []im.Message
	for page, err := range client.MessagePages(t.Context(), im.MessageQuery{SessionID: "g"}) {
		require.NoError(t, err)
		messages = append(messages, page.Messages...)
	}
	require.Len(t, messages, 2)
	m := messages[0]
	assert.Equal(t, int64(9007199254740993), m.SyncID)
	assert.Equal(t, "uid", m.UID)
	assert.Equal(t, "9007199254740995", m.SenderGID)
	assert.Equal(t, int64(1700000000123), m.SendTime.UnixMilli())
	assert.Equal(t, int64(1<<40), m.Type)
	assert.Equal(t, "eyJ0eXBlIjowfQ==", m.Content)
	assert.Equal(t, im.Message{SyncID: 21, SenderGID: "0", Type: -1}, messages[1])
}

func TestInvalidPageNotDelivered(t *testing.T) {
	t.Parallel()
	for _, cursor := range []string{"", "a", "b"} {
		var requests atomic.Int32
		client := newQueryClient(t, func(w http.ResponseWriter, _ *http.Request) {
			i := requests.Add(1)
			if i > 3 {
				t.Error("extra page")
				return
			}
			next := []string{"a", "b", cursor}[i-1]
			queryReply(t, w, 200, 0, `{"sessions":[{"sessionId":"g"}],"hasMore":true,"nextCursor":"`+next+`"}`)
		})
		var pages int
		for p, err := range client.SessionPages(t.Context(), im.SessionQuery{}) {
			pages++
			if pages == 3 {
				require.ErrorIs(t, err, youdubot.ErrInvalidCursor)
				assert.Zero(t, p)
				continue
			}
			require.NoError(t, err)
			require.Len(t, p.Sessions, 1)
		}
		assert.Equal(t, 3, pages)
	}
	for _, next := range []string{"0", "-1", "10", "11"} {
		client := newQueryClient(t, func(w http.ResponseWriter, _ *http.Request) {
			queryReply(t, w, 200, 0, `{"messages":[{"syncId":9}],"hasMore":true,"nextBefore":`+next+`}`)
		})
		var calls int
		for p, err := range client.MessagePages(t.Context(), im.MessageQuery{SessionID: "s", Before: 10}) {
			calls++
			require.ErrorIs(t, err, youdubot.ErrInvalidCursor)
			assert.Zero(t, p)
		}
		assert.Equal(t, 1, calls)
	}
}

func TestHistoryPagination(t *testing.T) {
	t.Parallel()
	var n atomic.Int32
	client := newQueryClient(t, func(w http.ResponseWriter, r *http.Request) {
		switch n.Add(1) {
		case 1, 2:
			queryReply(t, w, 200, 0, `{"sessions":[],"hasMore":true,"nextCursor":"loop"}`)
		case 3, 4, 5:
			queryReply(t, w, 200, 0, `{"messages":[],"hasMore":true,"nextBefore":15}`)
		default:
			t.Error("extra request")
		}
	})
	var last error
	for _, err := range client.SessionPages(t.Context(), im.SessionQuery{}) {
		last = err
	}
	require.ErrorIs(t, last, youdubot.ErrInvalidCursor)
	for _, err := range client.MessagePages(t.Context(), im.MessageQuery{SessionID: "g", Before: 14}) {
		last = err
	}
	require.ErrorIs(t, last, youdubot.ErrInvalidCursor)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	for _, err := range client.MessagePages(ctx, im.MessageQuery{SessionID: "g"}) {
		last = err
		cancel()
	}
	require.ErrorIs(t, last, context.Canceled)
	for _, err := range client.MessagePages(t.Context(), im.MessageQuery{SessionID: "g"}) {
		require.NoError(t, err)
		break
	}
	assert.EqualValues(t, 5, n.Load())
}

func TestHistoryResponseErrors(t *testing.T) {
	t.Parallel()
	var calls atomic.Int32
	client := newQueryClient(t, func(w http.ResponseWriter, r *http.Request) {
		switch calls.Add(1) {
		case 1:
			queryReply(t, w, 500, 70004, `{"messages":[{"content":"private"}],"hasMore":false}`)
		case 2:
			queryReply(t, w, 200, 0, `{"messages":[],"hasMore":true,"nextBefore":0}`)
		case 3:
			queryReply(t, w, 200, 0, `{"hasMore":false}`)
		case 4:
			queryReply(t, w, 200, 0, `{"messages":[],"hasMore":false,"nextBefore":0}`)
		default:
			t.Error("unexpected request")
		}
	})
	_, err := client.ListSessions(t.Context(), im.SessionQuery{Cursor: "\xff"})
	require.Error(t, err)
	q := im.MessageQuery{SessionID: "g"}
	page, err := client.ListMessages(t.Context(), q)
	var denied *youdubot.QueryError
	require.ErrorAs(t, err, &denied)
	assert.Equal(t, 500, denied.HTTPStatus)
	assert.Equal(t, 70004, denied.Code)
	assert.Empty(t, page)
	for _, readErr := range client.MessagePages(t.Context(), q) {
		err = readErr
	}
	require.ErrorIs(t, err, youdubot.ErrInvalidCursor)
	_, err = client.ListMessages(t.Context(), q)
	require.ErrorIs(t, err, youdubot.ErrInvalidQueryResponse)
	page, err = client.ListMessages(t.Context(), q)
	require.NoError(t, err)
	assert.Empty(t, page.Messages)
	assert.False(t, page.HasMore)
}
