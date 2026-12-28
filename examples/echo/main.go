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
	)
	if err != nil {
		return err
	}
	return serve(ctx, client, 45*time.Second)
}

// serve runs the bot. If the first authentication takes longer than startupTimeout, it returns early with
// the most recent connection error to help diagnose the configuration.
func serve(ctx context.Context, client *youdubot.Client, startupTimeout time.Duration) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- client.Run(ctx, echo(client)) }()

	readyCtx, cancelReady := context.WithTimeout(ctx, startupTimeout)
	err := client.WaitReady(readyCtx)
	cancelReady()
	if err != nil {
		lastErr := client.Status().LastError
		cancel()
		<-done //nolint:errcheck // Preserve the startup error after stopping the client.
		if errors.Is(err, context.DeadlineExceeded) && lastErr != nil {
			return fmt.Errorf("timed out waiting for Youdu authentication; last connection error: %w (%w)", lastErr, err)
		}
		return fmt.Errorf("waiting for Youdu authentication: %w", err)
	}
	slog.InfoContext(ctx, "authenticated with Youdu", "bot_gid", client.Status().BotGID)
	return <-done
}

func echo(client *youdubot.Client) youdubot.HandlerFunc {
	return func(ctx context.Context, m *youdubot.Message) {
		if m.Type == youdubot.MessageRevoke {
			return
		}
		if m.Chat.Type != youdubot.ChatSingle && !m.Mentioned {
			return
		}
		reply := youdubot.Text("Got it")
		if m.Text != "" {
			reply = youdubot.Text("Got it: " + m.Text)
		}
		if err := client.Reply(ctx, m, reply); err != nil {
			slog.WarnContext(ctx, "reply failed", "error", err, "msg_id", m.ID)
		}
	}
}
