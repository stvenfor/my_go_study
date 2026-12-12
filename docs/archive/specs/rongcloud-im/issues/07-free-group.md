---
status: archived
owner: backend
last-reviewed: 2026-12-12
supersedes: -
---

# 07 — 自由群（群主制）

**What to build:** 用户可创建与门店无关的自由群；仅群主可邀请、踢人、解散；成员可自行退群；群内可不互为好友仍能发言。

**Blocked by:** 01 — IM 真连（Token + 连接）；02 — 单聊文本 + 会话列表

**Status:** done

- [x] 创建自由群成功且创建者为群主
- [x] 仅群主邀请 / 踢人 / 解散；非群主操作被拒绝
- [x] 成员可退群；退群后不再收到该群消息（以融云成员状态为准）
- [x] Flutter 有可用的建群/管理入口；相关 usecase 缝有测试
