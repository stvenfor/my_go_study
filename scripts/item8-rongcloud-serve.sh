#!/usr/bin/env bash
# Start the worktree's Item #8 API with the isolated local Postgres and Redis.
set +x
set -euo pipefail
cd "$(dirname "$0")/.."

case "${1:-}" in
  seed)
    unset RONGCLOUD_APP_KEY RONGCLOUD_APP_SECRET
    ;;
  real)
    credentials="$(git rev-parse --path-format=absolute --git-common-dir)/rongcloud.local.env"
    if [[ ! -r "$credentials" ]]; then
      echo 'Missing the local RongCloud credential file.' >&2
      exit 1
    fi
    set -a
    # Suppress file output and parser diagnostics, which might include a secret.
    source "$credentials" >/dev/null 2>&1
    set +a
    if [[ -z "${RONGCLOUD_APP_KEY:-}" || -z "${RONGCLOUD_APP_SECRET:-}" ]]; then
      echo 'RongCloud credentials are incomplete.' >&2
      exit 1
    fi
    ;;
  *)
    echo 'Usage: bash scripts/item8-rongcloud-serve.sh seed|real' >&2
    exit 2
    ;;
esac

export APP_ENV=dev AUTH_PROVIDER=local SERVER_HOST=127.0.0.1 SERVER_PORT=18088
export DATABASE_HOST=127.0.0.1 DATABASE_PORT=15483 DATABASE_USER=postgres
export DATABASE_DBNAME=item8_rongcloud DATABASE_PASSWORD=item8-local-postgres
export REDIS_ADDR=127.0.0.1:16383 QUEUE_ENABLED=false GRPC_ENABLED=false
export AUTH_DEV_TEST_PHONE=disabled
export ELASTICSEARCH_URL=http://127.0.0.1:1 RAG_ENABLED=false SSE_ENABLED=false CS_AGENT_ENABLED=false
export LOG_FILE="$PWD/tmp/item8-rongcloud/api.log" LOG_LEVEL=error
export RONGCLOUD_API_BASE_URL=https://api.rong-api.com
export JWT_SECRET
JWT_SECRET="$(openssl rand -hex 32)"
# The default GORM stdout logger interpolates SQL arguments such as password hashes.
exec "$PWD/tmp/item8-rongcloud/api" >/dev/null
