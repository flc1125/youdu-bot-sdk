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
	run, err := client.Start(ctx, youdubot.Handlers{Message: echo})
	if err != nil {
		return fmt.Errorf("waiting for Youdu authentication: %w", err)
	}
	slog.InfoContext(ctx, "authenticated with Youdu", "bot_gid", client.Status().BotGID)
	return run.Wait()
}

func echo(ctx context.Context, in *youdubot.Incoming) {
	m := in.Message
	if !in.CanReply() || m.Type == youdubot.MessageRevoke {
		return
	}
	if _, direct := in.DirectPeer(); !direct && !m.Mentioned {
		return
	}
	reply := youdubot.Text("Got it")
	if m.Text != "" {
		reply = youdubot.Text("Got it: " + m.Text)
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	if _, err := in.Reply(ctx, reply); err != nil {
		slog.WarnContext(ctx, "reply failed", "error", err, "msg_id", m.ID)
	}
}
