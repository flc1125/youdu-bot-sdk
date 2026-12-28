// Package youdubot connects Go programs to Youdu digital employees (bots).
//
// A [Client] maintains an authenticated WebSocket connection for messages and
// session events. It also sends messages and transfers media.
//
// # Connecting and handling callbacks
//
// Create a client with [New]. Use [Client.Run] to block until shutdown or
// [Client.Start] to return after authentication. Register message and event
// callbacks independently through [Handlers]. [WithStartupTimeout] limits
// the first authentication and its retries. [Client.Status] reports the
// current connection state.
//
//	client, err := youdubot.New("https://youdu.example.com:7443", botID, secret,
//		youdubot.WithLogger(slog.Default()),
//		youdubot.WithStartupTimeout(45*time.Second),
//	)
//	if err != nil {
//		return err
//	}
//	onMessage := func(ctx context.Context, in *youdubot.Incoming) {
//		m := in.Message
//		if m.Type == youdubot.MessageRevoke || (m.Chat.Type != youdubot.ChatSingle && !m.Mentioned) {
//			return
//		}
//		if _, err := in.Reply(ctx, youdubot.Text("Got it")); err != nil {
//			slog.WarnContext(ctx, "reply failed", "error", err)
//		}
//	}
//	return client.Run(ctx, youdubot.Handlers{Message: onMessage})
//
// For a send-only client, use an empty [Handlers] value. The context passed
// to [Client.Start] controls the entire lifetime. [Run.Close] stops the
// connection and waits for shutdown. [Run.Wait] reports the exit error.
//
//	run, err := client.Start(ctx, youdubot.Handlers{})
//	if err != nil {
//		return err
//	}
//	defer run.Close()
//	sendCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
//	defer cancel()
//	_, err = client.Send(sendCtx, youdubot.SingleChat(userID), youdubot.Text("Done"))
//	return err
//
// # Sending messages and media
//
// Use [SingleChat] or [GroupChat] to specify the destination for [Client.Send].
//
//	_, err := client.Send(ctx, youdubot.GroupChat(groupID), youdubot.Text("Sync complete"))
//
// Both [Client.Send] and [Incoming.Reply] return a [DeliveryResult] and an
// error. Pass [WithFallback] to a reply to allow one direct send after an
// explicit [CodeContextMissing] rejection. An [ErrDeliveryUnknown] outcome
// means the message may have been delivered.
//
// For long text, [Client.SendTextParts] and [Incoming.ReplyTextParts] use
// [SplitText] and stop on the first unsuccessful part. Inspect
// [TextPartsResult.FailedDelivery] for that part's request and ACK.
//
// To send a local file, call [Client.Upload] and pass the returned [Media] to
// [Client.Send] or [Incoming.Reply]. Use [Client.Download] to read an attachment
// from an incoming message.
//
//	media, err := client.Upload(ctx, youdubot.MediaImage, "chart.png", file)
//	if err != nil {
//		return err
//	}
//	_, err = client.Send(ctx, youdubot.SingleChat(userID), media)
//
// # Read-only queries
//
// [Client.ListSessions] and [Client.ListMessages] read V5 data visible to the
// bot. Check the requester's access before sharing it. [Client.SessionPages]
// and [Client.MessagePages] follow the server's pagination tokens.
//
// [Incoming.KnowledgeBase] binds document and revision reads to the original
// callback sender. Keep the reader within that sender's request. Queries use
// separate V5 authentication and never require the Youdu CLI at runtime.
package youdubot
