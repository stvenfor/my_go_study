---
status: archived
owner: backend
last-reviewed: 2026-12-12
supersedes: -
---

# 01 — 积分账本 + 每日签到（含我的入口）

**What to build:** 已登录用户从「我的」右上角第二个日历图标进入签到页，能完成当日签到并看到积分余额与日历签到态；同一上海自然日不能重复签到；普通日 +5、连签第 3 日当日共 10、第 7 日共 20。首页「生活服务」只 toast「生活服务即将上线」。本票不做每日弹窗、成长任务领取、商城积分支付。

**Blocked by:** None — can start immediately

**Status:** done

- [x] Points 账本与签到持久化（`wys_` 前缀）；账号全局余额；SessionAuth API 可查余额/今日状态并可 POST 签到
- [x] 签到按 `Asia/Shanghai` 日界；重复签到被拒且不重复入账；连签 3/7 日分值符合规格常量
- [x] Points usecase 缝有自动化测试锁住上述行为（可用固定时钟）
- [x] Flutter：日历入口进入签到页（承接原签到商城路由）；页内可真签到并只展示「积分」；未登录进页引导登录
- [x] 首页「生活服务」→ toast「生活服务即将上线」，不再进入签到页
