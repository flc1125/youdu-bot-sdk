package main

import (
	"context"
	"errors"
	"log/slog"
	"os"
	"os/signal"
	"syscall"

	"github.com/flc1125/youdu-bot-sdk"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	if err := echo(ctx); err != nil && !errors.Is(err, context.Canceled) {
		slog.ErrorContext(ctx, "客户端退出", "error", err)
		os.Exit(1)
	}
}

func echo(ctx context.Context) error {
	client, err := youdubot.NewClient(youdubot.Config{
		Host:   os.Getenv("YOUDU_HOST"),
		BotID:  os.Getenv("YOUDU_BOT_ID"),
		Secret: os.Getenv("YOUDU_BOT_SECRET"),
	})
	if err != nil {
		return err
	}

	done := make(chan error, 1)
	go func() {
		done <- client.Run(ctx)
	}()

	for message := range client.Messages() {
		if ctx.Err() != nil {
			break
		}
		switch message.Chat.Type {
		case youdubot.ChatSingle:
		case youdubot.ChatGroup:
			if !message.Mentioned {
				continue
			}
		default:
			continue
		}
		if err := client.ReplyText(ctx, message, "收到"); err != nil {
			slog.WarnContext(ctx, "回复有度消息失败", "error", err)
		}
	}
	return <-done
}
