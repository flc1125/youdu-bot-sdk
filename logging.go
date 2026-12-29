package youdubot

import (
	"context"
	"log/slog"
)

// One bounded queue per run isolates the socket and callback workers from
// user-provided logging. Never wait for a logger that may itself call Close.
type logQueue chan logEntry

type logEntry struct {
	level   slog.Level
	message string
	args    []any
}

func startLogging(ctx context.Context, logger *slog.Logger) logQueue {
	if logger.Handler() == slog.DiscardHandler {
		return nil
	}
	q := make(logQueue, 32)
	go func() {
		for {
			select {
			case <-ctx.Done():
				return
			case entry := <-q:
				if ctx.Err() != nil {
					return
				}
				logger.Log(ctx, entry.level, entry.message, entry.args...)
			}
		}
	}()
	return q
}

func (q logQueue) write(level slog.Level, message string, args ...any) {
	select {
	case q <- logEntry{level, message, args}:
	default: // Drop diagnostics under load. Status.Dropped counts callbacks only.
	}
}
