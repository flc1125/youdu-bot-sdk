package youdubot

import (
	"cmp"
	"crypto/tls"
	"errors"
	"log/slog"
	"net"
	"net/url"
	"strconv"
	"strings"
	"time"
)

const (
	defaultPort  = "7443"
	socketPath   = "/cgi/bot/wss"
	uploadPath   = "/cgi/bot/file/upload"
	downloadPath = "/cgi/bot/file/download"
)

// Option configures a [Client] created by [New].
type Option interface {
	apply(*config)
}

type optionFunc func(*config)

func (f optionFunc) apply(c *config) { f(c) }

// WithTLSConfig sets the TLS configuration for the WebSocket connection,
// media requests and V5 queries.
//
// If cfg or its [tls.Config.RootCAs] field is nil, the client uses the system
// trust store and the embedded Youdu CAs. With the client's default
// verification, an IP connection whose certificate lacks a matching IP
// subject alternative name requires a chain to an embedded Youdu CA. An explicit
// [tls.Config.ServerName] supplies the name for standard verification.
func WithTLSConfig(cfg *tls.Config) Option {
	return optionFunc(func(c *config) { c.tls = cfg })
}

// WithDevice sets the [Device] reported during authentication.
// The client supplies defaults for empty fields.
func WithDevice(d Device) Option {
	return optionFunc(func(c *config) { c.device = d })
}

// WithLogger sets the logger for connection diagnostics, warnings and errors.
// By default, the client uses [slog.Default] only for unhandled callback
// failures and the warning about a missing bot user ID.
//
// The client calls the logger synchronously, including while it reads from the
// connection. A slow handler delays callbacks and acknowledgments. A handler
// must not call [Client.Close] or [Client.Wait], or wait for a send.
func WithLogger(l *slog.Logger) Option {
	return optionFunc(func(c *config) { c.logger = l })
}

// WithHeartbeat sets the interval between WebSocket pings and the timeout for
// a matching pong. Both durations must be positive. The defaults are 30 seconds
// for interval and 15 seconds for timeout.
func WithHeartbeat(interval, timeout time.Duration) Option {
	return optionFunc(func(c *config) { c.heartbeat, c.pongTimeout = interval, timeout })
}

// WithStartupTimeout limits the time [Client.Start] or [Client.Run] can spend
// reaching the first authenticated connection, including retries. Zero (the
// default) leaves startup bounded only by the caller's context.
func WithStartupTimeout(d time.Duration) Option {
	return optionFunc(func(c *config) { c.startupTimeout = d })
}

// WithAckTimeout limits the time for a message write and its acknowledgment.
// The duration must be positive and defaults to 5 seconds.
func WithAckTimeout(d time.Duration) Option {
	return optionFunc(func(c *config) { c.ackTimeout = d })
}

// WithMaxConcurrency limits how many callbacks run at once across chats.
// The limit must be positive and defaults to 16.
func WithMaxConcurrency(n int) Option {
	return optionFunc(func(c *config) { c.maxConcurrency = n })
}

// WithQueueSize limits accepted callbacks that are queued or still running.
// The limit must be positive and defaults to 256. New callbacks beyond the
// limit are counted in [Status.Dropped].
func WithQueueSize(n int) Option {
	return optionFunc(func(c *config) { c.queueSize = n })
}

// WithUploadBufferLimit limits how many bytes [Client.Upload] may buffer per
// file of unknown length. The default is 8 MiB. Zero disables the limit. Files with
// known lengths stream directly and are unaffected.
func WithUploadBufferLimit(n int64) Option {
	return optionFunc(func(c *config) { c.uploadBufferLimit = n })
}

// WithMaxFrameSize limits the total size in bytes of one incoming WebSocket
// message, including all fragments. The limit must be positive and defaults
// to 16 MiB. A larger message closes the connection. If the server keeps
// sending it, the client may keep reconnecting until you raise the limit.
func WithMaxFrameSize(n int64) Option {
	return optionFunc(func(c *config) { c.maxFrameSize = n })
}

type config struct {
	ep            endpoints
	botID, secret string

	tls    *tls.Config
	device Device
	logger *slog.Logger

	heartbeat, pongTimeout, ackTimeout time.Duration
	startupTimeout                     time.Duration
	maxConcurrency, queueSize          int
	uploadBufferLimit, maxFrameSize    int64
}

func newConfig(baseURL, botID, secret string, opts []Option) (config, error) {
	ep, err := parseBaseURL(baseURL)
	if err != nil {
		return config{}, err
	}
	if strings.TrimSpace(botID) == "" || strings.TrimSpace(secret) == "" {
		return config{}, errors.New("youdubot: bot ID and secret are required")
	}
	c := config{
		ep:                ep,
		botID:             botID,
		secret:            secret,
		heartbeat:         30 * time.Second,
		pongTimeout:       15 * time.Second,
		ackTimeout:        5 * time.Second,
		maxConcurrency:    16,
		uploadBufferLimit: 8 << 20,
		queueSize:         256,
		maxFrameSize:      16 << 20,
	}
	for _, opt := range opts {
		if nilArgument(opt) {
			return config{}, errors.New("youdubot: option is nil")
		}
		opt.apply(&c)
	}
	if c.heartbeat <= 0 || c.pongTimeout <= 0 || c.ackTimeout <= 0 {
		return config{}, errors.New("youdubot: heartbeat and ACK timeouts must be positive")
	}
	if c.startupTimeout < 0 {
		return config{}, errors.New("youdubot: negative startup timeout")
	}
	if c.maxConcurrency <= 0 || c.queueSize <= 0 {
		return config{}, errors.New("youdubot: concurrency and queue size must be positive")
	}
	if c.uploadBufferLimit < 0 {
		return config{}, errors.New("youdubot: negative upload buffer limit")
	}
	if c.maxFrameSize <= 0 {
		return config{}, errors.New("youdubot: maximum WebSocket message size must be positive")
	}
	c.device = c.device.withDefaults()
	return c, nil
}

type endpoints struct {
	host   string // without the port, for certificate verification
	socket string
	http   string
}

func parseBaseURL(raw string) (endpoints, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return endpoints{}, errors.New("youdubot: base URL is required")
	}
	if net.ParseIP(raw) != nil {
		raw = net.JoinHostPort(raw, defaultPort)
	}
	if !strings.Contains(raw, "://") {
		raw = "https://" + raw
	}
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil ||
		strings.Trim(u.Path, "/") != "" || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" {
		return endpoints{}, errors.New("youdubot: base URL must look like https://host[:port]")
	}
	port := cmp.Or(u.Port(), defaultPort)
	if n, err := strconv.ParseUint(port, 10, 16); err != nil || n == 0 {
		return endpoints{}, errors.New("youdubot: base URL has an invalid port")
	}
	hostport := net.JoinHostPort(u.Hostname(), port)
	return endpoints{
		host:   u.Hostname(),
		socket: "wss://" + hostport + socketPath,
		http:   "https://" + hostport,
	}, nil
}
