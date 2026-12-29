package youdubot

import (
	"net/http"
	"strings"
	"testing"

	"github.com/flc1125/youdu-bot-sdk/im"
)

func BenchmarkMixedCallback(b *testing.B) {
	f := callback(`{"chatType":"group","chatId":"g","from":{"userId":42},"raw":{"decoded":{"msgType":10,"atUser":[71,42],"text":[{"txt":"hello"},{"img":{"id":"i"}}],"reference":{"msgId":7,"text":[{"txt":"original"}]}}}}`)
	b.ReportAllocs()
	for b.Loop() {
		if _, _, err := parseMessage(f, "71"); err != nil {
			b.Fatal(err)
		}
	}
}

// Use an in-memory transport so page costs exclude network latency.
func benchmarkPageClient(b *testing.B, body string) *Client {
	b.Helper()
	c, err := New("test", "bot", "secret")
	if err != nil {
		b.Fatal(err)
	}
	c.queries.token = &accessToken{value: "test"}
	c.http.Transport = queryTransport(func(*http.Request) (*http.Response, error) {
		return queryResponse(body), nil
	})
	b.ReportAllocs()
	b.SetBytes(int64(len(body)))
	return c
}

func BenchmarkMessagePage(b *testing.B) {
	const item = `{"syncId":42,"msgType":0,"sender":71,"content":"hello"}`
	body := `{"messages":[` + strings.Repeat(item+",", 199) + item + `],"hasMore":false}`
	c := benchmarkPageClient(b, body)
	q := im.MessageQuery{SessionID: "g", Limit: 200}
	for b.Loop() {
		if _, err := c.ListMessages(b.Context(), q); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkDocumentListing(b *testing.B) {
	const item = `{"docId":"guide","title":"Guide","path":"A/Guide"}`
	body := `{"records":[` + strings.Repeat(item+",", 499) + item + `],"nextCursor":""}`
	reader := &KnowledgeBase{client: benchmarkPageClient(b, body), gid: 42}
	for b.Loop() {
		if _, err := reader.ListDocuments(b.Context(), "w"); err != nil {
			b.Fatal(err)
		}
	}
}
