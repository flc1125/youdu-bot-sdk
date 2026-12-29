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
	"time"
)

var (
	// ErrInvalidQueryResponse indicates an invalid or oversized V5 response.
	ErrInvalidQueryResponse = errors.New("youdubot: invalid query response")
	// ErrInvalidCursor indicates that a page cannot advance to a new cursor.
	ErrInvalidCursor = errors.New("youdubot: query cursor did not advance")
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
	gate  chan struct{}
	token *accessToken
}

type accessToken struct {
	value string
	until time.Time
}

// Serialize only token acquisition. Concurrent readers that received 70003
// for the same token reuse the first caller's replacement.
func (c *Client) queryToken(ctx context.Context, rejected *accessToken) (*accessToken, error) {
	select {
	case c.queries.gate <- struct{}{}:
		defer func() { <-c.queries.gate }()
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	token := c.queries.token
	if token != nil && token != rejected && (token.until.IsZero() || time.Now().Before(token.until)) {
		return token, nil
	}
	c.queries.token = nil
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
	token = &accessToken{value: auth.Token}
	if auth.ExpiresIn > 0 {
		token.until = started.Add(time.Duration(min(auth.ExpiresIn, 86400)) * time.Second)
	}
	c.queries.token = token
	return token, nil
}

func (c *Client) query(ctx context.Context, path string, body, dst any) error {
	token, err := c.queryToken(ctx, nil)
	if err != nil {
		return err
	}
	err = c.postV5(ctx, path, token.value, body, dst)
	if failure, ok := errors.AsType[*QueryError](err); !ok || failure.Code != 70003 {
		return err
	}
	token, err = c.queryToken(ctx, token)
	if err != nil {
		return err
	}
	return c.postV5(ctx, path, token.value, body, dst)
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
		return err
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
