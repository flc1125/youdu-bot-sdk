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
	client, err := youdubot.New(host, botID, secret, youdubot.WithStartupTimeout(45*time.Second))
	require.NoError(t, err)

	run, err := client.Start(t.Context(), youdubot.Handlers{})
	require.NoError(t, err)
	status := client.Status()
	run.Close()
	require.ErrorIs(t, run.Wait(), context.Canceled)
	require.NotEmpty(t, status.BotGID)
}
