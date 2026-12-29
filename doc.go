// Package youdubot connects Go programs to Youdu digital employees (bots).
//
// A [Client] maintains an authenticated WebSocket connection for messages and
// session events. It also sends messages and transfers media.
//
// # Connecting and handling callbacks
//
// Create a client with [New] and register callbacks through [Handlers].
// [Client.Run] blocks until shutdown. See the [Incoming.Reply] example for
// a bot that handles direct messages and group mentions, or the [Handlers]
// example to receive session events alone.
// Use [Incoming.DirectPeer] to check that a direct-only command came from
// a single chat explicitly identifying its sender.
//
// For a one-off notification, see the [Client.Start] example. Start waits
// for authentication and returns a handle. [Run.Stop] requests shutdown
// without waiting. Outside callbacks, [Run.Close] stops the client and
// waits for cleanup. [Run.Wait] reports the exit error.
//
// The context passed to either entry point controls the entire lifetime.
// [WithStartupTimeout] limits the first authentication and its retries.
// [Client.Status] reports the current connection state.
// Before startup, sends and media operations return [ErrNotStarted].
// [Client.WaitReady] can wait for another goroutine to start the client.
//
// # Sending messages and media
//
// Use [SingleChat] or [GroupChat] to specify the destination for [Client.Send].
//
//	_, err := client.Send(ctx, youdubot.GroupChat(groupID), youdubot.Text("Sync complete"))
//
// Use [Incoming.CanReply] to check for local reply context before doing work.
// A direct follow-up to a single chat also requires [Incoming.DirectPeer].
//
// Both [Client.Send] and [Incoming.Reply] return a [DeliveryResult] and an
// error. Check [DeliveryResult.Outcome] before inspecting the error. An
// [Unknown] request may have been delivered even if another request caused
// a session error. Pass [WithFallback] to a reply to allow one direct send
// after an explicit [CodeContextMissing] rejection.
// The client reconnects if it cannot safely match late reply ACKs to
// their requests. It never automatically resends an unconfirmed write.
//
// For long text, [Client.SendTextParts] and [Incoming.ReplyTextParts] use
// [SplitText] and stop on the first unsuccessful part. Inspect
// [TextPartsResult.FailedDelivery] for that part's request and ACK.
//
// To send a local file, call [Client.Upload] and pass the returned [Media] to
// [Client.Send] or [Incoming.Reply]. Use [Client.Download] to read an attachment
// from an incoming message. Uploads of unknown length are limited to 8 MiB
// by default. Use [WithUploadBufferLimit] to change the per-file limit.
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
// and [Client.MessagePages] follow the server's pagination tokens across
// empty pages. A null record stops iteration with [ErrInvalidQueryResponse].
//
// [Incoming.KnowledgeBase] binds document and revision reads to the original
// callback sender. Its example reads a document in response to a direct
// message. Keep the reader within that sender's request. Use
// [KnowledgeBase.DocumentPages] to stop a search early, or
// [KnowledgeBase.ListDocuments] for a complete listing. Queries use separate
// V5 authentication and never require the Youdu CLI at runtime. When using
// [KnowledgeBase.ReadDocuments], check both the batch error and each item's
// error. A failed token refresh stops the batch and preserves completed items.
package youdubot
