---
status: active
owner: backend
last-reviewed: 2026-12-12
supersedes: -
---

# 融云 IM 联调与配置

ADR：Go `docs/adr/0017`、`0018`；Flutter `docs/adr/0012`。Spec：`docs/archive/specs/rongcloud-im/rongcloud-im-spec.md`。

## 凭据

| 项 | 落点 |
|----|------|
| App Key | Flutter：`--dart-define=RONG_APP_KEY=...` 或 `EnvConfig.rongAppKey`（测试/预发默认 lab Key） |
| App Secret | Go：`.env` / `.env.local` → `RONGCLOUD_APP_SECRET`（勿进客户端） |
| API 域名 | 国内默认 `https://api.rong-api.com`；可选 `RONGCLOUD_API_BASE_URL` |

未配置或 App Key 含 `PLACEHOLDER`、或 `USE_MOCK_IM=true` 时，Flutter 走 Mock Engine。测试/预发默认真连；线上仍需配置真实 App Key。

`make lan-up`（Docker）需在 `.env.local` 写 `RONGCLOUD_APP_KEY` / `RONGCLOUD_APP_SECRET`，由 compose 注入容器；日志应出现「融云 IM 服务端已配置」。

## 主要 API（SessionAuth）

- `POST /api/v1/im/session` 无需请求体。成功为 HTTP 200，envelope 的 `code=0`，`data` 含字符串 `user_id`、`token` 和 `expires_in_seconds: 0`。融云 userId 取当前 App 会话的业务 UUID，签发时同步昵称及 HTTP(S) 头像。未配置返回 503，上游失败返回 502。
- `GET /api/v1/im/users/profile?user_ids=` → `{ items: [{ user_id, display_name, avatar_url, ... }] }`（会话列表昵称/头像）
- `GET /api/v1/im/users/search?q=`
- `GET /api/v1/im/friends` · `GET /api/v1/im/friends/requests`（收件箱）· `POST /api/v1/im/friends/requests` · `POST .../requests/:id/respond`
- `GET /api/v1/im/private/admission?peer_user_id=`
- `POST /api/v1/im/groups/free` · invite/kick/quit/dismiss
- `POST /api/v1/im/groups/store/sync` `{ store_id }`
- `POST /api/v1/im/messages/backup` `{ events: [...] }`

## Item #8 本机三账号联调

在 Go 工作区根目录首次创建本任务专用容器，并编译 API。数据库、Redis 和 API 只监听宿主机回环地址。

```bash
POSTGRES_PASSWORD=item8-local-postgres docker run -d --name item8-rongcloud-pg \
  -p 127.0.0.1:15483:5432 -e POSTGRES_DB=item8_rongcloud -e POSTGRES_PASSWORD postgres:16-alpine
docker run -d --name item8-rongcloud-redis -p 127.0.0.1:16383:6379 redis:7-alpine
docker exec item8-rongcloud-pg pg_isready -U postgres -d item8_rongcloud
mkdir -p tmp/item8-rongcloud
GOTOOLCHAIN=go1.25.0 go -C app build -o ../tmp/item8-rongcloud/api ./cmd/api
env -i PATH="$PATH" bash scripts/item8-rongcloud-serve.sh seed
```

等 `http://127.0.0.1:18088/health` 返回 200，在另一个终端运行 `python3 scripts/item8-rongcloud-accounts.py seed`。测试用户名为 `item8-im-alice@example.test`、`item8-im-bob@example.test` 和 `item8-im-carol@example.test`。在本机的 `tmp/item8-rongcloud/accounts.json` 读取登录密码及账号 UUID，该文件权限为 0600，受 Git 忽略。保留本机文件和原容器，重跑会复用三个账号。

停止 seed API，再用 `env -i PATH="$PATH" bash scripts/item8-rongcloud-serve.sh real` 启动。启动脚本从 Git 公共目录下的 `rongcloud.local.env` 加载 `RONGCLOUD_APP_KEY` 和 `RONGCLOUD_APP_SECRET`，使用国内 HTTPS 主域名 `api.rong-api.com`。以下命令先比对隔离库中的三个账号和本机记录，再走常规登录并对每个身份签发两次。它只输出账号名、HTTP 状态和断言结果。单设备机制会替换同一账号在移动端的会话，先跑验证再进行移动端联调。

```bash
python3 scripts/item8-rongcloud-accounts.py verify
```

- 登录 `POST /api/v1/user/login`，JSON 传 `username`（邮箱）、`password`、`device_id`、`platform`（`android` 或 `ios`）。后续业务请求传 `Authorization: Bearer <data.token>`、`X-Session-ID: <data.session_id>` 和登录时的 `X-Device-ID`。
- 私聊使用对方登录返回的 `data.user.user_id`。好友页可用这个 UUID 调 `GET /api/v1/im/users/search?q=<对方UUID>`，结果中 `data.items[].user_id` 是私聊目标 ID。
- Android 真机或已连接的 Android 模拟器，用 `adb -s <设备序列号> reverse tcp:8080 tcp:18088`，Flutter 用 `--dart-define=APP_ENV=test --dart-define=BACKEND_HOST=127.0.0.1 --dart-define=USE_MOCK_IM=false`。客户端 App Key 须与服务端同一应用，按自身本机 Flutter 配置提供。联调结束可用 `adb -s <设备序列号> reverse --remove tcp:8080` 移除映射。
- iOS 模拟器的测试环境访问宿主 `127.0.0.1:8080`。若端口可用，可用本机回环 TCP 转发到 `127.0.0.1:18088`。该启动脚本面向本机回环联调。
- 结束时在 API 终端按 Ctrl+C，再执行 `docker stop item8-rongcloud-pg item8-rongcloud-redis`。下次用 `docker start item8-rongcloud-pg item8-rongcloud-redis`，随后启动 real API。

## 边界

- 聊天消息客户端直连融云；不经 Realtime WS / SSE。
- 头像/昵称以业务 `users` 表为准；BFF 批量下发；`data:` 头像不同步到融云（仅 http/https）。
- AI 小石头仍走 SSE（Flutter ADR 0005）。
- 离线推送（融云推送 vs JPush）单独立项，本程序不挡主线。

## 验收清单（最低）

1. Go：配置 Secret 后，已登录调用 `/im/session` 拿到 token；缺配置返回「融云未配置」。
2. Flutter：调试页 `useMockIm=false`，连接成功；登出断开。
3. 会话列表标题/头像来自 `/im/users/profile`（非 picsum Mock）。
4. 两台已登录账号（已知 UUID）可单聊文本/图片/语音；会话列表来自 SDK（非 Mock 种子）。
5. 好友搜索手机号 → 申请 → 同意 → 可开单聊；非好友 admission=false。
6. 备份 flush 后业务库有记录且 message_uid 幂等。
7. 门店：入店/切店/登录补拉自动 Ensure；离店 Remove；自由群：好友页「建群」+ 群聊「…」邀请/退群/解散。

## 跑测

```bash
# Go
cd my_go_study
go test ./pkg/rongcloud/ ./internal/im/ -count=1 -run 'ImSession|ImFriend|ImGroup|ImBackup|GetToken'
go build -o /dev/null ./cmd/api

# Flutter
cd my_ai_project
dart analyze components/rongcloud_im/lib commons/core/lib/env features/chat/lib/chat/repository
```
