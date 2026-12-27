# wechat-notify

![CI](https://github.com/onewesong/wechat-notify/actions/workflows/ci.yml/badge.svg)
![Release](https://img.shields.io/github/v/release/onewesong/wechat-notify)
![Docker Image](https://img.shields.io/badge/ghcr.io-onewesong%2Fwechat--notify-blue)
![License](https://img.shields.io/github/license/onewesong/wechat-notify)

把微信 iLink 机器人通道封装成 **企业微信机器人 Webhook 兼容** 的通知服务：一条 curl 就能把消息推到微信。Go 单二进制 + 内嵌 Web 管理后台，前后端分离但无需单独部署前端。

> English: a self-hosted WeChat notification gateway exposing a WeCom-compatible webhook, with an embedded React admin UI, multiple API keys, per-key message prefixes, rate limiting and configurable message history.

## 特性

- **双端口、单进程**：Admin 后台与 Webhook API 各占一个独立 listener 与 mux，公网 Webhook 流量在代码层面摸不到管理接口
- **Go 内嵌 Web**：前端构建产物通过 `//go:embed` 打进二进制，`go build` / 部署都不需要 Node.js
- **多 API Key**：创建、停用、轮换、删除；只存 SHA-256 摘要，明文仅创建时显示一次
- **每 Key 消息前缀**：如 `[告警] `，服务端注入，调用方零改动；可配分隔符
- **企微 Webhook 兼容**：`POST /cgi-bin/webhook/send?key=...` + `{"msgtype":"text","text":{"content":"..."}}`，现有脚本换个域名即可复用
- **MCP 接入**：Webhook 端口上的 `/mcp`（Streamable HTTP），只暴露 `send_wechat_message` 一个工具，内部转发到同一个 Webhook API；用**同一把 API Key** 鉴权并绑定身份（前缀、限流、记录完全一致）
- **消息记录可选**：全局开关 + 每 Key 开关 + 保留条数上限，写入时自动裁剪
- **Web 测试推送**：后台选 Key 填内容直接发，实时看微信返回的 errcode
- **扫码登录 + 会话保活**：无缓存登录态时自动生成二维码（终端 ASCII / PNG / 后台页面），`getupdates` 长轮询刷新 `context_token`，会话超时自动重新扫码

## 架构

```
 调用方 ──► Webhook 域名（公网，仅靠 API Key 鉴权）
                POST /cgi-bin/webhook/send?key=...
                POST /mcp   （MCP Streamable HTTP，同一把 key）
                        │ 反向代理 / Tunnel
 管理员 ──► Admin 域名（SSO / Access 仅本人）
                        │
        ┌───────────────┴────────────────┐
        ▼                                ▼
  Admin : 127.0.0.1:9478         Webhook : 127.0.0.1:9479
  go:embed 前端 + /api/*          /cgi-bin/webhook/send + /mcp
                                        │ 进程内转发
                                        ▼
                                   webhook send handler
        └──────────── 同一个 Go 进程 ────────────┘
          ├─ internal/ilink   登录 / 保活 / sendmessage
          ├─ internal/markdown 可选的 Markdown → 纯文本降级排版
          ├─ internal/store   SQLite: keys / messages / settings
          ├─ data/state.json  微信登录缓存（600）
          └─ data/notify.db   业务数据
```

目录：`cmd/server`（入口）、`internal/{ilink,markdown,store,admin,webhook,mcp}`、`web/`（Vite + React + TS 前端源码）、`web/dist`（构建产物，已入库供 embed）、根 `embed.go`。

## 安装

### 一键安装二进制（Linux / macOS / Windows）

自动按系统与架构下载最新 Release，并校验 `checksums.txt`：

```bash
curl -fsSL https://raw.githubusercontent.com/onewesong/wechat-notify/main/install.sh | sh
# 指定版本或安装目录：
curl -fsSL https://raw.githubusercontent.com/onewesong/wechat-notify/main/install.sh | VERSION=v1.1.1 BINDIR="$HOME/.local/bin" sh
```

### Docker / Docker Compose

镜像发布在 GitHub Container Registry：`ghcr.io/onewesong/wechat-notify`（`linux/amd64` + `linux/arm64`，约 20 MB）。

```bash
docker run --rm -p 127.0.0.1:9478:9478 -p 127.0.0.1:9479:9479 \
  -v "$PWD/data:/data" ghcr.io/onewesong/wechat-notify:latest
```

或在仓库根目录用 `docker compose up -d --build`（见 `docker-compose.yml`）。容器内默认 `ADMIN_ADDR=0.0.0.0:9478`、`WEBHOOK_ADDR=0.0.0.0:9479`、`NOTIFY_DATA=/data`、`TZ=Asia/Shanghai`；`/data` 持久化 `notify.db` 与 `state.json`。**Admin 端口切勿直接暴露公网**，只绑回环并在外层挂 SSO/Access 或设置 `ADMIN_TOKEN`；Docker 部署首次扫码请打开 `http://127.0.0.1:9478/login/qr.png` 或后台「登录状态」页。

镜像标签策略：push `main` → `edge`、`sha-<shortsha>`；push tag `vX.Y.Z` → `X.Y.Z`、`X.Y`、`X`、`latest`。

### 源码构建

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
| `markdown` | `{"msgtype":"markdown","markdown":{"content":"..."}}` | 默认按原文透传，由微信客户端原生渲染；可选开启服务端纯文本排版 |
| `image` | `{"msgtype":"image","image":{"base64":"...","md5":"..."}}` 或 `{"image":{"url":"..."}}` | 图片（PNG/JPEG/GIF/WEBP），支持企微 `base64`+`md5` 或公网 URL |
| `file` | `{"msgtype":"file","file":{"url":"...","file_name":"..."}}` 或 `{"file":{"base64":"...","file_name":"..."}}` | 文件附件；企业微信 `media_id` 不适用，请改用 `url`/`base64` |
| `video` | `{"msgtype":"video","video":{"url":"..."}}` 或 `{"video":{"base64":"..."}}` | 视频（MP4/MOV） |

三种媒体类型都走 iLink 的 `getuploadurl` → CDN AES-128-ECB 上传 → `sendmessage`，上限 20 MiB；若该 Key 配了前缀，会先发一条带前缀的说明文字再发媒体，历史记录只存描述（如 `[图片] photo.png (26688 B)`），不存 base64。媒体 URL 仅允许公网 http/https，内建 SSRF 防护，拦截回环、私网、链路本地（含 `169.254.169.254`）与 CGNAT 地址，最多 3 次重定向。

```bash
# 图片（企微兼容 base64 + 可选 md5；也接受 data:image/png;base64,...）
curl -X POST 'https://wx-hook.example.com/cgi-bin/webhook/send?key=<API_KEY>' \
  -H 'Content-Type: application/json' \
  -d '{"msgtype":"image","image":{"base64":"<BASE64>","md5":"<MD5>"}}'

# 文件 / 视频（公网 URL）
curl -X POST 'https://wx-hook.example.com/cgi-bin/webhook/send?key=<API_KEY>' \
  -H 'Content-Type: application/json' \
  -d '{"msgtype":"file","file":{"url":"https://example.com/report.pdf","file_name":"report.pdf"}}'
```

### Markdown 支持说明

微信客户端对收到的文本会**原生渲染 Markdown 子集**（2026-12-27 在微信 ClawBot / iLink 通道截图实测）：

| 语法 | 微信实际效果 |
|---|---|
| `**加粗**` | 真加粗 |
| `` `行内代码` `` | 灰底代码样式 |
| `[文字](url)` | 可点击蓝色链接，只显示文字 |
| `- 列表` | 圆点列表 |
| `> 引用` | 左侧引用竖线 |
| ```` ```lang ... ``` ```` | 代码块卡片（语言标签 + 复制按钮） |
| GFM 表格 | 渲染成表格（列对齐 + 分隔线） |
| `---` | 分割线 |
| `## 二级标题`（行首） | 去掉 `##`，但**不放大字号**；若前面有 Key 前缀，`#` 不在行首则原样显示 `#` |
| `*斜体*`、`~~删除线~~` | 标记被去掉，但无斜体/删除线样式 |

建议用 `**加粗**` 作强调，不要依赖 `#` 标题与斜体/删除线。因此 `text` 和 `markdown` 默认都原样发送，不经过服务端改写，保留微信原生富文本效果；如需把 `#` 标题、表格、任务列表等压成纯文本排版，可在后台开启 `markdown_render`（默认关闭），由 `internal/markdown` 做降级转换：标题去掉 `#` 并加 `▍`、列表 `• `、任务 `☑/☐`、引用 `▎ `、代码块 `代码（语言）`、表格按列宽对齐等；前缀在渲染之后注入。

响应恒为 HTTP 200 + `{"errcode":0,"errmsg":"ok"}`（与企业微信机器人一致，便于脚本判断 errcode）：

| errcode | 含义 |
|---|---|
| `0` | 成功 |
| `40001` | 缺失 / 无效 / 已停用 API Key |
| `40003` | 参数错误（JSON、msgtype、空 content、媒体格式/大小/md5/URL 不合法） |
| `45009` | 触发该 Key 的每分钟限流 |
| `50001` | 微信会话失效，已自动重新发起扫码 |
| `50002` | 暂无会话上下文（需先给机器人发一条消息） |
| `50003` | 上游网络 / 微信返回错误（含 `ret != 0`，如 `ret=-2 prepare failed`） |

每个 Key 独立限流（默认 10 次/分钟，可在后台改）。

## MCP 接入（Streamable HTTP）

端点 `POST /mcp` 与 Webhook 共用同一个 listener（默认 `127.0.0.1:9479`），无需额外端口或 Access 配置。实现是**无状态**的 Streamable HTTP：每个请求返回单个 JSON-RPC 对象（`application/json`），不提供独立 SSE 流（GET 返回 405），不支持会话，`Mcp-Session-Id` 会被忽略。协议版本支持 `2025-06-18` 与 `2025-03-26`。

**鉴权与身份绑定**：所有 MCP 请求（包括 `initialize` 和 `tools/list`）都必须携带有效且启用的 API Key，取值方式与 Webhook 完全相同 —— `?key=`、`X-API-Key` 或 `Authorization: Bearer`。服务端解析出同一条 `api_keys` 记录作为身份；工具调用在进程内构造企微格式请求体，带上这把 key 交给 `/cgi-bin/webhook/send` 处理，因此**前缀注入、每分钟限流、消息记录与来源 IP、错误码全部与直接调 Webhook 一致**。无效 key 返回 HTTP 401 + JSON-RPC `-32001`。

客户端配置示例（如 `~/.workbuddy/mcp.json`、Claude Desktop、Cursor 等支持 `url` + `headers` 的客户端）：

```json
{
  "mcpServers": {
    "wechat-notify": {
      "url": "https://wx-hook.example.com/mcp",
      "headers": { "Authorization": "Bearer <API_KEY>" }
    }
  }
}
```

可用方法：`initialize`、`notifications/initialized`（返回 202 空体）、`ping`、`tools/list`、`tools/call`。`initialize` 的 `instructions` 会回显当前 Key 的名称与 id；`capabilities` 只声明 `tools`（无 `resources` / `prompts` / `logging`），其它方法一律返回 `-32601 Method not found`。

唯一工具 `send_wechat_message`：

| 参数 | 类型 | 说明 |
|---|---|---|
| `msgtype` | `text` / `markdown` / `image` / `file` / `video` | 默认 `text`；markdown 默认原文透传，由微信原生渲染（可选 `markdown_render` 降级排版） |
| `content` | string（文本必填） | 文本/markdown 内容，服务端按 Key 配置注入前缀 |
| `media_url` | string（媒体二选一） | 公网 http/https 媒体地址（私网/回环被拦截） |
| `media_base64` | string（媒体二选一） | Base64 媒体内容（接受 data URI） |
| `file_name` | string（可选） | 文件/视频显示名，URL 时自动推断 |
| `md5` | string（可选） | 媒体十六进制 MD5 校验 |

返回 `content[0].text` 与 `structuredContent` 均为 `{"errcode":0,"errmsg":"ok"}`；非 0 时 `isError: true`。未知工具、空 content、非法 msgtype 或媒体参数返回 `-32602`；媒体格式/下载失败经 Webhook 层映射为 `40003`。

```bash
curl -s -X POST 'https://wx-hook.example.com/mcp' \
  -H 'Content-Type: application/json' \
  -H 'Accept: application/json, text/event-stream' \
  -H 'Authorization: Bearer <API_KEY>' \
  -d '{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"send_wechat_message","arguments":{"content":"来自 MCP 的通知"}}}'
```

**能力边界**：MCP 层不持有管理后台的 handler，也不直接调用密钥管理/设置/历史接口，`tools/call` 只会以固定路径 `/cgi-bin/webhook/send` 调用 Webhook mux；`resources/*`、`prompts/*`、`logging/*` 与任何 `/api/*` 都不可达。为防 DNS rebinding，带 `Origin` 的请求默认只允许 localhost/127.0.0.1，其它来源需通过 `MCP_ALLOWED_ORIGINS`（逗号分隔）显式登记。若经 Cloudflare 接入，客户端需带正常的 `User-Agent`（实测无 UA/默认 urllib UA 会被 WAF 以 Error 1010 拦截，设置自定义 UA 后正常）。

## 管理后台

`GET /api/status`、`GET/POST /api/keys`、`PATCH|DELETE /api/keys/{id}`、`POST /api/keys/{id}/rotate`、`POST /api/test`、`GET|DELETE /api/messages`、`GET|PATCH /api/settings`、`POST /api/login/refresh`、`GET /login/qr.png`。

设置项：`record_enabled`（是否记录）、`max_records`（保留上限，0 = 不保留）、`default_rate_limit`、`prefix_separator`（前缀与内容之间的分隔符）、`webhook_public_url`（仅用于后台展示调用示例）、`markdown_render`（默认关闭；开启时把 `msgtype=markdown` 降级转换为微信可读纯文本排版）。「测试推送」页可选 `text` / `markdown` 并查看最终发出的内容。

## 微信斜杠命令

在微信里直接给机器人发以 `/` 开头的消息即可操作。通道绑定扫码登录的本人微信，因此不做身份/权限分层；回复会沿当前会话 `context_token` 发回。

| 命令 | 说明 |
|---|---|
| `/help` | 查看命令菜单 |
| `/ping` | 连通性检查（含版本与登录状态） |
| `/status` | 登录状态、会话上下文数、Key 与消息条数 |
| `/list` | 列出所有 API Key（不回显明文；兼容 `/keys`） |
| `/add <名称> [--prefix 前缀] [--limit N] [--no-record] [--note 备注]` | 新建 Key，明文仅显示一次（兼容 `/addkey`） |

轮换、前缀/限流修改、启停、删除 Key 以及全局设置都放在 Web 管理后台，不通过微信命令暴露。

## 配置参数

| flag | 环境变量 | 默认 | 说明 |
|---|---|---|---|
| `--admin-addr` | `ADMIN_ADDR` | `127.0.0.1:9478` | 管理后台，只绑 loopback |
| `--webhook-addr` | `WEBHOOK_ADDR` | `127.0.0.1:9479` | Webhook API |
| `--data` | `NOTIFY_DATA` | `./data` | 数据目录（建议 0700） |
| `--admin-token` | `ADMIN_TOKEN` | 空 | 可选管理令牌；空时由外层网关鉴权 |
| — | `MCP_ALLOWED_ORIGINS` | 空 | 额外允许的 MCP `Origin`（逗号分隔）；默认已允许 localhost/127.0.0.1 |

例：`ADMIN_ADDR=127.0.0.1:9480 WEBHOOK_ADDR=127.0.0.1:9481 ./bin/wechat-notify --data /srv/wn/data`

## 公网部署与安全建议

两个域名分别反代到两个端口，**只给 Admin 域名挂 SSO/Cloudflare Access，Webhook 域名不要挂 Access**（否则外部脚本会被登录页拦住，靠 API Key 校验即可）。以 Cloudflare Tunnel 为例：

```yaml
ingress:
  - hostname: wx.example.com
    service: http://localhost:9478      # Access policy: owner only
  - hostname: wx-hook.example.com
    service: http://localhost:9479      # 公网，程序内校验 key；/mcp 同端口
```

- Admin 只绑 `127.0.0.1`；无 Access 的自部署可设 `ADMIN_TOKEN`，前端会提示输入令牌
- `/mcp` 与 Webhook 共用域名与同一把 API Key，不要给它挂 Access（会破坏 MCP 客户端的 Bearer 鉴权），也不要用管理后台的令牌代替 API Key
- 密钥只存 hash，日志与消息记录都不含明文 Key；`data/` 不要提交或公开
- 建议给 Webhook 域名配 WAF/限流；每个 Key 自带分钟级限流
- 用 `make web` 可重新构建前端（需 Node 20+）；CI 会校验 `web/dist` 与源码一致

## 局限与免责

- 底层是微信 **iLink 机器人** 通道（`ilink/bot/*`），本质是「会话内回复」：出站必须携带 `getupdates` 下发的 `context_token`，**不是**微信官方开放平台的模板消息/服务号推送，不保证 7×24 可靠告警
- 会话可能 `-14 session timeout`；程序会自动清缓存并重新扫码，但扫码需要人工参与。生产告警建议同时配一个真正的推送通道（企业微信群机器人、Telegram 等）作为主通道
- 协议字段可能随微信客户端调整；本项目仅供个人自用与学习，请遵守微信相关服务条款，勿用于群发、营销或任何违规用途

## 开发

```bash
make web              # npm install + 前端构建 + 重新编译二进制
make dev              # 前端 dev server（/api 代理到 9478）
make test vet         # Go 检查
make docker-build     # 本地构建镜像（VERSION 可覆盖）
make goreleaser-check # 校验 Release 配置
```

Release 由 GitHub Actions 自动完成：push `v*` tag 时 GoReleaser 发布 `linux/darwin/windows` × `amd64/arm64` 二进制（`tar.gz` / Windows `zip` + `checksums.txt`），同时 `docker/build-push-action` 发布多平台镜像到 GHCR。

## License

MIT
