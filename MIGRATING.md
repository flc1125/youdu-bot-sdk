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
| `client.Send(ctx, to, content)` | Unchanged. A failure is now a `*DeliveryError`. |
| `Event` | `SessionEvent` |
| `Status.Ready` | `Status.State == StateReady` |
| `Status.BotGID` | `Status.BotUserID` |
| `io.ReadCloser` from `client.Download` | `*Download`, which is also an `io.ReadCloser` |

Callbacks receive an `*Incoming`, which embeds the `Message`, and return an error:

```go
client.OnMessage(func(ctx context.Context, in *youdubot.Incoming) error {
	return in.Reply(ctx, youdubot.Text("Got it"))
})
err := client.Run(ctx)
```

`OnMessage` receives only direct messages and group messages that mention the bot, so remove those checks from your handler. **Other group messages are ignored** unless you also register `OnAmbient`. To keep handling every message in one function, register it for both.

## From earlier main snapshots

### Callbacks and lifecycle

| Earlier call | Current API |
| --- | --- |
| `client.Run(ctx, youdubot.Handlers{Message: onMessage})` | `client.OnMessage(onMessage)`, then `client.Run(ctx)` |
| `Handlers.Event` | `client.OnSession(fn)` |
| A check for `MessageRevoke` | `client.OnRevoke(fn)`. Other callbacks never receive revocations. |
| A check for `m.Mentioned` or `in.DirectPeer()` | Remove it. `OnMessage` receives only these messages. |
| `in.DirectPeer()` for a direct-only command | `in.Chat.Type == youdubot.ChatSingle` inside `OnMessage` |
| `in.CanReply()` | Removed. `in.Reply` returns `ErrNotReplyable`. |
| `run, err := client.Start(ctx, handlers)` | `err := client.Start(ctx)` |
| `run.Wait()`, `run.Close()` | `client.Wait()`, `client.Close()`. `Close` now returns an error. |
| `run.Stop()` | Cancel the context passed to `Start` or `Run` |

Callback functions now return an error. Return failures instead of logging them, and register `OnError` to handle them in one place.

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
| `progress.Confirmed`, `progress.FailedPart` | `DeliveryError.Part`. The parts before it were delivered. |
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
| `youdubot.ErrPaginationLimit` | Removed. Listings have no page or total size limit. |

The `All…` methods always start at the first page. To resume from a cursor, use the single-page methods.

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
- Frames of up to 16 MiB are accepted. Previously, a callback over 1 MiB ended the connection. Change the limit with `WithMaxFrameSize`.
- Forwarded entries encoded as GB18030 or GBK are decoded instead of being marked `Invalid`.
- Chat types are matched without regard to case, and `direct` and `groupchat` are recognized. Event types such as `SESSION_UPDATE` are recognized too.
- Without `WithLogger`, callback errors, callback panics and the missing bot ID warning go to `slog.Default()`.
- A panic in a callback goes to `OnError` as a `*PanicError`. Without `OnError` it is logged with its value and stack.
- `WithLogger` is called synchronously again, and entries are no longer dropped.

## Behavior changes

These apply when upgrading from v0.2.0.

### Startup and shutdown

`Send`, `Upload` and `Download` return `ErrNotStarted` before startup instead of waiting. Replace `go client.Run(…)` followed by a send with `client.Start(ctx)`, which returns once authenticated. See the [notification example](example_notify_test.go).

### Chats and replies

- A missing `chatType` is `ChatUnknown` and a missing `chatId` is empty. Neither is inferred from the sender. Such messages go to `OnAmbient`.
- Sends reject an ID that is empty, `"0"`, surrounded by whitespace, or that contains control characters or invalid UTF-8.
- Outgoing text must be valid UTF-8 with at least one non-whitespace character.
- Two callbacks with the same request ID are answered one at a time. If a reply times out with its ACK still pending, the client reconnects before reusing the ID.

### Archives, errors and logs

- `encoding/json` ignores `Raw` fields and `ProtocolError.Message` when encoding and decoding. To keep the raw data, store it in your own struct.
- Error strings omit server diagnostics, URLs and raw values. Use `Code` and `Command` of a `*ProtocolError`. A non-200 media response is a `*MediaHTTPError`.
- A panic in a callback goes to `OnError` if you register it. Otherwise it is logged.

### Media

- Uploads of unknown length are limited to 8 MiB. Change this with `WithUploadBufferLimit`.
- An upload fails if the SDK cannot restore a seekable reader to its original position.
- Attachments come from the media list, then named media nodes, then inline elements. Matching IDs fill in missing metadata.
