---
status: archived
owner: backend
last-reviewed: 2026-12-12
supersedes: -
---

# R10 — Deal invoice（Go × Flutter）

| 字段 | 值 |
|------|-----|
| Round | R10 |
| 对照 | [module-parity-go-flutter.md](../../architecture/module-parity-go-flutter.md) |
| Ponytail | 已过滤 |
| 状态 | Done |

## 1. Before：`DealInvoiceMockRepository` 零引用。
## 2. Goals：G1 删除死 mock。
## 3. After：删 `features/settings/.../deal_invoice_mock_repository.dart`。行为不变。

