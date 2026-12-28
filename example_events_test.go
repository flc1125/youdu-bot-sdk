package youdubot_test

import (
	"context"
	"errors"
	"log/slog"
	"os"
	"os/signal"
	"time"

	youdubot "github.com/flc1125/youdu-bot-sdk"
)

// Subscribe to session events without registering a message handler.
func ExampleHandlers_eventsOnly() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()

	client, err := youdubot.New(
		os.Getenv("YOUDU_HOST"),
		os.Getenv("YOUDU_BOT_ID"),
		os.Getenv("YOUDU_BOT_SECRET"),
		youdubot.WithStartupTimeout(45*time.Second),
	)
	if err != nil {
		slog.Error("invalid config", "error", err)
		return
	}
	err = client.Run(ctx, sessionEvents(slog.Default()))
	if err != nil && !errors.Is(err, context.Canceled) {
		slog.Error("bot stopped", "error", err)
	}
}

func sessionEvents(logger *slog.Logger) youdubot.Handlers {
	return youdubot.Handlers{
		Event: func(ctx context.Context, e *youdubot.Event) {
			if e.Type == youdubot.EventSessionUpdate {
				logger.InfoContext(ctx, "session updated", "chat_id", e.Chat.ID, "version", e.Version)
			}
		},
	}
}
