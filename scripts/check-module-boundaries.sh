#!/usr/bin/env bash
# check-module-boundaries.sh — 商品 / 订单拆分的依赖与表所有权机检（P0）
#
# 背景：拆分的第一原则是「依赖单向 + 表有唯一所有者」。在 P0（只切包、不拆进程）
# 阶段就把这两条规则机检化，避免后续有人为了省事在订单包里 JOIN 商品表，
# 或在商品包里回调订单域，把耦合偷偷加回来。
#
# 规则：
#   R1 反向依赖   app/internal/catalog 不得 import app/internal/order
#   R2 实现回流   catalog / order 两个契约包不得 import app/internal/mall
#                 （P1 的适配器放在 mall 包内实现契约，方向是 mall → catalog/order）
#   R3 表所有权   order 包禁止出现商品域表名；catalog 包禁止出现订单域表名
#   R4 迁移清单   internal/mall 中跨域表名的文件分布（仅提示，不计失败）
#
# 只看 import 行，注释里的路径不会误报。
# 用法：./scripts/check-module-boundaries.sh   （0 = 通过）
set -euo pipefail

ROOT="$(git rev-parse --show-toplevel)"
cd "$ROOT"

CATALOG_DIR='app/internal/catalog'
ORDER_DIR='app/internal/order'
fail=0

violation() { printf '  VIOLATION  [%s] %s\n' "$2" "$1"; fail=1; }

# 只匹配真实 import 行：可选别名 + 引号包裹的路径
import_rule() { # $1=目录 $2=禁止的 import 路径 $3=规则名
  local hits
  hits="$(grep -rnE --include='*.go' \
    "^[[:space:]]*([A-Za-z_][A-Za-z0-9_]*[[:space:]]+)?\"$2\"" "$1" 2>/dev/null || true)"
  if [ -n "$hits" ]; then
    while IFS= read -r line; do violation "$line" "$3"; done <<< "$hits"
  fi
}

table_rule() { # $1=目录 $2=禁止的表名正则 $3=规则名
  local hits
  hits="$(grep -rnE --include='*.go' -- "$2" "$1" 2>/dev/null || true)"
  if [ -n "$hits" ]; then
    while IFS= read -r line; do violation "$line" "$3"; done <<< "$hits"
  fi
}

echo '[R1] catalog 不得反向依赖 order'
import_rule "$CATALOG_DIR" 'app/internal/order' 'R1'

echo '[R2] 契约包不得 import internal/mall'
import_rule "$CATALOG_DIR" 'app/internal/mall' 'R2'
import_rule "$ORDER_DIR" 'app/internal/mall' 'R2'

echo '[R3] 表所有权'
table_rule "$ORDER_DIR" 'wys_mall_(product|sku|stock_log)' 'R3'
table_rule "$CATALOG_DIR" 'wys_mall_(order|payment|aftersales)' 'R3'

echo '[R4] internal/mall 跨域表分布（提示，不计失败）'
grep -rlE --include='*.go' 'wys_mall_(product|sku|stock_log)' app/internal/mall 2>/dev/null \
  | sed 's/^/    catalog: /' || true
grep -rlE --include='*.go' 'wys_mall_(order|payment|aftersales)' app/internal/mall 2>/dev/null \
  | sed 's/^/    order  : /' || true

if [ "$fail" -ne 0 ]; then
  echo 'FAIL: 模块边界检查未通过' >&2
  exit 1
fi
echo 'OK: 模块边界检查通过'
