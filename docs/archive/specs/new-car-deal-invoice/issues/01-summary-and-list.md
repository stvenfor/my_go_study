---
status: archived
owner: backend
last-reviewed: 2026-12-12
supersedes: -
---

# 01 — 首页「新车成交」：真摘要 + 真列表

**What to build:** 已登录且有当前店的用户，在首页看到入口文案「新车成交」；点入后顶栏展示真实展示名、门店职务文案、店名、头像，以及本人在当前店的四格统计（已上传/待审核/已通过/未通过）；下方 Tab 列表（全部/待审核/已通过/未通过）展示种子成交发票，可下拉刷新与上拉加载更多。本票不做选客户、选图、提交、重提。

**Blocked by:** None — can start immediately

**Status:** done

- [x] `wys_store_customer` 具备手机号；新建成交发票表；种子含当前店客户与四态各至少一条本人发票
- [x] `GET` 摘要返回人设 + 四格统计；`GET` 列表按 status Tab 与分页过滤，仅当前店且本人上传
- [x] 无当前店时业务读接口失败方式与现有门店业务一致
- [x] usecase 缝有自动化测试锁住统计与列表过滤
- [x] Flutter：首页文案为「新车成交」；列表页顶栏与列表走 BFF，不再用演示常量/Mock 列表
