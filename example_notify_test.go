package youdubot_test

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"time"

	youdubot "github.com/flc1125/youdu-bot-sdk"
)

// Send one notification to the Youdu user identified by YOUDU_USER_ID.
func ExampleClient_Start() {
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
	to := youdubot.SingleChat(os.Getenv("YOUDU_USER_ID"))
	if err := notify(context.Background(), client, to); err != nil {
		slog.Error("notification failed", "error", err)
	}
}

func notify(ctx context.Context, client *youdubot.Client, to youdubot.Chat) error {
	if err := client.Start(ctx); err != nil {
		return err
	}
	defer func() { _ = client.Close() }()

	sendCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	err := client.Send(sendCtx, to, youdubot.Text("Task complete"))
	if failure, ok := errors.AsType[*youdubot.DeliveryError](err); ok && failure.Outcome == youdubot.OutcomeUnknown {
		return fmt.Errorf("check delivery of request %s before retrying: %w", failure.RequestID, err)
	}
	return err
}
