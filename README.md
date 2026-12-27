# wechat-notify

把微信 iLink 机器人通道封装成 **企业微信机器人 Webhook 兼容** 的通知服务：一条 curl 就能把消息推到微信。Go 单二进制 + 内嵌 Web 管理后台，前后端分离但无需单独部署前端。

> English: a self-hosted WeChat notification gateway exposing a WeCom-compatible webhook, with an embedded React admin UI, multiple API keys, per-key message prefixes, rate limiting and configurable message history.

## 特性

- **双端口、单进程**：Admin 后台与 Webhook API 各占一个独立 listener 与 mux，公网 Webhook 流量在代码层面摸不到管理接口
- **Go 内嵌 Web**：前端构建产物通过 `//go:embed` 打进二进制，`go build` / 部署都不需要 Node.js
- **多 API Key**：创建、停用、轮换、删除；只存 SHA-256 摘要，明文仅创建时显示一次
- **每 Key 消息前缀**：如 `[告警] `，服务端注入，调用方零改动；可配分隔符
- **企微 Webhook 兼容**：`POST /cgi-bin/webhook/send?key=...` + `{"msgtype":"text","text":{"content":"..."}}`，现有脚本换个域名即可复用
- **消息记录可选**：全局开关 + 每 Key 开关 + 保留条数上限，写入时自动裁剪
- **Web 测试推送**：后台选 Key 填内容直接发，实时看微信返回的 errcode
- **扫码登录 + 会话保活**：无缓存登录态时自动生成二维码（终端 ASCII / PNG / 后台页面），`getupdates` 长轮询刷新 `context_token`，会话超时自动重新扫码

## 架构

```
 调用方 ──► Webhook 域名（公网，仅靠 API Key 鉴权）
                POST /cgi-bin/webhook/send?key=...
                        │ 反向代理 / Tunnel
 管理员 ──► Admin 域名（SSO / Access 仅本人）
                        │
        ┌───────────────┴────────────────┐
        ▼                                ▼
  Admin : 127.0.0.1:9478         Webhook : 127.0.0.1:9479
  go:embed 前端 + /api/*          仅 webhook 路由
        └──────────── 同一个 Go 进程 ────────────┘
          ├─ internal/ilink   登录 / 保活 / sendmessage
          ├─ internal/store   SQLite: keys / messages / settings
          ├─ data/state.json  微信登录缓存（600）
          └─ data/notify.db   业务数据
```

目录：`cmd/server`（入口）、`internal/{ilink,store,admin,webhook}`、`web/`（Vite + React + TS 前端源码）、`web/dist`（构建产物，已入库供 embed）、根 `embed.go`。

## 快速开始

```bash
git clone https://github.com/onewesong/wechat-notify.git
cd wechat-notify
make build                       # 前端 dist 已入库，无需 Node
mkdir -p data
./bin/wechat-notify              # 默认 admin 9478 / webhook 9479 / data ./
```

首次启动没有 `data/state.json` 时，终端会打印二维码，也可打开 `http://127.0.0.1:9478/login/qr.png` 或后台「登录状态」页扫码。确认后 token 落盘（600），之后重启不用再扫。扫码完成后**先在微信里给机器人发一条消息**，让 `getupdates` 拿到 `context_token`。

打开 `http://127.0.0.1:9478` → 「API Keys」创建一个 Key，复制明文，然后：

```bash
curl -X POST 'http://127.0.0.1:9479/cgi-bin/webhook/send?key=<API_KEY>' \
  -H 'Content-Type: application/json' \
  -d '{"msgtype":"text","text":{"content":"Hello from wechat-notify"}}'
# {"errcode":0,"errmsg":"ok"}
```

## 对外 API（企业微信 Webhook 格式）

`POST /cgi-bin/webhook/send?key=<API_KEY>`（别名 `/webhook/send`），Key 也可用 `X-API-Key` 或 `Authorization: Bearer` 传。

| msgtype | 请求体 | 说明 |
|---|---|---|
| `text` | `{"msgtype":"text","text":{"content":"..."}}` | 文本，前缀注入到 content 前 |
| `markdown` | `{"msgtype":"markdown","markdown":{"content":"..."}}` | 按文本发送（iLink 通道只支持纯文本） |

响应恒为 HTTP 200 + `{"errcode":0,"errmsg":"ok"}`（与企业微信机器人一致，便于脚本判断 errcode）：

| errcode | 含义 |
|---|---|
| `0` | 成功 |
| `40001` | 缺失 / 无效 / 已停用 API Key |
| `40003` | 参数错误（JSON、msgtype、空 content） |
| `45009` | 触发该 Key 的每分钟限流 |
| `50001` | 微信会话失效，已自动重新发起扫码 |
| `50002` | 暂无会话上下文（需先给机器人发一条消息） |
| `50003` | 上游网络 / 微信返回错误 |

每个 Key 独立限流（默认 10 次/分钟，可在后台改）。

## 管理后台

`GET /api/status`、`GET/POST /api/keys`、`PATCH|DELETE /api/keys/{id}`、`POST /api/keys/{id}/rotate`、`POST /api/test`、`GET|DELETE /api/messages`、`GET|PATCH /api/settings`、`POST /api/login/refresh`、`GET /login/qr.png`。

设置项：`record_enabled`（是否记录）、`max_records`（保留上限，0 = 不保留）、`default_rate_limit`、`prefix_separator`（前缀与内容之间的分隔符）、`webhook_public_url`（仅用于后台展示调用示例）。

## 配置参数

| flag | 环境变量 | 默认 | 说明 |
|---|---|---|---|
| `--admin-addr` | `ADMIN_ADDR` | `127.0.0.1:9478` | 管理后台，只绑 loopback |
| `--webhook-addr` | `WEBHOOK_ADDR` | `127.0.0.1:9479` | Webhook API |
| `--data` | `NOTIFY_DATA` | `./data` | 数据目录（建议 0700） |
| `--admin-token` | `ADMIN_TOKEN` | 空 | 可选管理令牌；空时由外层网关鉴权 |

例：`ADMIN_ADDR=127.0.0.1:9480 WEBHOOK_ADDR=127.0.0.1:9481 ./bin/wechat-notify --data /srv/wn/data`

## 公网部署与安全建议

两个域名分别反代到两个端口，**只给 Admin 域名挂 SSO/Cloudflare Access，Webhook 域名不要挂 Access**（否则外部脚本会被登录页拦住，靠 API Key 校验即可）。以 Cloudflare Tunnel 为例：

```yaml
ingress:
  - hostname: wx.example.com
    service: http://localhost:9478      # Access policy: owner only
  - hostname: wx-hook.example.com
    service: http://localhost:9479      # 公网，程序内校验 key
```

- Admin 只绑 `127.0.0.1`；无 Access 的自部署可设 `ADMIN_TOKEN`，前端会提示输入令牌
- 密钥只存 hash，日志与消息记录都不含明文 Key；`data/` 不要提交或公开
- 建议给 Webhook 域名配 WAF/限流；每个 Key 自带分钟级限流
- 用 `make web` 可重新构建前端（需 Node 20+）；CI 会校验 `web/dist` 与源码一致

## 局限与免责

- 底层是微信 **iLink 机器人** 通道（`ilink/bot/*`），本质是「会话内回复」：出站必须携带 `getupdates` 下发的 `context_token`，**不是**微信官方开放平台的模板消息/服务号推送，不保证 7×24 可靠告警
- 会话可能 `-14 session timeout`；程序会自动清缓存并重新扫码，但扫码需要人工参与。生产告警建议同时配一个真正的推送通道（企业微信群机器人、Telegram 等）作为主通道
- 协议字段可能随微信客户端调整；本项目仅供个人自用与学习，请遵守微信相关服务条款，勿用于群发、营销或任何违规用途

## 开发

```bash
make web       # npm install + 前端构建 + 重新编译二进制
make dev       # 前端 dev server（/api 代理到 9478）
make test vet  # Go 检查
```

## License

MIT
