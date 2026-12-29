package youdubot

import (
	"context"
	"errors"
	"log/slog"
	"runtime/debug"

	"github.com/flc1125/youdu-bot-sdk/internal/wire"
)

// handlers is fixed once the client starts, so workers read it without locking.
type handlers struct {
	message, ambient func(context.Context, *Incoming) error
	revoke           func(context.Context, *Revocation) error
	session          func(context.Context, *SessionEvent) error
	failure          func(context.Context, error)
}

// OnMessage handles direct messages and group messages that mention the bot.
// A direct chat ID must match the sender's user ID. A group mention can reach
// this handler even if the group ID is missing. For direct-only commands,
// check that the chat type is [ChatSingle] inside this handler.
//
// Call each registration method at most once before starting the client.
// Passing a nil function, registering twice with the same method or registering
// after startup causes a panic. The same function can handle both OnMessage
// and [Client.OnAmbient].
//
// Handlers for one chat run one at a time in arrival order. Different chats
// can run concurrently. The client cancels the context at shutdown and never
// retries a failed handler. See [Client.OnError] for errors and panics.
func (c *Client) OnMessage(fn func(context.Context, *Incoming) error) {
	register(c, "OnMessage", &c.handlers.message, fn)
}

// OnAmbient handles messages that do not qualify for [Client.OnMessage].
// These include messages with an unknown chat type, unverified direct
// messages and group messages that mention everyone without mentioning
// the bot individually. If the bot's user ID is unavailable, all group
// messages go to OnAmbient.
// Revocation notices always go to [Client.OnRevoke].
func (c *Client) OnAmbient(fn func(context.Context, *Incoming) error) {
	register(c, "OnAmbient", &c.handlers.ambient, fn)
}

// OnRevoke handles notices that a message was revoked.
func (c *Client) OnRevoke(fn func(context.Context, *Revocation) error) {
	register(c, "OnRevoke", &c.handlers.revoke, fn)
}

// OnSession handles session changes, such as the bot joining a group.
func (c *Client) OnSession(fn func(context.Context, *SessionEvent) error) {
	register(c, "OnSession", &c.handlers.session, fn)
}

// OnError handles errors from the other callbacks, including panics wrapped
// in [*PanicError]. The handler returns no value and runs before the next
// callback from the same chat. If you omit it, the client logs failures using
// the logger set by [WithLogger] or [slog.Default]. The client ignores
// cancellation errors caused by shutdown.
func (c *Client) OnError(fn func(context.Context, error)) {
	register(c, "OnError", &c.handlers.failure, fn)
}

func register[T any](c *Client, name string, dst *T, fn T) {
	c.mu.Lock()
	defer c.mu.Unlock()
	switch {
	case nilArgument(fn):
		panic("youdubot: " + name + " function is nil")
	case c.started:
		panic("youdubot: " + name + " called after the client started")
	case !nilArgument(*dst):
		panic("youdubot: " + name + " called more than once")
	}
	*dst = fn
}

// wants reports whether a callback of this kind could reach any function.
func (h *handlers) wants(cmd string) bool {
	switch cmd {
	case wire.CmdMessage:
		return h.message != nil || h.ambient != nil || h.revoke != nil
	case wire.CmdEvent:
		return h.session != nil
	default:
		return true
	}
}

// inboundCallback is decoded once, even when it arrives before authentication.
type inboundCallback struct {
	key   Chat // orders callbacks, even when the destination is ambiguous
	route Chat // only set for a verified destination
	reqID string
	msg   *Message
	event *SessionEvent
}

func (c *Client) decodeCallback(f wire.Frame, gid wire.ID) (inboundCallback, bool) {
	var cb inboundCallback
	var err error
	if f.Cmd == wire.CmdEvent {
		cb.event, err = parseEvent(f)
	} else {
		cb.reqID = f.Headers.ReqID
		cb.msg, cb.key, err = parseMessage(f, gid)
	}
	if err != nil {
		c.log(slog.LevelWarn, "youdubot: ignored malformed callback", "cmd", f.Cmd)
		return inboundCallback{}, false
	}
	if m := cb.msg; m != nil && m.Chat.validate() == nil && (m.Chat.Type == ChatGroup || m.Chat.ID == m.Sender.UserID) {
		cb.route = m.Chat
	}
	return cb, true
}

func (cb *inboundCallback) hasHandler(h *handlers) bool {
	switch {
	case cb.event != nil:
		return h.session != nil
	case cb.msg.Type == messageRevoke:
		return h.revoke != nil
	default:
		return cb.messageHandler(h) != nil
	}
}

func (cb *inboundCallback) messageHandler(h *handlers) func(context.Context, *Incoming) error {
	if cb.msg.Mentioned || cb.route.Type == ChatSingle {
		return h.message
	}
	return h.ambient
}

func (c *Client) dispatch(d *dispatcher, cb inboundCallback) {
	if e := cb.event; e != nil {
		submit(c, d, e.dispatchKey(), wire.CmdEvent, c.handlers.session, e)
		return
	}
	m := cb.msg
	if m.Type == messageRevoke {
		r := &Revocation{ID: m.ID, UID: m.UID, Chat: m.Chat, Sender: m.Sender, Time: m.Time, Raw: m.Raw}
		submit(c, d, cb.key, wire.CmdMessage, c.handlers.revoke, r)
		return
	}
	if fn := cb.messageHandler(&c.handlers); fn != nil {
		in := &Incoming{
			Message: *m, client: c, reqID: cb.reqID, senderID: m.Sender.UserID,
			route: cb.route, replying: make(chan struct{}, 1),
		}
		submit(c, d, cb.key, wire.CmdMessage, fn, in)
	}
}

func submit[T any](c *Client, d *dispatcher, key Chat, cmd string, fn func(context.Context, *T) error, arg *T) {
	if fn == nil {
		return
	}
	accepted := d.submit(key, func(ctx context.Context) {
		if err := recovered(func() error { return fn(ctx, arg) }); err != nil {
			c.reportError(ctx, err)
		}
	})
	if !accepted {
		c.dropped(cmd)
	}
}

func (c *Client) reportError(ctx context.Context, err error) {
	if ctx.Err() != nil && errors.Is(err, context.Canceled) {
		return
	}
	if fn := c.handlers.failure; fn != nil {
		c.logFailure("youdubot: OnError failed", recovered(func() error { fn(ctx, err); return nil }))
		return
	}
	c.logFailure("youdubot: callback failed", err)
}

func (c *Client) logFailure(message string, err error) {
	if err == nil {
		return
	}
	args := []any{"error", err}
	if p, ok := errors.AsType[*PanicError](err); ok {
		args = append(args, "stack", string(p.Stack))
	}
	c.alert(slog.LevelError, message, args...)
}

// recovered calls fn and returns a panic as a [*PanicError].
func recovered(fn func() error) (err error) {
	defer func() {
		if r := recover(); r != nil {
			err = &PanicError{Value: r, Stack: debug.Stack()}
		}
	}()
	return fn()
}
