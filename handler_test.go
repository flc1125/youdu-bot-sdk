package youdubot_test

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	youdubot "github.com/flc1125/youdu-bot-sdk"
)

func TestMessageRouting(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ name, body, want string }{
		{"direct", `{"chatType":"single","chatId":"42","from":{"userId":42}}`, "message"},
		{"direct alias", `{"chatType":"Direct","chatId":"42","from":{"userId":42}}`, "message"},
		{"mention", `{"chatType":"group","chatId":"g","raw":{"decoded":{"atUser":[71]}}}`, "message"},
		{"mention in unnamed group", `{"chatType":"group","raw":{"decoded":{"atUser":[71]}}}`, "message"},
		{"mention with everyone", `{"chatType":"group","chatId":"g","raw":{"decoded":{"atUser":[1,71]}}}`, "message"},
		{"everyone", `{"chatType":"group","chatId":"g","raw":{"decoded":{"atUser":[1]}}}`, "ambient"},
		{"other member", `{"chatType":"group","chatId":"g","raw":{"decoded":{"atUser":[72]}}}`, "ambient"},
		{"plain group", `{"chatType":"group","chatId":"g"}`, "ambient"},
		{"direct with another sender", `{"chatType":"single","chatId":"42","from":{"userId":43}}`, "ambient"},
		{"direct without sender", `{"chatType":"single","chatId":"42"}`, "ambient"},
		{"direct without chat ID", `{"chatType":"single","from":{"userId":42}}`, "ambient"},
		{"no chat type", `{"chatId":"42","from":{"userId":42}}`, "ambient"},
		{"unknown chat type", `{"chatType":"channel","chatId":"42","from":{"userId":42}}`, "ambient"},
		{"revoked mention", `{"chatType":"group","chatId":"g","msgType":"revoke","raw":{"decoded":{"atUser":[71]}}}`, "revoke"},
		{"revoked direct", `{"chatType":"single","chatId":"42","from":{"userId":42},"raw":{"decoded":{"msgType":31}}}`, "revoke"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			server := newFakeServer(t, func(s fakeSocket) {
				if _, ok := s.accept(map[string]any{"token": "session", "gid": 71}); ok && s.message("cb", tc.body) {
					s.drain()
				}
			}, nil)
			client := newClient(t, server)
			routes := make(chan string, 2)
			client.OnMessage(func(context.Context, *youdubot.Incoming) error { routes <- "message"; return nil })
			client.OnAmbient(func(context.Context, *youdubot.Incoming) error { routes <- "ambient"; return nil })
			client.OnRevoke(func(context.Context, *youdubot.Revocation) error { routes <- "revoke"; return nil })
			h := run(t, client, handlers{})
			assert.Equal(t, tc.want, receive(t, h.ctx, routes))
		})
	}
}

func TestUnregisteredKindsAreIgnored(t *testing.T) {
	t.Parallel()
	server := newFakeServer(t, func(s fakeSocket) {
		if _, ok := s.accept(map[string]any{"token": "session", "gid": 71}); !ok {
			return
		}
		for _, body := range []string{
			`{"chatType":"group","chatId":"g"}`,
			`{"chatType":"group","chatId":"g","msgType":"revoke"}`,
			textMessage,
		} {
			if !s.message("cb", body) {
				return
			}
		}
		s.drain()
	}, nil)
	client := newClient(t, server, youdubot.WithQueueSize(1))
	messages := make(chan string, 3)
	client.OnMessage(func(_ context.Context, in *youdubot.Incoming) error { messages <- in.Text; return nil })
	h := run(t, client, handlers{})
	assert.Equal(t, "hello", receive(t, h.ctx, messages))
	assert.Zero(t, client.Status().Dropped, "ignored callbacks take no queue space")
}

func TestStartupQueueFiltersByHandler(t *testing.T) {
	t.Parallel()
	const (
		direct  = `{"chatType":"single","chatId":"42","from":{"userId":42},"text":{"content":"direct"}}`
		ambient = `{"chatType":"group","chatId":"g","text":{"content":"ambient"}}`
		other   = `{"chatType":"group","chatId":"g","raw":{"decoded":{"atUser":[72]}}}`
		revoke  = `{"chatType":"group","chatId":"g","raw":{"push":{"Msg":{"msgType":31}}},"msgId":"revoked"}`
	)
	for _, tc := range []struct {
		name, ignored, kept, want string
	}{
		{"ordinary group before direct", ambient, direct, "direct"},
		{"malformed before direct", `null`, direct, "direct"},
		{"revocation before direct", revoke, direct, "direct"},
		{"unverified sender before direct", `{"chatType":"single","chatId":"42","from":{"userId":43}}`, direct, "direct"},
		{"everyone before mention", `{"chatType":"group","raw":{"decoded":{"atUser":[1]}}}`, textMessage, "hello"},
		{"other mention before direct", other, direct, "direct"},
		{"other mention before bot mention", other, textMessage, "hello"},
		{"bot mention before ambient", textMessage, ambient, "ambient"},
		{"direct before revocation", direct, revoke, "revoked"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			server := newFakeServer(t, func(s fakeSocket) {
				auth, ok := s.read()
				if ok && s.message("ignored", tc.ignored) && s.message("kept", tc.kept) &&
					s.ack(auth, 0, map[string]any{"token": "session", "gid": 71}) {
					s.drain()
				}
			}, nil)
			c := newClient(t, server, youdubot.WithQueueSize(1))
			got := make(chan string, 2)
			record := func(_ context.Context, in *youdubot.Incoming) error { got <- in.Text; return nil }
			switch tc.kept {
			case revoke:
				c.OnRevoke(func(_ context.Context, r *youdubot.Revocation) error { got <- r.ID; return nil })
			case ambient:
				c.OnAmbient(record)
			default:
				c.OnMessage(record)
			}
			h := run(t, c, handlers{})
			require.NoError(t, c.WaitReady(h.ctx))
			require.Zero(t, c.Status().Dropped)
			assert.Equal(t, tc.want, receive(t, h.ctx, got))
		})
	}
}

func TestStartupQueuePreservesFirstMatchingCallback(t *testing.T) {
	t.Parallel()
	server := newFakeServer(t, func(s fakeSocket) {
		auth, ok := s.read()
		if ok && s.message("other", `{"chatType":"group","raw":{"decoded":{"atUser":[72]}}}`) &&
			s.message("first", textMessage) &&
			s.message("second", `{"chatType":"single","chatId":"42","from":{"userId":42},"text":{"content":"second"}}`) &&
			s.ack(auth, 0, map[string]any{"token": "session", "gid": 71}) {
			s.drain()
		}
	}, nil)
	c := newClient(t, server, youdubot.WithQueueSize(1))
	got := make(chan *youdubot.Incoming, 2)
	c.OnMessage(func(_ context.Context, in *youdubot.Incoming) error { got <- in; return nil })
	h := run(t, c, handlers{})
	in := receive(t, h.ctx, got)
	assert.True(t, in.Mentioned)
	assert.Equal(t, "hello", in.Text)
	assert.EqualValues(t, 1, c.Status().Dropped)
}

func TestStartupQueueBoundsUnresolvedMentions(t *testing.T) {
	t.Parallel()
	server := newFakeServer(t, func(s fakeSocket) {
		auth, ok := s.read()
		if !ok {
			return
		}
		for range 20 {
			if !s.message("mention", `{"chatType":"group","raw":{"decoded":{"atUser":[71]}}}`) {
				return
			}
		}
		if s.message("direct", `{"chatType":"single","chatId":"42","from":{"userId":42}}`) &&
			s.ack(auth, 0, map[string]any{"token": "session"}) {
			s.drain()
		}
	}, nil)
	c := newClient(t, server, youdubot.WithQueueSize(1), youdubot.WithMaxFrameSize(256))
	got := make(chan *youdubot.Incoming, 1)
	c.OnMessage(func(_ context.Context, in *youdubot.Incoming) error { got <- in; return nil })
	h := run(t, c, handlers{})
	// Without a bot ID, none of the group mentions can go to OnMessage.
	// The staging limit must still leave room for the verified direct chat.
	in := receive(t, h.ctx, got)
	assert.Equal(t, youdubot.SingleChat("42"), in.Chat)
	assert.Positive(t, c.Status().Dropped)
}

func TestRegistrationPanics(t *testing.T) {
	t.Parallel()
	message := func(context.Context, *youdubot.Incoming) error { return nil }
	client, err := youdubot.New("localhost", "test-bot", "secret")
	require.NoError(t, err)
	assert.PanicsWithValue(t, "youdubot: OnMessage function is nil", func() { client.OnMessage(nil) })
	client.OnMessage(message)
	assert.PanicsWithValue(t, "youdubot: OnMessage called more than once", func() { client.OnMessage(message) })

	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	require.ErrorIs(t, client.Run(ctx), context.Canceled)
	for name, register := range map[string]func(){
		"OnAmbient": func() { client.OnAmbient(message) },
		"OnRevoke":  func() { client.OnRevoke(func(context.Context, *youdubot.Revocation) error { return nil }) },
		"OnSession": func() { client.OnSession(func(context.Context, *youdubot.SessionEvent) error { return nil }) },
		"OnError":   func() { client.OnError(func(context.Context, error) {}) },
	} {
		assert.PanicsWithValue(t, "youdubot: "+name+" called after the client started", register)
	}
}

// failingCallbacks sends one callback of each kind from the same chat.
func failingCallbacks(t *testing.T) *fakeServer {
	t.Helper()
	return newFakeServer(t, func(s fakeSocket) {
		if _, ok := s.accept(map[string]any{"token": "session", "gid": 71}); ok &&
			s.message("cb", textMessage) &&
			s.message("cb", `{"chatType":"group","chatId":"{group}"}`) &&
			s.message("cb", `{"chatType":"group","chatId":"{group}","msgType":"revoke"}`) &&
			s.raw(`{"cmd":"event_callback","body":{"eventType":"sessionUpdated","sessionId":"{group}","data":{"type":"group"}}}`) {
			s.drain()
		}
	}, nil)
}

func registerFailures(client *youdubot.Client) {
	client.OnMessage(func(context.Context, *youdubot.Incoming) error { return errors.New("message failed") })
	client.OnAmbient(func(context.Context, *youdubot.Incoming) error { return errors.New("ambient failed") })
	client.OnRevoke(func(context.Context, *youdubot.Revocation) error { return errors.New("revoke failed") })
	client.OnSession(func(context.Context, *youdubot.SessionEvent) error { return errors.New("session failed") })
}

var failureOrder = []string{"message failed", "ambient failed", "revoke failed", "session failed"}

func TestOnErrorReceivesCallbackErrors(t *testing.T) {
	t.Parallel()
	client := newClient(t, failingCallbacks(t))
	registerFailures(client)
	failures := make(chan error, 4)
	client.OnError(func(_ context.Context, err error) { failures <- err })
	h := run(t, client, handlers{})
	for _, want := range failureOrder {
		assert.EqualError(t, receive(t, h.ctx, failures), want)
	}
}

func TestCallbackErrorsAreLogged(t *testing.T) {
	// This test runs serially because one case replaces slog.Default.
	for _, configured := range []bool{true, false} {
		t.Run(fmt.Sprintf("logger configured=%t", configured), func(t *testing.T) {
			logs := make(diagnosticWriter, 8)
			logger := slog.New(slog.NewTextHandler(logs, &slog.HandlerOptions{Level: slog.LevelWarn}))
			option := youdubot.WithLogger(logger)
			if !configured {
				previous := slog.Default()
				slog.SetDefault(logger)
				t.Cleanup(func() { slog.SetDefault(previous) })
				option = youdubot.WithQueueSize(16)
			}
			client := newUnloggedClient(t, failingCallbacks(t), option)
			registerFailures(client)
			h := run(t, client, handlers{})
			for _, want := range failureOrder {
				line := receive(t, h.ctx, logs)
				assert.Contains(t, line, "level=ERROR")
				assert.Contains(t, line, want)
			}
		})
	}
}

func TestCallbackPanics(t *testing.T) {
	t.Parallel()
	register := func(client *youdubot.Client) {
		client.OnMessage(func(context.Context, *youdubot.Incoming) error { panic("message panicked") })
		client.OnAmbient(func(context.Context, *youdubot.Incoming) error { return errors.New("ambient failed") })
	}
	t.Run("reported to OnError", func(t *testing.T) {
		t.Parallel()
		client := newClient(t, failingCallbacks(t))
		register(client)
		failures := make(chan error, 2)
		client.OnError(func(_ context.Context, err error) { failures <- err })
		h := run(t, client, handlers{})
		var failure *youdubot.PanicError
		require.ErrorAs(t, receive(t, h.ctx, failures), &failure)
		assert.Equal(t, "message panicked", failure.Value)
		assert.EqualError(t, failure, "youdubot: callback panicked: message panicked")
		assert.Contains(t, string(failure.Stack), "handler_test.go")
		require.EqualError(t, receive(t, h.ctx, failures), "ambient failed", "the next callback still runs")
	})
	for _, inOnError := range []bool{false, true} {
		t.Run(fmt.Sprintf("logged, in OnError=%t", inOnError), func(t *testing.T) {
			t.Parallel()
			logs := make(diagnosticWriter, 8)
			client := newClient(t, failingCallbacks(t),
				youdubot.WithLogger(slog.New(slog.NewTextHandler(logs, &slog.HandlerOptions{Level: slog.LevelWarn}))))
			register(client)
			want := []string{"message panicked", "ambient failed"}
			if inOnError {
				client.OnError(func(_ context.Context, err error) { panic("OnError got " + err.Error()) })
				want = []string{"OnError got youdubot: callback panicked: message panicked", "OnError got ambient failed"}
			}
			h := run(t, client, handlers{})
			for i, message := range want {
				line := receive(t, h.ctx, logs)
				assert.Contains(t, line, message)
				assert.Equal(t, i == 0 || inOnError, strings.Contains(line, "handler_test.go"), "only panics have a stack")
			}
		})
	}
}

func TestMissingBotUserIDWarning(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name          string
		gid           any
		onlyAmbient   bool
		wantedWarning bool
	}{
		{"missing", nil, false, true},
		{"present", 71, false, false},
		{"not needed", nil, true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			var connections atomic.Int32
			server := newFakeServer(t, func(s fakeSocket) {
				if _, ok := s.accept(map[string]any{"token": "session", "gid": tc.gid}); !ok || connections.Add(1) < 3 {
					return // Reconnect twice: the warning must not repeat.
				}
				if s.message("cb", textMessage) {
					s.drain()
				}
			}, nil)
			logs := make(diagnosticWriter, 32)
			client := newClient(t, server, youdubot.WithLogger(slog.New(slog.NewTextHandler(logs, nil))))
			routes := make(chan string, 1)
			if !tc.onlyAmbient {
				client.OnMessage(func(context.Context, *youdubot.Incoming) error { routes <- "message"; return nil })
			}
			client.OnAmbient(func(context.Context, *youdubot.Incoming) error { routes <- "ambient"; return nil })
			h := run(t, client, handlers{})
			want := "message"
			if tc.gid == nil {
				want = "ambient"
			}
			assert.Equal(t, want, receive(t, h.ctx, routes))

			var warnings, authenticated int
			for authenticated < 3 {
				line := receive(t, h.ctx, logs)
				authenticated += strings.Count(line, "youdubot: authenticated")
				warnings += strings.Count(line, "no bot user ID")
			}
			assert.Equal(t, tc.wantedWarning, warnings == 1, "got %d warnings", warnings)
		})
	}
}

func TestMaxFrameSize(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name      string
		opts      []youdubot.Option
		size      int
		delivered bool
	}{
		{"large by default", nil, 4 << 20, true},
		{"within limit", []youdubot.Option{youdubot.WithMaxFrameSize(8 << 10)}, 4 << 10, true},
		{"over limit", []youdubot.Option{youdubot.WithMaxFrameSize(8 << 10)}, 16 << 10, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			var connections atomic.Int32
			server := newFakeServer(t, func(s fakeSocket) {
				if _, ok := s.accept(map[string]any{"token": "session"}); !ok {
					return
				}
				if connections.Add(1) == 1 {
					body := `{"chatType":"group","chatId":"g","text":{"content":"` + strings.Repeat("x", tc.size) + `"}}`
					// The client may close the connection while this is being written.
					_ = s.conn.Write(s.ctx, websocket.MessageText, []byte(`{"cmd":"msg_callback","body":`+body+`}`))
				}
				s.drain()
			}, nil)
			rec := newRecorder()
			h := start(t, server, rec.handlers(), tc.opts...)
			if tc.delivered {
				assert.Len(t, receive(t, h.ctx, rec.messages).Text, tc.size)
				assert.EqualValues(t, 1, connections.Load())
				return
			}
			require.Eventually(t, func() bool { return connections.Load() == 2 }, 5*time.Second, time.Millisecond)
			assert.Empty(t, rec.messages)
		})
	}
}
