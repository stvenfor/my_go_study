---
status: active
owner: backend
last-reviewed: 2026-12-12
supersedes: -
---

# 业务域

每个业务域 = `app/internal/<domain>/`（`service.go` + `repository*.go` + `router.go`）。
路由由各域实现 `shared.Registrable` 自行挂载，`router.Setup` 只负责遍历（见 [../architecture/overview.md](../architecture/overview.md) §5）。

## 域 → 代码 → 文档

| 域 | 代码 | 文档 |
|----|------|------|
| 权限 / 账号状态 | `app/internal/access` | [../architecture/local-auth-postgres.md](../architecture/local-auth-postgres.md) |
| 首页待办卡 | `app/internal/home` | — |
| 积分 | `app/internal/points` | [cash-wallet-api.md](cash-wallet-api.md)（同钱包口径） |
| 钱包 / 余额 | `app/internal/wallet` | [cash-wallet-api.md](cash-wallet-api.md) |
| 二手车订单 | `app/internal/used_car` | — |
| 新车跟进 | `app/internal/new_car_follow` | [new-car-follow-api.md](new-car-follow-api.md) |
| 售后专区 | `app/internal/after_sales` | [after-sales-zone-api.md](after-sales-zone-api.md) |
| 成交发票 | `app/internal/deal_invoice` | [deal-invoice-api.md](deal-invoice-api.md) |
| 购车计算器 | `app/internal/purchase_calculator` | — |
| 商城 | `app/internal/mall` | [mall-mixed-payment.md](mall-mixed-payment.md) |
| 会员订阅 | `app/internal/membership` | [membership-subscribe-api.md](membership-subscribe-api.md) |
| 支付 | `app/internal/payment` | [mall-mixed-payment.md](mall-mixed-payment.md) |
| 社区动态 | `app/internal/community` | [community-posts-api.md](community-posts-api.md) |
| 文章 / 资讯 | `app/internal/article` | — |
| 短视频 | `app/internal/short_video` | [short-videos-api.md](short-videos-api.md) |
| 收支账本 | `app/internal/transaction` | [../guides/transactions-beginner-walkthrough.md](../guides/transactions-beginner-walkthrough.md) |
| 车友会 | `app/internal/club` | — |
| 音乐 | `app/internal/music` | — |
| 生活服务 | `app/internal/life_service` | — |
| 我的服务 | `app/internal/mine_service` | — |
| 跟读 | `app/internal/transliter` | — |
| 行政区划 | `app/internal/region` | — |
| 设备 / 推送 | `app/internal/device` · `app/internal/repository/postgres`（推送表） | [jpush-integration.md](jpush-integration.md) |
| 融云 IM | `core/rongcloud` + `app/internal/repository/postgres` | [rongcloud-im.md](rongcloud-im.md) |
| 客服 Agent | `app/internal/assistant` + `app/internal/rag` | [cs-agent-eino.md](cs-agent-eino.md) |
| 华为一键登录 | `app/internal/auth`（HuaweiAuth） | [huawei-account-login.md](huawei-account-login.md) |
| 商品 / 订单拆分 | `app/internal/catalog` · `app/internal/order` | [../architecture/overview.md](../architecture/overview.md) §7 |

## 新增一个域的检查清单

1. `app/internal/<domain>/`：`service.go`、`repository.go`、`router.go`（实现 `shared.Registrable`）。
2. 表结构写 `migrations/*.up.sql`，实体放 `model/entity/`，仓储接口放 `model/repository/`。
3. `app/cmd/api` 的 bootstrap 里构造并注册到 `DomainRouters`。
4. 补一篇 `docs/domains/<domain>.md`（表 / 接口 / 口径 / 权限），并在上表加一行。
