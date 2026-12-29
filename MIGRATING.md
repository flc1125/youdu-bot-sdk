# Upgrading to the current Go SDK

This guide targets the API on `main`. Start with the version you use.

- **[v0.2.0](https://github.com/flc1125/youdu-bot-sdk/tree/v0.2.0)** — [update handlers and sends](#from-v020), then [check stored data and error handling](#behavior-changes).
- **An earlier commit on `main`** — also check the [intermediate methods](#from-earlier-main-snapshots) introduced between releases.

## From v0.2.0

### Register callbacks

Replace `Handler`, `HandlerFunc` and `EventHandler` with a `youdubot.Handlers` value. Register functions or method values directly. The message callback takes `*youdubot.Incoming`. The event callback still takes `*youdubot.Event`.

| v0.2.0 | Current API |
| --- | --- |
| `client.Run(ctx, youdubot.HandlerFunc(onMessage))` | `client.Run(ctx, youdubot.Handlers{Message: onMessage})` |
| `client.Run(ctx, bot)` with both handler methods | `client.Run(ctx, youdubot.Handlers{Message: bot.HandleMessage, Event: bot.HandleEvent})` |
| A no-op message handler to receive events | `client.Run(ctx, youdubot.Handlers{Event: onEvent})` |

Use `in.Message` for business logic and storage. Use `in.Reply` inside the callback to reply through the client that received it. This lets one handler serve several bots without capturing a client.

```go
func onMessage(ctx context.Context, in *youdubot.Incoming) {
	m := in.Message
	_, direct := in.DirectPeer()
	if !in.CanReply() || m.Type == youdubot.MessageRevoke || (!direct && !m.Mentioned) {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	result, err := in.Reply(ctx, youdubot.Text("Got it"))
	if err != nil {
		slog.WarnContext(ctx, "reply failed", "request_id", result.RequestID, "error", err)
	}
}
```

See the complete [message](example_reply_test.go) and [event-only](example_events_test.go) examples. Omitted callbacks skip the queue, including during authentication. Registered messages and events from the same chat still run in arrival order.

### Update sends and replies

Both calls return `(youdubot.DeliveryResult, error)`. To keep existing error handling, discard the result.

| v0.2.0 | Current API |
| --- | --- |
| `err := client.Send(ctx, to, content)` | `_, err := client.Send(ctx, to, content)` |
| `err := client.Reply(ctx, m, content)` | `_, err := in.Reply(ctx, content)` |

Check [`result.Outcome()`](README.md#delivery-results-and-expired-replies) before inspecting the error. A session-level `*ProtocolError` can accompany `ErrDeliveryUnknown` when another request was rejected. Only `Rejected` confirms a rejection of this request. For `Unknown`, keep `RequestID` to investigate before retrying. Replies to one callback reuse that ID. Use [message identifiers](README.md#delivery-semantics-and-errors) for deduplication.

Update interfaces, method values and mocks to match the new signatures. Compile-time checks can catch drift in your application.

```go
type MessageSender interface {
	Send(context.Context, youdubot.Chat, youdubot.Content) (youdubot.DeliveryResult, error)
}

type Replier interface {
	Reply(context.Context, youdubot.Content, ...youdubot.ReplyOption) (youdubot.DeliveryResult, error)
}

var _ MessageSender = (*youdubot.Client)(nil)
var _ Replier = (*youdubot.Incoming)(nil)
```

### Choose how to start the bot

Before startup, `Send`, `SendTextParts`, `Upload` and `Download` now return `ErrNotStarted` immediately. An upload leaves its reader untouched. Replace `go client.Run(...)` followed by an immediate send with the [notification example](example_notify_test.go).

```go
run, err := client.Start(ctx, youdubot.Handlers{})
if err != nil {
	return err
}
defer run.Close()
```

Keep `Run` for a blocking service. `WaitReady` can still wait before startup. Both sends and media transfers still wait during authentication and reconnects. Each client can start only once.

Inside a callback, request shutdown with `run.Stop()` and return. If the handle is unavailable, cancel the parent context. A callback can run before `Start` returns. Call `Wait` or `Close` only outside callbacks because both wait for active callbacks to finish.

Use `WithStartupTimeout` to bound the initial authentication and its retries. Its default is zero. A deadline on the context passed to `Start` or `Run` applies to the entire lifetime, including reconnects.

## From earlier main snapshots

Some commits after v0.2.0 provided additional methods. If your code uses them, apply these replacements directly.

| Earlier call | Current API |
| --- | --- |
| `client.SendWithResult(ctx, to, content)` | `client.Send(ctx, to, content)` |
| `client.ReplyWithResult(ctx, m, content)` | `in.Reply(ctx, content)` |
| `client.ReplyWithFallback(ctx, m, content)` or `in.ReplyWithFallback(ctx, content)` | `in.Reply(ctx, content, youdubot.WithFallback())` |
| `client.ReplyTextParts(ctx, m, text, limit)` | `in.ReplyTextParts(ctx, text, limit)` |
| `client.KnowledgeBase(m)` | `in.KnowledgeBase()` |

- **Fallback** applies to one reply. Only a `1202` rejection and an explicit, unchanged chat route allow a direct send. A failure before the direct write now preserves the reply's `1202` result with `FallbackAttempted == false`. Once a direct write is attempted, the result describes that send. A `*FallbackError` exposes both errors.
- **Long text** still requires `client.SendTextParts` or `in.ReplyTextParts`. Inspect `Confirmed`, `FailedPart` and `FailedDelivery` before attempting to resume. Only multipart replies require a direct route. Use named fields in result literals to accommodate the added fields.
- **Knowledge base access** stays bound to the original sender. Keep the reader within that request. Replacing the message pointer or reconstructing an `Incoming` from JSON loses reply and knowledge base access. See the [direct-message document example](example_knowledge_base_test.go).

## Behavior changes

### Check archives and logs

Go's `encoding/json` now ignores `Message.Raw`, `Event.Raw`, the `Raw` fields on knowledge base records and `ProtocolError.Message` when encoding **and** decoding. The fields remain available on live Go values. If you need an old archive's raw data, decode those fields into a separate application-owned struct. Review storage permissions before persisting them again. Ordinary text and document Markdown still appear in JSON.

Use `errors.AsType` to inspect errors. For `*youdubot.ProtocolError`, branch on `Code` and `Command`. The error string omits the server's diagnostic message. Non-200 media responses return `*youdubot.MediaHTTPError` with `Operation` and `HTTPStatus`. The SDK discards the response body and status text.

`WithLogger` uses a bounded asynchronous queue. Keep the handler safe for a final in-progress call after shutdown. Entries may be dropped under load or at shutdown. Use `Status().Dropped` for the callback drop count. Error text omits invalid configuration URLs, raw ID and number values, and HTTP request URLs. Avoid logging unwrapped transport errors because the original URL may identify a document or attachment. Protocol integer fields reject fractional, non-finite and out-of-range values.

### Verify direct messages

Message callbacks no longer infer a single chat from a missing `chatType` or fill a missing `chatId` from the sender. The missing values are `ChatUnknown` and `""`. Unfamiliar type strings are preserved. The SDK retains legacy defaults only for callback ordering. A session event without `data.type` now reports `ChatUnknown` too. Update code that assumed `ChatSingle` for those events. Null message and event bodies are skipped.

For direct-only commands, replace `m.Chat.Type == youdubot.ChatSingle` with `peer, ok := in.DirectPeer()` and proceed only when `ok` is true. Use `m.Sender` for display. Stored messages cannot establish the original callback identity. A callback with a request ID can still use `in.Reply` even if the route is incomplete. A direct send requires a valid destination. Reject empty IDs, `"0"`, surrounding whitespace, control characters and invalid UTF-8 before sending.

For single chats, `WithFallback()` and multi-part `ReplyTextParts` now require `DirectPeer()` to succeed. Without a verified peer, fallback keeps the original rejection and multi-part replies fail before the first write. Group chats still require the original explicit route. Use `in.CanReply()` to skip expensive work when no local reply context exists. Knowledge base access remains independent.

When two callbacks share a request ID on one connection, the second reply now waits for the first reply's ACK. If that ACK remains outstanding after a timeout, the client reconnects before reusing the ID. Use a context deadline to bound the wait. A canceled wait returns `NotAttempted`. Logging a delivery outcome now produces a stable text label such as `not_attempted`.

### Handle invalid history pages

`ListSessions` and `ListMessages` previously decoded a `null` array element into a zero-value record. They now return `ErrInvalidQueryResponse` and a zero page. Check the error before using the page. `SessionPages` and `MessagePages` stop on that error. Empty arrays, message type zero and empty content remain valid.

The iterators now withhold a page with a stalled cursor and report `ErrInvalidCursor` once. Single-page queries still expose the returned cursor. `SessionPages` reports `ErrPaginationLimit` beyond 10,000 pages or 32 MiB of request cursors. Resume using `NextCursor` from the last valid page. Knowledge base listings use the same error for the 100-page or 32 MiB cursor limit.

### Check batch and document errors

`ListDocuments` still returns the complete flat listing or `nil` and an error. For early exit, switch to `for page, err := range reader.DocumentPages(ctx, wikiID)`. Handle `err` on every iteration, even after receiving valid pages. An empty page can have a successor. See the [document lookup example](README.md#knowledge-base).

`ReadDocuments` now stops the batch when token acquisition or refresh fails. Check the returned error even when the result slice is nonempty. If refresh fails on the second document, only the first result is returned. Inspect each completed item's `Err` for a missing or denied document. Use `errors.AsType[*youdubot.QueryError](err)` to read a wrapped V5 status and code.

### Handle reconnects after reply timeouts

The SDK now bounds the number of late reply ACKs tracked per connection. A reply timeout at capacity can force a reconnect, including while other requests are in flight. Use `result.Outcome()` for each request and investigate `Unknown` before retrying. Normal in-flight requests do not consume this allowance.

### Check message handling and uploads

- Skip `MessageRevoke` before replying. Revocations, including native codes 20 and 31, clear message content and mentions. Forwarded revocations retain their position with `Revoked` set. The original `Raw` can still contain revoked content.
- Attachment parsing uses the first source with valid media IDs in this order — the media list, named media nodes, then inline elements. Matching IDs fill missing metadata. Files with distinct IDs can share a name.
- Validate outgoing text as nonblank UTF-8. Invalid input fails before any part is sent. Nil options, content and upload readers return errors.
- A seekable upload fails if the SDK cannot restore the original offset after checking length. The default buffer limit for unknown lengths is now 8 MiB per file. Pass `WithUploadBufferLimit(0)` to restore unlimited buffering or choose an explicit byte limit. Known lengths still stream. The SDK rejects upload responses larger than 1 MiB or containing extra non-whitespace data after a JSON value.
