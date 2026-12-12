---
status: active
owner: backend
last-reviewed: 2026-12-12
supersedes: -
---

# 指南

面向「第一次读这份代码」和「要跟 Flutter 仓一起改」的场景。

| 文档 | 用途 |
|------|------|
| [auth-beginner-walkthrough.md](auth-beginner-walkthrough.md) | 认证：登录 → session → 中间件 → 上下文 |
| [transactions-beginner-walkthrough.md](transactions-beginner-walkthrough.md) | 收支 API：表 / 接口 / ES 同步 |
| [realtime-beginner-walkthrough.md](realtime-beginner-walkthrough.md) | 实时：ticket → WS → 扇出 |
| [coding-playbook-dual-repo.md](coding-playbook-dual-repo.md) | 双仓 8 步编码流程（含提示词与坑） |
| [gin-http-vs-grpc.md](gin-http-vs-grpc.md) | Gin HTTP 与 gRPC 概念对比、什么时候用哪个 |
| [analytics-flutter-trial.md](analytics-flutter-trial.md) | 数据分析 gRPC 联调（proto → Flutter） |
| [lan-ops-abc-beginner.md](lan-ops-abc-beginner.md) | Docker 联调运维 A/B/C：Flutter 对齐 / 改码生效 / 排障 |

## 推荐阅读顺序

```text
1. ../../README.md                  仓库入口 + 五分钟上手
2. ../architecture/overview.md      分层与装配
3. auth-beginner-walkthrough.md     认证（几乎所有接口都依赖）
4. ../domains/README.md             挑你要改的域
5. coding-playbook-dual-repo.md     真要动手时的流程
```
