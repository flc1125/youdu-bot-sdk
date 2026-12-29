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

// Reply to direct messages and group mentions until interrupted. Errors go to
// the default logger because no OnError function is registered.
func ExampleClient_OnMessage() {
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
	client.OnMessage(acknowledge)
	if err := client.Run(ctx); err != nil && !errors.Is(err, context.Canceled) {
		slog.Error("bot stopped", "error", err)
	}
}

func acknowledge(ctx context.Context, in *youdubot.Incoming) error {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	return in.Reply(ctx, youdubot.Text("Got it"))
}
