# Epic — dual-simplify-parity

Program：`plans/2026-09-23-dual-simplify-program.md`

## Backlog

R01→R22 见 `docs/architecture/module-parity-go-flutter.md`；每轮 Slice：`plans/slices/simplify-Rxx-*.md` + 报告 `docs/archive/simplify-r1/Rxx-*.md`。

## 规则

- Ponytail 过滤可修清单
- /simplify 三路只读 → 父聚合 → executor
- 中间不询问；异常 Rework 同轮重做
- 验收文档单写者：conductor（父 Agent）
