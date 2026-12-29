package youdubot

import (
	"context"
	"log/slog"
	"runtime/debug"
	"sync"
)

// dispatcher runs tasks serially per chat: each chat with pending tasks uses one goroutine to run them in order,
// and a global semaphore limits how many tasks run at once. submit never blocks; it rejects new tasks once
// the backlog reaches the limit.
type dispatcher struct {
	ctx   context.Context
	alert func(slog.Level, string, ...any)
	slots chan struct{}
	limit int

	mu      sync.Mutex
	pending int // tasks accepted but not yet finished
	lanes   map[Chat][]func(context.Context)
	workers sync.WaitGroup
}

func newDispatcher(ctx context.Context, concurrency, limit int, alert func(slog.Level, string, ...any)) *dispatcher {
	return &dispatcher{
		ctx:   ctx,
		alert: alert,
		slots: make(chan struct{}, concurrency),
		limit: limit,
		lanes: make(map[Chat][]func(context.Context)),
	}
}

func (d *dispatcher) submit(key Chat, task func(context.Context)) bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.ctx.Err() != nil || d.pending >= d.limit {
		return false
	}
	d.pending++
	lane, busy := d.lanes[key]
	d.lanes[key] = append(lane, task)
	if !busy {
		d.workers.Go(func() { d.drain(key) })
	}
	return true
}

func (d *dispatcher) drain(key Chat) {
	for {
		d.mu.Lock()
		lane := d.lanes[key]
		if len(lane) == 0 {
			delete(d.lanes, key)
			d.mu.Unlock()
			return
		}
		task := lane[0]
		lane[0] = nil
		d.lanes[key] = lane[1:]
		d.mu.Unlock()

		select {
		case d.slots <- struct{}{}:
			if d.ctx.Err() == nil {
				d.run(task)
			}
			<-d.slots
		case <-d.ctx.Done():
		}

		d.mu.Lock()
		d.pending--
		d.mu.Unlock()
	}
}

func (d *dispatcher) run(task func(context.Context)) {
	defer func() {
		if r := recover(); r != nil {
			d.alert(slog.LevelError, "youdubot: callback panicked", "stack", string(debug.Stack()))
		}
	}()
	task(d.ctx)
}

// wait waits for all tasks to finish. Cancel ctx first; tasks that have not started are discarded.
func (d *dispatcher) wait() {
	d.workers.Wait()
}
