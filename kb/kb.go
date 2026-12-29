// Package kb reads the knowledge base with a user's access. In a message callback,
// obtain a [Reader] for the sender from the parent youdubot package's Incoming.KB.
// For other users, pass [AsUser] to Client.KB.
// Raw fields preserve the original server records for explicit access.
// The encoding/json package ignores them.
package kb

import "encoding/json"

// Wiki describes an accessible knowledge base space.
type Wiki struct {
	ID   string
	Name string
	// Raw preserves the complete record, including deployment-specific fields.
	Raw json.RawMessage `json:"-"`
}

// Document describes one entry in a flat document listing.
type Document struct {
	ID    string
	Title string
	Path  string
	Raw   json.RawMessage `json:"-"`
}

// Version describes a historical revision. Raw preserves the server's metadata.
type Version struct {
	ID  string
	Raw json.RawMessage `json:"-"`
}

// Content contains the Markdown returned for a document or a specific revision.
type Content struct {
	DocID     string
	VersionID string
	Title     string
	Markdown  string
	Raw       json.RawMessage `json:"-"`
}

// ReadResult is one requested document in a batch. Failed items have an
// empty Document and a non-nil Err.
type ReadResult struct {
	DocID    string
	Document Content
	Err      error
}
