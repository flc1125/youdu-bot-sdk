package youdubot_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	youdubot "github.com/flc1125/youdu-bot-sdk"
	"github.com/flc1125/youdu-bot-sdk/kb"
)

func startKB(t *testing.T, next http.HandlerFunc) (harness, *kb.Reader) {
	t.Helper()
	return startKBWithHTTP(t, queryHandler(t, next))
}

func startKBWithHTTP(t *testing.T, handler http.HandlerFunc) (harness, *kb.Reader) {
	t.Helper()
	server := newFakeServer(t, func(s fakeSocket) {
		if _, ok := s.accept(map[string]any{"token": "socket-session", "ownerGid": 88}); ok && s.message("callback", textMessage) {
			s.drain()
		}
	}, handler)
	rec := newRecorder()
	h := start(t, server, rec.handlers())
	return h, receive(t, h.ctx, rec.messages).KB()
}

func TestKnowledgeBaseIdentity(t *testing.T) {
	t.Parallel()
	var queries atomic.Int32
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
	}, queryHandler(t, func(w http.ResponseWriter, r *http.Request) {
		queries.Add(1)
		// Reads keep the original sender after the message is edited.
		assertRequest(t, r, `{"gids":[9007199254740993],"limit":500}`)
		queryReply(t, w, 200, 0, `{"records":[],"nextCursor":""}`)
	}))
	rec := newRecorder()
	h := start(t, server, rec.handlers())
	for range 4 {
		in := receive(t, h.ctx, rec.messages)
		known := in.Sender.UserID == "9007199254740993"
		in.Sender.UserID = "123"
		_, err := youdubot.Collect(in.KB().Wikis(h.ctx))
		if known {
			assert.NoError(t, err)
		} else {
			assert.ErrorIs(t, err, kb.ErrInvalidScope)
		}
	}
	assert.EqualValues(t, 1, queries.Load())
}

func TestKnowledgeBaseAsUser(t *testing.T) {
	t.Parallel()
	var queries atomic.Int32
	client := newQueryClient(t, func(w http.ResponseWriter, r *http.Request) {
		queries.Add(1)
		assertRequest(t, r, `{"gids":[42],"limit":500}`)
		queryReply(t, w, 200, 0, `{"records":[{"wikiId":"w"}],"nextCursor":""}`)
	})
	wikis, err := youdubot.Collect(client.KB(kb.AsUser("42")).Wikis(t.Context()))
	require.NoError(t, err)
	assert.Len(t, wikis, 1)
	for _, scope := range []kb.Scope{{}, kb.AsUser(""), kb.AsUser("0"), kb.AsUser("-1"), kb.AsUser("name"), kb.AsUser(" 42")} {
		_, err := client.KB(scope).ReadDocument(t.Context(), "d")
		assert.ErrorIs(t, err, kb.ErrInvalidScope)
	}
	assert.EqualValues(t, 1, queries.Load())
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
	wikis, err := youdubot.Collect(reader.Wikis(h.ctx))
	require.NoError(t, err)
	require.Len(t, wikis, 1)
	assert.Equal(t, "w", wikis[0].ID)
	assert.Equal(t, "Space", wikis[0].Name)
	assert.Contains(t, string(wikis[0].Raw), "extra")
	docs, err := youdubot.Collect(reader.Documents(h.ctx, wikis[0].ID))
	require.NoError(t, err)
	require.Len(t, docs, 1)
	assert.Equal(t, "d", docs[0].ID)
	assert.Equal(t, "A/Intro", docs[0].Path)
	versions, err := youdubot.Collect(reader.Versions(h.ctx, docs[0].ID))
	require.NoError(t, err)
	require.Len(t, versions, 1)
	assert.Equal(t, "9007199254740993", versions[0].ID)
	empty, err := youdubot.Collect(reader.Wikis(h.ctx))
	require.NoError(t, err)
	assert.Empty(t, empty)
}

func TestDocuments(t *testing.T) {
	t.Parallel()
	t.Run("lazy and repeatable", testDocumentTraversal)
	t.Run("cancellation", testDocumentCancellation)
	t.Run("invalid inputs", func(t *testing.T) {
		h, reader := startKBWithHTTP(t, func(http.ResponseWriter, *http.Request) {
			t.Error("invalid input triggered an HTTP request")
		})
		for _, tc := range []struct {
			reader *kb.Reader
			id     string
		}{{reader, "../bad"}, {nil, "w"}, {new(kb.Reader), "w"}} {
			var calls int
			for doc, err := range tc.reader.Documents(h.ctx, tc.id) {
				calls++
				assert.Zero(t, doc)
				if tc.id == "w" {
					assert.ErrorIs(t, err, kb.ErrInvalidScope)
				} else {
					assert.ErrorContains(t, err, "invalid knowledge base ID")
				}
			}
			assert.Equal(t, 1, calls)
		}
	})
	for _, tc := range []struct {
		name         string
		status, code int
		body         string
		want         error
	}{
		{"denied", 401, 70004, `{"records":[],"nextCursor":""}`, &youdubot.QueryError{HTTPStatus: 401, Code: 70004}},
		{"bad record", 200, 0, `{"records":[{"id":"valid"},null],"nextCursor":"more"}`, youdubot.ErrInvalidQueryResponse},
		{"bad record and repeated cursor", 200, 0, `{"records":[null],"nextCursor":"a"}`, youdubot.ErrInvalidQueryResponse},
		{"missing cursor", 200, 0, `{"records":[]}`, youdubot.ErrInvalidQueryResponse},
		{"broken JSON", 200, 0, `{"records":`, youdubot.ErrInvalidQueryResponse},
		{"repeated cursor", 200, 0, `{"records":[{"id":"again"}],"nextCursor":"a"}`, youdubot.ErrInvalidCursor},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var calls atomic.Int32
			h, reader := startKB(t, func(w http.ResponseWriter, r *http.Request) {
				switch calls.Add(1) {
				case 1, 3:
					assertRequest(t, r, `{"gids":[9007199254740993],"limit":500,"flat":true}`)
					queryReply(t, w, 200, 0, `{"records":[{"id":"first"}],"nextCursor":"a"}`)
				case 2, 4:
					assertRequest(t, r, `{"gids":[9007199254740993],"limit":500,"flat":true,"cursor":"a"}`)
					queryReply(t, w, tc.status, tc.code, tc.body)
				default:
					t.Error("unexpected request after a failed page")
				}
			})
			var yields int
			for doc, err := range reader.Documents(h.ctx, "w") {
				yields++
				if yields == 1 {
					require.NoError(t, err)
					assert.Equal(t, "first", doc.ID)
				} else {
					assert.Zero(t, doc)
					assert.Equal(t, tc.want, err)
				}
			}
			assert.Equal(t, 2, yields)
			require.EqualValues(t, 2, calls.Load())
			docs, err := youdubot.Collect(reader.Documents(h.ctx, "w"))
			assert.Nil(t, docs)
			assert.Equal(t, tc.want, err)
			assert.EqualValues(t, 4, calls.Load())
		})
	}
}

func testDocumentTraversal(t *testing.T) {
	var tokens, reads atomic.Int32
	handler := queryHandler(t, func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "/cgi/v5/kb/wikis/w/docs/tree", r.URL.Path)
		switch reads.Add(1) {
		case 1, 2, 5:
			assertRequest(t, r, `{"gids":[9007199254740993],"limit":500,"flat":true}`)
			queryReply(t, w, 200, 0, `{"records":[{"docId":9007199254740993,"title":"First","path":"A","extra":true},{"id":"d2"}],"nextCursor":"a+/=="}`)
		case 3, 6:
			assertRequest(t, r, `{"gids":[9007199254740993],"limit":500,"flat":true,"cursor":"a+/=="}`)
			queryReply(t, w, 200, 0, `{"records":[],"nextCursor":"b"}`)
		case 4, 7:
			assertRequest(t, r, `{"gids":[9007199254740993],"limit":500,"flat":true,"cursor":"b"}`)
			queryReply(t, w, 200, 0, `{"records":[{"docId":"d3"}],"nextCursor":""}`)
		default:
			t.Error("extra document request")
		}
	})
	h, reader := startKBWithHTTP(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/cgi/v5/token" {
			tokens.Add(1)
		}
		handler(w, r)
	})
	listing := reader.Documents(h.ctx, "w")
	assert.Zero(t, tokens.Load())
	assert.Zero(t, reads.Load())
	for doc, err := range listing {
		require.NoError(t, err)
		assert.Contains(t, string(doc.Raw), "extra")
		break
	}
	require.EqualValues(t, 1, tokens.Load())
	require.EqualValues(t, 1, reads.Load())
	docs, err := youdubot.Collect(listing)
	require.NoError(t, err)
	require.Len(t, docs, 3)
	assert.Equal(t, "9007199254740993", docs[0].ID)
	assert.Equal(t, "First", docs[0].Title)
	assert.Equal(t, "A", docs[0].Path)
	assert.Equal(t, "d2", docs[1].ID)
	assert.Equal(t, "d3", docs[2].ID)
	require.EqualValues(t, 4, reads.Load())
	all, err := youdubot.Collect(reader.Documents(h.ctx, "w"))
	require.NoError(t, err)
	assert.Equal(t, docs, all)
	assert.EqualValues(t, 7, reads.Load())
	assert.EqualValues(t, 1, tokens.Load())
}

func testDocumentCancellation(t *testing.T) {
	var calls atomic.Int32
	h, reader := startKB(t, func(w http.ResponseWriter, _ *http.Request) {
		calls.Add(1)
		queryReply(t, w, 200, 0, `{"records":[{"docId":"d"}],"nextCursor":"a"}`)
	})
	ctx, cancel := context.WithCancel(h.ctx)
	defer cancel()
	var yields int
	for doc, err := range reader.Documents(ctx, "w") {
		yields++
		if yields == 1 {
			require.NoError(t, err)
			cancel()
		} else {
			assert.ErrorIs(t, err, context.Canceled)
			assert.Zero(t, doc)
		}
	}
	assert.Equal(t, 2, yields)
	assert.EqualValues(t, 1, calls.Load())
}

func TestDocumentPageLimits(t *testing.T) {
	for _, more := range []bool{false, true} {
		t.Run(fmt.Sprintf("page 100 has next=%t", more), func(t *testing.T) {
			var calls atomic.Int32
			h, reader := startKB(t, func(w http.ResponseWriter, r *http.Request) {
				n := calls.Add(1)
				if n > 100 {
					t.Error("requested page 101")
					return
				}
				var args struct{ Cursor string }
				assert.NoError(t, json.NewDecoder(r.Body).Decode(&args))
				if n > 1 {
					assert.Equal(t, fmt.Sprint(n-1), args.Cursor)
				}
				next := fmt.Sprint(n)
				if n == 100 && !more {
					next = ""
				}
				queryReply(t, w, 200, 0, `{"records":[{}],"nextCursor":"`+next+`"}`)
			})
			var pages, failures int
			for doc, err := range reader.Documents(h.ctx, "w") {
				if err != nil {
					assert.ErrorContains(t, err, "100 pages")
					assert.ErrorIs(t, err, youdubot.ErrPaginationLimit)
					assert.Zero(t, doc)
					failures++
					continue
				}
				pages++
			}
			assert.Equal(t, 100, pages)
			assert.EqualValues(t, 100, calls.Load())
			if more {
				assert.Equal(t, 1, failures)
			} else {
				assert.Zero(t, failures)
			}
		})
	}

	// Padding inside the object counts toward both limits. Trailing
	// whitespace outside the JSON counts only toward the response limit.
	const (
		limit  = 32 << 20
		prefix = `{"records":[`
		suffix = `],"nextCursor":"next"}`
		spare  = len(prefix) + len(suffix)
	)
	payload := bytes.Repeat([]byte(" "), limit+1)
	copy(payload, prefix+"{")
	copy(payload[limit-len(suffix)-1:], "}"+suffix)
	for _, tc := range []struct {
		name          string
		first, second int
		wantPages     int
	}{
		{"exact response and total", limit, spare, 2},
		{"response over by one", limit + 1, 0, 0},
		{"total over by one", limit, spare + 1, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var calls atomic.Int32
			h, reader := startKB(t, func(w http.ResponseWriter, _ *http.Request) {
				switch calls.Add(1) {
				case 1:
					w.Header().Set("xy-status-code", "0")
					_, err := w.Write(payload[:tc.first])
					assert.NoError(t, err)
				case 2:
					if tc.second < 2 {
						t.Error("unexpected second page")
						return
					}
					record := "{" + string(bytes.Repeat([]byte(" "), tc.second-2)) + "}"
					queryReply(t, w, 200, 0, prefix+record+`],"nextCursor":""}`)
				default:
					t.Error("unexpected page")
				}
			})
			var sizes []int
			var failures int
			for doc, err := range reader.Documents(h.ctx, "w") {
				if err != nil {
					assert.ErrorIs(t, err, youdubot.ErrInvalidQueryResponse)
					assert.Zero(t, doc)
					failures++
					continue
				}
				sizes = append(sizes, len(doc.Raw))
			}
			require.Len(t, sizes, tc.wantPages)
			if tc.wantPages == 2 {
				assert.Equal(t, limit, sizes[0]+sizes[1])
				assert.Zero(t, failures)
			} else {
				assert.Equal(t, 1, failures)
			}
			assert.EqualValues(t, len(sizes)+failures, calls.Load())
		})
	}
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
	results, err := reader.ReadDocuments(h.ctx, []string{"missing", "forbidden", "d"})
	require.NoError(t, err)
	require.Len(t, results, 3)
	assert.Equal(t, "missing", results[0].DocID)
	assert.Equal(t, "forbidden", results[1].DocID)
	assert.Equal(t, "d", results[2].DocID)
	assert.NoError(t, results[2].Err)
	assert.Equal(t, current, results[2].Document)
	for i, code := range []int{70007, 70004} {
		var q *youdubot.QueryError
		require.ErrorAs(t, results[i].Err, &q)
		assert.Equal(t, code, q.Code)
		assert.NotContains(t, q.Error(), "private")
		assert.Empty(t, results[i].Document)
	}
}

func TestReadDocumentsAuthFailure(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name    string
		refresh bool
		status  int
		code    int
	}{
		{"initial denial", false, 500, 70004},
		{"initial missing", false, 200, 70007},
		{"refresh denial", true, 500, 70004},
		{"refresh missing", true, 200, 70007},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var tokens, docs atomic.Int32
			h, reader := startKBWithHTTP(t, func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/cgi/v5/token" {
					assertTokenRequest(t, r)
					if tokens.Add(1) == 1 && tc.refresh {
						queryReply(t, w, 200, 0, `{"access_token":"old"}`)
						return
					}
					queryReply(t, w, tc.status, tc.code, `{"content":"private"}`)
					return
				}
				assert.Equal(t, "Bearer old", r.Header.Get("xy-authorization"))
				switch docs.Add(1) {
				case 1:
					assert.Equal(t, "/cgi/v5/kb/docs/d1/content", r.URL.Path)
					queryReply(t, w, 200, 0, `{"content":"first"}`)
				case 2:
					assert.Equal(t, "/cgi/v5/kb/docs/d2/content", r.URL.Path)
					queryReply(t, w, 401, 70003, `{}`)
				default:
					t.Error("unexpected document read after failed refresh")
				}
			})
			results, err := reader.ReadDocuments(h.ctx, []string{"d1", "d2", "d3"})
			if tc.refresh {
				assert.EqualValues(t, 2, tokens.Load())
				assert.EqualValues(t, 2, docs.Load())
				require.Len(t, results, 1)
				assert.Equal(t, "d1", results[0].DocID)
				assert.NoError(t, results[0].Err)
				assert.Equal(t, "first", results[0].Document.Markdown)
			} else {
				assert.EqualValues(t, 1, tokens.Load())
				assert.Zero(t, docs.Load())
				assert.Empty(t, results)
			}
			var failure *youdubot.QueryError
			require.ErrorAs(t, err, &failure)
			assert.Equal(t, tc.status, failure.HTTPStatus)
			assert.Equal(t, tc.code, failure.Code)
			assert.NotContains(t, err.Error(), "private")
		})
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
	check(youdubot.Collect(reader.Wikis(h.ctx)))
	check(youdubot.Collect(reader.Documents(h.ctx, "w")))
	check(youdubot.Collect(reader.Versions(h.ctx, "d")))
	check(reader.ReadDocument(h.ctx, "d"))
	check(reader.ReadVersion(h.ctx, "d", "v"))
	check(reader.ReadDocuments(h.ctx, []string{"d", "next"}))
	assert.EqualValues(t, 6, calls.Load())
	for _, id := range []string{"", ".", "..", "/a", "a/b", "a\\b", "file\n", " a"} {
		_, err := youdubot.Collect(reader.Documents(h.ctx, id))
		assert.Error(t, err)
		_, err = youdubot.Collect(reader.Versions(h.ctx, id))
		assert.Error(t, err)
		_, err = reader.ReadVersion(h.ctx, "d", id)
		assert.Error(t, err)
		_, err = reader.ReadDocument(h.ctx, id)
		assert.Error(t, err)
		_, err = reader.ReadDocuments(h.ctx, []string{"d", id})
		assert.Error(t, err)
	}
	assert.EqualValues(t, 6, calls.Load())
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
	_, err := youdubot.Collect(reader.Documents(h.ctx, "w"))
	assert.ErrorIs(t, err, youdubot.ErrInvalidCursor)
	_, err = youdubot.Collect(reader.Wikis(h.ctx))
	assert.ErrorIs(t, err, youdubot.ErrInvalidQueryResponse)
	_, err = youdubot.Collect(reader.Versions(h.ctx, "d"))
	assert.ErrorIs(t, err, youdubot.ErrInvalidQueryResponse)
	_, err = reader.ReadDocument(h.ctx, "d")
	assert.ErrorIs(t, err, youdubot.ErrInvalidQueryResponse)
	_, err = reader.ReadVersion(h.ctx, "..", "v")
	assert.Error(t, err)
	_, err = reader.ReadDocuments(h.ctx, nil)
	assert.Error(t, err)
	var unbound kb.Reader
	_, err = youdubot.Collect(unbound.Wikis(h.ctx))
	assert.ErrorIs(t, err, kb.ErrInvalidScope)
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
