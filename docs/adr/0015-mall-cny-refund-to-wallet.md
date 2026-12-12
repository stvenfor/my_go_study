---
status: accepted
owner: backend
last-reviewed: 2026-11-27
supersedes: -
---

# Mall CNY refunds credit the cash wallet

Status: **Superseded by [`0020-mall-original-channel-refund.md`](./0020-mall-original-channel-refund.md)**（2026-11-25 人批）。
保留原文以说明当时的取舍理由；注意 0015 **只裁定资金去向，从未涉及库存回补**——后者另见（待批的）0021。

When a mall order has already taken CNY (Alipay/WeChat/IAP/balance) and payment fails or the buyer cancels, that CNY is credited to the account **cash wallet**, not returned to the original PSP channel. Local-sim has no real PSP reverse; routing refunds into the wallet keeps one clear ledger and matches how points already restore on cancel. Rejected for this phase: original-channel refunds and withdraw-to-card.
