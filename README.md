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
- Reply to messages, and send text and media to single or group chats
- Upload and download images, files, voice messages and videos
- Receive session events, such as the bot joining a group or a group being renamed
- Authentication, heartbeats, reconnects and delivery ACKs are handled for you
- Embedded Youdu private CAs, so private deployments reached by IP work out of the box

<a name="installation"></a>

## 📦 Installation

```sh
go get github.com/flc1125/youdu-bot-sdk
```

Requires Go 1.26 or later. The package name is `youdubot`.

<a name="quick-start"></a>

## 🚀 Quick start

```go
package main

import (
	"context"
	"log/slog"
	"os"
	"os/signal"

	"github.com/flc1125/youdu-bot-sdk"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()

	client, err := youdubot.New(
		"https://youdu.example.com:7443",
		os.Getenv("YOUDU_BOT_ID"),
		os.Getenv("YOUDU_BOT_SECRET"),
		youdubot.WithLogger(slog.Default()),
	)
	if err != nil {
		slog.Error("invalid config", "error", err)
		os.Exit(1)
	}

	err = client.Run(ctx, youdubot.HandlerFunc(func(ctx context.Context, m *youdubot.Message) {
		if m.Chat.Type == youdubot.ChatGroup && !m.Mentioned {
			return // in groups, only respond when the bot is @-mentioned
		}
		if err := client.Reply(ctx, m, youdubot.Text("Got it")); err != nil {
			slog.WarnContext(ctx, "reply failed", "error", err)
		}
	}))
	slog.Info("bot stopped", "error", err)
}
```

See the [Youdu help center](https://youdu.cn/doc) for how to get a Bot ID and Secret. [`examples/echo`](examples/echo) is a complete echo bot:

```sh
export YOUDU_HOST='youdu.example.com:7443'
export YOUDU_BOT_ID='your-bot-id'
read -rs YOUDU_BOT_SECRET && export YOUDU_BOT_SECRET
go run ./examples/echo
```

<a name="usage"></a>

## 📖 Usage

### Handling messages

`Run` keeps the connection alive and passes each received message to the `Handler`. Messages from the same chat are handled one at a time in arrival order, while different chats are handled concurrently. A slow task in one chat only delays later messages in that chat, not in other chats.

The main fields of `Message`:

| Field | Description |
| --- | --- |
| `Type` | Message type, such as `MessageText`, `MessageImage` or `MessageFile`. Unknown types are kept as is. |
| `Chat` | The chat the message belongs to. It can be used directly as the target of a reply or send. |
| `Sender` | The sender's user ID, account and name. |
| `Text` | Text content. |
| `Media` | Attachments, which can be downloaded with `client.Download`. |
| `Mentioned` | Whether a group message mentions the bot with a native `@`. |
| `Raw` | The original callback JSON, for structures the SDK does not model yet, such as quotes and merged forwards. |

`Run` returns when `ctx` is canceled or the server rejects the credentials, after waiting for all handlers to return. Each `Client` can run only once.

### Sending messages

```go
err := client.Send(ctx, youdubot.GroupChat(groupID), youdubot.Text("Sync complete"))
```

Use `SingleChat(userID)` for a single chat and `GroupChat(chatID)` for a group chat. The chat type must be explicit; otherwise the server treats a group ID as a user ID.

While no connection is ready, `Send`, `Reply`, `Upload` and `Download` wait for the connection to recover until `ctx` is done.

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
err = client.Send(ctx, youdubot.SingleChat(userID), media)
```

The `Media` returned by `Upload` can be passed directly to `Send` or `Reply`. To download a received attachment:

```go
body, err := client.Download(ctx, m.Media[0])
if err != nil {
	return err
}
defer body.Close()
```

### Session events

If the handler also implements `EventHandler`, it receives session events too, ordered together with the messages of the same chat:

```go
type bot struct{ client *youdubot.Client }

func (b *bot) HandleMessage(ctx context.Context, m *youdubot.Message) { /* ... */ }

func (b *bot) HandleEvent(ctx context.Context, e *youdubot.Event) {
	if e.Type == youdubot.EventSessionUpdate {
		slog.InfoContext(ctx, "group renamed", "chat_id", e.Chat.ID, "title", e.Title)
	}
}
```

### Connection state

`WaitReady` waits for the first authentication to complete. Call it at startup to catch address, credential or certificate problems early. `Status` returns a snapshot of the current state: whether the client is ready, the bot's user ID, the most recent connection error, and the number of messages dropped because of backlog.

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
| `WithLogger` | Discard | A `*slog.Logger` that records connections, reconnects, drops and similar events. |
| `WithHeartbeat` | 30s, 15s | Interval between heartbeats, and how long to wait for a response before reconnecting. |
| `WithAckTimeout` | 5s | Time limit for each send, from the write until the ACK arrives. |
| `WithMaxConcurrency` | 16 | Maximum number of handlers running at once. |
| `WithQueueSize` | 256 | Maximum number of received messages not yet handled. New messages beyond the limit are dropped. |

Durations and limits must be positive; `New` returns an error otherwise.

<a name="delivery-semantics-and-errors"></a>

## 📬 Delivery semantics and errors

`Send` and `Reply` return `nil` only after the server acknowledges the message.

- **Multiple replies to one message** are sent one at a time in call order, and can be made from multiple goroutines. If a reply's ACK is still outstanding when the next reply starts, the SDK reconnects before sending it.
- **Reconnects**: messages received before a reconnect can still be replied to afterwards.
- **Backlog and drops**: when the backlog exceeds the queue size set by `WithQueueSize`, new messages are dropped and counted in `Status().Dropped`. Backlog never delays heartbeats or ACKs.
- **Deduplication**: inbound delivery is best effort; deduplicate by `Message.ID` if needed.

| Error | Meaning and handling |
| --- | --- |
| `ErrDeliveryUnknown` | The request may have been sent but no ACK arrived, so the message may have been delivered. Consider the impact of a duplicate before resending. |
| `*ProtocolError` | The server rejected the request; `Code` and `Message` give the reason. `CodeAuthFailed` means the credentials are wrong. |
| `ErrClosed` | `Run` has returned. The error also wraps the reason it exited. |
| `ErrNotReplyable` | The message was not delivered by the SDK and cannot be replied to. |
| `ErrAlreadyStarted` | `Run` was called more than once on the same `Client`. |

Use `errors.Is` to check the `Err…` sentinels and `errors.AsType[*youdubot.ProtocolError](err)` to inspect server errors.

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

Tests run against a local fake Youdu server and need no real environment. To verify authentication against a real server, set the three environment variables above and run:

```sh
go test -tags=integration -run '^TestLiveAuthentication$' -count=1 -v .
```

<a name="license"></a>

## ⚖️ License

This project is licensed under the [MIT License](LICENSE).

| Component | Copyright |
| --- | --- |
| Youdu Bot SDK for Go | © 2026 flc1125 |
| Protocol reference and embedded Youdu CA certificates from [`@youdu/openclaw-youdu`](https://www.npmjs.com/package/@youdu/openclaw-youdu) | © 2026 Xinda Jiuzhou Youdu |
