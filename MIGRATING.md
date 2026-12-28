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
	if m.Type == youdubot.MessageRevoke || (m.Chat.Type != youdubot.ChatSingle && !m.Mentioned) {
		return
	}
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

When the error matches `ErrDeliveryUnknown`, the server may have received the message. Keep the result's `RequestID` to investigate before retrying. Replies to one callback reuse that ID. Use [message identifiers](README.md#delivery-semantics-and-errors) for deduplication.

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

Keep `Run` for a blocking service. If you used a goroutine and `WaitReady` to send a notification, [`Start(ctx, youdubot.Handlers{})`](example_notify_test.go) now waits for authentication and returns a handle. Defer `run.Close()` to stop the client and wait for cleanup. Each client can start only once.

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

- **Fallback** applies to one reply. Only a `1202` rejection and an explicit, unchanged chat route allow a direct send. Check `FallbackAttempted` even on failure. A `*FallbackError` exposes both errors.
- **Long text** still requires `client.SendTextParts` or `in.ReplyTextParts`. Inspect `Confirmed`, `FailedPart` and `FailedDelivery` before attempting to resume. Only multipart replies require a direct route. Use named fields in result literals to accommodate the added fields.
- **Knowledge base access** stays bound to the original sender. Keep the reader within that request. Replacing the message pointer or reconstructing an `Incoming` from JSON loses reply and knowledge base access. See the [direct-message document example](example_knowledge_base_test.go).

## Behavior changes

### Check archives and logs

Go's `encoding/json` now ignores `Message.Raw`, `Event.Raw`, the `Raw` fields on knowledge base records and `ProtocolError.Message` when encoding **and** decoding. The fields remain available on live Go values. If you need an old archive's raw data, decode those fields into a separate application-owned struct. Review storage permissions before persisting them again. Ordinary text and document Markdown still appear in JSON.

Use `errors.AsType` to inspect errors. For `*youdubot.ProtocolError`, branch on `Code` and `Command`. The error string omits the server's diagnostic message. Non-200 media responses return `*youdubot.MediaHTTPError` with `Operation` and `HTTPStatus`. The SDK discards the response body and status text.

### Check message handling and uploads

- Skip `MessageRevoke` before replying. Revocations, including native codes 20 and 31, clear message content and mentions. Forwarded revocations retain their position with `Revoked` set. The original `Raw` can still contain revoked content.
- Handle unknown chat types explicitly. An omitted type still defaults to a single chat for display. An unsupported type fails validation for direct sends.
- Attachment parsing uses the first source with valid media IDs in this order — the media list, named media nodes, then inline elements. Matching IDs fill missing metadata. Files with distinct IDs can share a name.
- Validate outgoing text as nonblank UTF-8. Invalid input fails before any part is sent. Nil options, content and upload readers return errors.
- A seekable upload fails if the SDK cannot restore the original offset after checking length. For an unknown length, `WithUploadBufferLimit` can cap buffering. The default leaves it unlimited.
