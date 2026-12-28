// Package im defines read-only V5 conversation and history queries.
// Use the parent youdubot package's Client to execute them.
package im

import "time"

// SessionQuery selects one session page. The zero value requests the first page.
type SessionQuery struct {
	// Cursor is an opaque token from the preceding page.
	Cursor string `json:"cursor,omitempty"`
	// Limit is 1 through 100. Zero selects 50.
	Limit int `json:"limit"`
}

// SessionPage may be empty even when HasMore is true.
type SessionPage struct {
	Sessions   []Session
	HasMore    bool
	NextCursor string
}

// Session identifies a conversation by ID. Titles can be empty or duplicated.
type Session struct {
	ID             string
	Type           string
	Title          string
	PeerGID        string
	MemberCount    int
	LastActiveTime time.Time
	External       bool
}

// MessageQuery selects one page of V5 sync history.
type MessageQuery struct {
	// SessionID comes from Session.ID, not a chat title or peer GID.
	SessionID string `json:"sessionId"`
	// Before is the preceding page's NextBefore, or zero for the newest page.
	Before int64 `json:"before"`
	// Limit is 1 through 200. Zero selects 50.
	Limit int `json:"limit"`
}

// MessagePage is one history response. Only use NextBefore when HasMore is true.
type MessagePage struct {
	Messages   []Message
	HasMore    bool
	NextBefore int64
}

// Message is a historical sync entry. It has no live callback context.
type Message struct {
	SyncID    int64
	UID       string
	SenderGID string
	SendTime  time.Time
	// Type is the server's numeric type, including unknown values and -1.
	Type int64
	// Content is the unmodified server string, possibly empty or Base64 encoded.
	Content string
}
