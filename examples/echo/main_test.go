package main

import (
	"context"
	"crypto/x509"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	youdubot "github.com/flc1125/youdu-bot-sdk"
)

func TestServeReportsStartupConnectionError(t *testing.T) {
	t.Parallel()

	server := httptest.NewUnstartedServer(http.NotFoundHandler())
	server.Config.ErrorLog = log.New(io.Discard, "", 0)
	server.StartTLS()
	t.Cleanup(server.Close)
	client, err := youdubot.New(server.URL, "fixture-bot", "fixture-secret")
	require.NoError(t, err)

	err = serve(t.Context(), client, 2*time.Second)
	require.ErrorIs(t, err, context.DeadlineExceeded)
	var authorityError x509.UnknownAuthorityError
	require.ErrorAs(t, err, &authorityError)
	require.ErrorIs(t, client.WaitReady(t.Context()), youdubot.ErrClosed)
}
