package youdubot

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
)

var (
	// ErrInvalidQueryResponse indicates an invalid or oversized V5 response.
	ErrInvalidQueryResponse = errors.New("youdubot: invalid query response")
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

// Token and document endpoints can return identical status codes. Keep the
// source available to batch readers without changing the public error.
type tokenExchangeError struct{ err error }

func (e *tokenExchangeError) Error() string { return e.err.Error() }
func (e *tokenExchangeError) Unwrap() error { return e.err }

// V5 credentials have a lifecycle independent of WebSocket authentication.
type queryAuth struct {
	mu      sync.Mutex
	pending *tokenExchange
	token   *accessToken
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

func (c *Client) queryToken(ctx context.Context) (*accessToken, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	a := &c.queries
	a.mu.Lock()
	if token := a.token; token != nil && (token.until.IsZero() || time.Now().Before(token.until)) {
		a.mu.Unlock()
		return token, nil
	}
	x := a.pending
	if x == nil {
		exchangeCtx, cancel := context.WithCancel(context.WithoutCancel(ctx))
		x = &tokenExchange{done: make(chan struct{}), cancel: cancel}
		a.pending = x
		go c.exchangeToken(exchangeCtx, x)
	}
	x.readers++
	a.mu.Unlock()
	select {
	case <-x.done:
		return x.token, x.err
	case <-ctx.Done():
		a.mu.Lock()
		x.readers--
		if x.readers == 0 && a.pending == x {
			a.pending = nil
			x.cancel()
		}
		a.mu.Unlock()
		return nil, ctx.Err()
	}
}

func (c *Client) exchangeToken(ctx context.Context, x *tokenExchange) {
	defer x.cancel()
	x.token, x.err = c.fetchToken(ctx)
	a := &c.queries
	a.mu.Lock()
	// The last reader may have canceled and another exchange may have started.
	if a.pending == x {
		a.pending = nil
		a.token = x.token
	}
	close(x.done)
	a.mu.Unlock()
}

func (c *Client) fetchToken(ctx context.Context) (*accessToken, error) {
	body := map[string]string{
		"grant_type": "client_credentials", "client_source": "bot",
		"client_id": c.cfg.botID, "client_secret": c.cfg.secret,
	}
	var auth struct {
		Token     string `json:"access_token"`
		ExpiresIn int64  `json:"expires_in"`
	}
	started := time.Now()
	if err := c.postV5(ctx, "/token", "", body, &auth); err != nil {
		return nil, &tokenExchangeError{err: err}
	}
	if auth.Token == "" || strings.ContainsAny(auth.Token, " \r\n\t") || auth.ExpiresIn < 0 {
		return nil, ErrInvalidQueryResponse
	}
	token := &accessToken{value: auth.Token}
	if auth.ExpiresIn > 0 {
		token.until = started.Add(time.Duration(min(auth.ExpiresIn, 86400)) * time.Second)
	}
	return token, nil
}

func (c *Client) query(ctx context.Context, path string, body, dst any) error {
	for attempt := 0; ; attempt++ {
		token, err := c.queryToken(ctx)
		if err != nil {
			return err
		}
		err = c.postV5(ctx, path, token.value, body, dst)
		if failure, ok := errors.AsType[*QueryError](err); !ok || failure.Code != CodeAccessTokenInvalid {
			return err
		}
		// Evict even the rejected replacement, but never a newer token.
		c.queries.mu.Lock()
		if c.queries.token == token {
			c.queries.token = nil
		}
		c.queries.mu.Unlock()
		if attempt == 1 {
			return err
		}
	}
}

const maxQueryBytes = 32 << 20

func (c *Client) postV5(ctx context.Context, path, token string, body, dst any) error {
	data, err := json.Marshal(body)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.cfg.ep.http+"/cgi/v5"+path, bytes.NewReader(data))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	if token != "" {
		req.Header.Set("xy-authorization", "Bearer "+token)
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return &requestError{operation: "query", cause: err}
	}
	defer func() { _ = resp.Body.Close() }()
	code, parseErr := strconv.Atoi(resp.Header.Get("xy-status-code"))
	if resp.StatusCode != http.StatusOK || code != 0 {
		return &QueryError{HTTPStatus: resp.StatusCode, Code: code}
	}
	if parseErr != nil {
		return ErrInvalidQueryResponse
	}
	data, err = io.ReadAll(io.LimitReader(resp.Body, maxQueryBytes+1))
	if err != nil {
		return err
	}
	if len(data) > maxQueryBytes || json.Unmarshal(data, dst) != nil {
		return ErrInvalidQueryResponse
	}
	return nil
}
