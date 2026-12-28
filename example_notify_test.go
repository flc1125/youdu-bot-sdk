package youdubot_test

import (
	"context"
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
	run, err := client.Start(ctx, youdubot.Handlers{})
	if err != nil {
		return err
	}
	defer run.Close()

	sendCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	_, err = client.Send(sendCtx, to, youdubot.Text("Task complete"))
	return err
}
