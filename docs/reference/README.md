---
status: active
owner: backend
last-reviewed: 2026-12-12
supersedes: -
---

# 参考

原理笔记、审计结论、需要长期查询的清单。

| 文档 | 用途 |
|------|------|
| [placeholder-inventory.md](placeholder-inventory.md) | **假实现 / 降级路径登记**（五态 + `degraded_path_total` 指标）；改到相关代码先查这里 |
| [money-unit-audit.md](money-unit-audit.md) | 金额单位口径审计：分/元边界、四舍五入 vs 拒绝 |
| [llm-ai-fundamentals.md](llm-ai-fundamentals.md) | LLM / Embedding 基础，用于理解 SSE 与 RAG 实现 |

约定：**新增占位或降级实现必须在 `placeholder-inventory.md` 登记**，并挂对应的 metric 标签，
否则代码评审视为未完成（`.harness/rules/no-silent-accept.md`）。
