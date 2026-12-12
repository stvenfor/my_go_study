#!/usr/bin/env bash
# check-layer-deps.sh — 分层依赖方向机检
#
# 背景：go.work 五模块的分层是「依赖单向」才成立的。规则一旦被一次「临时 import」打破，
# 后续所有人都会照着抄。本脚本只看 import 行，注释里的路径不会误报。
#
# 规则：
#   L1 叶子模块   model / common 不得 import app 或 core
#   L2 基建模块   core 不得 import app
#   L3 仓储层     app/internal/repository 不得 import app/internal/usecase
#                 （业务端口 → 基建客户端的翻译器放 app/internal/adapter/）
#   L4 仓储层     app/internal/repository 不得 import 任何业务域包
#                 （仓储只依赖 model 契约与 core 基建）
#
# 用法：./scripts/check-layer-deps.sh   （0 = 通过）
set -euo pipefail

ROOT="$(git rev-parse --show-toplevel)"
cd "$ROOT"

fail=0
violation() { printf '  VIOLATION  [%s] %s\n' "$2" "$1"; fail=1; }

# $1=目录 $2=禁止的 import 前缀（正则） $3=规则名
import_rule() {
  local hits
  hits="$(grep -rnE --include='*.go' \
    "^[[:space:]]*([A-Za-z_][A-Za-z0-9_]*[[:space:]]+)?\"$2" "$1" 2>/dev/null || true)"
  if [ -n "$hits" ]; then
    while IFS= read -r line; do violation "$line" "$3"; done <<< "$hits"
  fi
}

# L1
import_rule model  'app/'  'L1 model 不得依赖 app'
import_rule model  'core/' 'L1 model 不得依赖 core'
import_rule common 'app/'  'L1 common 不得依赖 app'
import_rule common 'core/' 'L1 common 不得依赖 core'

# L2
import_rule core 'app/' 'L2 core 不得依赖 app'

# L3：用例切片包（原 app/internal/usecase 已按域拆开，逐个禁止）
import_rule app/internal/repository 'app/internal/(auth|profile|im|realtime|assistant|analytics|push)"' \
  'L3 仓储层不得依赖用例层（适配器请放 app/internal/adapter）'

# L4：业务域清单 = app/internal 下带 router.go 的包
domains="$(ls app/internal/*/router.go 2>/dev/null | sed 's|app/internal/||;s|/router.go||')"
for d in $domains; do
  import_rule app/internal/repository "app/internal/$d" "L4 仓储层不得依赖业务域 $d"
done

if [ "$fail" -eq 0 ]; then
  echo "分层依赖检查通过：model/common → core → app 单向，仓储层不依赖业务域"
fi
exit "$fail"
