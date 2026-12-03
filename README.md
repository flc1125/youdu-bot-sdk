# Youdu Bot SDK for Go

有度数字员工的 Go WebSocket 客户端。支持接收单聊和群聊文本、识别群聊原生 `@`、回复原消息和主动发送文本。客户端负责心跳、断线重连和发送回执。

## 安装

需要 Go 1.26.0 或更高版本，以及支持数字员工长连接的有度服务端。

```sh
go get github.com/flc1125/youdu-bot-sdk
```

导入路径为 `github.com/flc1125/youdu-bot-sdk`，包名为 `youdubot`。

## 跑通第一个回声机器人

按[有度帮助中心的数字员工绑定指南](https://youdu.cn/doc)取得测试机器人的 Bot ID 和 Secret。运行 SDK 的机器需要能够访问有度服务端。`YOUDU_HOST` 填域名或 IP，可带端口，默认端口为 `7443`。客户端会使用 `wss://` 和 `/cgi/bot/wss` 建立连接。

在仓库根目录运行下列命令。替换域名和 Bot ID，并在 `read` 等待时输入 Secret。

```sh
export YOUDU_HOST='youdu.example.com:7443'
export YOUDU_BOT_ID='your-bot-id'
read -rs YOUDU_BOT_SECRET
export YOUDU_BOT_SECRET
go run ./examples/echo
```

向机器人发送私聊文本，或在支持数字员工的测试群里用原生 `@` 提到它，机器人应回复「收到」。用 `Ctrl+C` 停止示例。群聊功能取决于服务端版本及机器人权限。

TLS 默认使用系统信任库并验证主机名。使用企业自有 CA 时，可把 CA 加入运行环境的信任库，或通过 `Config.TLSConfig.RootCAs` 传入证书池。`Host` 应使用证书覆盖的域名或 IP。

## 主动发送

创建客户端后启动 `Run(ctx)`，并持续消费 `Messages()`。主动发送前，用有超时的 `WaitReady(ctx)` 等待认证。单聊的会话 ID 是对方的有度用户 ID，群聊使用群会话 ID。处理收到的消息时也可以直接复用 `message.Chat`。

```go
func notifyGroup(ctx context.Context, client *youdubot.Client, groupID string) error {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()

	if _, err := client.WaitReady(ctx); err != nil {
		return err
	}
	return client.SendText(ctx, youdubot.Chat{
		ID:   groupID,
		Type: youdubot.ChatGroup,
	}, "同步完成")
}
```

## 连接和回执

- 每个客户端管理一个机器人的连接，`Run` 只调用一次。取消它的 context 可以关闭客户端，`Messages()` 会随 `Run` 退出而关闭。服务端明确拒绝认证时，`Run` 返回错误码为 `1101` 的 `*ProtocolError`。
- 持续消费 `Messages()`。默认缓冲 128 条消息，缓冲已满时接收新消息会触发重连。用 `Status()` 查看认证状态、最近取得的机器人用户 ID 和连接错误。如果服务端从未返回机器人用户 ID，`WaitReady` 返回空 ID，群消息的 `Mentioned` 为 `false`。
- 回复引用只在接收原消息的连接上有效。若要多次回复同一条消息，每次等待上一条回复返回后再发送。
- `SendText` 和 `ReplyText` 收到服务端的成功 ACK 后返回 `nil`。默认 ACK 超时为 5 秒，覆盖写入和等待回执。

| 错误 | 处理方式 |
| --- | --- |
| `ErrNotReady` | 客户端尚未认证或正在重连。可用 `WaitReady` 等待恢复。 |
| `ErrReplyExpired` | 原消息属于旧连接。主动发送新消息时可使用 `message.Chat`。 |
| `ErrReplyInFlight` | 同一条消息还有一条回复在等待 ACK。等待前一次调用结束。 |
| `*ProtocolError` | 有度拒绝了请求。通过 `Code` 和 `Message` 查看原因。 |
| `ErrDeliveryUnknown` | 发送已尝试，消息可能已经投递。确认投递结果或评估重复发送的影响后再补发。 |

用 `errors.Is` 判断 `Err…`，用 `errors.AsType[*youdubot.ProtocolError]` 读取服务端错误。

## 测试

默认测试使用本机模拟 WSS 服务，覆盖认证、群聊原生 `@`、收发回执、心跳和重连。

```sh
go test -race ./...
go vet -tags=integration ./...
```

连接真实有度服务端的认证测试需要显式启用 `integration` 标签。设置回声示例中的三个环境变量后运行下面的命令。

```sh
go test -tags=integration -run '^TestLiveAuthentication$' -timeout=1m -count=1 -v .
```

认证通过后，可在专用测试会话中用回声示例检查私聊和群 `@`，用 `SendText` 检查主动发送。临时断开 SDK 与测试服务端之间的连接，恢复后再发一条文本，以检查断线重连。记录有度服务端版本及每项联调结果。

## 协议参考与许可证

本 SDK 采用 [MIT 许可证](LICENSE)。有度数字员工 WebSocket 协议参考了 npm 包 [`@youdu/openclaw-youdu`](https://www.npmjs.com/package/@youdu/openclaw-youdu)。仓库附带[上游 MIT 许可和版权声明](LICENSES/openclaw-youdu.txt)。
