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

- Receive direct messages and group mentions over a long-lived WebSocket connection, with other group messages kept separate
- Read quoted replies, merged chat records, mixed attachments and revocation notices
- Reply to messages, and send text and media to single or group chats
- Tell rejected messages from ones that may have arrived, fall back to a direct send for expired replies, and split long text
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

This bot answers direct messages and group messages that mention it:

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

| More examples | What it does | Additional setup |
| --- | --- | --- |
| [Reply to a message](example_reply_test.go) | Reply with a deadline for each message. | None |
| [Send a notification](example_notify_test.go) | Authenticate, send one message and close the client. | Set `YOUDU_USER_ID` to the recipient's user ID. |
| [Receive session events](example_events_test.go) | Log session updates without handling messages. | None |
| [Read a document](example_knowledge_base_test.go) | Answer a direct `/handbook` message with a document title. | Grant the bot `kb:read` and set `YOUDU_DOC_ID`. |

To run one in your own module, copy its file to `main.go`, change the package to `main` and rename the `Example…` function to `main`. The examples connect to the configured server and can send real messages.

<a name="usage"></a>

## 📖 Usage

### Callbacks

Register callbacks before starting the client. Each takes one function that returns an error.

| Method | Receives |
| --- | --- |
| `OnMessage` | Messages addressed to the bot: direct messages, and group messages that mention it |
| `OnAmbient` | All other messages, including those that only mention everyone (`in.MentionedAll`) |
| `OnRevoke` | Notices that a message was revoked |
| `OnSession` | Session changes, such as the bot joining a group or a group being renamed |
| `OnError` | Errors returned by the callbacks above, and their panics as a `*PanicError` |

- Callbacks without a function are ignored and take no queue space. Before authentication, group mentions that need the bot's user ID to select a handler are buffered separately. If that buffer fills, further candidates count toward `Status().Dropped`.
- Callbacks of all kinds from one chat run one at a time in arrival order. Different chats can run concurrently.
- Registering a nil function, the same callback twice, or a callback after startup panics.
- Without `OnError`, errors and panics go to the `WithLogger` logger, or to `slog.Default()` if there is none. A failed callback is never retried.
- A message counts as direct only if the server names a single chat whose ID matches the sender. Anything ambiguous goes to `OnAmbient`.
- Group mentions are matched against the bot's user ID, which the server supplies during authentication. If it is missing, the client logs one warning and group mentions go to `OnAmbient`.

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

Use `SingleChat(userID)` or `GroupChat(chatID)` for the destination. `Send` and `in.Reply` return nil once the server accepts the message. While the client reconnects they wait, so give each call a context deadline.

| Option | Use with | Effect |
| --- | --- | --- |
| `WithSplit(limit)` | `Send`, `Reply` | Sends long text in ordered parts of up to `limit` UTF-16 code units, or 4,000 if zero. It stops at the first failure. |
| `WithReceipts(&receipts)` | `Send`, `Reply` | Appends the request and message IDs of each accepted message. |
| `WithFallback()` | `Reply` | If the server no longer has the reply context (`1202`), sends the message directly to the original chat, once. |

```go
err := in.Reply(ctx, youdubot.Text(report), youdubot.WithSplit(0), youdubot.WithFallback())
```

With `WithSplit`, a reply sends its first part as the reply and the rest directly to the chat. That and `WithFallback` need a chat that the server identified unambiguously. Text is not split unless you ask. `SplitText` returns the same parts without sending them.

### Delivery errors

Every failed `Send` or `Reply` returns a `*DeliveryError`. Check `Outcome` before retrying:

| `Outcome` | Meaning | Resending the failed part |
| --- | --- | --- |
| `OutcomeNotAttempted` | Nothing was written. | Safe |
| `OutcomeRejected` | The server refused it. `Err` is a `*ProtocolError` with the code. | Safe |
| `OutcomeUnknown` | It was written but not acknowledged. | **May duplicate it** |

```go
err := bot.Send(ctx, to, youdubot.Text(report), youdubot.WithSplit(0))
if failure, ok := errors.AsType[*youdubot.DeliveryError](err); ok {
	slog.WarnContext(ctx, "delivery failed",
		"outcome", failure.Outcome, "part", failure.Part, "request_id", failure.RequestID, "error", err)
}
```

`Part` is the one-based part that failed. Earlier parts were delivered and later ones were not sent, so resend from that part rather than the whole text. The SDK never resends a message on its own. Accepted does not mean read.

### Media

```go
media, err := bot.Upload(ctx, youdubot.MediaImage, "chart.png", file)
if err != nil {
	return err
}
return bot.Send(ctx, youdubot.SingleChat(userID), media)
```

Files with a known length are streamed. Others are buffered up to the `WithUploadBufferLimit` limit.

```go
file, err := bot.Download(ctx, in.Media[0])
if err != nil {
	return err
}
defer file.Close()
fmt.Println(file.ContentType, file.Size) // Size is -1 if unknown.
```

### Starting and stopping

| Method | Behavior |
| --- | --- |
| `Run(ctx)` | Blocks until the client stops. |
| `Start(ctx)` | Returns after the first authentication and keeps running in the background. |
| `Wait()` | Blocks until the client has stopped, then returns the reason. |
| `Close()` | Stops the client and waits for active callbacks. Returns nil after a requested stop. |

The context controls the entire lifetime, and canceling it stops the client. Use that inside a callback, where `Close` and `Wait` would wait for the callback itself. A client can start only once.

Temporary connection errors are retried. Rejected credentials (`CodeAuthFailed`) stop the client. By default the first authentication is retried indefinitely. Set `WithStartupTimeout` to limit it.

For a one-off notification:

```go
if err := bot.Start(ctx); err != nil {
	return err
}
defer bot.Close()
return bot.Send(ctx, to, youdubot.Text("Task complete"))
```

`Status()` returns the connection state, the last error, the number of dropped callbacks, and the user IDs of the bot and its owner. `WaitReady(ctx)` waits for a connection. Before startup, sends and transfers return `ErrNotStarted` immediately. After the client stops they return `ErrClosed`.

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

`AllSessions` and `AllMessages` request pages as needed, with no limit on the total. `Sessions` and `Messages` return a single page with its cursor. `im.Message.Content` is the server's string, which may be Base64 or empty.

### Knowledge base

`in.KB()` reads with the access of the message's sender. It needs the `kb:read` permission. Other group members may lack access to the document. Like the [handbook example](example_knowledge_base_test.go), check for a direct chat inside `OnMessage` before reading or replying.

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

Outside a callback, use `bot.KB(kb.AsUser(userID))` with a user ID that you have verified. A missing or nonnumeric ID gives `kb.ErrInvalidScope`. Reads never fall back to the bot's own access.

Listings have no total limit. An iterator yields an error once and then stops, so check it before concluding that something is missing. `youdubot.Collect` reads a listing to the end:

```go
docs, err := youdubot.Collect(in.KB().Documents(ctx, wikiID))
```

Failed queries return a `*QueryError` with the HTTP status and a code such as `CodeAccessDenied` or `CodeRateLimited`. The SDK refreshes an expired access token once and does not retry other failures, including rate limits.

The V5 requests follow [Youdu CLI](https://www.npmjs.com/package/@youdu/cli) 2026.12.25 and the [DSH plugin](https://www.npmjs.com/package/@youdu/dsh-youdu-plugin) 2026.12.25. They have been tested only against a local server. Before exposing results to users, verify both an allowed and a denied user on your deployment.

<a name="configuration"></a>

## ⚙️ Configuration

`New` takes the server address, Bot ID and Secret. The address may be a bare host name or IP; `https://` and port `7443` are assumed. Everything else is set with options:

| Option | Default | Description |
| --- | --- | --- |
| `WithTLSConfig` | System CAs and Youdu CAs | See [TLS](#tls) below. |
| `WithDevice` | Detected automatically | Device information shown in Youdu as the machine the bot runs on. |
| `WithLogger` | None | A `*slog.Logger` for connection diagnostics and problems. Without it, only callback errors, callback panics and the missing bot ID warning are logged, to `slog.Default()`. It is called synchronously, so a slow handler delays callbacks and ACKs. |
| `WithStartupTimeout` | 0 (disabled) | Total time for the first authentication, including retries. |
| `WithHeartbeat` | 30s, 15s | Interval between heartbeats, and how long to wait for a response before reconnecting. |
| `WithAckTimeout` | 5s | Time limit for each message, from the write until the ACK arrives. |
| `WithMaxConcurrency` | 16 | Maximum number of callbacks running at once. |
| `WithQueueSize` | 256 | Maximum number of unfinished callbacks. More are dropped and counted in `Status().Dropped`. |
| `WithMaxFrameSize` | 16 MiB | Maximum size of one WebSocket frame from the server. A larger frame ends the connection. |
| `WithUploadBufferLimit` | 8 MiB (0 disables the limit) | Maximum size of an upload whose length is unknown. |

`New` rejects invalid values and nil options.

<a name="deduplication"></a>

## 📬 Deduplication and reply ordering

The server can deliver a callback more than once, and the SDK passes each one on. Deduplicate by `Message.UID`, or `Message.ID` if that is empty. Skip empty and `"0"` keys, and scope them to the bot and chat. See the [batch example](metadata_test.go).

Replies to one callback share a request ID, so they are sent one at a time. If a reply times out with its ACK still pending, the client reconnects before reusing the ID. It also reconnects if more than 1,024 replies on one connection are waiting for late ACKs. Other messages in flight then fail with `OutcomeUnknown`.

Error strings omit the server's own diagnostics, which may contain private data. They remain available in `ProtocolError.Message`.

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
