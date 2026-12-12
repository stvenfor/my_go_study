---
status: archived
owner: backend
last-reviewed: 2026-12-12
supersedes: -
---

# 02 — 首页每日签到弹窗

**What to build:** 已登录用户在设备本地自然日首次进入首页、且服务端显示当日尚未签到时，看到轻量每日签到弹窗并可在弹窗内完成签到；已签到、未登录、或同日已展示过弹窗时不再弹出。

**Blocked by:** 01 — 积分账本 + 每日签到（含我的入口）

**Status:** done

- [x] 首页在满足条件时展示轻量签到弹窗；可在弹窗内调用签到并成功入账
- [x] 未登录不弹；服务端已签不弹；同日本地已记录「已弹」不弹（频控仿社区公约弹窗，设备本地 `yyyy-MM-dd`）
- [x] 弹窗展示与否的客户端逻辑有小测试或可复现的手工验收步骤（logged out / already checked in / prefs already shown）
