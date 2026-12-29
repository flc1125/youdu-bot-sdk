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
// [Client.OnMessage] receives messages addressed to the bot: direct messages
// and group mentions. [Client.OnAmbient] receives the rest. Revocations and
// session changes go to [Client.OnRevoke] and [Client.OnSession]. Errors and
// panics from callbacks go to [Client.OnError], or to a logger without it.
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
// A nil error means that the server accepted the message. Any failure is a
// [*DeliveryError]. Check its Outcome before retrying, because a message with
// an [OutcomeUnknown] outcome may have been delivered. The client never
// resends a message by itself. See [WithSplit], [WithFallback] and [WithReceipts].
//
// # Read-only queries
//
// [Client.IM] reads the sessions and history visible to the bot. Check the
// requester's access before sharing them. [Incoming.KB] reads the knowledge
// base with the access of the message's sender. Listings are iterators that
// yield an error once and then stop. [Collect] reads one to the end. Queries
// use separate V5 authentication and work before startup.
package youdubot
