---
status: active
owner: backend
last-reviewed: 2026-12-12
supersedes: -
---

# openspec 变更索引

`openspec/changes/<change>/` 是**变更提案**（spec-driven）：`proposal.md`（为什么/改什么）、
`design.md`（怎么做）、`tasks.md`（可勾选任务）、`specs/`（能力契约）。
`tasks.md` 的勾选状态是本表的唯一事实来源（`grep -c '^- \[x\]'` 统计）。

| 变更 | 完成度 | 状态 | 备注 |
|------|--------|------|------|
| `after-sales-zone-mvp` | 12/12 | 已落地 | 售后专区表 + 接口，验收见 `docs/archive/acceptance/` |
| `consolidate-users-table` | 12/12 | 已落地 | `postgres.ConsolidateLocalUsers` |
| `design-mall-schema` | 11/11 | 已落地 | 商城表设计（`wys_mall_*`） |
| `mall-my-orders` | 10/10 | 已落地 | 买家订单列表/详情 |
| `redesign-users-table` | 14/14 | 已落地 | users 表重构 |
| `membership-subscribe-ohos-mvp` | 18/20 | **未完成** | 剩余任务见 `changes/membership-subscribe-ohos-mvp/tasks.md` |
| `community-publish-feed-ux` | 13/16 | **未完成** | 剩余任务见 `changes/community-publish-feed-ux/tasks.md` |
| `community-publish-media-picker` | 11/14 | **未完成** | 剩余任务见 `changes/community-publish-media-picker/tasks.md` |

## 约定

1. 未完成的变更**不要**归档到 `docs/archive/`，它就留在这里当排期。
2. 全部勾完 → 在 `docs/` 下补在用文档（域 / 架构），再把提案标记为已落地并更新本表。
3. 提案里的路径引用同样受 `./scripts/check-docs.sh` 约束。
