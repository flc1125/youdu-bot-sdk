package youdubot_test

import (
	"context"
	"encoding/json"
	"errors"
	"iter"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	youdubot "github.com/flc1125/youdu-bot-sdk"
	"github.com/flc1125/youdu-bot-sdk/im"
)

func assertRequest(t *testing.T, r *http.Request, want string) {
	t.Helper()
	expected, actual := json.NewDecoder(strings.NewReader(want)), json.NewDecoder(r.Body)
	// Retain the exact spelling of sender IDs larger than 2^53.
	expected.UseNumber()
	actual.UseNumber()
	var a, b any
	if assert.NoError(t, expected.Decode(&a)) && assert.NoError(t, actual.Decode(&b)) {
		assert.Equal(t, a, b)
	}
}

func queryReply(t *testing.T, w http.ResponseWriter, status, code int, data string) {
	t.Helper()
	w.Header().Set("xy-status-code", strconv.Itoa(code))
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_, err := w.Write([]byte(data))
	assert.NoError(t, err)
}

func assertTokenRequest(t *testing.T, r *http.Request) {
	t.Helper()
	assert.Empty(t, r.Header.Get("xy-authorization"))
	assertRequest(t, r, `{"grant_type":"client_credentials","client_source":"bot","client_id":"test-bot","client_secret":"secret"}`)
}

func queryHandler(t *testing.T, next http.HandlerFunc) http.HandlerFunc {
	t.Helper()
	return func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, http.MethodPost, r.Method)
		assert.Equal(t, "application/json", r.Header.Get("Content-Type"))
		assert.Empty(t, r.URL.RawQuery)
		assert.Empty(t, r.Header.Get("x-token"))
		if r.URL.Path == "/cgi/v5/token" {
			assertTokenRequest(t, r)
			queryReply(t, w, 200, 0, `{"access_token":"synthetic","expires_in":7200}`)
			return
		}
		assert.Equal(t, "Bearer synthetic", r.Header.Get("xy-authorization"))
		next(w, r)
	}
}

func newQueryClient(t *testing.T, next http.HandlerFunc) *youdubot.Client {
	t.Helper()
	return newClient(t, newFakeServer(t, nil, queryHandler(t, next)))
}

func TestConcurrentQueryTokens(t *testing.T) {
	t.Parallel()
	const readers = 6
	var tokens, stale atomic.Int32
	started := make(chan struct{})
	allStale := make(chan struct{})
	release, permit := context.WithCancel(t.Context())
	defer permit()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	client := newClient(t, newFakeServer(t, nil, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/cgi/v5/token" {
			if tokens.Add(1) == 1 {
				close(started)
				select {
				case <-release.Done():
				case <-ctx.Done():
					return
				}
				queryReply(t, w, 200, 0, `{"access_token":"old"}`)
			} else {
				queryReply(t, w, 200, 0, `{"access_token":"new"}`)
			}
			return
		}
		if r.Header.Get("xy-authorization") == "Bearer old" {
			if stale.Add(1) == readers {
				close(allStale)
			}
			select {
			case <-allStale:
				queryReply(t, w, 401, 70003, `{}`)
			case <-ctx.Done():
			}
			return
		}
		assert.Equal(t, "Bearer new", r.Header.Get("xy-authorization"))
		queryReply(t, w, 200, 0, `{"sessions":[],"hasMore":false}`)
	}))
	var group sync.WaitGroup
	for range readers {
		group.Go(func() { _, err := client.IM().Sessions(ctx, im.SessionQuery{}); assert.NoError(t, err) })
	}
	receive(t, ctx, started)
	canceled, stop := context.WithCancel(ctx)
	stop()
	_, err := client.IM().Sessions(canceled, im.SessionQuery{})
	assert.ErrorIs(t, err, context.Canceled)
	permit()
	group.Wait()
	assert.EqualValues(t, 2, tokens.Load())
}

func TestQueryCanceledDuringRefresh(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	release := make(chan struct{})
	defer close(release)
	var tokens, reads atomic.Int32
	client := newClient(t, newFakeServer(t, nil, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/cgi/v5/token" {
			if tokens.Add(1) == 1 {
				queryReply(t, w, 200, 0, `{"access_token":"old"}`)
				return
			}
			cancel()
			<-release // Let the client observe cancellation before the handler can return HTTP 200.
			return
		}
		reads.Add(1)
		queryReply(t, w, 401, 70003, `{}`)
	}))
	_, err := client.IM().Sessions(ctx, im.SessionQuery{})
	require.ErrorIs(t, err, context.Canceled)
	assert.EqualValues(t, 2, tokens.Load())
	assert.EqualValues(t, 1, reads.Load())
}

func TestRejectedRefreshIsNotReused(t *testing.T) {
	t.Parallel()
	var tokens atomic.Int32
	attempts := make(chan string, 4)
	c := newClient(t, newFakeServer(t, nil, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/cgi/v5/token" {
			token := strconv.Itoa(int(tokens.Add(1)))
			queryReply(t, w, 200, 0, `{"access_token":"`+token+`"}`)
			return
		}
		token := r.Header.Get("xy-authorization")
		attempts <- token
		if token == "Bearer 3" {
			queryReply(t, w, 200, 0, `{"sessions":[],"hasMore":false}`)
			return
		}
		queryReply(t, w, 401, 70003, "{}")
	}))
	_, err := c.IM().Sessions(t.Context(), im.SessionQuery{})
	require.Error(t, err)
	_, err = c.IM().Sessions(t.Context(), im.SessionQuery{})
	require.NoError(t, err)
	require.Len(t, attempts, 3)
	for _, want := range []string{"Bearer 1", "Bearer 2", "Bearer 3"} {
		assert.Equal(t, want, <-attempts)
	}
}

func TestQueryFailures(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name   string
		token  bool
		code   int
		status int
		body   string
	}{
		{"no token", true, 0, 200, `{}`},
		{"invalid token", true, 0, 200, `{"access_token":"private\nvalue"}`},
		{"token denied", true, 70004, 401, `{"content":"private"}`},
		{"invalid JSON", false, 0, 200, `{private`},
		{"missing fields", false, 0, 200, `{"sessions":[]}`},
		{"missing status", false, 0, 0, `{"sessions":[],"hasMore":false}`},
		{"expired twice", false, 70003, 401, `{"content":"private"}`},
		{"redirect", false, 0, 307, `{}`},
		{"rate limit", false, 70006, 429, `{}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var calls atomic.Int32
			client := newClient(t, newFakeServer(t, nil, func(w http.ResponseWriter, r *http.Request) {
				if !tc.token && r.URL.Path == "/cgi/v5/token" {
					queryReply(t, w, 200, 0, `{"access_token":"private"}`)
					return
				}
				calls.Add(1)
				if tc.status == 307 {
					w.Header().Set("Location", "/redirected")
				}
				if tc.status == 0 {
					_, _ = w.Write([]byte(tc.body))
					return
				}
				queryReply(t, w, tc.status, tc.code, tc.body)
			}))
			_, err := client.IM().Sessions(t.Context(), im.SessionQuery{})
			require.Error(t, err)
			assert.NotContains(t, err.Error(), "private")
			if tc.status == 200 || tc.status == 0 {
				assert.ErrorIs(t, err, youdubot.ErrInvalidQueryResponse)
			} else {
				var failure *youdubot.QueryError
				require.ErrorAs(t, err, &failure)
				assert.Equal(t, tc.code, failure.Code)
				assert.Equal(t, tc.status, failure.HTTPStatus)
			}
			want := 1
			if tc.code == 70003 {
				want++
			}
			assert.EqualValues(t, want, calls.Load())
		})
	}
}

func TestCollect(t *testing.T) {
	t.Parallel()
	failed := errors.New("page failed")
	listing := func(err error) iter.Seq2[int, error] {
		return func(yield func(int, error) bool) {
			if yield(1, nil) && yield(2, nil) && err != nil {
				yield(0, err)
			}
		}
	}
	records, err := youdubot.Collect(listing(nil))
	require.NoError(t, err)
	assert.Equal(t, []int{1, 2}, records)
	records, err = youdubot.Collect(listing(failed))
	require.ErrorIs(t, err, failed)
	assert.Nil(t, records)
}
