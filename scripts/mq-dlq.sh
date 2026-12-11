#!/usr/bin/env bash
# RabbitMQ 死信队列运维助手：list / replay / purge（P1-7）。
#
# 背景：消费失败超过 max_retries 的消息会 Nack(requeue=false) 进 <queue>.dlq，
# 完整取证在消息里（x-retry-count、x-death[{reason,count,queue}]、x-first-death-*）。
# 修复下游后，需要把死信放回业务队列重跑；确认是垃圾再清空。
#
# 依赖：curl + python3（JSON 解析/拼装）；管理插件默认 127.0.0.1:15672。
#
# 用法：
#   scripts/mq-dlq.sh list                          # 列出所有队列：messages / consumers / 死信参数
#   scripts/mq-dlq.sh peek   [--queue q.dlq] [--n 5]        # 只看前 n 条（requeue，不消费）
#   scripts/mq-dlq.sh replay [--queue q.dlq] [--target q] [--n 50]  # 取回死信并重投业务队列
#   scripts/mq-dlq.sh purge  [--queue q.dlq] --yes          # 清空死信队列（不可逆）
#
# 环境变量：
#   RABBITMQ_MGMT_URL（默认 http://127.0.0.1:15672）
#   RABBITMQ_USER / RABBITMQ_PASS（默认 guest/guest）
#   RABBITMQ_QUEUE（默认 my_go_study.tasks，用于派生默认 DLQ 与 replay 目标）
set -euo pipefail

MGMT_URL="${RABBITMQ_MGMT_URL:-http://127.0.0.1:15672}"
RABBIT_USER="${RABBITMQ_USER:-guest}"
RABBIT_PASS="${RABBITMQ_PASS:-guest}"
BASE_QUEUE="${RABBITMQ_QUEUE:-my_go_study.tasks}"
DLQ="${RABBITMQ_DLQ:-${BASE_QUEUE}.dlq}"
TARGET="${BASE_QUEUE}"
LIMIT=50

cmd="${1:-help}"
shift || true

while [ $# -gt 0 ]; do
  case "$1" in
    --queue)  DLQ="$2"; shift 2 ;;
    --target) TARGET="$2"; shift 2 ;;
    --n)      LIMIT="$2"; shift 2 ;;
    --yes)    YES=1; shift ;;
    *) echo "❌ 未知参数：$1" >&2; exit 2 ;;
  esac
done

api() { curl -fsS -u "${RABBIT_USER}:${RABBIT_PASS}" "$@"; }

# vhost 编码：默认 vhost "/" 在 URL 里是 %2F。
VHOST="${RABBITMQ_VHOST:-%2F}"

case "$cmd" in
  list)
    api "${MGMT_URL}/api/queues/${VHOST}" | python3 -c '
import json, sys
rows = json.load(sys.stdin)
print("%-44s %8s %8s %9s  %s" % ("queue", "msgs", "unacked", "consumers", "dead-letter-to"))
for q in sorted(rows, key=lambda x: x["name"]):
    args = q.get("arguments") or {}
    print("%-44s %8d %8d %9d  %s" % (
        q["name"], q.get("messages", 0), q.get("messages_unacknowledged", 0),
        q.get("consumers", 0), args.get("x-dead-letter-routing-key", "")))
'
    ;;

  peek)
    # ackmode=ack_requeue_true：看完放回队列，不消费。
    api -X POST "${MGMT_URL}/api/queues/${VHOST}/${DLQ}/get" \
      -H 'content-type: application/json' \
      -d "{\"count\":${LIMIT},\"ackmode\":\"ack_requeue_true\",\"encoding\":\"auto\",\"truncate\":20000}" |
    python3 -c '
import json, sys
msgs = json.load(sys.stdin)
if not msgs:
    print("（空队列）")
for m in msgs:
    headers = (m.get("properties") or {}).get("headers") or {}
    print("---")
    print("routing_key:", m.get("routing_key"))
    print("message_id :", (m.get("properties") or {}).get("message_id"))
    print("x-retry-count:", headers.get("x-retry-count"))
    print("x-death      :", headers.get("x-death"))
    print("payload      :", (m.get("payload") or "")[:500])
'
    ;;

  replay)
    # 先 ack_requeue_false 取走（消费），再逐条发布到业务队列。
    # 发布失败的原文打到 stdout，避免「已经取走但没投回去」静默丢消息。
    tmp="$(mktemp)"
    trap 'rm -f "$tmp"' EXIT
    api -X POST "${MGMT_URL}/api/queues/${VHOST}/${DLQ}/get" \
      -H 'content-type: application/json' \
      -d "{\"count\":${LIMIT},\"ackmode\":\"ack_requeue_false\",\"encoding\":\"auto\",\"truncate\":50000}" > "$tmp"
    python3 - "$tmp" "$MGMT_URL" "$VHOST" "$RABBIT_USER" "$RABBIT_PASS" "$TARGET" <<'PY'
import base64, json, sys, urllib.request

path, mgmt, vhost, user, password, target = sys.argv[1:7]
msgs = json.load(open(path))
if not msgs:
    print("（空队列，无需重放）")
    sys.exit(0)

def publish(msg):
    props = dict(msg.get("properties") or {})
    # 清空 headers：否则 x-retry-count 仍是超限值，重投会立刻再次进死信。
    props["headers"] = {}
    body = json.dumps({
        "properties": props,
        "routing_key": target,
        "payload": msg.get("payload") or "",
        "payload_encoding": "string",
    }).encode()
    url = f"{mgmt}/api/exchanges/{vhost}/amq.default/publish"
    req = urllib.request.Request(url, data=body, method="POST")
    token = base64.b64encode(f"{user}:{password}".encode()).decode()
    req.add_header("Authorization", "Basic " + token)
    req.add_header("Content-Type", "application/json")
    with urllib.request.urlopen(req, timeout=10) as resp:
        return json.load(resp).get("routed", False)

ok = fail = 0
for m in msgs:
    try:
        if publish(m):
            ok += 1
        else:
            fail += 1
            print("❌ 未路由（目标队列不存在？）：", m.get("payload", "")[:200])
    except Exception as e:  # noqa: BLE001
        fail += 1
        print("❌ 发布失败：", e, "payload=", (m.get("payload") or "")[:200])
print(f"重放完成：成功 {ok}，失败 {fail}（目标 {target}）")
PY
    ;;

  purge)
    if [ "${YES:-}" != "1" ]; then
      echo "❌ purge 不可逆：确认要清空 ${DLQ} 时加 --yes" >&2
      exit 2
    fi
    api -X DELETE "${MGMT_URL}/api/queues/${VHOST}/${DLQ}/contents"
    echo "已清空死信队列：${DLQ}"
    ;;

  *)
    sed -n '2,22p' "$0" | sed 's/^# \{0,1\}//'
    ;;
esac
