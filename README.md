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

- Handle direct messages and group mentions separately from other group messages
- Read quoted replies, merged chat records, mixed attachments and revocation notices
- Reply to messages and send text or media to direct and group chats
- Split long text into shorter messages
- Fall back to a new message in the original chat if the reply context expires
- Distinguish a rejected message from one that may have arrived
- Upload and download images, files, voice messages and videos
- Receive session events, such as the bot joining a group or a group being renamed
- Query V5 session history and read knowledge base documents and revisions over HTTPS
- Let the SDK manage WebSocket authentication, heartbeats, reconnects and acknowledgments (ACKs)
- Connect to private deployments by IP using the [embedded Youdu CAs](#tls)

<a name="installation"></a>

## 📦 Installation

The SDK requires Go 1.26 or later. The package name is `youdubot`. To use the latest tagged release, install it with the command below and follow the README for that tag.

```sh
go get github.com/flc1125/youdu-bot-sdk@latest
```

The examples below use the development API on `main`. To try them before upgrading your application, install this version in a separate module.

```sh
go get github.com/flc1125/youdu-bot-sdk@main
```

The callback API and the signature of `Send` have changed since [v0.2.0](https://github.com/flc1125/youdu-bot-sdk/blob/v0.2.0/README.md). See the [migration guide](MIGRATING.md) if you're upgrading from that release or an earlier snapshot of `main`.

<a name="quick-start"></a>

## 🚀 Quick start

Set `YOUDU_HOST`, `YOUDU_BOT_ID` and `YOUDU_BOT_SECRET` for a test bot. See the [Youdu help center](https://youdu.cn/doc) for how to get a Bot ID and Secret.

```sh
export YOUDU_HOST='youdu.example.com:7443'
export YOUDU_BOT_ID='your-bot-id'
read -rs YOUDU_BOT_SECRET && export YOUDU_BOT_SECRET
```

This bot replies to direct messages and group messages that mention it.

```go
package main

import (
	"context"
	"errors"
	"log/slog"
	"os"
	"os/signal"

	"github.com/flc1125/youdu-bot-sdk"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()

	bot, err := youdubot.New(
		os.Getenv("YOUDU_HOST"),
		os.Getenv("YOUDU_BOT_ID"),
		os.Getenv("YOUDU_BOT_SECRET"),
	)
	if err != nil {
		slog.Error("invalid config", "error", err)
		return
	}

	bot.OnMessage(func(ctx context.Context, in *youdubot.Incoming) error {
		return in.Reply(ctx, youdubot.Text("Got it: "+in.Text))
	})

	if err := bot.Run(ctx); err != nil && !errors.Is(err, context.Canceled) {
		slog.Error("bot stopped", "error", err)
	}
}
```

To run the [echo bot](examples/echo) from a checkout of this repository, use `go run ./examples/echo`.

| Example | What it does | Additional setup |
| --- | --- | --- |
| [Reply to a message](example_reply_test.go) | Reply with a deadline for each message. | None |
| [Send a notification](example_notify_test.go) | Authenticate, send one message and close the client. | Set `YOUDU_USER_ID` to the recipient's user ID. |
| [Receive session events](example_events_test.go) | Log session updates without handling messages. | None |
| [Read a document](example_knowledge_base_test.go) | Answer a direct `/handbook` message with a document title. | Grant the bot `kb:read` and set `YOUDU_DOC_ID`. |

To run one in your own module, copy its file to `main.go`, change the package to `main` and rename the `Example…` function to `main`. The examples connect to the configured server and can send real messages.

<a name="usage"></a>

## 📖 Usage

### Callbacks

Register handlers before starting the client. Each method accepts one function. Only the `OnError` handler has no return value.

| Method | Handler signature | Receives |
| --- | --- | --- |
| `OnMessage` | `func(context.Context, *youdubot.Incoming) error` | Direct messages and group messages that mention the bot |
| `OnAmbient` | `func(context.Context, *youdubot.Incoming) error` | Other messages, including those that mention everyone (`in.MentionedAll`) without mentioning the bot individually |
| `OnRevoke` | `func(context.Context, *youdubot.Revocation) error` | Message revocation notices |
| `OnSession` | `func(context.Context, *youdubot.SessionEvent) error` | Session changes, such as the bot joining a group or a group being renamed |
| `OnError` | `func(context.Context, error)` | Errors returned by the other handlers and panics wrapped in `*youdubot.PanicError` |

- A direct message reaches `OnMessage` only if the server identifies a direct chat whose ID matches the sender's user ID. For a direct-only command, check `in.Chat.Type == youdubot.ChatSingle` inside `OnMessage`.
- A group message that mentions the bot reaches `OnMessage` even if the group ID is missing. The SDK matches mentions against `Status().BotUserID`, the user ID supplied during authentication. If that ID is unavailable, group messages go to `OnAmbient`. Clients with an `OnMessage` handler log a warning once.
- Calling the same registration method twice, passing a nil function or registering after startup causes a panic. You can use the same function for both `OnMessage` and `OnAmbient`.
- The SDK skips events with no matching handler. Before authentication, it buffers group mentions separately when it needs the bot's user ID to choose a handler. If that buffer fills, additional mentions count toward `Status().Dropped`.
- Handlers for the same chat run one at a time in arrival order. Different chats can run concurrently.
- The SDK never retries a failed handler. Without `OnError`, it logs errors and panics using the logger configured with `WithLogger` or, by default, `slog.Default()`.

### Messages

`Incoming` embeds the received `Message` and adds `Reply` and `KB`. Both keep using the original chat and sender even if you edit the message fields. For long-term storage keep only `in.Message`. A decoded or constructed `Incoming` cannot reply.

| Field | Description |
| --- | --- |
| `ID`, `UID` | The message ID and optional unique ID. See [deduplication](#deduplication). |
| `Type` | Such as `MessageText` or `MessageImage`. Unrecognized types are preserved in lowercase. |
| `Chat`, `Sender`, `Time` | Where, who and when, as reported by the server. Missing values stay zero. |
| `Text` | The current message text, including native emoji codes. |
| `Media` | Attachments on the current message. |
| `Quote` | The original message in a quoted reply, or `nil`. |
| `Merged` | A forwarded conversation, or `nil`. |
| `Mentioned`, `MentionedAll`, `MentionedUserIDs` | Mentions in a group message. |
| `Raw` | The original callback body, which `encoding/json` ignores. In a forwarded conversation it may include revoked content. |

Check `Quote` and `Merged` directly, because the outer type can still be `text` or `raw`.

```go
if q := in.Quote; q != nil {
	fmt.Println("In reply to", q.Sender.Name, q.Text)
}
if record := in.Merged; record != nil {
	for _, item := range record.Items {
		if !item.Invalid && !item.Revoked {
			fmt.Println(item.Sender.Name, item.Text, item.Media)
		}
	}
}
```

Forwarded entries are decoded as UTF-8 or GB18030 JSON. An entry that cannot be decoded keeps its position with `Invalid` set. A record is limited to 10,000 entries and three levels. `Truncated` reports that something was omitted. An attachment listed in a forwarded entry may not be downloadable.

### Sending and replying

```go
err := bot.Send(ctx, youdubot.GroupChat(groupID), youdubot.Text("Sync complete"))
```

Use `SingleChat(userID)` for a direct chat or `GroupChat(chatID)` for a group. `Send` and `in.Reply` return nil once the server accepts all parts of the message. This does not guarantee that the recipient received or read it. Both calls wait during reconnects, so give each call a context deadline.

| Option | Use with | Effect |
| --- | --- | --- |
| `WithSplit(limit)` | `Send`, `Reply` | Sends long text in ordered parts of up to `limit` UTF-16 code units, or 4,000 if zero. It stops at the first failure. |
| `WithReceipts(&receipts)` | `Send`, `Reply` | Appends the request and message IDs of each accepted message. |
| `WithFallback()` | `Reply` | Tries once to send a new message to the original chat if the server rejects the reply with `CodeContextMissing` (`1202`). |

```go
err := in.Reply(ctx, youdubot.Text(report), youdubot.WithSplit(0), youdubot.WithFallback())
```

Text stays in one message unless you enable `WithSplit`. Use `SplitText` to preview the parts. When a reply spans multiple messages, the SDK sends the first part as a reply and the rest as new messages in the original chat. `WithFallback` applies only to the first part.

Fallback and multi-part replies require a valid group ID or a direct chat ID that matches the sender's user ID. Without that information, the SDK skips fallback and rejects multi-part replies before sending any part. A single-part reply can still use the callback's request ID.

### Delivery errors

Every failed `Send` or `Reply` returns a `*DeliveryError`. Check `Outcome` before deciding whether to retry.

| `Outcome` | Meaning | What to do |
| --- | --- | --- |
| `OutcomeNotAttempted` | The SDK never attempted a write. | Address the cause before retrying. |
| `OutcomeRejected` | The server rejected the request. | Inspect the rejection with `errors.AsType[*youdubot.ProtocolError](err)` before retrying. |
| `OutcomeUnknown` | The SDK attempted a write but could not confirm the outcome. | **Check delivery before retrying.** A retry can create a duplicate. |

```go
err := bot.Send(ctx, to, youdubot.Text(report), youdubot.WithSplit(0))
if failure, ok := errors.AsType[*youdubot.DeliveryError](err); ok {
	slog.WarnContext(ctx, "delivery failed",
		"outcome", failure.Outcome, "part", failure.Part, "request_id", failure.RequestID, "error", err)
}
```

`Part` identifies the failed part, starting at 1. The server accepted all earlier parts and the SDK skipped the rest. If you confirm that retrying is safe, resume at `Part`. The SDK never retries a send or reply with an unknown outcome.

`ProtocolError.Error()` and JSON encoding omit `ProtocolError.Message` because it may contain private server diagnostics. Other errors can include application data, such as the panic value in `PanicError`.

### Media

```go
media, err := bot.Upload(ctx, youdubot.MediaImage, "chart.png", file)
if err != nil {
	return err
}
return bot.Send(ctx, youdubot.SingleChat(userID), media)
```

The SDK streams files of known length. For other files, it buffers up to the limit set by `WithUploadBufferLimit`.

To download the first attachment in a message handler, check that the message has one.

```go
if len(in.Media) == 0 {
	return nil
}
file, err := bot.Download(ctx, in.Media[0])
if err != nil {
	return err
}
defer file.Close()
fmt.Println(file.ContentType, file.Size) // Size is -1 if unknown.
return nil
```

### Starting and stopping

| Method | Behavior |
| --- | --- |
| `Run(ctx)` | Blocks until the client stops. |
| `Start(ctx)` | Returns after the first authentication and keeps running in the background. |
| `Wait()` | Blocks until the client has stopped, then returns the reason. |
| `Close()` | Stops the client and waits for active callbacks. Returns nil after a requested stop. |

The context passed to `Start` or `Run` controls the client's lifetime. To stop the client from a handler, cancel that context. Calling `Close` or `Wait` inside a handler would make it wait for itself. A client can start only once.

The client retries temporary connection failures until the context ends. Rejected credentials (`CodeAuthFailed`) stop the client. Set `WithStartupTimeout` to limit how long the first authentication can take, including retries.

For a one-off notification, start the client and close it after sending.

```go
if err := bot.Start(ctx); err != nil {
	return err
}
defer bot.Close()
return bot.Send(ctx, to, youdubot.Text("Task complete"))
```

`Status()` reports the connection state, the last connection error, the number of dropped callbacks and the user IDs of the bot and its owner. `WaitReady(ctx)` waits for an authenticated connection, even when called before startup.

Before startup or after shutdown, sends and media transfers fail immediately. Use `errors.Is(err, youdubot.ErrNotStarted)` or `errors.Is(err, youdubot.ErrClosed)` to check for these conditions, including when `Send` wraps the cause in a `*DeliveryError`.

### Session history

`bot.IM()` reads the sessions and messages visible to the bot. It needs the `im:read` permission and works without starting the client. Results can include conversations visible to the bot's owner, so **check the requester's access yourself** before sharing them.

```go
for session, err := range bot.IM().AllSessions(ctx) {
	if err != nil {
		return err
	}
	fmt.Println(session.ID, session.Title)
}
```

`AllSessions` and `AllMessages` fetch pages as needed with no cap on the total number of pages or records. For a single page and its cursor, use `Sessions` (up to 100 sessions) or `Messages` (up to 200 messages). Both default to 50 items per page. `im.Message.Content` preserves the server's string, which may be Base64-encoded or empty.

### Knowledge base

`in.KB()` reads documents using the sender's permissions. The bot needs `kb:read`. Other group members may lack access to the document, so check for a direct chat inside `OnMessage` before reading or replying, as in the [handbook example](example_knowledge_base_test.go).

```go
bot.OnMessage(func(ctx context.Context, in *youdubot.Incoming) error {
	if in.Chat.Type != youdubot.ChatSingle || in.Text != "/handbook" {
		return nil
	}
	doc, err := in.KB().ReadDocument(ctx, docID)
	if err != nil {
		return err
	}
	return in.Reply(ctx, youdubot.Text(doc.Markdown), youdubot.WithSplit(0))
})
```

| Method | Result |
| --- | --- |
| `Wikis`, `Documents`, `Versions` | Iterators over the listing |
| `ReadDocument`, `ReadVersion` | One document or revision as Markdown |
| `ReadDocuments` | Up to 200 documents. Check both the returned error and each item's `Err`. |

Outside a callback, use `bot.KB(kb.AsUser(userID))` with a user ID you have verified. The ID must be a positive decimal integer that fits in a `uint64`. With an invalid ID, every read fails with `kb.ErrInvalidScope`. Reads never fall back to the bot's own permissions.

Listing iterators have no cap on the total number of records. An iterator yields an error once and then stops, so check for errors before concluding that a document is missing. Use `youdubot.Collect` to read the entire listing into memory.

```go
docs, err := youdubot.Collect(in.KB().Documents(ctx, wikiID))
```

### Query errors

For IM and knowledge base queries, use `errors.AsType[*youdubot.QueryError](err)` to inspect HTTP errors and V5 business errors, including those from token requests. Check `HTTPStatus` and `Code` for details. Validation failures, network errors and invalid responses can return other error types.

The SDK limits each V5 response body to 32 MiB. A larger response triggers `ErrInvalidQueryResponse`. If the server reports `CodeAccessTokenInvalid`, the SDK refreshes the token and retries the query once. It does not retry other failures, including `CodeRateLimited`.

The V5 requests follow [Youdu CLI](https://www.npmjs.com/package/@youdu/cli) 2026.12.25 and the [DSH plugin](https://www.npmjs.com/package/@youdu/dsh-youdu-plugin) 2026.12.25. They have been tested only against a local server. Before exposing results to users, verify both an allowed and a denied user on your deployment.

<a name="configuration"></a>

## ⚙️ Configuration

`New` takes the server address, Bot ID and Secret. For a bare host name or IP address, the SDK defaults to HTTPS on port `7443`. Use the following options to configure the client.

| Option | Default | Description |
| --- | --- | --- |
| `WithTLSConfig` | System CAs and Youdu CAs | See [TLS](#tls) below. |
| `WithDevice` | Detected automatically | Device information shown in Youdu as the machine the bot runs on. |
| `WithLogger` | None | Sets a `*slog.Logger` for diagnostics. By default, only unhandled callback errors, panics and the warning about a missing bot user ID go to `slog.Default()`. Logging is synchronous, so a slow logger delays callbacks and ACKs. |
| `WithStartupTimeout` | 0 (disabled) | Total time for the first authentication, including retries. |
| `WithHeartbeat` | 30s, 15s | Interval between heartbeats, and how long to wait for a response before reconnecting. |
| `WithAckTimeout` | 5s | Time allowed to write each message and receive its ACK. |
| `WithMaxConcurrency` | 16 | Maximum number of callbacks running at once. |
| `WithQueueSize` | 256 | Maximum number of unfinished callbacks. More are dropped and counted in `Status().Dropped`. |
| `WithMaxFrameSize` | 16 MiB | Maximum size of one incoming WebSocket message, including all fragments. A larger message closes the connection. |
| `WithUploadBufferLimit` | 8 MiB (0 disables the limit) | Maximum size of an upload whose length is unknown. |

`New` rejects invalid values and nil options.

<a name="deduplication"></a>

## 📬 Deduplication and reply ordering

The server can deliver the same message more than once. The SDK leaves deduplication to your application. Within each bot and chat, use `Message.UID` as the key. If it is empty or `"0"`, try `Message.ID`. If neither is usable, process the message without recording a key. See the [batch example](metadata_test.go).

Replies to one callback share a request ID and are sent one at a time. After a timeout, the client can reuse the ID on the same connection if the late ACK arrives first. If the ACK is still missing when another reply needs that ID, the client reconnects before sending it.

The client also reconnects if more than 1,024 replies on one connection are waiting for late ACKs. Other sends and replies still waiting for an ACK on that connection can fail with `OutcomeUnknown`.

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

The examples compile with the test suite. Run `go test -race -run '^TestExample' .` to exercise them offline.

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
