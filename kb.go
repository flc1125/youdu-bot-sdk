package youdubot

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

	"github.com/flc1125/youdu-bot-sdk/internal/wire"
	"github.com/flc1125/youdu-bot-sdk/kb"
)

// ErrUntrustedSender means no original numeric sender could be verified.
var ErrUntrustedSender = errors.New("youdubot: knowledge base requires an original callback sender")

// KnowledgeBase is a read-only view scoped to one callback sender.
// Obtain it through [Incoming.KnowledgeBase] and do not share it across users.
type KnowledgeBase struct {
	client *Client
	gid    uint64
}

// KnowledgeBase binds all reads to the original callback sender.
// Missing, nonnumeric or changed sender IDs cannot enable bot-only reads.
func (in *Incoming) KnowledgeBase() (*KnowledgeBase, error) {
	if !in.bound() || in.Message.Sender.UserID != in.senderID {
		return nil, ErrUntrustedSender
	}
	gid, err := strconv.ParseUint(in.senderID, 10, 64)
	if err != nil || gid == 0 {
		return nil, ErrUntrustedSender
	}
	return &KnowledgeBase{client: in.client, gid: gid}, nil
}

func (k *KnowledgeBase) query(ctx context.Context, path string, args map[string]any, dst any) error {
	if k == nil || k.client == nil || k.gid == 0 {
		return ErrUntrustedSender
	}
	args["gids"] = []uint64{k.gid}
	return k.client.query(ctx, "/kb"+path, args, dst)
}

// ListWikis returns all accessible spaces, following the server's cursors.
func (k *KnowledgeBase) ListWikis(ctx context.Context) ([]kb.Wiki, error) {
	pages := kbPages(ctx, k, "/wikis", false, func(r wire.KBRecord, raw json.RawMessage) kb.Wiki {
		return kb.Wiki{ID: string(cmp.Or(r.WikiID, r.ID)), Name: cmp.Or(r.Name, r.Title), Raw: raw}
	})
	return kbList(pages)
}

// ListDocuments returns the complete flat listing or nil on any error.
// Use [KnowledgeBase.DocumentPages] to stop early or consume partial results.
func (k *KnowledgeBase) ListDocuments(ctx context.Context, wikiID string) ([]kb.Document, error) {
	return kbList(k.DocumentPages(ctx, wikiID))
}

// DocumentPages yields flat document pages in server order. Each traversal
// starts at the first page and fetches the next only when iteration continues.
// Pages can be empty. On failure it yields nil and the error once, then stops.
// Pages already returned remain valid.
func (k *KnowledgeBase) DocumentPages(ctx context.Context, wikiID string) iter.Seq2[[]kb.Document, error] {
	id, err := pathID(wikiID)
	if err != nil {
		return func(yield func([]kb.Document, error) bool) { yield(nil, err) }
	}
	return kbPages(ctx, k, "/wikis/"+id+"/docs/tree", true, func(r wire.KBRecord, raw json.RawMessage) kb.Document {
		return kb.Document{ID: string(cmp.Or(r.DocID, r.ID)), Title: r.Title, Path: r.Path, Raw: raw}
	})
}

// ListVersions returns the available revisions of a document.
func (k *KnowledgeBase) ListVersions(ctx context.Context, docID string) ([]kb.Version, error) {
	id, err := pathID(docID)
	if err != nil {
		return nil, err
	}
	pages := kbPages(ctx, k, "/docs/"+id+"/versions", false, func(r wire.KBRecord, raw json.RawMessage) kb.Version {
		return kb.Version{ID: string(cmp.Or(r.VersionID, r.VID, r.ID)), Raw: raw}
	})
	return kbList(pages)
}

func pathID(id string) (string, error) {
	if id == "" || id == "." || id == ".." || strings.TrimSpace(id) != id || !utf8.ValidString(id) ||
		strings.ContainsAny(id, "/\\") || strings.ContainsFunc(id, unicode.IsControl) {
		return "", errors.New("youdubot: invalid knowledge base ID")
	}
	return url.PathEscape(id), nil
}

func kbList[T any](pages iter.Seq2[[]T, error]) ([]T, error) {
	var records []T
	for page, err := range pages {
		if err != nil {
			return nil, err
		}
		// kbPages allocates an independent slice for every page. Take
		// ownership of the first nonempty one and preserve nil for empty lists.
		if records == nil && len(page) != 0 {
			records = page
		} else {
			records = append(records, page...)
		}
	}
	return records, nil
}

func kbPages[T any](ctx context.Context, k *KnowledgeBase, path string, flat bool, decode func(wire.KBRecord, json.RawMessage) T) iter.Seq2[[]T, error] {
	return func(yield func([]T, error) bool) {
		args := map[string]any{"limit": 500}
		if flat {
			args["flat"] = true
		}
		seen := make(map[string]bool)
		remaining, cursorBytes := maxQueryBytes, maxQueryBytes
		for range 100 {
			if err := ctx.Err(); err != nil {
				yield(nil, err)
				return
			}
			var page wire.KBPage
			if err := k.query(ctx, path, args, &page); err != nil {
				yield(nil, err)
				return
			}
			if page.Records == nil || page.NextCursor == nil {
				yield(nil, ErrInvalidQueryResponse)
				return
			}
			records := make([]T, len(page.Records))
			for i, raw := range page.Records {
				var r wire.KBRecord
				remaining -= len(raw)
				if remaining < 0 || raw[0] != '{' || json.Unmarshal(raw, &r) != nil {
					yield(nil, ErrInvalidQueryResponse)
					return
				}
				records[i] = decode(r, raw)
			}
			// Record errors take precedence over cursor errors in the list APIs.
			cursor := *page.NextCursor
			if seen[cursor] {
				yield(nil, ErrInvalidCursor)
				return
			}
			if !yield(records, nil) || cursor == "" {
				return
			}
			cursorBytes -= len(cursor)
			if cursorBytes < 0 {
				yield(nil, ErrPaginationLimit)
				return
			}
			seen[cursor] = true
			args["cursor"] = cursor
		}
		yield(nil, fmt.Errorf("%w: knowledge base listing exceeded 100 pages", ErrPaginationLimit))
	}
}

// ReadDocument reads the current Markdown for one document.
func (k *KnowledgeBase) ReadDocument(ctx context.Context, docID string) (kb.Content, error) {
	id, err := pathID(docID)
	if err != nil {
		return kb.Content{}, err
	}
	return k.read(ctx, "/docs/"+id+"/content", docID, "")
}

// ReadVersion reads exactly the specified historical revision.
func (k *KnowledgeBase) ReadVersion(ctx context.Context, docID, versionID string) (kb.Content, error) {
	doc, err := pathID(docID)
	if err != nil {
		return kb.Content{}, err
	}
	version, err := pathID(versionID)
	if err != nil {
		return kb.Content{}, err
	}
	return k.read(ctx, "/docs/"+doc+"/versions/"+version+"/content", docID, versionID)
}

func (k *KnowledgeBase) read(ctx context.Context, path, docID, versionID string) (kb.Content, error) {
	var raw json.RawMessage
	if err := k.query(ctx, path, map[string]any{"format": "markdown"}, &raw); err != nil {
		return kb.Content{}, err
	}
	var doc struct {
		wire.KBRecord
		Content *string `json:"content"`
	}
	if json.Unmarshal(raw, &doc) != nil || doc.Content == nil {
		return kb.Content{}, ErrInvalidQueryResponse
	}
	revision := string(cmp.Or(doc.VersionID, doc.VID))
	if (doc.DocID != "" && string(doc.DocID) != docID) || (versionID != "" && revision != "" && revision != versionID) {
		return kb.Content{}, ErrInvalidQueryResponse
	}
	return kb.Content{
		DocID: docID, Title: doc.Title, VersionID: cmp.Or(revision, versionID),
		Markdown: *doc.Content, Raw: raw,
	}, nil
}

func documentError(err error) bool {
	if _, ok := errors.AsType[*tokenExchangeError](err); ok {
		return false
	}
	q, ok := errors.AsType[*QueryError](err)
	return ok && (q.Code == CodeResourceNotFound || q.Code == CodeAccessDenied && q.HTTPStatus == http.StatusInternalServerError)
}

// ReadDocuments reads 1 to 200 current documents in order. Per-document
// denials and missing documents are reported in each result. Token exchange
// failures, including refresh failures, and other batch-wide errors stop
// further requests and return the completed prefix and error.
func (k *KnowledgeBase) ReadDocuments(ctx context.Context, docIDs []string) ([]kb.ReadResult, error) {
	if len(docIDs) == 0 || len(docIDs) > 200 {
		return nil, errors.New("youdubot: expected 1 to 200 document IDs")
	}
	for _, id := range docIDs {
		if _, err := pathID(id); err != nil {
			return nil, err
		}
	}
	results := make([]kb.ReadResult, 0, len(docIDs))
	remaining := maxQueryBytes
	for _, id := range docIDs {
		doc, err := k.ReadDocument(ctx, id)
		if err != nil && !documentError(err) {
			return results, err
		}
		remaining -= len(doc.Raw)
		if remaining < 0 {
			return results, ErrInvalidQueryResponse
		}
		results = append(results, kb.ReadResult{DocID: id, Document: doc, Err: err})
	}
	return results, nil
}
