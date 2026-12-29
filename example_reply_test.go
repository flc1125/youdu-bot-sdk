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

// Reply to direct messages and explicit group mentions until interrupted.
func ExampleIncoming_Reply() {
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
	err = client.Run(ctx, youdubot.Handlers{Message: onMessage})
	if err != nil && !errors.Is(err, context.Canceled) {
		slog.Error("bot stopped", "error", err)
	}
}

func onMessage(ctx context.Context, in *youdubot.Incoming) {
	m := in.Message
	_, direct := in.DirectPeer()
	if !in.CanReply() || m.Type == youdubot.MessageRevoke || (!direct && !m.Mentioned) {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	result, err := in.Reply(ctx, youdubot.Text("Got it"))
	if err != nil {
		slog.WarnContext(ctx, "reply failed", "request_id", result.RequestID, "error", err)
	}
}
