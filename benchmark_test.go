package youdubot

import "testing"

func BenchmarkMixedCallback(b *testing.B) {
	f := callback(`{"chatType":"group","chatId":"g","from":{"userId":42},"raw":{"decoded":{"msgType":10,"atUser":[71,42],"text":[{"txt":"hello"},{"img":{"id":"i"}}],"reference":{"msgId":7,"text":[{"txt":"original"}]}}}}`)
	b.ReportAllocs()
	for b.Loop() {
		if _, _, err := parseMessage(f, "71"); err != nil {
			b.Fatal(err)
		}
	}
}
