package youdubot

import (
	"context"
	"log/slog"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestDispatcherOrdersEachChat(t *testing.T) {
	t.Parallel()

	d := newDispatcher(t.Context(), 4, 100, func(slog.Level, string, ...any) {})
	var mu sync.Mutex
	seen := map[Chat][]int{}
	var running, peak atomic.Int32
	chats := []Chat{SingleChat("1"), SingleChat("2"), GroupChat("1")}
	for i := range 30 {
		chat := chats[i%len(chats)]
		require.True(t, d.submit(chat, func(context.Context) {
			peak.Store(max(peak.Load(), running.Add(1)))
			defer running.Add(-1)
			mu.Lock()
			seen[chat] = append(seen[chat], i)
			mu.Unlock()
		}))
	}
	d.wait()
	for offset, chat := range chats {
		var want []int
		for i := offset; i < 30; i += len(chats) {
			want = append(want, i)
		}
		assert.Equal(t, want, seen[chat], chat)
	}
	assert.LessOrEqual(t, peak.Load(), int32(len(chats)))
}

func TestDispatcherLimitsConcurrency(t *testing.T) {
	t.Parallel()

	d := newDispatcher(t.Context(), 2, 100, func(slog.Level, string, ...any) {})
	release := make(chan struct{})
	started := make(chan struct{}, 10)
	var running, peak atomic.Int32
	for i := range 6 {
		d.submit(SingleChat(string(rune('a'+i))), func(context.Context) {
			peak.Store(max(peak.Load(), running.Add(1)))
			started <- struct{}{}
			<-release
			running.Add(-1)
		})
	}
	<-started
	<-started
	close(release)
	d.wait()
	assert.Equal(t, int32(2), peak.Load())
}

func TestDispatcherRejectsWhenFull(t *testing.T) {
	t.Parallel()

	d := newDispatcher(t.Context(), 1, 2, func(slog.Level, string, ...any) {})
	release := make(chan struct{})
	block := func(context.Context) { <-release }
	assert.True(t, d.submit(SingleChat("1"), block))
	assert.True(t, d.submit(SingleChat("2"), block))
	assert.False(t, d.submit(SingleChat("3"), block))
	close(release)
	d.wait()
	assert.True(t, d.submit(SingleChat("3"), func(context.Context) {}))
	d.wait()
}

func TestDispatcherRecoversPanicsAndStopsOnCancel(t *testing.T) {
	t.Parallel()

	ctx, cancel := context.WithCancel(t.Context())
	d := newDispatcher(ctx, 1, 10, func(slog.Level, string, ...any) {})
	chat := SingleChat("1")
	var ran atomic.Int32
	d.submit(chat, func(context.Context) { ran.Add(1); panic("boom") })
	d.submit(chat, func(context.Context) { ran.Add(1); cancel() })
	d.submit(chat, func(context.Context) { ran.Add(1) })
	d.wait()
	assert.Equal(t, int32(2), ran.Load())
	assert.False(t, d.submit(chat, func(context.Context) {}))
}
