package youdubot

import (
	"iter"

	"github.com/flc1125/youdu-bot-sdk/im"
	v5 "github.com/flc1125/youdu-bot-sdk/internal/v5"
	"github.com/flc1125/youdu-bot-sdk/kb"
)

var (
	// ErrInvalidQueryResponse indicates an invalid or oversized V5 response.
	ErrInvalidQueryResponse = v5.ErrInvalidResponse
	// ErrPaginationLimit means a listing would exceed the page or cursor
	// budget. The caller may have already consumed valid records.
	ErrPaginationLimit = v5.ErrPaginationLimit
	// ErrInvalidCursor indicates that a page cannot advance to a new cursor.
	ErrInvalidCursor = v5.ErrInvalidCursor
)

// V5 business codes reported by [QueryError]. HTTPStatus can distinguish
// permission failures for an operation from those for a single resource.
const (
	CodeInvalidArgument    = v5.CodeInvalidArgument
	CodeServiceUnavailable = v5.CodeServiceUnavailable
	CodeAccessTokenInvalid = v5.CodeAccessTokenInvalid
	CodeAccessDenied       = v5.CodeAccessDenied
	CodeInternalError      = v5.CodeInternalError
	CodeRateLimited        = v5.CodeRateLimited
	CodeResourceNotFound   = v5.CodeResourceNotFound
)

// QueryError is an HTTP or business error from a V5 read or token exchange.
// HTTPStatus is the response status. Code is the xy-status-code value, or zero
// if unavailable. The server body is omitted because it may be private.
type QueryError = v5.QueryError

// IM reads the sessions and history visible to the bot. It uses separate V5
// authentication and works before startup. Check the requester's access
// before sharing any result.
func (c *Client) IM() *im.Reader { return im.NewReader(c.v5) }

// KB reads the knowledge base with the access of the given scope, such as
// [kb.AsUser]. The caller must establish that identity. Inside a message
// callback use [Incoming.KB], which is bound to the original sender.
func (c *Client) KB(scope kb.Scope) *kb.Reader { return kb.NewReader(c.v5, scope) }

// Collect reads a listing to the end. It returns nil and the error if any
// page fails.
func Collect[T any](seq iter.Seq2[T, error]) ([]T, error) {
	var records []T
	for record, err := range seq {
		if err != nil {
			return nil, err
		}
		records = append(records, record)
	}
	return records, nil
}
