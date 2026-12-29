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

// Receive session events without handling messages.
func ExampleClient_OnSession() {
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
	client.OnSession(logSessionUpdates(slog.Default()))
	if err := client.Run(ctx); err != nil && !errors.Is(err, context.Canceled) {
		slog.Error("bot stopped", "error", err)
	}
}

func logSessionUpdates(logger *slog.Logger) func(context.Context, *youdubot.SessionEvent) error {
	return func(ctx context.Context, e *youdubot.SessionEvent) error {
		if e.Type == youdubot.EventSessionUpdate {
			logger.InfoContext(ctx, "session updated", "chat_id", e.Chat.ID, "version", e.Version)
		}
		return nil
	}
}
