package im

import (
	"io"
	"net/http"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	v5 "github.com/flc1125/youdu-bot-sdk/internal/v5"
)

type transport func() string

// RoundTrip answers the token exchange, then uses f for each query.
func (f transport) RoundTrip(r *http.Request) (*http.Response, error) {
	if err := r.Context().Err(); err != nil {
		return nil, err
	}
	body := `{"access_token":"test"}`
	if r.URL.Path != "/cgi/v5/token" {
		body = f()
	}
	return &http.Response{
		StatusCode: http.StatusOK,
		Header:     http.Header{http.CanonicalHeaderKey("xy-status-code"): {"0"}},
		Body:       io.NopCloser(strings.NewReader(body)),
	}, nil
}

func testReader(f transport) *Reader {
	return NewReader(v5.New(&http.Client{Transport: f}, "https://test", "bot", "secret"))
}

func TestSessionPageBudget(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, padding string
		pages         int
	}{
		{"pages", "", 10_000},
		{"cursor bytes", strings.Repeat("x", v5.MaxBytes/4), 4},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var n int
			r := testReader(func() string {
				n++
				return `{"sessions":[{}],"hasMore":true,"nextCursor":"` + strconv.Itoa(n) + tc.padding + `"}`
			})
			var records, failures int
			for _, err := range r.AllSessions(t.Context()) {
				if err != nil {
					require.ErrorIs(t, err, v5.ErrPaginationLimit)
					failures++
					continue
				}
				records++
			}
			assert.Equal(t, 1, failures)
			assert.Equal(t, tc.pages, n)
			assert.Equal(t, n, records)
		})
	}
}

func BenchmarkMessagePage(b *testing.B) {
	const item = `{"syncId":42,"msgType":0,"sender":71,"content":"hello"}`
	body := `{"messages":[` + strings.Repeat(item+",", 199) + item + `],"hasMore":false}`
	r := testReader(func() string { return body })
	b.ReportAllocs()
	b.SetBytes(int64(len(body)))
	for b.Loop() {
		if _, err := r.Messages(b.Context(), MessageQuery{SessionID: "g", Limit: 200}); err != nil {
			b.Fatal(err)
		}
	}
}
