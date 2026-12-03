package youdubot

import "context"

// Handler handles messages received by [Client.Run].
//
// Messages from the same chat are passed to the handler in arrival order.
// Handlers must support concurrent calls for different chats. The client
// recovers and logs panics in callbacks.
type Handler interface {
	// HandleMessage handles an incoming message. The context is canceled when
	// the client shuts down.
	HandleMessage(ctx context.Context, m *Message)
}

// HandlerFunc adapts a function to the [Handler] interface.
type HandlerFunc func(ctx context.Context, m *Message)

// HandleMessage calls f(ctx, m).
func (f HandlerFunc) HandleMessage(ctx context.Context, m *Message) { f(ctx, m) }

// EventHandler is an optional extension of [Handler] for session events.
// Events and messages from the same chat share the same callback order.
type EventHandler interface {
	// HandleEvent handles an incoming session event. The context is canceled
	// when the client shuts down.
	HandleEvent(ctx context.Context, e *Event)
}
