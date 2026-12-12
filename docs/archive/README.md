---
status: archived
owner: backend
last-reviewed: 2026-12-12
supersedes: -
---

# 归档

**这里的文档不再维护**，只作为历史证据保留。要改结论请写到 `docs/` 下的在用文档，并在新文档
front matter 的 `supersedes` 里指回这里。

| 目录 | 内容 | 篇数 |
|------|------|------|
| [acceptance/](acceptance/) | 验收记录：每个 slice 做完的证据（表 / 接口 / 测试 / 截图说明） | 34 |
| [simplify-r1/](simplify-r1/) | 双端简化第一轮报告（R01 ~ R22 + README） | 24 |
| [simplify-r2/](simplify-r2/) | 双端简化第二轮报告（P2-R01 ~ P2-R22 + CROSS） | 27 |
| [specs/](specs/) | 已落地的特性 spec（原 `.scratch/`，8 个特性 + issues 拆分） | 46 |
| [design/](design/) | 早期设计稿（点赞系统优化） | 1 |
| [debug/](debug/) | 真机调试记录（iOS 局域网） | 1 |
| [analysis/](analysis/) | 竞品差距分析（小红书对标） | 1 |

## 命名约定

- 验收记录：`YYYY-MM-DD-<program>-<slice>.md`
- 简化报告：`R<编号>-<主题>.md`（R1）/ `P2-R<编号>-<主题>.md`（R2）
- spec：`<feature>/<feature>-spec.md` + `<feature>/issues/<编号>-<主题>.md`
