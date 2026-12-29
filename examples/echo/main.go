// Echo replies to direct messages and group messages that mention the bot.
package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"syscall"
	"time"

	youdubot "github.com/flc1125/youdu-bot-sdk"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)

	logger := slog.New(slog.NewTextHandler(os.Stderr, nil))
	err := run(ctx, logger)
	stop()
	if err != nil && !errors.Is(err, context.Canceled) {
		logger.Error("bot stopped", "error", err)
		os.Exit(1)
	}
}

func run(ctx context.Context, logger *slog.Logger) error {
	client, err := youdubot.New(
		os.Getenv("YOUDU_HOST"),
		os.Getenv("YOUDU_BOT_ID"),
		os.Getenv("YOUDU_BOT_SECRET"),
		youdubot.WithLogger(logger),
		youdubot.WithStartupTimeout(45*time.Second),
	)
	if err != nil {
		return err
	}
	return serve(ctx, client)
}

func serve(ctx context.Context, client *youdubot.Client) error {
	client.OnMessage(echo)
	if err := client.Start(ctx); err != nil {
		return fmt.Errorf("waiting for Youdu authentication: %w", err)
	}
	slog.InfoContext(ctx, "authenticated with Youdu", "bot_user_id", client.Status().BotUserID)
	return client.Wait()
}

func echo(ctx context.Context, in *youdubot.Incoming) error {
	reply := youdubot.Text("Got it")
	if in.Text != "" {
		reply = youdubot.Text("Got it: " + in.Text)
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	if err := in.Reply(ctx, reply); err != nil {
		return fmt.Errorf("reply to message %s: %w", in.ID, err)
	}
	return nil
}
