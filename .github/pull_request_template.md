## 改了什么

<!-- 一句话说明；关联计划见 plans/slices/<id>.md 或 openspec/changes/<change>/ -->

## 验证证据

- [ ] `go build all`
- [ ] 相关 `go test ./...`（写出包名）
- [ ] `./scripts/check-module-boundaries.sh`
- [ ] `./scripts/check-layer-deps.sh`
- [ ] `make check-secrets`（涉及配置/密钥时）

## 文档

- [ ] 新增/修改的能力已在 `docs/` 对应层补文档（架构 `docs/architecture/`、域 `docs/domains/`、运维 `docs/ops/`）
- [ ] 新文档带 front matter 四行（`status` / `owner` / `last-reviewed` / `supersedes`）
- [ ] 完结的验收 / spec 已进 `docs/archive/`，没有留在根目录或业务目录
- [ ] `./scripts/check-docs.sh` 通过

## 风险与回滚

<!-- 有 DDL / 配置开关 / 兼容性变化时必填：怎么回滚 -->
