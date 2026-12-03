//go:build integration

package youdubot_test

import (
	"context"
	"os"
	"testing"
	"time"

	"github.com/flc1125/youdu-bot-sdk"
	"github.com/stretchr/testify/require"
)

func TestLiveAuthentication(t *testing.T) {
	config := youdubot.Config{
		Host:   os.Getenv("YOUDU_HOST"),
		BotID:  os.Getenv("YOUDU_BOT_ID"),
		Secret: os.Getenv("YOUDU_BOT_SECRET"),
	}
	if config.Host == "" || config.BotID == "" || config.Secret == "" {
		t.Skip("set YOUDU_HOST, YOUDU_BOT_ID and YOUDU_BOT_SECRET to test a live server")
	}

	client, err := youdubot.NewClient(config)
	require.NoError(t, err)

	ctx, cancel := context.WithTimeout(t.Context(), 45*time.Second)
	defer cancel()
	done := make(chan error, 1)
	go func() {
		done <- client.Run(ctx)
	}()

	_, readyErr := client.WaitReady(ctx)
	lastConnectionErr := client.Status().LastError
	cancel()
	runErr := <-done
	require.NoError(t, readyErr, "last connection error: %v", lastConnectionErr)
	require.ErrorIs(t, runErr, context.Canceled)
}
