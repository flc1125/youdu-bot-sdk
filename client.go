// Package youdubot 提供有度数字员工的 WebSocket 文本通信。
package youdubot

import (
	"context"
	"crypto/tls"
	"errors"
	"math/rand/v2"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/coder/websocket"
)

const (
	default_port    = "7443"
	connection_path = "/cgi/bot/wss"
	connect_timeout = 30 * time.Second
	max_frame_bytes = 1 << 20
	fast_retries    = 10
)

var (
	// ErrAlreadyRun 表示客户端已经启动过，需要创建新客户端才能再次运行。
	ErrAlreadyRun = errors.New("youdubot: client has already run")
	// ErrNotReady 表示机器人尚未完成认证或连接已断开。
	ErrNotReady = errors.New("youdubot: client is not authenticated")
	// ErrMessageBufferFull 表示消息未被及时消费，客户端已中止当前连接。
	ErrMessageBufferFull = errors.New("youdubot: message buffer is full")
)

// Config 保存数字员工凭证和连接选项。
type Config struct {
	// Host 支持域名或 IP，可带端口，默认端口为 7443。
	Host   string
	BotID  string
	Secret string

	// TLSConfig 可为企业自有 CA 设置 RootCAs，默认使用系统信任和主机名校验。
	TLSConfig *tls.Config
	// HeartbeatInterval 默认每 30 秒发送一次 WebSocket Ping。
	HeartbeatInterval time.Duration
	// PongTimeout 默认等待 Pong 15 秒。
	PongTimeout time.Duration
	// AckTimeout 默认给每次文本发送和等待 ACK 合计 5 秒。
	AckTimeout time.Duration
	// MessageBuffer 默认缓冲 128 条待消费消息。
	MessageBuffer int
}

// Status 是连接状态快照，BotGID 为最近一次认证取得的机器人用户 ID。
type Status struct {
	Ready     bool
	BotGID    string
	LastError error
}

// Client 管理一个 Bot ID 的长连接。通过 Run 启动并用其 context 停止。
type Client struct {
	config   Config
	endpoint string
	http     *http.Client
	messages chan Message

	mu      sync.Mutex
	started bool
	active  *session
	status  Status
	endErr  error
	changed chan struct{}
}

// NewClient 校验配置并创建客户端，网络连接由 Run 建立。
func NewClient(config Config) (*Client, error) {
	endpoint, err := websocketURL(config.Host)
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(config.BotID) == "" || strings.TrimSpace(config.Secret) == "" {
		return nil, errors.New("youdubot: BotID and Secret are required")
	}
	if config.HeartbeatInterval < 0 || config.PongTimeout < 0 || config.AckTimeout < 0 || config.MessageBuffer < 0 {
		return nil, errors.New("youdubot: timeouts and buffer capacity must not be negative")
	}
	if config.HeartbeatInterval == 0 {
		config.HeartbeatInterval = 30 * time.Second
	}
	if config.PongTimeout == 0 {
		config.PongTimeout = 15 * time.Second
	}
	if config.AckTimeout == 0 {
		config.AckTimeout = 5 * time.Second
	}
	if config.MessageBuffer == 0 {
		config.MessageBuffer = 128
	}

	transport := &http.Transport{
		Proxy:               http.ProxyFromEnvironment,
		TLSHandshakeTimeout: connect_timeout,
	}
	if config.TLSConfig != nil {
		transport.TLSClientConfig = config.TLSConfig.Clone()
	}
	return &Client{
		config:   config,
		endpoint: endpoint,
		http: &http.Client{
			Transport: transport,
			CheckRedirect: func(_ *http.Request, _ []*http.Request) error {
				return http.ErrUseLastResponse
			},
		},
		messages: make(chan Message, config.MessageBuffer),
		changed:  make(chan struct{}),
	}, nil
}

func websocketURL(host string) (string, error) {
	host = strings.TrimSpace(host)
	if net.ParseIP(host) != nil {
		host = net.JoinHostPort(host, default_port)
	}
	endpoint, err := url.Parse("wss://" + host)
	if err != nil || endpoint.Hostname() == "" || endpoint.User != nil || endpoint.Path != "" ||
		endpoint.ForceQuery || endpoint.RawQuery != "" || strings.Contains(host, "#") {
		return "", errors.New("youdubot: Host must be a DNS name or IP with an optional port")
	}
	port := endpoint.Port()
	if port == "" && !strings.HasSuffix(host, ":") {
		port = default_port
	}
	portNumber, err := strconv.ParseUint(port, 10, 16)
	if err != nil || portNumber == 0 {
		return "", errors.New("youdubot: invalid port")
	}
	endpoint.Host = net.JoinHostPort(endpoint.Hostname(), port)
	endpoint.Path = connection_path
	return endpoint.String(), nil
}

// Messages 返回收到的文本消息。调用方应持续消费，Run 结束后通道关闭。
func (c *Client) Messages() <-chan Message {
	return c.messages
}

// Status 返回连接是否已认证、机器人用户 ID 和最近一次连接错误。
func (c *Client) Status() Status {
	c.mu.Lock()
	defer c.mu.Unlock()
	status := c.status
	status.Ready = c.active != nil && c.active.ctx.Err() == nil
	return status
}

// WaitReady 等待认证成功并返回机器人用户 ID。有度未返回 gid 时该值为空。
func (c *Client) WaitReady(ctx context.Context) (string, error) {
	for ctx.Err() == nil {
		c.mu.Lock()
		active, endErr, changed := c.active, c.endErr, c.changed
		c.mu.Unlock()
		if active != nil && active.ctx.Err() == nil {
			return string(active.auth.GID), nil
		}
		if endErr != nil {
			return "", endErr
		}
		select {
		case <-changed:
		case <-ctx.Done():
		}
	}
	return "", ctx.Err()
}

// Run 认证并维持连接，直到 context 取消或有度明确拒绝认证。
func (c *Client) Run(ctx context.Context) (runErr error) {
	c.mu.Lock()
	if c.started {
		c.mu.Unlock()
		return ErrAlreadyRun
	}
	c.started = true
	c.mu.Unlock()

	defer func() {
		c.mu.Lock()
		c.active = nil
		c.endErr = runErr
		close(c.changed)
		close(c.messages)
		c.mu.Unlock()
		c.http.CloseIdleConnections()
	}()

	var previous authentication
	attempt := 0
	for ctx.Err() == nil {
		active, early, err := c.connect(ctx, previous)
		if err == nil {
			previous = active.auth
			attempt = 0
			c.update(active, nil)
			err = c.runSession(active, early)
		}
		if ctx.Err() != nil {
			break
		}
		c.update(nil, err)
		if protocolErr, ok := errors.AsType[*ProtocolError](err); ok {
			if protocolErr.Code == code_auth_failed {
				return err
			}
			if active == nil || protocolErr.Code == code_token_invalid {
				previous.Token = ""
			}
		}
		if err := waitRetry(ctx, attempt); err != nil {
			return err
		}
		attempt = min(attempt+1, fast_retries)
	}
	return ctx.Err()
}

func waitRetry(ctx context.Context, attempt int) error {
	delay := min(30*time.Second, time.Second<<attempt)
	if attempt >= fast_retries {
		// 避免有度长时间离线时，多个客户端持续以高频率同时重连。
		delay = 4*time.Minute + rand.N(2*time.Minute)
	}
	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

func (c *Client) update(active *session, err error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.active = active
	c.status.LastError = err
	if active != nil {
		c.status.BotGID = string(active.auth.GID)
	}
	close(c.changed)
	c.changed = make(chan struct{})
}

func (c *Client) currentSession() (*session, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.active == nil || c.active.ctx.Err() != nil {
		return nil, ErrNotReady
	}
	return c.active, nil
}

func closeSocket(conn *websocket.Conn) error {
	err := conn.CloseNow()
	if errors.Is(err, net.ErrClosed) {
		return nil
	}
	return err
}
