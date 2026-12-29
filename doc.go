// Package youdubot connects Go programs to Youdu digital employees (bots).
//
// A [Client] maintains an authenticated WebSocket connection for messages and
// session events. It also sends messages and transfers media.
//
// # Handling callbacks
//
// Create a client with [New], register callbacks, then call [Client.Run].
//
//	bot.OnMessage(func(ctx context.Context, in *youdubot.Incoming) error {
//		return in.Reply(ctx, youdubot.Text("Got it"))
//	})
//	err := bot.Run(ctx)
//
// [Client.OnMessage] receives direct messages and group messages that mention
// the bot. [Client.OnAmbient] receives other messages. Revocations go to
// [Client.OnRevoke] and session changes go to [Client.OnSession].
// [Client.OnError] handles errors and panics from these callbacks. If you
// omit the error handler, the client logs them.
//
// # Starting and stopping
//
// Run blocks until shutdown. [Client.Start] returns after the first
// authentication and leaves the client running until [Client.Close]. Either
// way, the context controls the entire lifetime. Cancel it to stop the client
// from a callback. [WithStartupTimeout] limits the first authentication.
//
// # Sending messages and media
//
// Use [SingleChat] or [GroupChat] as the destination for [Client.Send]. To
// send a file, pass the [Media] returned by [Client.Upload].
//
//	err := bot.Send(ctx, youdubot.GroupChat(groupID), youdubot.Text("Sync complete"))
//
// [Client.Send] and [Incoming.Reply] return nil once the server accepts all
// parts of the message. On failure, check [DeliveryError.Outcome] before
// retrying. If it is [OutcomeUnknown], verify delivery first to avoid
// duplicates. See [WithSplit], [WithFallback] and [WithReceipts].
//
// # Read-only queries
//
// [Client.IM] reads the sessions and history visible to the bot. Check the
// requester's access before sharing them. [Incoming.KB] reads the knowledge
// base using the sender's permissions. Listings are iterators that
// yield an error once and then stop. [Collect] reads one to the end. Queries
// use separate V5 authentication and work before startup.
package youdubot
