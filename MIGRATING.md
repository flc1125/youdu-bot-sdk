# Upgrading to the current Go SDK

This guide targets the API on `main`. Start with the version you use.

- **[v0.2.0](https://github.com/flc1125/youdu-bot-sdk/tree/v0.2.0)** — [replace handlers and replies](#from-v020), then review the [behavior changes](#behavior-changes).
- **An earlier commit on `main`** — use the [replacement tables](#from-earlier-main-snapshots), then review [what else changed](#what-else-changed-since-those-snapshots).

## From v0.2.0

| v0.2.0 | Current API |
| --- | --- |
| `client.Run(ctx, handler)` | `client.OnMessage(fn)`, then `client.Run(ctx)` |
| `EventHandler.HandleEvent` | `client.OnSession(fn)` |
| `client.Reply(ctx, m, content)` | `in.Reply(ctx, content)` |
| `client.Send(ctx, to, content)` | Existing three-argument calls still work. Add `...youdubot.SendOption` to interface methods and function types that match `Send`. Failures now return a `*DeliveryError`. |
| `Event` | `SessionEvent` |
| `Status.Ready` | `Status.State == StateReady` |
| `Status.BotGID` | `Status.BotUserID` |
| `io.ReadCloser` from `client.Download` | `*Download`, which is also an `io.ReadCloser` |

The handlers for `OnMessage` and `OnAmbient` receive the original `Message` embedded in `*youdubot.Incoming`. Return an error from the handler if processing fails.

```go
client.OnMessage(func(ctx context.Context, in *youdubot.Incoming) error {
	return in.Reply(ctx, youdubot.Text("Got it"))
})
err := client.Run(ctx)
```

`OnMessage` handles direct messages and group messages that mention the bot. If your old handler accepted both, you can remove that combined filter. **Keep the chat check for direct-only commands.** Inside `OnMessage`, use `in.Chat.Type == youdubot.ChatSingle` before responding to those commands.

Register `OnAmbient` to receive other messages. You can pass the same function to both methods. Revocations go exclusively to `OnRevoke` (`*youdubot.Revocation`) and session changes go to `OnSession` (`*youdubot.SessionEvent`). See the [handler signatures](README.md#callbacks).

## From earlier main snapshots

### Callbacks and lifecycle

| Earlier call | Current API |
| --- | --- |
| `client.Run(ctx, youdubot.Handlers{Message: onMessage})` | `client.OnMessage(onMessage)`, then `client.Run(ctx)` |
| `Handlers.Event` | `client.OnSession(fn)` |
| A check for `MessageRevoke` | `client.OnRevoke(fn)`. Other callbacks never receive revocations. |
| A filter that accepts both direct messages and group mentions of the bot | Register `OnMessage`. It already applies this filter. |
| `in.DirectPeer()` for a direct-only command | `in.Chat.Type == youdubot.ChatSingle` inside `OnMessage` |
| `in.CanReply()` | Call `in.Reply` and check `errors.Is(err, youdubot.ErrNotReplyable)` for a missing callback or request ID. |
| `run, err := client.Start(ctx, handlers)` | `err := client.Start(ctx)` |
| `run.Wait()`, `run.Close()` | `client.Wait()`, `client.Close()`. `Close` now returns an error. |
| `run.Stop()` | Cancel the context passed to `Start` or `Run` |

The handlers for `OnMessage`, `OnAmbient`, `OnRevoke` and `OnSession` return an error. To handle failures in one place, register `OnError` with a `func(context.Context, error)` that returns nothing.

### Sending

| Earlier call | Current API |
| --- | --- |
| `result, err := client.Send(…)` or `in.Reply(…)` | `err := client.Send(…)` or `in.Reply(…)` |
| `result.Outcome()`, `result.RequestID` on failure | `Outcome` and `RequestID` of the `*DeliveryError` |
| `youdubot.NotAttempted`, `Unknown`, `Rejected` | `youdubot.OutcomeNotAttempted`, `OutcomeUnknown`, `OutcomeRejected` |
| `result.MessageID`, `result.MessageUID` on success | `youdubot.WithReceipts(&receipts)` |
| `youdubot.Accepted` | A nil error |
| `result.AckCode` | `Code` of the wrapped `*ProtocolError` |
| `client.SendTextParts(ctx, to, text, limit)` | `client.Send(ctx, to, youdubot.Text(text), youdubot.WithSplit(limit))` |
| `in.ReplyTextParts(ctx, text, limit)` | `in.Reply(ctx, youdubot.Text(text), youdubot.WithSplit(limit))` |
| `progress.Confirmed`, `progress.FailedPart` | `DeliveryError.Part` identifies the failed part, starting at 1. The server accepted all earlier parts. Check `Outcome` before retrying. |
| `*FallbackError` | A `*DeliveryError` whose `Err` wraps the send error, then the original rejection |
| `client.SendWithResult`, `client.ReplyWithResult`, `client.ReplyWithFallback` | `client.Send`, `in.Reply`, `in.Reply` with `youdubot.WithFallback()` |

```go
err := client.Send(ctx, to, content)
if failure, ok := errors.AsType[*youdubot.DeliveryError](err); ok && failure.Outcome == youdubot.OutcomeUnknown {
	// The message may have been delivered. Check before sending it again.
}
```

### Queries

| Earlier call | Current API |
| --- | --- |
| `client.ListSessions(ctx, q)`, `client.ListMessages(ctx, q)` | `client.IM().Sessions(ctx, q)`, `client.IM().Messages(ctx, q)` |
| `client.SessionPages(ctx, q)` | `client.IM().AllSessions(ctx)`, which yields one session at a time |
| `client.MessagePages(ctx, q)` | `client.IM().AllMessages(ctx, sessionID)`, which yields one message at a time |
| `reader, err := in.KnowledgeBase()` | `in.KB()`. An invalid sender makes each read fail instead. |
| `reader.DocumentPages(ctx, wikiID)` | `reader.Documents(ctx, wikiID)`, which yields one document at a time |
| `reader.ListWikis`, `ListDocuments`, `ListVersions` | `youdubot.Collect(reader.Wikis(ctx))`, and likewise `Documents` and `Versions` |
| `*youdubot.KnowledgeBase` | `*kb.Reader` |
| `youdubot.ErrUntrustedSender` | `kb.ErrInvalidScope` |
| `youdubot.ErrPaginationLimit` | Removed. Iterators have no cap on the total number of pages or records. Per-request limits still apply. |

The `All…` methods start at the first page. To resume from a cursor, use `Sessions` (up to 100 sessions per page) or `Messages` (up to 200 messages per page). Each V5 response is limited to 32 MiB.

### Renamed fields

| Earlier name | Current name |
| --- | --- |
| `Event` | `SessionEvent` |
| `Status.BotGID`, `Status.OwnerGID` | `Status.BotUserID`, `Status.OwnerUserID` |
| `Status.Ready` | `Status.State == StateReady` |
| `im.Session.PeerGID`, `im.Message.SenderGID` | `PeerUserID`, `SenderUserID` |
| `MergedItem.Attachments`, `AttachmentSummary` | `MergedItem.Media`, `Media` |

The `im` types no longer carry JSON tags. If you store them as JSON, define your own struct.

### What else changed since those snapshots

- Editing or replacing the message in an `Incoming` no longer disables replies, fallback or knowledge base access. They always use the original chat and sender.
- `WithFallback` can be combined with `WithSplit`. It applies to the first part.
- The default size limit for an incoming WebSocket message increased from 1 MiB to 16 MiB. `WithMaxFrameSize` applies to the whole message, including all fragments.
- Forwarded entries encoded as GB18030 or GBK are decoded instead of being marked `Invalid`.
- Chat types are matched without regard to case, and `direct` and `groupchat` are recognized. Event types such as `SESSION_UPDATE` are recognized too.
- The client passes callback errors to `OnError` and wraps each panic in a `*PanicError`. Without an error handler, the client logs failures, including the value and stack trace of each panic.
- Without `WithLogger`, the client uses `slog.Default()` for unhandled callback failures and the warning about a missing bot user ID. This ID comes from authentication and is separate from the Bot ID you pass to `New`.
- The client calls the logger synchronously again. A slow logger can delay callbacks and ACKs.

## Behavior changes

These apply when upgrading from v0.2.0.

### Startup and shutdown

Before startup, `Send`, `Upload` and `Download` fail immediately. Check `errors.Is(err, youdubot.ErrNotStarted)` because `Send` wraps the cause in a `*DeliveryError`. If you previously launched `go client.Run(…)` and called `Send` immediately, switch to `client.Start(ctx)` and wait for it to return nil before sending. See the [notification example](example_notify_test.go).

### Chats and replies

- The SDK leaves a missing `chatType` as `ChatUnknown` and a missing `chatId` empty. It never infers either field from the sender. Messages with an unknown chat type go to `OnAmbient`. A direct message reaches `OnMessage` only when the chat ID matches the sender's user ID.
- A group message that mentions the bot still reaches `OnMessage` if the group ID is missing. You can reply using the callback's request ID, but fallback and multi-part replies require a verified chat destination.
- Sends reject an ID that is empty, `"0"`, surrounded by whitespace, or that contains control characters or invalid UTF-8.
- Outgoing text must be valid UTF-8 with at least one non-whitespace character.
- The client serializes replies that share a request ID. After a timeout, it reconnects if the previous ACK is still missing when the next reply needs that ID. If the late ACK arrives first, the client can reuse the connection. See [reply ordering](README.md#deduplication) for the limit on pending late ACKs.

### Archives, errors and logs

- `encoding/json` ignores `Raw` fields and `ProtocolError.Message` when encoding and decoding. To keep the raw data, store it in your own struct.
- `ProtocolError.Error()` reports the command and code and omits the server's diagnostic message. A non-200 media response produces a `*MediaHTTPError` with the operation and HTTP status.
- A panic in a callback goes to `OnError` if you register it. Otherwise the client logs it. Review error text before sharing it because `PanicError.Error()` includes the panic value.

### Media

- Uploads of unknown length are limited to 8 MiB. Change this with `WithUploadBufferLimit`.
- An upload fails if the SDK cannot restore a seekable reader to its original position.
- The SDK checks the media list, named media nodes and inline elements in that order. The first source with usable IDs determines which attachments appear and in what order. Later sources can fill in missing metadata for those IDs.
