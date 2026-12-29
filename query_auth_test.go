package youdubot

import (
	"context"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/flc1125/youdu-bot-sdk/im"
)

type queryTransport func(*http.Request) (*http.Response, error)

func (f queryTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	defer func() { _ = r.Body.Close() }()
	return f(r)
}

func queryResponse(data string) *http.Response {
	header := make(http.Header)
	header.Set("xy-status-code", "0")
	return &http.Response{StatusCode: 200, Header: header, Body: io.NopCloser(strings.NewReader(data))}
}

func TestQueryTransportPrivacy(t *testing.T) {
	t.Parallel()
	c, err := New("test", "bot", "secret")
	require.NoError(t, err)
	c.queries.token = &accessToken{value: "test"}
	c.http.Transport = queryTransport(func(*http.Request) (*http.Response, error) { return nil, context.DeadlineExceeded })
	k := KnowledgeBase{client: c, gid: 42}
	_, err = k.ReadDocument(t.Context(), "private-marker")
	require.ErrorIs(t, err, context.DeadlineExceeded)
	var cause *url.Error
	require.ErrorAs(t, err, &cause)
	assert.NotContains(t, err.Error(), "private-marker")
}

func TestKBListReusesFirstPage(t *testing.T) {
	t.Parallel()
	first := []string{"one", "two"}
	docs, err := kbList(func(yield func([]string, error) bool) {
		if yield([]string{}, nil) {
			yield(first, nil)
		}
	})
	require.NoError(t, err)
	require.Equal(t, first, docs)
	assert.Same(t, &first[0], &docs[0])
}

func TestSessionPageBudget(t *testing.T) {
	t.Parallel()
	c, err := New("test", "bot", "secret")
	require.NoError(t, err)
	c.queries.token = &accessToken{value: "test"}
	var n int
	c.http.Transport = queryTransport(func(*http.Request) (*http.Response, error) {
		n++
		return queryResponse(`{"sessions":[],"nextCursor":"` + strconv.Itoa(n) + `","hasMore":true}`), nil
	})
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	var pages int
	var failure error
	for _, err := range c.SessionPages(ctx, im.SessionQuery{}) {
		if err != nil {
			failure = err
			break
		}
		pages++
		if pages > 10000 {
			break
		}
	}
	require.ErrorIs(t, failure, ErrPaginationLimit)
	assert.Equal(t, 10000, n)
	assert.Equal(t, n, pages)
	for _, err := range c.SessionPages(ctx, im.SessionQuery{Cursor: strings.Repeat("x", maxQueryBytes+1)}) {
		require.ErrorIs(t, err, ErrPaginationLimit)
	}
	assert.Equal(t, 10000, n)
}

func TestCanceledTokenCannotReplaceNewerToken(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		c, err := New("test", "bot", "secret")
		require.NoError(t, err)
		var calls atomic.Int32
		release := make(chan struct{})
		c.http.Transport = queryTransport(func(r *http.Request) (*http.Response, error) {
			if calls.Add(1) == 1 {
				<-r.Context().Done()
				<-release
				return queryResponse(`{"access_token":"abandoned"}`), nil
			}
			return queryResponse(`{"access_token":"current"}`), nil
		})
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		result := make(chan error, 1)
		go func() { _, err := c.queryToken(ctx); result <- err }()
		synctest.Wait()
		cancel()
		require.ErrorIs(t, <-result, context.Canceled)
		current, err := c.queryToken(t.Context())
		require.NoError(t, err)
		require.Equal(t, "current", current.value)
		close(release)
		synctest.Wait()
		cached, err := c.queryToken(t.Context())
		require.NoError(t, err)
		assert.Same(t, current, cached)
		assert.EqualValues(t, 2, calls.Load())
	})
}

func TestConcurrentTokenFailure(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		c, err := New("test", "bot", "secret")
		require.NoError(t, err)
		var calls atomic.Int32
		release := make(chan struct{})
		c.http.Transport = queryTransport(func(r *http.Request) (*http.Response, error) {
			calls.Add(1)
			select {
			case <-release:
			case <-r.Context().Done():
				return nil, r.Context().Err()
			}
			h := make(http.Header)
			h.Set("xy-status-code", "70006")
			return &http.Response{StatusCode: 429, Header: h, Body: io.NopCloser(strings.NewReader("{}"))}, nil
		})
		first, cancel := context.WithCancel(t.Context())
		defer cancel()
		failures := make(chan error, 12)
		read := func(ctx context.Context) { _, err := c.ListSessions(ctx, im.SessionQuery{}); failures <- err }
		go read(first)
		synctest.Wait()
		for range 11 {
			go read(t.Context())
		}
		synctest.Wait()
		cancel()
		require.ErrorIs(t, <-failures, context.Canceled)
		synctest.Wait()
		close(release)
		for range 11 {
			var failure *QueryError
			require.ErrorAs(t, <-failures, &failure)
			assert.Equal(t, CodeRateLimited, failure.Code)
		}
		assert.EqualValues(t, 1, calls.Load())
		read(t.Context())
		require.Error(t, <-failures)
		assert.EqualValues(t, 2, calls.Load(), "later reads may try again")
	})
}
