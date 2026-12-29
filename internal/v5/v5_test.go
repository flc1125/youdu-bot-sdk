package v5

import (
	"context"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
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

func newTestClient(f queryTransport) *Client {
	return New(&http.Client{Transport: f}, "https://test", "bot", "secret")
}

func TestQueryTransportPrivacy(t *testing.T) {
	t.Parallel()
	c := newTestClient(func(*http.Request) (*http.Response, error) { return nil, context.DeadlineExceeded })
	c.token = &accessToken{value: "test"}
	err := c.Query(t.Context(), "/private-marker", nil, nil)
	require.ErrorIs(t, err, context.DeadlineExceeded)
	var cause *url.Error
	require.ErrorAs(t, err, &cause)
	assert.NotContains(t, err.Error(), "private-marker")
}

func TestCanceledTokenCannotReplaceNewerToken(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		var calls atomic.Int32
		release := make(chan struct{})
		c := newTestClient(func(r *http.Request) (*http.Response, error) {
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
		go func() { _, err := c.accessToken(ctx); result <- err }()
		synctest.Wait()
		cancel()
		require.ErrorIs(t, <-result, context.Canceled)
		current, err := c.accessToken(t.Context())
		require.NoError(t, err)
		require.Equal(t, "current", current.value)
		close(release)
		synctest.Wait()
		cached, err := c.accessToken(t.Context())
		require.NoError(t, err)
		assert.Same(t, current, cached)
		assert.EqualValues(t, 2, calls.Load())
	})
}

func TestConcurrentTokenFailure(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		var calls atomic.Int32
		release := make(chan struct{})
		c := newTestClient(func(r *http.Request) (*http.Response, error) {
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
		read := func(ctx context.Context) { failures <- c.Query(ctx, "/im/sessions", nil, new(any)) }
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
