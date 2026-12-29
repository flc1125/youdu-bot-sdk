package wire

import "encoding/json"

// Sessions is one V5 session list response. Pointers distinguish null
// elements from records whose fields all have zero values.
type Sessions struct {
	Sessions []*struct {
		ID             ID     `json:"sessionId"`
		Type           string `json:"type"`
		Title          string `json:"title"`
		PeerGID        ID     `json:"peerGid"`
		MemberCount    int    `json:"memberCount"`
		LastActiveTime Int    `json:"lastActiveTime"`
		External       bool   `json:"external"`
	} `json:"sessions"`
	HasMore    *bool  `json:"hasMore"`
	NextCursor string `json:"nextCursor"`
}

// Messages is one V5 history response. A nil entry is an invalid record.
type Messages struct {
	Messages []*struct {
		SyncID  int64  `json:"syncId"`
		UID     ID     `json:"msgUid"`
		Sender  ID     `json:"sender"`
		Time    Int    `json:"sendTime"`
		Type    int64  `json:"msgType"`
		Content string `json:"content"`
	} `json:"messages"`
	HasMore    *bool `json:"hasMore"`
	NextBefore int64 `json:"nextBefore"`
}

// KBPage is a V5 knowledge base page. An empty cursor ends a listing.
type KBPage struct {
	Records    []json.RawMessage `json:"records"`
	NextCursor *string           `json:"nextCursor"`
}

// KBRecord carries the identifiers and labels shared by V5 listing responses.
type KBRecord struct {
	ID        ID     `json:"id"`
	WikiID    ID     `json:"wikiId"`
	DocID     ID     `json:"docId"`
	VersionID ID     `json:"versionId"`
	VID       ID     `json:"vId"`
	Title     string `json:"title"`
	Name      string `json:"name"`
	Path      string `json:"path"`
}
