// Package youdubot connects Go programs to Youdu digital employees (bots).
//
// A [Client] maintains an authenticated WebSocket connection for messages and
// session events. It also sends messages and transfers media.
//
// # Connecting and handling callbacks
//
// Create a client with [New] and start it with [Client.Run]. A [Handler]
// receives messages. A handler that also implements [EventHandler] receives
// session events. Use [Client.WaitReady] to wait for authentication and
// [Client.Status] to inspect the current connection state.
//
//	client, err := youdubot.New("https://youdu.example.com:7443", botID, secret,
//		youdubot.WithLogger(slog.Default()),
//	)
//	if err != nil {
//		return err
//	}
//	return client.Run(ctx, youdubot.HandlerFunc(func(ctx context.Context, m *youdubot.Message) {
//		if m.Type == youdubot.MessageRevoke || (m.Chat.Type != youdubot.ChatSingle && !m.Mentioned) {
//			return
//		}
//		if err := client.Reply(ctx, m, youdubot.Text("Got it")); err != nil {
//			slog.WarnContext(ctx, "reply failed", "error", err)
//		}
//	}))
//
// # Sending messages and media
//
// Use [SingleChat] or [GroupChat] to specify the destination for [Client.Send].
//
//	err := client.Send(ctx, youdubot.GroupChat(groupID), youdubot.Text("Sync complete"))
//
// Use [Client.SendWithResult] or [Client.ReplyWithResult] to inspect the
// server acknowledgment. [Client.ReplyWithFallback] allows one direct send
// after an explicit [CodeContextMissing] rejection. An [ErrDeliveryUnknown]
// outcome may indicate that the message was already delivered.
//
// For long text, [Client.SendTextParts] and [Client.ReplyTextParts] use
// [SplitText] and stop on the first unsuccessful part.
//
// To send a local file, call [Client.Upload] and pass the returned [Media] to
// [Client.Send] or [Client.Reply]. Use [Client.Download] to read an attachment
// from an incoming message.
//
//	media, err := client.Upload(ctx, youdubot.MediaImage, "chart.png", file)
//	if err != nil {
//		return err
//	}
//	err = client.Send(ctx, youdubot.SingleChat(userID), media)
//
// # Read-only queries
//
// [Client.ListSessions] and [Client.ListMessages] read V5 data visible to the
// bot. Check the requester's access before sharing it. [Client.SessionPages]
// and [Client.MessagePages] follow the server's pagination tokens.
//
// [Client.KnowledgeBase] binds document and revision reads to the original
// callback sender. Keep the reader within that sender's request. Queries use
// separate V5 authentication and never require the Youdu CLI at runtime.
package youdubot
