<div align="center">

<img src="internal/arts/logo.png" width="180" alt="Youdu Bot SDK logo">

# Youdu Bot SDK for Go

[![Go 1.26.0 or later](https://img.shields.io/badge/Go-%3E%3D1.26.0-blue)](#installation)
[![Go Reference](https://pkg.go.dev/badge/github.com/flc1125/youdu-bot-sdk.svg)](https://pkg.go.dev/github.com/flc1125/youdu-bot-sdk)
[![Release](https://img.shields.io/github/v/release/flc1125/youdu-bot-sdk)](https://github.com/flc1125/youdu-bot-sdk/releases/latest)
[![CI](https://github.com/flc1125/youdu-bot-sdk/actions/workflows/ci.yml/badge.svg)](https://github.com/flc1125/youdu-bot-sdk/actions/workflows/ci.yml)
[![Codecov](https://codecov.io/gh/flc1125/youdu-bot-sdk/branch/main/graph/badge.svg)](https://app.codecov.io/gh/flc1125/youdu-bot-sdk)
[![License: MIT](https://img.shields.io/badge/License-MIT-blue.svg)](LICENSE)

</div>

A Go SDK for [Youdu](https://youdu.cn) digital employees (bots).

- Receive single and group chat messages over a long-lived WebSocket connection, with native `@` mention detection in groups
- Read quoted replies, merged chat records, mixed attachments and revocation notices
- Reply to messages, and send text and media to single or group chats
- Inspect delivery acknowledgments, opt into a fallback for expired replies, and split long text into ordered parts
- Upload and download images, files, voice messages and videos
- Receive session events, such as the bot joining a group or a group being renamed
- Query V5 session history and read knowledge base documents and revisions over HTTPS
- Authentication, heartbeats, reconnects and delivery ACKs are handled for you
- Embedded Youdu private CAs, so private deployments reached by IP work out of the box

<a name="installation"></a>

## 📦 Installation

Requires Go 1.26 or later. The package name is `youdubot`. To install the latest tagged release, use the following command and follow the README for that tag.

```sh
go get github.com/flc1125/youdu-bot-sdk@latest
```

The examples below use the development API on `main`. To try them before upgrading your application, install this version in a separate module.

```sh
go get github.com/flc1125/youdu-bot-sdk@main
```

The [v0.2.0 API](https://github.com/flc1125/youdu-bot-sdk/blob/v0.2.0/README.md) has different handler and send signatures. See the [migration guide](MIGRATING.md) when upgrading from v0.2.0 or an earlier snapshot of `main`.

<a name="quick-start"></a>

## 🚀 Quick start

Set `YOUDU_HOST`, `YOUDU_BOT_ID` and `YOUDU_BOT_SECRET` for a test bot. See the [Youdu help center](https://youdu.cn/doc) for how to get a Bot ID and Secret.

```sh
export YOUDU_HOST='youdu.example.com:7443'
export YOUDU_BOT_ID='your-bot-id'
read -rs YOUDU_BOT_SECRET && export YOUDU_BOT_SECRET
```

| Go example | What it does | Additional setup |
| --- | --- | --- |
| [Reply to a message](example_reply_test.go) | Reply to direct messages and group mentions. Skip revocations. | None |
| [Send a notification](example_notify_test.go) | Authenticate, send one message and close the client. | Set `YOUDU_USER_ID` to the recipient's user ID. |
| [Subscribe to events](example_events_test.go) | Log session updates without handling messages. | None |
| [Read a document](example_knowledge_base_test.go) | Reply with the document title if the sender of a direct `/handbook` request has access. | Grant the bot `kb:read` and set `YOUDU_DOC_ID` to a test document ID. |

To run an example in your own module, copy its file to `main.go`, change the package to `main` and rename the `Example…` function to `main`. Run `go run .` in that directory. The examples connect to the configured server and can send real messages.

### Run a bot

Use `Run` for a service that handles callbacks until shutdown. This example gives the bot 45 seconds to authenticate, including retries. After the first successful authentication, the bot can keep running and reconnecting until you stop it.

```go
package main

import (
	"context"
	"errors"
	"log/slog"
	"os"
	"os/signal"
	"time"

	"github.com/flc1125/youdu-bot-sdk"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()

	client, err := youdubot.New(
		os.Getenv("YOUDU_HOST"),
		os.Getenv("YOUDU_BOT_ID"),
		os.Getenv("YOUDU_BOT_SECRET"),
		youdubot.WithStartupTimeout(45*time.Second),
	)
	if err != nil {
		slog.Error("invalid config", "error", err)
		return
	}

	err = client.Run(ctx, youdubot.Handlers{Message: onMessage})
	if err != nil && !errors.Is(err, context.Canceled) {
		slog.Error("bot stopped", "error", err)
	}
}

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

To run the [echo bot](examples/echo) from a checkout of this repository, use the same environment variables.

```sh
go run ./examples/echo
```

### Send a notification

For a one-off notification or a bot embedded in another service, call `Start` on a new client. It waits for the first successful authentication and returns a handle while the connection runs in the background. The context passed to `Start` controls the entire lifetime. Use a separate deadline for the send.

```go
func notify(ctx context.Context, client *youdubot.Client, to youdubot.Chat) error {
	run, err := client.Start(ctx, youdubot.Handlers{})
	if err != nil {
		return err
	}
	defer run.Close()

	sendCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	result, err := client.Send(sendCtx, to, youdubot.Text("Task complete"))
	if result.Outcome() == youdubot.Unknown {
		return fmt.Errorf("check delivery of request %s before retrying: %w", result.RequestID, err)
	}
	return err
}
```

Each client can start once, through either `Run` or `Start`. Startup failure returns an error after cleanup. Create a new client to try again. Both methods retry temporary connection errors. An explicit credential rejection (`CodeAuthFailed`) stops the client.

Set `WithStartupTimeout` on `New` to bound the first authentication. When that timeout expires, the error matches `context.DeadlineExceeded` and wraps the last connection failure if available. For example, use `errors.As` to inspect a certificate error. The default has no additional startup deadline.

`run.Stop()` requests shutdown and returns immediately. `run.Close()` requests shutdown and waits for cleanup, including active callbacks. `run.Wait()` waits for cleanup and reports the exit error, including `context.Canceled` on a requested stop or a later credential rejection. All three methods support concurrent and repeated calls.

A callback can run before `Start` returns. Inside a callback, cancel the parent context or call `run.Stop()` if you already have the handle, then return. Calling `Wait` or `Close` there would wait for the callback itself.

<a name="usage"></a>

## 📖 Usage

### Handling messages

`Run` and `Start` accept a `Handlers` value. Register `Message`, `Event` or both. Use `Handlers{}` for a send-only client. Unregistered callbacks skip the queue, including during authentication. Messages and events from the same chat run one at a time in arrival order. Different chats can run concurrently within the shared queue and concurrency limits.

The message handler receives an `*Incoming` bound to the client that received the callback. Use `in.Reply` to reply and `in.KnowledgeBase()` to read as the original sender. If a task requires a reply, check `in.CanReply()` before doing the work. It checks the local binding and request ID. The server can still reject an expired context. The same handler can serve multiple clients.

Use `m := in.Message` for the message data. Treat it as read-only. Retain just `m` for later processing so the client and its credentials can be released. Replacing the message pointer invalidates the binding. Creating an `Incoming` from stored data cannot restore it.

The main fields of `Message`:

| Field | Description |
| --- | --- |
| `ID`, `UID` | The callback's `msgId` and optional `msgUid`. See [deduplication](#delivery-semantics-and-errors). |
| `Type` | Message type, such as `MessageText`, `MessageImage` or `MessageRevoke`. Unrecognized types are preserved in lowercase. |
| `Chat` | The source conversation as reported. A missing type is `ChatUnknown` and a missing ID stays empty. Use `in.DirectPeer()` for direct-only commands. |
| `Sender` | The sender's user ID, account and name. |
| `Time` | Message creation time, or the zero time if unavailable. |
| `Text` | Current message text. When reading inline elements, the SDK joins text and native emoji codes in order. |
| `Media` | Attachments on the current message. Use `client.Download` to fetch one. |
| `Quote` | Original message in a quoted reply, or `nil`. |
| `Merged` | Forwarded conversation with its title and ordered entries, or `nil`. |
| `Mentioned` | Whether a group message directly mentions the bot. Requires the bot's user ID. |
| `MentionedUserIDs`, `MentionedAll` | Distinct user IDs in first-mention order and a separate flag for `@all`. An `@all` alone leaves `Mentioned` false. |
| `Raw` | Original callback body for explicit access. It may include revoked content. Go's `encoding/json` ignores this field. |

### Quoted replies and forwarded conversations

Check `Quote` and `Merged` directly. The outer message type can still be `text` or `raw`.

```go
if q := m.Quote; q != nil {
	fmt.Println("Original", q.Sender.Name, q.Text)
	fmt.Println("Reply", m.Sender.Name, m.Text)
}
if record := m.Merged; record != nil {
	fmt.Println(record.Title)
	for _, item := range record.Items {
		if item.Invalid || item.Revoked {
			continue
		}
		fmt.Println(item.Sender.Name, item.Text, item.Attachments)
	}
	if record.Truncated {
		fmt.Println("Some forwarded content exceeded the decoding limits")
	}
}
```

For quoted replies, `Text` prefers the current inline text and falls back to `text.content`. `Quote` carries the original ID, chat ID, sender, time, text and media when supplied. Reading a quote does not change how `Reply` sends messages.

Each forwarded entry has its own sender, time, text and attachment summaries. It may also contain a quote or a nested conversation. Summaries do not guarantee download access. A malformed Base64 or UTF-8 JSON entry keeps its position with `Invalid` set. The SDK limits a record to 100 entries and 256 KiB of decoded content across all levels, with at most three levels including the outer record. `Truncated` indicates omitted content anywhere in the record.

Revocation notices in forwarded conversations, including nested entries, keep their position, sender and timestamp. They have `Revoked` set to true, `Invalid` set to false and no text, attachments, quote or nested conversation.

### Upgrading existing handlers

Change the message parameter to `*youdubot.Incoming`, read fields through `in.Message` and reply through `in.Reply`. The [migration guide](MIGRATING.md) maps old calls to the current API and covers changes to JSON archives, revocations and errors.

### Sending messages

```go
_, err := client.Send(ctx, youdubot.GroupChat(groupID), youdubot.Text("Sync complete"))
```

Use `SingleChat(userID)` for a single chat and `GroupChat(chatID)` for a group chat. Always specify the chat type so that a group ID cannot be interpreted as a user ID. IDs must be nonempty UTF-8, with no surrounding whitespace or control characters. The ID `"0"` is invalid.

Outgoing text must be valid UTF-8 and contain at least one non-whitespace character. Invalid text fails before any part is sent.

After startup, `Send`, `Reply`, `Upload` and `Download` wait for a connection during reconnects. Give each operation a context deadline. The ACK timeout starts at the write and excludes waiting for a connection or a previous reply.

### Delivery results and expired replies

`client.Send` and `in.Reply` each make one attempt by default. Both return a `DeliveryResult` with request and acknowledgment (ACK) details, including the request ID when the outcome is unknown.

```go
result, err := client.Send(ctx, youdubot.GroupChat(groupID), youdubot.Text("Sync complete"))
if result.Outcome() == youdubot.Unknown {
	return fmt.Errorf("check delivery of request %s before retrying: %w", result.RequestID, err)
}
if err != nil {
	return err
}
fmt.Println(result.Command, result.MessageID)
```

| `result.Outcome()` | `DeliveryResult` | Error |
| --- | --- | --- |
| `youdubot.Accepted` | `*AckCode == 0` | `nil` |
| `youdubot.Rejected` | `*AckCode != 0` | `*ProtocolError` or `*FallbackError`. For a failure before the direct write, inspect `FallbackError.Reply`. |
| `youdubot.Unknown` | Write attempted, `RequestID` set, `AckCode == nil` | Wraps `ErrDeliveryUnknown` |
| `youdubot.NotAttempted` | Zero value | Validation, connection or context error |

Log `result.Outcome()` as `accepted`, `rejected`, `unknown` or `not_attempted`. Check `Outcome()` before inspecting the error chain. If the server rejects B with `1102` while A is pending, B is `Rejected`. A remains `Unknown` even if its error includes a `*ProtocolError` for the session.

`RequestID` correlates requests and ACKs. Multiple replies can share one callback request ID, so avoid using it as a global idempotency key. `MessageID` and `MessageUID` come only from `body.msgId` and `body.msgUid` in a successful ACK. Both may be empty. The result omits credentials and the raw frame. Acceptance does not guarantee that the recipient has read the message.

Pass `WithFallback()` to a single reply to allow **one direct send** after an explicit `1202` (`CodeContextMissing`) rejection.

```go
result, err := in.Reply(ctx, youdubot.Text("Report ready"), youdubot.WithFallback())
if result.FallbackAttempted {
	slog.InfoContext(ctx, "attempted direct send", "request_id", result.RequestID)
}
if err != nil {
	return err
}
```

The callback must explicitly supply a single or group chat and a nonempty, nonzero ID without surrounding whitespace. Control characters and invalid UTF-8 are rejected. Changing `m.Chat` disables the fallback. For single chats, `in.DirectPeer()` must also confirm the original sender. If the route is unavailable, the original rejection is returned. Timeouts, disconnects and other rejection codes never trigger a resend.

The result describes the last attempted write. If the direct send fails before writing, the result keeps the original `1202` rejection and `FallbackAttempted` stays false. Once the SDK attempts the direct write, `FallbackAttempted` is true and `Outcome()` describes that send. If both operations fail, `*FallbackError` exposes `Reply` and `Send`. Unwrapping it inspects the final send error.

### Long text

Use `SendTextParts` to send a sequence or `ReplyTextParts` to reply with the first part and send the rest directly to the same chat. A single part only needs a valid reply context. For multiple parts, `ReplyTextParts` checks the original route before the first write using the same rules as `WithFallback()`. It holds the reply lock for the sequence and never falls back. Each part waits for the preceding ACK.

```go
progress, err := in.ReplyTextParts(ctx, report, 0)
if progress.FailedDelivery.Outcome() == youdubot.Unknown {
	return fmt.Errorf("check part %d (request %s) before retrying: %w",
		progress.FailedPart, progress.FailedDelivery.RequestID, err)
}
if err != nil {
	return fmt.Errorf("confirmed %d parts: %w", progress.Confirmed, err)
}
```

`Confirmed` counts accepted parts. `FailedPart` is one-based and stays zero on success or a preflight failure. `FailedDelivery` holds the failed part's delivery result and is zero if no write was attempted for that part. If the second part times out after the first was accepted, `Confirmed` is 1, `FailedPart` is 2 and `FailedDelivery` has a request ID with a nil `AckCode`. That part may have arrived. The SDK stops immediately and never retries the sequence.

`SplitText(report, limit)` previews the exact parts. A zero limit uses `DefaultTextLimit` (4,000 UTF-16 code units), the reference plugin's setting. Adjust it for your server. The splitter prefers paragraphs, newlines and whitespace near the end of a part, preserves all whitespace and keeps Unicode code points intact. It rejects invalid UTF-8, negative limits and limits too small for a single code point.

### Media

```go
f, err := os.Open("chart.png")
if err != nil {
	return err
}
defer f.Close()

media, err := client.Upload(ctx, youdubot.MediaImage, "chart.png", f)
if err != nil {
	return err
}
_, err = client.Send(ctx, youdubot.SingleChat(userID), media)
```

`Upload` streams files whose remaining length it can determine using `Len` or `io.Seeker`. If seeking fails to restore the original position, the upload stops before making an HTTP request. For inputs of unknown length, the SDK buffers up to 8 MiB per file by default. Configure a different limit with `WithUploadBufferLimit(16 << 20)` for 16 MiB or explicitly pass `0` for unlimited buffering. The SDK reads up to one extra byte to detect overflow and rejects the entire file if it exceeds the limit.

A successful upload response must be a single JSON value of at most 1 MiB. The SDK accepts both `mediaId` and `data.mediaId`.

The `Media` returned by `Upload` can be passed directly to `Send` or `Reply`. To download a received attachment:

```go
body, err := client.Download(ctx, m.Media[0])
if err != nil {
	return err
}
defer body.Close()
```

### Read-only V5 queries

These methods use the bot credentials passed to `New` and obtain a separate V5 access token on the first query. They require no CLI installation. Existing WebSocket and media operations do not request this token. Use a context with a deadline for each query or sequence.

We checked requests from [Youdu CLI](https://www.npmjs.com/package/@youdu/cli) 2026.12.25 against a local HTTPS test server and reviewed how the [DSH plugin](https://www.npmjs.com/package/@youdu/dsh-youdu-plugin) 2026.12.25 passes the sender's identity. Minimum server versions and live tenant permissions remain unverified. Verify both allowed and denied identities before exposing results to users.

#### Sessions and history

Import `github.com/flc1125/youdu-bot-sdk/im` for query and page types. The bot needs `im:read`. These calls work without starting the client. Depending on the bot's grants, the result can include conversations visible to its owner. **Check the requester's access independently** before sharing any history. Never automatically relay it to a different chat.

```go
func recentCount(ctx context.Context, client *youdubot.Client, sessionID string) (int, error) {
	page, err := client.ListMessages(ctx, im.MessageQuery{SessionID: sessionID, Limit: 20})
	return len(page.Messages), err
}

func sessionCount(ctx context.Context, client *youdubot.Client) (int, error) {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	count := 0
	for page, err := range client.SessionPages(ctx, im.SessionQuery{}) {
		if err != nil {
			return count, err
		}
		count += len(page.Sessions)
	}
	return count, nil
}
```

Use `ListSessions` and `ListMessages` for a single page. Both default to 50 results, with limits of 100 sessions and 200 messages. Select a session by its `ID` from the listing. Titles may be missing or duplicated. `SessionPages` and `MessagePages` follow `NextCursor` and `NextBefore` while `HasMore` is true, including across empty pages. Breaking out of the loop stops requests. When `HasMore` is true, both iterators check the next cursor before returning the page. A missing, repeated or non-advancing cursor yields a zero page and `ErrInvalidCursor` once. Single-page methods leave cursor handling to the caller.

`SessionPages` remembers previously requested cursors. Continuing past 10,000 pages or 32 MiB of request cursors returns `ErrPaginationLimit`. To resume, pass the last successful page's `NextCursor` in a new query. `MessagePages` only needs the previous numeric cursor.

An empty array is a valid page. A missing or `null` array, or a `null` element within it, returns `ErrInvalidQueryResponse` and a zero page. Both iterators report the error once and stop. Previously returned pages remain usable.

History covers V5 sync messages. `im.Message.Content` preserves the server string, which may be Base64 or empty. `Type` preserves numeric codes including zero and unknown values. Historical messages have no reply context.

#### Knowledge base

The bot needs `kb:read`. Obtain a reader from the incoming callback. Every request carries that sender's numeric GID for the server to enforce access. Missing, invalid, modified or foreign sender identities return `ErrUntrustedSender`. Keep the reader scoped to the requesting user. A sender's permission does not establish access for everyone in a group.

The [handbook example](example_knowledge_base_test.go) uses `peer, direct := in.DirectPeer()` before reading a document. It requires an explicit single chat whose original ID matches the sender. An incomplete route or a change to either ID fails this check. Group handlers can still use `in.KnowledgeBase()` when their sharing rules allow it.

```go
func changed(ctx context.Context, in *youdubot.Incoming, docID, versionID string) (bool, error) {
	reader, err := in.KnowledgeBase()
	if err != nil {
		return false, err
	}
	current, err := reader.ReadDocument(ctx, docID)
	if err != nil {
		return false, err
	}
	previous, err := reader.ReadVersion(ctx, docID, versionID)
	if err != nil {
		return false, err
	}
	return current.Markdown != previous.Markdown, nil
}
```

Use `ListWikis(ctx)`, `ListDocuments(ctx, wikiID)` and `ListVersions(ctx, docID)` to retrieve complete lists. They return `nil` on error. The [kb types](kb/kb.go) retain raw JSON for deployment-specific metadata. Treat it as private.

Use `DocumentPages` to search a flat document listing one page at a time. Creating the iterator makes no requests. Each traversal starts on the first page, follows cursors across empty pages and stops when you break or return. If a page fails, the iterator yields `nil` and the error once. Earlier pages stay usable.

This [lookup](example_knowledge_base_test.go) returns as soon as it finds a match. Check the error before treating `found == false` as a completed search.

```go
func findDocumentTitle(ctx context.Context, reader *youdubot.KnowledgeBase, wikiID, docID string) (string, bool, error) {
	for page, err := range reader.DocumentPages(ctx, wikiID) {
		if err != nil {
			return "", false, err
		}
		for _, doc := range page {
			if doc.ID == docID {
				return doc.Title, true, nil
			}
		}
	}
	return "", false, nil
}
```

Each knowledge base listing requests 500 records per page. Continuing past 100 pages or 32 MiB of cursor data reports `ErrPaginationLimit` without requesting another page. A repeated cursor returns `ErrInvalidCursor`. Both the iterator and the complete listing enforce the same 32 MiB limits on each response and on the combined raw records.

`ReadDocuments(ctx, ids)` reads up to 200 documents sequentially in input order. Check both the returned error and each item's `Err`. A document response with `70007` or HTTP 500 plus `70004` leaves that item's content and `Raw` empty and lets the batch continue. Token acquisition and refresh failures always stop the batch, even with those same codes. A batch error returns only the items completed before the failure.

#### Query errors

`*QueryError` carries the HTTP status and `xy-status-code` without the response body. Concurrent readers share an in-flight token exchange, including failures. Each caller can cancel independently. When a read returns `CodeAccessTokenInvalid`, the SDK discards that token and retries the read at most once. A second rejection also evicts the rejected replacement. Other codes do not trigger retries. The SDK rejects redirects. `ErrInvalidQueryResponse` covers invalid responses and the 32 MiB limit per response or accumulated knowledge base result.

| V5 code | Constant |
| --- | --- |
| 70001 | `CodeInvalidArgument` |
| 70002 | `CodeServiceUnavailable` |
| 70003 | `CodeAccessTokenInvalid` |
| 70004 | `CodeAccessDenied` |
| 70005 | `CodeInternalError` |
| 70006 | `CodeRateLimited` |
| 70007 | `CodeResourceNotFound` |

### Session events

Set `Handlers.Event` to receive session events. The [event-only example](example_events_test.go) logs the chat ID and version. When caching titles, compare `Event.Version` within the same chat to detect stale updates. Use `Event.Time` when no version is available. Missing fields have their zero values. In particular, a missing or empty `data.type` gives `ChatUnknown`. The SDK skips message and event callbacks with a null body.

```go
return client.Run(ctx, youdubot.Handlers{
	Event: func(ctx context.Context, e *youdubot.Event) {
		if e.Type == youdubot.EventSessionUpdate {
			slog.InfoContext(ctx, "session updated", "chat_id", e.Chat.ID, "version", e.Version)
		}
	},
})
```

### Connection state

Use `Start` when the next operation needs a connection. Starting `Run` in another goroutine and immediately calling `Send` can race with startup.

| Client state | `Send`, `SendTextParts`, `Upload` and `Download` | `WaitReady` |
| --- | --- | --- |
| `StateIdle` | Return `ErrNotStarted` before reading an upload or writing a request | Wait for startup and authentication |
| `StateConnecting` or `StateRetryWait` | Wait for authentication | Wait for authentication |
| `StateReady` | Proceed | Return `nil` |
| `StateStopped` | Return `ErrClosed` wrapping the exit error | Return the same error |

The table assumes valid inputs and a live context. A deadline on `WaitReady` only ends that wait. IM queries use separate V5 authentication and work before startup. `Status` reports readiness, the bot's user ID, its current owner's user ID, the most recent connection error and the number of callbacks dropped due to backlog.

`Status().OwnerGID` comes from the current authentication. It is empty while disconnected or when the server omits the owner or returns zero. Require a nonempty owner ID before comparing it to `m.Sender.UserID` for owner-only actions.

`Status().State` distinguishes `StateIdle`, `StateConnecting` (including authentication), `StateReady`, `StateRetryWait` and `StateStopped`. During retry wait, `NextRetryAt` gives the scheduled reconnect time. It is zero in all other states. `RetryCount` is one-based while waiting or retrying and resets on successful authentication or shutdown. Reading a snapshot requires no subscription.

```go
if err := client.WaitReady(ctx); err != nil {
	return fmt.Errorf("connecting to Youdu: %w (last error: %v)", err, client.Status().LastError)
}
```

<a name="configuration"></a>

## ⚙️ Configuration

`New` takes the server address, Bot ID and Secret. The address may be a bare host name or IP; `https://` and port `7443` are assumed. Everything else is set with options:

```go
client, err := youdubot.New("10.0.0.8", botID, secret,
	youdubot.WithLogger(logger),
	youdubot.WithMaxConcurrency(32),
	youdubot.WithAckTimeout(10*time.Second),
)
```

| Option | Default | Description |
| --- | --- | --- |
| `WithTLSConfig` | System CAs and Youdu CAs | See [TLS](#tls) below. |
| `WithDevice` | Detected automatically | Device information reported during authentication, shown in Youdu as the machine the bot runs on. |
| `WithLogger` | Discard | A `*slog.Logger` for asynchronous diagnostics. Each run buffers up to 32 log entries. Excess entries and pending entries at shutdown may be dropped. A blocked handler can finish after shutdown. |
| `WithHeartbeat` | 30s, 15s | Interval between heartbeats, and how long to wait for a response before reconnecting. |
| `WithStartupTimeout` | 0 (disabled) | Total time for the first authentication, including dial attempts and retry delays. Reconnects after success are unaffected. |
| `WithAckTimeout` | 5s | Time limit for each send, from the write until the ACK arrives. |
| `WithMaxConcurrency` | 16 | Maximum number of handlers running at once. |
| `WithQueueSize` | 256 | Maximum number of received messages not yet handled. New messages beyond the limit are dropped. |
| `WithUploadBufferLimit` | 8 MiB (0 disables the limit) | Maximum file size in bytes for uploads of unknown length. Known-length uploads stream directly. |

The startup timeout and upload buffer limit must be nonnegative. Other durations and limits must be positive. `New` rejects invalid values and nil options.

<a name="delivery-semantics-and-errors"></a>

## 📬 Delivery semantics and errors

`client.Send` and `in.Reply` return a nil error only after the server acknowledges the message.

- **Concurrent replies** on one connection allow one outstanding write per request ID, even across distinct callbacks with that ID. Waiting callers can cancel before writing. Different request IDs can proceed independently. If a write timed out or was canceled and the ACK has yet to arrive, the SDK reconnects before reusing that ID.
- **Late reply ACKs** consume one slot per timed-out or canceled reply after a write. A matching ACK releases the slot. The SDK currently keeps up to 1,024 such slots per connection, separate from active requests. If another slot is needed, it reconnects. Other writes without an ACK can return `Unknown` and are never resent automatically.
- **Replies stay bound to the receiving client** across reconnects. Copies of the same `Incoming` share the reply lock.
- **Backlog and drops**: when the backlog exceeds the queue size set by `WithQueueSize`, new messages are dropped and counted in `Status().Dropped`. Slow log handlers do not block heartbeats or ACKs. Lost log entries do not affect this count.
- **Deduplication** is up to the application. Redeliveries reach the handler. Prefer `Message.UID`, then fall back to `Message.ID`. Skip empty and `"0"` keys. Scope keys to the bot and chat, and bound the retention window. See the [batch example](metadata_test.go).

| Error | Meaning and handling |
| --- | --- |
| `ErrDeliveryUnknown` | The request may have been sent but no ACK arrived, so the message may have been delivered. Consider the impact of a duplicate before resending. |
| `*ProtocolError` | Check `Code` and `Command`. A `"session"` error describes the disconnect. Use `DeliveryResult.Outcome()` to classify each request. The error string omits the server's diagnostic `Message`, which may contain private data. `CodeAuthFailed` means the credentials are wrong. |
| `*MediaHTTPError` | An upload or download returned a non-200 HTTP status. Check `Operation` and `HTTPStatus`. The SDK discards the response body and server status text. |
| `ErrNotStarted` | The client is idle. Call `Start` or wait for a background `Run` with `WaitReady` before sending or transferring media. |
| `ErrClosed` | The client stopped. The error also wraps the reason it exited. |
| `ErrNotReplyable` | The callback is unbound, its message was replaced, or the callback had no request ID. |
| `ErrAlreadyStarted` | `Start` or `Run` was called on a client that had already started or stopped. |

Use `errors.Is` to check the `Err…` sentinels and `errors.AsType[*youdubot.ProtocolError](err)` to inspect server errors.

When a token is rejected during an active session, the disconnect error uses `"session"` as its command. The caller awaiting the rejected request still gets the original send or reply command.

<a name="tls"></a>

## 🔒 TLS

When the TLS configuration does not set `RootCAs`, the SDK trusts the system CAs and the embedded Youdu private CAs.

Private Youdu deployments are often reached by IP with certificates that do not include that IP. In that case the SDK first verifies the certificate the standard way; if that fails, it accepts the certificate only if it was issued by a Youdu CA. Certificates from any other CA that do not include the IP are rejected. Set `tls.Config.ServerName` to verify the certificate against a specific DNS name when dialing an IP address.

To use your organization's own CA, set `RootCAs` with `WithTLSConfig`, and the SDK uses standard verification only:

```go
client, err := youdubot.New(baseURL, botID, secret,
	youdubot.WithTLSConfig(&tls.Config{RootCAs: pool}),
)
```

<a name="contributing"></a>

## 🤝 Contributing

```sh
make lint
make test
```

Run `make test-coverage` to write a local coverage report to `coverage.out`.
GitHub Actions uploads the Go 1.27 report to Codecov.

The four quick-start examples compile with the test suite. Run `go test -race -run '^TestExample' .` to exercise their handlers and notification code offline.

Tests run against a local fake Youdu server and need no real environment. To verify authentication against a real server, set the three environment variables above and run:

```sh
go test -tags=integration -run '^TestLiveAuthentication$' -count=1 -v .
```

The optional [read-only integration tests](query_integration_test.go) use the same test bot environment. Enable each scope separately. Leave both unset for offline work.

| Test | Expected permission | Test inputs |
| --- | --- | --- |
| `TestLiveIMRead` | `YOUDU_TEST_IM=allow` or `deny` | For `allow` set `YOUDU_TEST_SESSION_ID`. The denial case checks the session list. |
| `TestLiveKBRead` | `YOUDU_TEST_KB=allow` or `deny` | Set `YOUDU_TEST_SENDER_GID` and `YOUDU_TEST_DOC_ID`. For `allow` also set `YOUDU_TEST_WIKI_ID` and `YOUDU_TEST_VERSION_ID`. |

```sh
go test -tags=integration -run '^TestLive(IM|KB)Read$' -count=1 -v .
```

For the KB test, have the designated test user send `/sdk-kb-read-test` directly to the test bot when prompted. The handler does not reply. Tests report counts or error codes and omit message and document bodies.

<a name="license"></a>

## ⚖️ License

This project is licensed under the [MIT License](LICENSE).

| Component | Copyright |
| --- | --- |
| Youdu Bot SDK for Go | © 2026 flc1125 |
| Protocol reference and embedded Youdu CA certificates from [`@youdu/openclaw-youdu`](https://www.npmjs.com/package/@youdu/openclaw-youdu) | © 2026 Xinda Jiuzhou Youdu |
