package youdubot_test

import (
	"net/http"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	youdubot "github.com/flc1125/youdu-bot-sdk"
)

func startKB(t *testing.T, next http.HandlerFunc) (harness, *youdubot.KnowledgeBase) {
	t.Helper()
	server := newFakeServer(t, func(s fakeSocket) {
		if _, ok := s.accept(map[string]any{"token": "socket-session", "ownerGid": 88}); ok && s.message("callback", textMessage) {
			s.drain()
		}
	}, queryHandler(t, next))
	rec := newRecorder()
	h := start(t, server, rec)
	reader, err := h.client.KnowledgeBase(receive(t, h.ctx, rec.messages))
	require.NoError(t, err)
	return h, reader
}

func TestKnowledgeBaseIdentity(t *testing.T) {
	t.Parallel()
	server := newFakeServer(t, func(s fakeSocket) {
		if _, ok := s.accept(map[string]any{"token": "socket-session"}); !ok {
			return
		}
		for _, body := range []string{`{}`, `{"from":{"userId":0}}`, `{"from":{"userId":"abc"}}`, textMessage} {
			if !s.message("source", body) {
				return
			}
		}
		s.drain()
	}, func(http.ResponseWriter, *http.Request) { t.Error("unexpected HTTP request") })
	rec := newRecorder()
	h := start(t, server, rec)
	other := newClient(t, server)
	for _, m := range []*youdubot.Message{nil, {Sender: youdubot.Sender{UserID: "123"}}} {
		_, err := h.client.KnowledgeBase(m)
		assert.ErrorIs(t, err, youdubot.ErrUntrustedSender)
	}
	for range 4 {
		m := receive(t, h.ctx, rec.messages)
		_, err := other.KnowledgeBase(m)
		assert.ErrorIs(t, err, youdubot.ErrUntrustedSender)
		if m.Sender.UserID == "9007199254740993" {
			m.Sender.UserID = "123"
		}
		_, err = h.client.KnowledgeBase(m)
		assert.ErrorIs(t, err, youdubot.ErrUntrustedSender)
	}
}

func TestKnowledgeBaseLists(t *testing.T) {
	t.Parallel()
	var calls atomic.Int32
	h, reader := startKB(t, func(w http.ResponseWriter, r *http.Request) {
		switch calls.Add(1) {
		case 1:
			assert.Equal(t, "/cgi/v5/kb/wikis", r.URL.Path)
			assertRequest(t, r, `{"gids":[9007199254740993],"limit":500}`)
			queryReply(t, w, 200, 0, `{"records":[],"nextCursor":"next+=="}`)
		case 2:
			assertRequest(t, r, `{"gids":[9007199254740993],"limit":500,"cursor":"next+=="}`)
			queryReply(t, w, 200, 0, `{"records":[{"wikiId":"w","name":"Space","extra":123}],"nextCursor":""}`)
		case 3:
			assert.Equal(t, "/cgi/v5/kb/wikis/w/docs/tree", r.URL.Path)
			assertRequest(t, r, `{"gids":[9007199254740993],"limit":500,"flat":true}`)
			queryReply(t, w, 200, 0, `{"records":[{"docId":"d","title":"Intro","path":"A/Intro"}],"nextCursor":""}`)
		case 4:
			assert.Equal(t, "/cgi/v5/kb/docs/d/versions", r.URL.Path)
			assertRequest(t, r, `{"gids":[9007199254740993],"limit":500}`)
			queryReply(t, w, 200, 0, `{"records":[{"versionId":9007199254740993}],"nextCursor":""}`)
		case 5:
			queryReply(t, w, 200, 0, `{"records":[],"nextCursor":""}`)
		default:
			t.Error("unexpected query")
		}
	})
	wikis, err := reader.ListWikis(h.ctx)
	require.NoError(t, err)
	require.Len(t, wikis, 1)
	assert.Equal(t, "w", wikis[0].ID)
	assert.Equal(t, "Space", wikis[0].Name)
	assert.Contains(t, string(wikis[0].Raw), "extra")
	docs, err := reader.ListDocuments(h.ctx, wikis[0].ID)
	require.NoError(t, err)
	require.Len(t, docs, 1)
	assert.Equal(t, "d", docs[0].ID)
	assert.Equal(t, "A/Intro", docs[0].Path)
	versions, err := reader.ListVersions(h.ctx, docs[0].ID)
	require.NoError(t, err)
	require.Len(t, versions, 1)
	assert.Equal(t, "9007199254740993", versions[0].ID)
	empty, err := reader.ListWikis(h.ctx)
	require.NoError(t, err)
	assert.Empty(t, empty)
}

func TestReadDocumentVersions(t *testing.T) {
	t.Parallel()
	h, reader := startKB(t, func(w http.ResponseWriter, r *http.Request) {
		assertRequest(t, r, `{"gids":[9007199254740993],"format":"markdown"}`)
		switch r.URL.Path {
		case "/cgi/v5/kb/docs/d/content":
			queryReply(t, w, 200, 0, `{"docId":"d","title":"Notes","content":"# Current","versionId":"v2"}`)
		case "/cgi/v5/kb/docs/d/versions/v1/content":
			queryReply(t, w, 200, 0, `{"docId":"d","title":"Notes","content":"# Previous","versionId":"v1"}`)
		case "/cgi/v5/kb/docs/missing/content":
			queryReply(t, w, 200, 70007, `{"content":"private"}`)
		case "/cgi/v5/kb/docs/forbidden/content":
			queryReply(t, w, 500, 70004, `{"content":"private"}`)
		default:
			t.Errorf("unexpected endpoint %s", r.URL.Path)
		}
	})
	current, err := reader.ReadDocument(h.ctx, "d")
	require.NoError(t, err)
	assert.Equal(t, "# Current", current.Markdown)
	assert.Equal(t, "Notes", current.Title)
	old, err := reader.ReadVersion(h.ctx, "d", "v1")
	require.NoError(t, err)
	assert.Equal(t, "# Previous", old.Markdown)
	assert.Equal(t, "v1", old.VersionID)
	assert.NotEqual(t, current.Markdown, old.Markdown)
	results, err := reader.ReadDocuments(h.ctx, []string{"missing", "d", "forbidden"})
	require.NoError(t, err)
	require.Len(t, results, 3)
	assert.Equal(t, "d", results[1].DocID)
	assert.NoError(t, results[1].Err)
	assert.Equal(t, current, results[1].Document)
	for i, code := range map[int]int{0: 70007, 2: 70004} {
		var q *youdubot.QueryError
		require.ErrorAs(t, results[i].Err, &q)
		assert.Equal(t, code, q.Code)
		assert.NotContains(t, q.Error(), "private")
		assert.Empty(t, results[i].Document)
	}
}

func TestKnowledgeBaseDenied(t *testing.T) {
	t.Parallel()
	var calls atomic.Int32
	h, reader := startKB(t, func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		queryReply(t, w, 401, 70004, `{"records":[{"title":"private"}],"content":"private"}`)
	})
	check := func(data any, err error) {
		t.Helper()
		var denied *youdubot.QueryError
		require.ErrorAs(t, err, &denied)
		assert.Equal(t, 70004, denied.Code)
		assert.NotContains(t, err.Error(), "private")
		assert.Empty(t, data)
	}
	check(reader.ListWikis(h.ctx))
	check(reader.ListDocuments(h.ctx, "w"))
	check(reader.ListVersions(h.ctx, "d"))
	check(reader.ReadDocument(h.ctx, "d"))
	check(reader.ReadVersion(h.ctx, "d", "v"))
	assert.EqualValues(t, 5, calls.Load())
	for _, id := range []string{"", ".", "..", "/a", "a/b", "a\\b", "file\n", " a"} {
		_, err := reader.ListDocuments(h.ctx, id)
		assert.Error(t, err)
		_, err = reader.ListVersions(h.ctx, id)
		assert.Error(t, err)
		_, err = reader.ReadVersion(h.ctx, "d", id)
		assert.Error(t, err)
		_, err = reader.ReadDocument(h.ctx, id)
		assert.Error(t, err)
		_, err = reader.ReadDocuments(h.ctx, []string{"d", id})
		assert.Error(t, err)
	}
	assert.EqualValues(t, 5, calls.Load())
}

func TestKnowledgeBaseFailures(t *testing.T) {
	t.Parallel()
	var n atomic.Int32
	h, reader := startKB(t, func(w http.ResponseWriter, r *http.Request) {
		switch n.Add(1) {
		case 1, 2:
			queryReply(t, w, 200, 0, `{"records":[],"nextCursor":"loop"}`)
		case 3:
			queryReply(t, w, 200, 0, `{"records":[]}`)
		case 4:
			queryReply(t, w, 200, 0, `{"records":[null],"nextCursor":""}`)
		case 5:
			queryReply(t, w, 200, 0, `{"title":"Private"}`)
		case 6:
			queryReply(t, w, 200, 0, `{"content":"first"}`)
		case 7:
			queryReply(t, w, 429, 70006, `{"content":"private"}`)
		case 8:
			queryReply(t, w, 200, 0, `{"docId":"other","versionId":"v2","content":"wrong document"}`)
		case 9:
			queryReply(t, w, 200, 0, `{"docId":"d1","versionId":"v2","content":"wrong version"}`)
		default:
			t.Error("unexpected read")
		}
	})
	_, err := reader.ListDocuments(h.ctx, "w")
	assert.ErrorIs(t, err, youdubot.ErrInvalidCursor)
	_, err = reader.ListWikis(h.ctx)
	assert.ErrorIs(t, err, youdubot.ErrInvalidQueryResponse)
	_, err = reader.ListVersions(h.ctx, "d")
	assert.ErrorIs(t, err, youdubot.ErrInvalidQueryResponse)
	_, err = reader.ReadDocument(h.ctx, "d")
	assert.ErrorIs(t, err, youdubot.ErrInvalidQueryResponse)
	_, err = reader.ReadVersion(h.ctx, "..", "v")
	assert.Error(t, err)
	_, err = reader.ReadDocuments(h.ctx, nil)
	assert.Error(t, err)
	var unbound youdubot.KnowledgeBase
	_, err = unbound.ListWikis(h.ctx)
	assert.ErrorIs(t, err, youdubot.ErrUntrustedSender)
	results, err := reader.ReadDocuments(h.ctx, []string{"d1", "d2", "d3"})
	var failure *youdubot.QueryError
	require.ErrorAs(t, err, &failure)
	assert.Equal(t, 70006, failure.Code)
	require.Len(t, results, 1)
	assert.Equal(t, "d1", results[0].DocID)
	for range 2 {
		doc, err := reader.ReadVersion(h.ctx, "d1", "v1")
		assert.ErrorIs(t, err, youdubot.ErrInvalidQueryResponse)
		assert.Empty(t, doc)
	}
}
