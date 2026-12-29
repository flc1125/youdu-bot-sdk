// Package v5 authenticates and executes read-only V5 queries over HTTPS.
package v5

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/flc1125/youdu-bot-sdk/internal/transport"
)

var (
	// ErrInvalidResponse indicates an invalid or oversized V5 response.
	ErrInvalidResponse = errors.New("youdubot: invalid query response")
	// ErrPaginationLimit means a listing would exceed the page or cursor
	// budget. The caller may have already consumed valid pages.
	ErrPaginationLimit = errors.New("youdubot: pagination limit exceeded")
	// ErrInvalidCursor indicates that a page cannot advance to a new cursor.
	ErrInvalidCursor = errors.New("youdubot: query cursor did not advance")
)

// V5 business codes reported by [QueryError]. HTTPStatus can distinguish
// permission failures for an operation from those for a single resource.
const (
	CodeInvalidArgument    = 70001
	CodeServiceUnavailable = 70002
	CodeAccessTokenInvalid = 70003
	CodeAccessDenied       = 70004
	CodeInternalError      = 70005
	CodeRateLimited        = 70006
	CodeResourceNotFound   = 70007
)

// QueryError is an HTTP or business error from a V5 read or token exchange.
// The server body is deliberately omitted to avoid exposing private data.
type QueryError struct {
	// HTTPStatus is the HTTP response status.
	HTTPStatus int
	// Code is the xy-status-code value, or zero if unavailable.
	Code int
}

// Error returns the numeric status and code without echoing the response.
func (e *QueryError) Error() string {
	return fmt.Sprintf("youdubot: query failed (HTTP %d, code %d)", e.HTTPStatus, e.Code)
}

// TokenError marks a failed token exchange. Token and document endpoints can
// return identical status codes, so batch readers need to know the source.
type TokenError struct{ err error }

func (e *TokenError) Error() string { return e.err.Error() }

// Unwrap returns the public error.
func (e *TokenError) Unwrap() error { return e.err }

// Client has credentials with a lifecycle independent of WebSocket authentication.
type Client struct {
	http          *http.Client
	baseURL       string
	botID, secret string

	mu      sync.Mutex
	pending *tokenExchange
	token   *accessToken
}

// New creates a client for the server at baseURL. It sends no requests until
// the first query.
func New(client *http.Client, baseURL, botID, secret string) *Client {
	return &Client{http: client, baseURL: baseURL, botID: botID, secret: secret}
}

type accessToken struct {
	value string
	until time.Time
}

// Callers share only a currently running exchange. One canceled reader
// cannot stop another reader's exchange. The last one cancels the request.
type tokenExchange struct {
	done    chan struct{}
	cancel  context.CancelFunc
	readers int
	token   *accessToken
	err     error
}

func (c *Client) accessToken(ctx context.Context) (*accessToken, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	c.mu.Lock()
	if token := c.token; token != nil && (token.until.IsZero() || time.Now().Before(token.until)) {
		c.mu.Unlock()
		return token, nil
	}
	x := c.pending
	if x == nil {
		exchangeCtx, cancel := context.WithCancel(context.WithoutCancel(ctx))
		x = &tokenExchange{done: make(chan struct{}), cancel: cancel}
		c.pending = x
		go c.exchangeToken(exchangeCtx, x)
	}
	x.readers++
	c.mu.Unlock()
	select {
	case <-x.done:
		return x.token, x.err
	case <-ctx.Done():
		c.mu.Lock()
		x.readers--
		if x.readers == 0 && c.pending == x {
			c.pending = nil
			x.cancel()
		}
		c.mu.Unlock()
		return nil, ctx.Err()
	}
}

func (c *Client) exchangeToken(ctx context.Context, x *tokenExchange) {
	defer x.cancel()
	x.token, x.err = c.fetchToken(ctx)
	c.mu.Lock()
	// The last reader may have canceled and another exchange may have started.
	if c.pending == x {
		c.pending = nil
		c.token = x.token
	}
	close(x.done)
	c.mu.Unlock()
}

func (c *Client) fetchToken(ctx context.Context) (*accessToken, error) {
	body := map[string]string{
		"grant_type": "client_credentials", "client_source": "bot",
		"client_id": c.botID, "client_secret": c.secret,
	}
	var auth struct {
		Token     string `json:"access_token"`
		ExpiresIn int64  `json:"expires_in"`
	}
	started := time.Now()
	if err := c.post(ctx, "/token", "", body, &auth); err != nil {
		return nil, &TokenError{err: err}
	}
	if auth.Token == "" || strings.ContainsAny(auth.Token, " \r\n\t") || auth.ExpiresIn < 0 {
		return nil, ErrInvalidResponse
	}
	token := &accessToken{value: auth.Token}
	if auth.ExpiresIn > 0 {
		token.until = started.Add(time.Duration(min(auth.ExpiresIn, 86400)) * time.Second)
	}
	return token, nil
}

// Query posts body to a path below /cgi/v5 and decodes the response into dst.
// It replaces a rejected access token once.
func (c *Client) Query(ctx context.Context, path string, body, dst any) error {
	if c == nil {
		return errors.New("youdubot: query reader has no client")
	}
	for attempt := 0; ; attempt++ {
		token, err := c.accessToken(ctx)
		if err != nil {
			return err
		}
		err = c.post(ctx, path, token.value, body, dst)
		if failure, ok := errors.AsType[*QueryError](err); !ok || failure.Code != CodeAccessTokenInvalid {
			return err
		}
		// Evict even the rejected replacement, but never a newer token.
		c.mu.Lock()
		if c.token == token {
			c.token = nil
		}
		c.mu.Unlock()
		if attempt == 1 {
			return err
		}
	}
}

// MaxBytes limits one response and the records and cursors of one listing.
const MaxBytes = 32 << 20

func (c *Client) post(ctx context.Context, path, token string, body, dst any) error {
	data, err := json.Marshal(body)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.baseURL+"/cgi/v5"+path, bytes.NewReader(data))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	if token != "" {
		req.Header.Set("xy-authorization", "Bearer "+token)
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return &transport.RequestError{Operation: "query", Cause: err}
	}
	defer func() { _ = resp.Body.Close() }()
	code, parseErr := strconv.Atoi(resp.Header.Get("xy-status-code"))
	if resp.StatusCode != http.StatusOK || code != 0 {
		return &QueryError{HTTPStatus: resp.StatusCode, Code: code}
	}
	if parseErr != nil {
		return ErrInvalidResponse
	}
	data, err = io.ReadAll(io.LimitReader(resp.Body, MaxBytes+1))
	if err != nil {
		return err
	}
	if len(data) > MaxBytes || json.Unmarshal(data, dst) != nil {
		return ErrInvalidResponse
	}
	return nil
}
