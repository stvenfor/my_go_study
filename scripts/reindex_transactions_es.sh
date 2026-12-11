#!/usr/bin/env bash
# 全量 reindex：Postgres transactions → Elasticsearch（幂等，可重复执行）。
#
#   ./scripts/reindex_transactions_es.sh
#   ELASTICSEARCH_URL=http://127.0.0.1:9200 ./scripts/reindex_transactions_es.sh
#
# 依赖：elasticsearch.url（或 ELASTICSEARCH_URL）已配置；库已跑 20261211120000 金额迁移。
# 说明：索引名 = <index_prefix>_v1，写入走别名 <index_prefix>；
#       mapping 升级时改 transaction.TransactionsIndexVersion 后再执行本脚本，
#       然后人工切换别名（或删旧索引让 alias 重新指向新版本）。
set -euo pipefail
ROOT="$(cd "$(dirname "$0")/.." && pwd)"
cd "$ROOT"

if [[ -z "${ELASTICSEARCH_URL:-}" ]]; then
  echo "ELASTICSEARCH_URL 未设置，尝试使用 configs/*.yaml 的 elasticsearch.url" >&2
fi

exec ./scripts/load-env.sh go -C app run ./cmd/es-reindex
