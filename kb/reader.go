package kb

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"iter"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	v5 "github.com/flc1125/youdu-bot-sdk/internal/v5"
	"github.com/flc1125/youdu-bot-sdk/internal/wire"
)

// ErrInvalidScope means a [Reader] has no valid user to read as. It never
// falls back to the bot's own access.
var ErrInvalidScope = errors.New("youdubot: knowledge base requires a numeric user ID")

// Scope selects whose access a [Reader] uses. The zero value is invalid.
type Scope struct{ gid uint64 }

// AsUser reads with the access of one user. A missing, zero or nonnumeric
// ID gives a scope whose reads all fail with [ErrInvalidScope].
func AsUser(userID string) Scope {
	gid, err := strconv.ParseUint(userID, 10, 64)
	if err != nil {
		return Scope{}
	}
	return Scope{gid: gid}
}

// Reader executes read-only queries for one [Scope]. Obtain it from the KB
// methods of the parent package's Incoming and Client.
type Reader struct {
	client *v5.Client
	scope  Scope
}

// NewReader is for the parent package. Applications use Incoming.KB or Client.KB.
func NewReader(client *v5.Client, scope Scope) *Reader { return &Reader{client: client, scope: scope} }

func (r *Reader) query(ctx context.Context, path string, args map[string]any, dst any) error {
	if r == nil || r.client == nil || r.scope.gid == 0 {
		return ErrInvalidScope
	}
	args["gids"] = []uint64{r.scope.gid}
	return r.client.Query(ctx, "/kb"+path, args, dst)
}

// Wikis yields the accessible spaces, following the server's cursors.
func (r *Reader) Wikis(ctx context.Context) iter.Seq2[Wiki, error] {
	return list(ctx, r, "/wikis", false, func(rec wire.KBRecord, raw json.RawMessage) Wiki {
		return Wiki{ID: string(cmp.Or(rec.WikiID, rec.ID)), Name: cmp.Or(rec.Name, rec.Title), Raw: raw}
	})
}

// Documents yields a space's documents as a flat listing in server order.
// Each traversal starts at the first page and requests the next only when
// iteration continues. On failure it yields the error once, then stops.
// Records already yielded remain valid.
func (r *Reader) Documents(ctx context.Context, wikiID string) iter.Seq2[Document, error] {
	id, err := pathID(wikiID)
	if err != nil {
		return failed[Document](err)
	}
	return list(ctx, r, "/wikis/"+id+"/docs/tree", true, func(rec wire.KBRecord, raw json.RawMessage) Document {
		return Document{ID: string(cmp.Or(rec.DocID, rec.ID)), Title: rec.Title, Path: rec.Path, Raw: raw}
	})
}

// Versions yields the available revisions of a document.
func (r *Reader) Versions(ctx context.Context, docID string) iter.Seq2[Version, error] {
	id, err := pathID(docID)
	if err != nil {
		return failed[Version](err)
	}
	return list(ctx, r, "/docs/"+id+"/versions", false, func(rec wire.KBRecord, raw json.RawMessage) Version {
		return Version{ID: string(cmp.Or(rec.VersionID, rec.VID, rec.ID)), Raw: raw}
	})
}

func failed[T any](err error) iter.Seq2[T, error] {
	return func(yield func(T, error) bool) {
		var zero T
		yield(zero, err)
	}
}

func pathID(id string) (string, error) {
	if id == "" || id == "." || id == ".." || strings.TrimSpace(id) != id || !utf8.ValidString(id) ||
		strings.ContainsAny(id, "/\\") || strings.ContainsFunc(id, unicode.IsControl) {
		return "", errors.New("youdubot: invalid knowledge base ID")
	}
	return url.PathEscape(id), nil
}

func list[T any](ctx context.Context, r *Reader, path string, flat bool, decode func(wire.KBRecord, json.RawMessage) T) iter.Seq2[T, error] {
	return func(yield func(T, error) bool) {
		for page, err := range pages(ctx, r, path, flat, decode) {
			if err != nil {
				var zero T
				yield(zero, err)
				return
			}
			for _, record := range page {
				if !yield(record, nil) {
					return
				}
			}
		}
	}
}

// pages validates a whole page before yielding any of its records.
func pages[T any](ctx context.Context, r *Reader, path string, flat bool, decode func(wire.KBRecord, json.RawMessage) T) iter.Seq2[[]T, error] {
	return func(yield func([]T, error) bool) {
		args := map[string]any{"limit": 500}
		if flat {
			args["flat"] = true
		}
		seen := make(map[string]bool)
		remaining, cursorBytes := v5.MaxBytes, v5.MaxBytes
		for range 100 {
			if err := ctx.Err(); err != nil {
				yield(nil, err)
				return
			}
			var page wire.KBPage
			if err := r.query(ctx, path, args, &page); err != nil {
				yield(nil, err)
				return
			}
			if page.Records == nil || page.NextCursor == nil {
				yield(nil, v5.ErrInvalidResponse)
				return
			}
			records := make([]T, len(page.Records))
			for i, raw := range page.Records {
				var rec wire.KBRecord
				remaining -= len(raw)
				if remaining < 0 || raw[0] != '{' || json.Unmarshal(raw, &rec) != nil {
					yield(nil, v5.ErrInvalidResponse)
					return
				}
				records[i] = decode(rec, raw)
			}
			// Record errors take precedence over cursor errors.
			cursor := *page.NextCursor
			if seen[cursor] {
				yield(nil, v5.ErrInvalidCursor)
				return
			}
			if !yield(records, nil) || cursor == "" {
				return
			}
			cursorBytes -= len(cursor)
			if cursorBytes < 0 {
				yield(nil, v5.ErrPaginationLimit)
				return
			}
			seen[cursor] = true
			args["cursor"] = cursor
		}
		yield(nil, fmt.Errorf("%w: knowledge base listing exceeded 100 pages", v5.ErrPaginationLimit))
	}
}

// ReadDocument reads the current Markdown for one document.
func (r *Reader) ReadDocument(ctx context.Context, docID string) (Content, error) {
	id, err := pathID(docID)
	if err != nil {
		return Content{}, err
	}
	return r.read(ctx, "/docs/"+id+"/content", docID, "")
}

// ReadVersion reads exactly the specified historical revision.
func (r *Reader) ReadVersion(ctx context.Context, docID, versionID string) (Content, error) {
	doc, err := pathID(docID)
	if err != nil {
		return Content{}, err
	}
	version, err := pathID(versionID)
	if err != nil {
		return Content{}, err
	}
	return r.read(ctx, "/docs/"+doc+"/versions/"+version+"/content", docID, versionID)
}

func (r *Reader) read(ctx context.Context, path, docID, versionID string) (Content, error) {
	var raw json.RawMessage
	if err := r.query(ctx, path, map[string]any{"format": "markdown"}, &raw); err != nil {
		return Content{}, err
	}
	var doc struct {
		wire.KBRecord
		Content *string `json:"content"`
	}
	if json.Unmarshal(raw, &doc) != nil || doc.Content == nil {
		return Content{}, v5.ErrInvalidResponse
	}
	revision := string(cmp.Or(doc.VersionID, doc.VID))
	if (doc.DocID != "" && string(doc.DocID) != docID) || (versionID != "" && revision != "" && revision != versionID) {
		return Content{}, v5.ErrInvalidResponse
	}
	return Content{
		DocID: docID, Title: doc.Title, VersionID: cmp.Or(revision, versionID),
		Markdown: *doc.Content, Raw: raw,
	}, nil
}

func documentError(err error) bool {
	if _, ok := errors.AsType[*v5.TokenError](err); ok {
		return false
	}
	q, ok := errors.AsType[*v5.QueryError](err)
	return ok && (q.Code == v5.CodeResourceNotFound || q.Code == v5.CodeAccessDenied && q.HTTPStatus == http.StatusInternalServerError)
}

// ReadDocuments reads 1 to 200 current documents in order. Per-document
// denials and missing documents are reported in each result. Token exchange
// failures, including refresh failures, and other batch-wide errors stop
// further requests and return the completed prefix and error.
func (r *Reader) ReadDocuments(ctx context.Context, docIDs []string) ([]ReadResult, error) {
	if len(docIDs) == 0 || len(docIDs) > 200 {
		return nil, errors.New("youdubot: expected 1 to 200 document IDs")
	}
	for _, id := range docIDs {
		if _, err := pathID(id); err != nil {
			return nil, err
		}
	}
	results := make([]ReadResult, 0, len(docIDs))
	remaining := v5.MaxBytes
	for _, id := range docIDs {
		doc, err := r.ReadDocument(ctx, id)
		if err != nil && !documentError(err) {
			return results, err
		}
		remaining -= len(doc.Raw)
		if remaining < 0 {
			return results, v5.ErrInvalidResponse
		}
		results = append(results, ReadResult{DocID: id, Document: doc, Err: err})
	}
	return results, nil
}
