#!/usr/bin/env bash
# 对已启动的测试 API 发起点赞负载；只用于隔离环境，执行前准备独立账号和内容。
set -euo pipefail

if [ "${LIKE_ALLOW_WRITE:-}" != "1" ]; then
  echo "需要 LIKE_ALLOW_WRITE=1（本脚本会实际点赞测试内容）" >&2
  exit 1
fi
if [ -z "${LIKE_BASE_URL:-}" ] || [ -z "${LIKE_AUTH_FILE:-}" ] || [ -z "${LIKE_COMMUNITY_IDS:-}" ] || [ -z "${LIKE_VIDEO_IDS:-}" ]; then
  echo "需要 LIKE_BASE_URL、LIKE_AUTH_FILE、LIKE_COMMUNITY_IDS、LIKE_VIDEO_IDS" >&2
  exit 1
fi

python3 - <<'PY'
import concurrent.futures
import csv
import os
import time
import urllib.error
import urllib.request

base = os.environ["LIKE_BASE_URL"].rstrip("/")
with open(os.environ["LIKE_AUTH_FILE"], newline="", encoding="utf-8") as f:
    auth = [row for row in csv.reader(f) if row and not row[0].startswith("#")]
if not auth or any(len(row) != 3 for row in auth):
    raise SystemExit("LIKE_AUTH_FILE 每行必须是 token,session_id,device_id")

ids = {
    "community": [x.strip() for x in os.environ["LIKE_COMMUNITY_IDS"].split(",") if x.strip()],
    "short_video": [x.strip() for x in os.environ["LIKE_VIDEO_IDS"].split(",") if x.strip()],
}
if any(len(v) < 3 for v in ids.values()):
    raise SystemExit("每个业务至少提供三个未点赞的测试内容 ID：一个热点、两个以上分散内容")

requests = int(os.environ.get("LIKE_REQUESTS", "200"))
workers = int(os.environ.get("LIKE_CONCURRENCY", "20"))
if requests <= 0 or workers <= 0:
    raise SystemExit("LIKE_REQUESTS 和 LIKE_CONCURRENCY 必须为正数")
if len(auth) < requests:
    raise SystemExit("写入容量测试需要每轮至少 LIKE_REQUESTS 个不同测试用户，避免重复点赞变成空操作")

def one(domain, scenario, i):
    content_id = ids[domain][0 if scenario == "hot" else 1 + i % (len(ids[domain]) - 1)]
    token, session_id, device_id = auth[i % len(auth)]
    path = (f"/api/v1/community/posts/{content_id}/like" if domain == "community"
            else f"/api/v1/short-videos/{content_id}/like")
    req = urllib.request.Request(base + path, data=b"", method="POST", headers={
        "Authorization": "Bearer " + token,
        "X-Session-ID": session_id,
        "X-Device-ID": device_id,
    })
    start = time.perf_counter()
    try:
        with urllib.request.urlopen(req, timeout=10) as res:
            res.read()
            status = res.status
    except urllib.error.HTTPError as err:
        status = err.code
        err.read()
    except Exception:
        status = 0
    return (time.perf_counter() - start) * 1000, status

def percentile(values, p):
    return values[max(0, min(len(values) - 1, int((len(values) - 1) * p + 0.9999)))]

for domain in ("community", "short_video"):
    for scenario in ("hot", "spread"):
        start = time.perf_counter()
        with concurrent.futures.ThreadPoolExecutor(max_workers=workers) as pool:
            results = list(pool.map(lambda i: one(domain, scenario, i), range(requests)))
        elapsed = time.perf_counter() - start
        latencies = sorted(ms for ms, _ in results)
        errors = sum(status < 200 or status >= 300 for _, status in results)
        codes = sorted({status for _, status in results})
        print(f"{domain} {scenario}: n={requests} concurrency={workers} "
              f"rps={requests / elapsed:.1f} p95_ms={percentile(latencies, .95):.1f} "
              f"p99_ms={percentile(latencies, .99):.1f} errors={errors} "
              f"error_rate={errors / requests:.2%} statuses={codes}", flush=True)
PY
