package youdubot

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"strings"
	"time"
	"unicode/utf8"

	"golang.org/x/text/encoding/simplifiedchinese"

	"github.com/flc1125/youdu-bot-sdk/internal/wire"
)

// MergedMessage is a forwarded conversation in a [Message].
type MergedMessage struct {
	// Title is the forwarded conversation's title.
	Title string
	// Items preserves the original order, including invalid entries.
	Items []MergedItem
	// Truncated reports whether an item, byte or nesting limit was reached
	// anywhere in this conversation. The full callback remains in [Message.Raw].
	Truncated bool
}

// MergedItem is one entry in a forwarded conversation.
type MergedItem struct {
	// Sender and Time describe the original message.
	Sender Sender
	Time   time.Time
	// Text contains the entry's text and native emoji codes.
	Text string
	// Media lists forwarded attachments. The server may still refuse to let the
	// bot download one.
	Media []Media
	// Quote holds the referenced message in a quoted entry.
	Quote *Quote
	// Merged contains a nested forwarded conversation.
	Merged *MergedMessage
	// Revoked marks a revocation notice. Only sender and time are retained.
	Revoked bool `json:",omitempty"`
	// Invalid reports an entry whose content could not be decoded.
	Invalid bool
}

const (
	maxMergedItems = 100
	maxMergedBytes = 256 << 10
	maxMergedDepth = 3
)

// Nested conversations share both budgets. Decode the list incrementally
// so a long list of tiny entries cannot allocate an unbounded item slice.
type mergeBudget struct {
	items int
	bytes int
}

func (b *mergeBudget) parse(d *wire.Decoded, depth int) *MergedMessage {
	out := &MergedMessage{Title: d.Title}
	list := json.NewDecoder(bytes.NewReader(d.List))
	if token, err := list.Token(); err != nil || token != json.Delim('[') {
		return nil
	}
	for list.More() {
		if b.items >= maxMergedItems {
			out.Truncated = true
			break
		}
		b.items++
		var raw json.RawMessage
		if list.Decode(&raw) != nil {
			out.Truncated = true
			break
		}
		entry, limited := b.item(raw, depth)
		out.Items = append(out.Items, entry)
		out.Truncated = out.Truncated || limited
	}
	return out
}

func (b *mergeBudget) item(raw json.RawMessage, depth int) (MergedItem, bool) {
	var node wire.MergedEntry
	if json.Unmarshal(raw, &node) != nil {
		return MergedItem{Invalid: true}, false
	}
	item := MergedItem{
		Sender:  Sender{UserID: string(node.Sender), Name: node.SenderName},
		Time:    fromMillis(node.SendTime),
		Invalid: true,
	}
	content := strings.TrimSpace(node.Content)
	remaining := maxMergedBytes - b.bytes
	if len(content) > base64.StdEncoding.EncodedLen(remaining) {
		return item, true
	}
	data, err := base64.StdEncoding.DecodeString(content)
	if err != nil {
		return item, false
	}
	if len(data) > remaining {
		return item, true
	}
	b.bytes += len(data)
	var d *wire.Decoded
	if data = entryText(data); json.Unmarshal(data, &d) != nil || d == nil {
		return item, false
	}

	item.Invalid = false
	if wire.IsRevoke(d.MsgType) {
		item.Revoked = true
		return item, false
	}
	if d.MsgType == "12" {
		if depth >= maxMergedDepth {
			return item, true
		}
		item.Merged = b.parse(d, depth+1)
		item.Invalid = item.Merged == nil
		return item, item.Merged != nil && item.Merged.Truncated
	}
	if d.MsgType == "10" {
		item.Quote = parseQuote(d.Reference)
	}
	var a attachments
	item.Text = a.elements(d.Text)
	if d.MsgType == "3" && len(d.File) == 0 {
		// Some versions put the file ID, name and size directly on the item.
		a.add(data, MediaFile)
	} else {
		a.add(d.File, MediaFile)
	}
	item.Media = a.media("")
	return item, false
}

// Early Youdu versions encoded some entries as GBK. GB18030 is a superset.
// It returns nil if the bytes are text in neither encoding.
func entryText(data []byte) []byte {
	if utf8.Valid(data) {
		return data
	}
	decoded, err := simplifiedchinese.GB18030.NewDecoder().Bytes(data)
	if err != nil || bytes.ContainsRune(decoded, utf8.RuneError) {
		return nil
	}
	return decoded
}
