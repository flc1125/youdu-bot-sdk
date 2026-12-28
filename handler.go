package youdubot

import "context"

// Handlers selects the callbacks delivered by [Client.Run]. Each function is
// optional. Use Handlers{} for a client that only sends messages.
//
// Messages and events from the same chat run in arrival order. Different
// chats can run concurrently. The client recovers and logs callback panics
// and cancels the callback context during shutdown.
type Handlers struct {
	// Message receives a message bound to the client that received it.
	Message func(context.Context, *Incoming)
	// Event receives session changes.
	Event func(context.Context, *Event)
}
