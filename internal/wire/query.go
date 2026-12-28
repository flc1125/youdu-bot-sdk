package wire

// Sessions is one V5 session list response.
type Sessions struct {
	Sessions []struct {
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

// Messages is one V5 history response.
type Messages struct {
	Messages []struct {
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
