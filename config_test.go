package youdubot

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestConfigPrivacyAndUploadLimit(t *testing.T) {
	t.Parallel()
	for _, addr := range []string{"https://host?token=private-marker", "https://private-marker@host", "private-marker.test:99999"} {
		_, err := New(addr, "bot", "secret")
		require.Error(t, err)
		assert.NotContains(t, err.Error(), "private-marker")
	}
	cfg, err := newConfig("test", "bot", "secret", nil)
	require.NoError(t, err)
	assert.EqualValues(t, 8<<20, cfg.uploadBufferLimit)
	cfg, err = newConfig("test", "bot", "secret", []Option{WithUploadBufferLimit(0)})
	require.NoError(t, err)
	assert.Zero(t, cfg.uploadBufferLimit)
}

func TestParseBaseURL(t *testing.T) {
	t.Parallel()

	for input, want := range map[string]string{
		"youdu.example.com":            "youdu.example.com:7443",
		"youdu.example.com:8443":       "youdu.example.com:8443",
		"https://youdu.example.com/":   "youdu.example.com:7443",
		"HTTPS://youdu.example.com:1":  "youdu.example.com:1",
		"10.0.0.8":                     "10.0.0.8:7443",
		"10.0.0.8:9000":                "10.0.0.8:9000",
		"::1":                          "[::1]:7443",
		"[::1]:9000":                   "[::1]:9000",
		" https://[fe80::1]:7443  ":    "[fe80::1]:7443", //nolint:gocritic // Verify that the parser trims surrounding whitespace.
		"https://youdu.example.com:/":  "youdu.example.com:7443",
		"https://youdu.example.com//":  "youdu.example.com:7443",
		"youdu.example.com:7443/":      "youdu.example.com:7443",
		"https://YOUDU.example.com:80": "YOUDU.example.com:80",
	} {
		ep, err := parseBaseURL(input)
		require.NoError(t, err, input)
		assert.Equal(t, "wss://"+want+"/cgi/bot/wss", ep.socket, input)
		assert.Equal(t, "https://"+want, ep.http, input)
	}

	for _, input := range []string{
		"", "http://youdu.example.com", "wss://youdu.example.com", "https://user@youdu.example.com",
		"https://youdu.example.com/cgi", "https://youdu.example.com?x=1", "https://youdu.example.com#x",
		"https://youdu.example.com:0", "https://youdu.example.com:70000", "https://:7443",
	} {
		_, err := parseBaseURL(input)
		assert.Error(t, err, input)
	}
}

func TestNewConfig(t *testing.T) {
	t.Parallel()

	cfg, err := newConfig("youdu.example.com", "bot", "secret", nil)
	require.NoError(t, err)
	assert.Equal(t, 30*time.Second, cfg.heartbeat)
	assert.Equal(t, 15*time.Second, cfg.pongTimeout)
	assert.Equal(t, 5*time.Second, cfg.ackTimeout)
	assert.Zero(t, cfg.startupTimeout)
	assert.Equal(t, 16, cfg.maxConcurrency)
	assert.Equal(t, 256, cfg.queueSize)
	assert.NotNil(t, cfg.logger)
	assert.NotEmpty(t, cfg.device.Platform)

	cfg, err = newConfig("youdu.example.com", "bot", "secret", []Option{
		WithHeartbeat(time.Second, 2*time.Second),
		WithAckTimeout(3 * time.Second),
		WithStartupTimeout(45 * time.Second),
		WithMaxConcurrency(4),
		WithQueueSize(8),
		WithLogger(nil),
		WithDevice(Device{DisplayName: "bot-host"}),
	})
	require.NoError(t, err)
	assert.Equal(t, time.Second, cfg.heartbeat)
	assert.Equal(t, 2*time.Second, cfg.pongTimeout)
	assert.Equal(t, 3*time.Second, cfg.ackTimeout)
	assert.Equal(t, 45*time.Second, cfg.startupTimeout)
	assert.Equal(t, 4, cfg.maxConcurrency)
	assert.Equal(t, 8, cfg.queueSize)
	assert.NotNil(t, cfg.logger)
	assert.Equal(t, "bot-host", cfg.device.DisplayName)
	assert.NotEmpty(t, cfg.device.Platform)

	for _, tc := range []struct {
		botID, secret string
		opts          []Option
	}{
		{"", "secret", nil},
		{"bot", " ", nil},
		{"bot", "secret", []Option{WithQueueSize(8), nil}},
		{"bot", "secret", []Option{WithUploadBufferLimit(-1)}},
		{"bot", "secret", []Option{WithQueueSize(0)}},
		{"bot", "secret", []Option{WithMaxConcurrency(-1)}},
		{"bot", "secret", []Option{WithHeartbeat(time.Second, 0)}},
		{"bot", "secret", []Option{WithAckTimeout(-time.Second)}},
		{"bot", "secret", []Option{WithStartupTimeout(-time.Second)}},
	} {
		_, err := newConfig("youdu.example.com", tc.botID, tc.secret, tc.opts)
		assert.Error(t, err, tc)
	}
}

func TestDeviceSanitization(t *testing.T) {
	t.Parallel()

	d := Device{DisplayName: " youdu\x00-host\n ", Model: "0123456789012345678901234567890123456789"}.wire()
	assert.Equal(t, "youdu-host", d.DisplayName)
	assert.Len(t, d.ModelIdentifier, 32)
}

func TestRetryDelay(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		attempt  int
		min, max time.Duration
	}{
		{0, 800 * time.Millisecond, time.Second},
		{1, 1600 * time.Millisecond, 2 * time.Second},
		{fastRetries - 1, 24 * time.Second, 30 * time.Second},
		{fastRetries, 4 * time.Minute, 6 * time.Minute},
	} {
		for range 20 {
			delay := retryDelay(tc.attempt)
			assert.GreaterOrEqual(t, delay, tc.min)
			assert.Less(t, delay, tc.max)
		}
	}
}
