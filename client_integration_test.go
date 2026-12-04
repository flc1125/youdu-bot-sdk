//go:build integration

package youdubot_test

import (
	"context"
	"os"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	youdubot "github.com/flc1125/youdu-bot-sdk"
)

func TestLiveAuthentication(t *testing.T) {
	host, botID, secret := os.Getenv("YOUDU_HOST"), os.Getenv("YOUDU_BOT_ID"), os.Getenv("YOUDU_BOT_SECRET")
	if host == "" || botID == "" || secret == "" {
		t.Skip("set YOUDU_HOST, YOUDU_BOT_ID and YOUDU_BOT_SECRET to test a live server")
	}
	client, err := youdubot.New(host, botID, secret)
	require.NoError(t, err)

	ctx, cancel := context.WithTimeout(t.Context(), 45*time.Second)
	defer cancel()
	done := make(chan error, 1)
	go func() {
		done <- client.Run(ctx, youdubot.HandlerFunc(func(context.Context, *youdubot.Message) {}))
	}()

	readyErr := client.WaitReady(ctx)
	status := client.Status()
	cancel()
	require.ErrorIs(t, <-done, context.Canceled)
	require.NoError(t, readyErr, "last connection error: %v", status.LastError)
	require.NotEmpty(t, status.BotGID)
}
