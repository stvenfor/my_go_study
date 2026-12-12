# Slice — ma-3-return-policy

> 前置门：依赖 `ma-2`（`wys_mall_return_policy` / `wys_mall_shipment` / `wys_mall_category` 必须先存在）。

## Slice Brief

- SOURCE_MODULE: `app/internal/mall`（新增政策判定）、`model/entity/aftersales.go`
- TARGET_MODULE: 同一批文件 + 新 `app/internal/mall/policy.go`（资格判定单一入口）
- Source entry: `ma-2` 落的 `wys_mall_return_policy` / `wys_mall_shipment` 表；`model/entity/mall.go:109-126`（`price`/`price_points` 与 `MallPointsPerYuan` 口径，退款金额派生必须复用而非重算）
- Target entry: `policy.go: EligibilityInput` / `policy.go: CheckReturnEligibility(ctx, in) (Decision, error)`
- **本轮 ONLY**（4 项，全做完才算可验收）:
  1. **政策仓储读路径**：`repository.go` 增 `GetReturnPolicy(ctx, storeID, categoryID, kind)` 与 `ListReturnPolicies`；`repo_postgres.go` 实现，含「类目无政策 → 向上取父类目 → 再取门店兜底 → 再无则判不可退」的解析顺序，顺序写进函数注释，不许散在调用点。
  2. **资格判定纯逻辑**：`CheckReturnEligibility` 吃 `{order, items, shipment, policy, existingReturns}` 出 `{allowed, reasonCode, maxRefundAmount, maxRefundPoints, requiresReview}`。判定项至少覆盖：订单已付/已履约、`policy.returnable`、`signed_at + window_days` 未过期、`qty` 未超未退数量、无进行中退货、`max_refund_ratio` 上限。
  3. **缺数据一律判不合格**（`.harness/rules/no-silent-accept` 落到业务）：`shipment` 不存在、`signed_at` 为 NULL、`policy` 解析不到、金额无法解析 → 返回明确 `reasonCode` 的**不允许**，**绝不默认放行**。这条是本轮最硬的验收项。
  4. **不变量测试**：金额派生只用 `price`/`price_points` 全额腿，**`entity.PointsValueFen` 严禁出现在本片任何结算/退款算式里**（ADR-0019 硬约束：用它净额抵扣 = 二次打折 = 反向资损）。
- 不做:
  - **不做 HTTP 路由、不做 handler**（后台配置入口归 `ma-7`；买家申请入口归 `ma-4`）
  - 不做规则引擎/DSL/配置化规则：判定逻辑就是 Go 函数，写死可审计；`max_refund_ratio` 是**数据**不是表达式
  - 不做退款执行（`ma-5`）、不做退货单创建（`ma-4`）
  - 不改正向支付/结算主路径（`service.go:320-390`、`:660-730`）
  - 不改 `wys_mall_return_policy` 表结构（发现列不够 → 停下报 Blocked，回 ma-2 修）
  - 不做「法定退货权 vs 商家规则」的合规兜底：文章提到内部规则不得排除法定权利，本 Brief 只在文档登记为**已知边界**，不写代码
  - 不动 `ma-1` 已落的 `CancelPaidOrder` 回补链、不动 `app/internal/payment/**`
  - 不 commit、不 push
- 验收:
  - [ ] `CheckReturnEligibility` 是**纯函数 + 显式输入**（不自己查库），调用方（ma-4）拿不到上下文就无法调用 —— 防止绕道判定
  - [ ] 每个 `reasonCode` 有常量定义与中文语义注释，且一一对应测试用例
  - [ ] 缺数据四类（无 shipment / `signed_at` NULL / 无 policy / 金额解析失败）**全部判不合格**，有测试证明；不存在「查询失败 → 默认 allowed」
  - [ ] 类目政策解析顺序有测试覆盖（子类目命中、回退父类目、回退门店兜底、四路皆空判不可退）
  - [ ] 窗口计算以 `shipment.signed_at` 起算；**未签收一律不可退**（文章 `delivery_status != SIGNED` 口径），且这条有测试
  - [ ] `grep -rn "PointsValueFen" app/internal/mall/policy*.go` 为空；退款上限金额 = 实付现金 / 实扣积分全额腿，测试断言无二次打折
  - [ ] `max_refund_ratio` 生效时向下取整方向明确（余数归商家还是顾客写进注释 + 测试）
  - [ ] `docs/mall-return-policy.md`：政策字段语义、判定顺序、reasonCode 全表、与 ADR-0019/0020/0021 的关系、**商家规则不排除法定权利**的边界声明
  - [ ] `docs/reference/placeholder-inventory.md` 登记：政策无后台配置入口（待 ma-7）、无真实物流数据（手录，未签收即不可退）
  - [ ] 状态词只用五态；只落判定未接入口 → `Degraded` + note「政策与判定已就绪，买家入口在 ma-4」
- 文件白名单:
  - `app/internal/mall/policy.go`、`app/internal/mall/policy_test.go`（新建）
  - `app/internal/mall/repository.go`（仅新增政策方法签名与哨兵）
  - `app/internal/mall/repo_postgres.go`（**仅限**政策读方法，追加在文件尾部，不改既有函数）
  - `app/internal/mall/*_test.go`
  - `model/entity/aftersales.go`（仅政策相关常量/DTO）
  - `docs/mall-return-policy.md`（新建）
  - `docs/archive/acceptance/2026-11-25-ma-3-return-policy.md`
  - `docs/reference/placeholder-inventory.md`（追加式）
  - `plans/slices/ma-3-return-policy.md`（仅 Context Card）
- 文件黑名单:
  - `app/internal/mall/router.go`、`app/internal/mall/handler.go`
  - `app/internal/delivery/http/router/**`、`app/cmd/**`
  - `app/internal/payment/**`、`app/internal/transaction/**`
  - `migrations/**`、`app/internal/repository/postgres/sql/**`（表结构归 ma-2）
  - `docs/adr/**`
  - `app/go.mod`、`app/go.sum`
- 验证命令:
  - `go -C app test ./internal/mall/ -run 'Policy|Eligib|Window|Reason|Returnable' -count=1`
  - `go -C app test ./internal/mall/ -count=1`（全量回归）
  - `GOTOOLCHAIN=local go build all`
  - 反证净额抵扣：`grep -rn "PointsValueFen" app/internal/mall/ | grep -v _test.go` → 只应命中定义与注释，不得命中算式
  - 反证默认放行：`grep -n "return .*allowed.*true\|Allowed: *true" app/internal/mall/policy.go` 逐条人工核对上下文
  - scratch 库 `ma3_it`（`P03_PG_DEPTH`/`P03_PG_DBNAME=ma3_it`）跑政策读路径集成用例；**绝不连业务库 `my_go_study`**
- 证据: `docs/archive/acceptance/2026-11-25-ma-3-return-policy.md`

## Context Card — ma-3-return-policy

- 已完成:（待 executor 填）
- 未做/Deferred:
- 关键文件:
  - `model/entity/mall.go:109-126`（`price` = 抵扣后应付现金 / `price_points` = 抵扣所需积分；`PointsValueFen` 只用于展示派生，**严禁进结算**）
  - `docs/adr/0019-mall-mixed-payment-exchange-rate.md`（两腿并列互不净额）
  - `.harness/rules/no-silent-accept.md`（缺数据不得静默放行）
- harness: post ok? — 待填
- 下一 Slice 建议:
  - ma-4 用 `CheckReturnEligibility` 建 Return 申请链；ma-7 给政策配后台入口
- 已知坑:
  - **不要用 `PointsValueFen` 折成现金去抵扣退款金额** —— 它在口径② 下只是展示派生入口，进结算=二次打折。h9 已把这条钉成硬约束（`service.go` 注释写明「严禁用于结算」）。
  - 「未签收」在本仓库是**常态**（无物流数据源，后台手录才可能有 `signed_at`）。若把「缺 shipment」当放行，等于退货全开；必须判不合格并在文案里区分「未签收」与「未查到物流记录」。
  - `signed_at + window_days` 的时区口径要跟 `paid_at`/`updated_at` 现有写法一致（全仓用 `time.Now()` + `timestamptz`），别混 UTC 比较导致窗口差 8 小时。
  - 政策回退顺序（子类目 → 父类目 → 门店兜底 → 不可退）必须有唯一实现处；若 ma-4 想再判一遍，只能调这个函数。
  - 业务库 `my_go_study` 只允许 `SELECT`。
