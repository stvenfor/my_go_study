---
status: archived
owner: backend
last-reviewed: 2026-12-12
supersedes: -
---

# 04 — 双向好友 + 单聊准入

**What to build:** 用户可用手机号或业务 UUID 搜索他人并发起好友申请；对方同意后成为好友，可从好友列表开单聊；非好友不能开单聊。群内发言不要求互为好友。

**Blocked by:** 01 — IM 真连（Token + 连接）；02 — 单聊文本 + 会话列表

**Status:** done

- [x] 搜索手机号 / UUID → 发起申请；同意 / 拒绝（或忽略）行为正确
- [x] 好友列表可打开单聊；非好友打开单聊被拒绝（客户端 + 必要的服务端校验）
- [x] Friend 占位页变为可用流程；未登录引导登录
- [x] Friend/相关 usecase 缝有自动化测试覆盖申请与准入
