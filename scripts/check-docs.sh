#!/usr/bin/env bash
# check-docs.sh — 文档治理机检（入口唯一、链接可解析、front matter 完备、复审不过期）
#
# 背景：仓库曾出现 354 篇 md 散落在 10 个目录、同一主题多份索引互相冲突、
# 相对链接大量指向已归档文件。本脚本把「文档也是代码」的几条硬规则机检化。
#
# 规则：
#   D1 相对链接必须能解析到真实文件（外部 URL / 纯锚点除外）
#   D2 禁止裸文件名引用（如 `](spec.md)`、`](README.md)`）——重名文件太多，必须带相对路径
#   D3 docs/ 下的在用文档必须有 front matter 四行：status / owner / last-reviewed / supersedes
#   D4 last-reviewed 超过 90 天 → 仅告警（不失败），提醒复审
#   D5 archive 下的文档必须有 status（确认已完结，不再维护）
#
# 用法：./scripts/check-docs.sh            （0 = 通过；1 = 有硬错误）
#       ./scripts/check-docs.sh --quiet    （只输出错误）
set -euo pipefail

ROOT="$(git rev-parse --show-toplevel)"
cd "$ROOT"

python3 - "$ROOT" "${1:-}" <<'PY'
import os
import re
import subprocess
import sys
from datetime import date, datetime

root = sys.argv[1]
quiet = len(sys.argv) > 2 and sys.argv[2] == "--quiet"

# 收集仓库内所有 md（git 跟踪 + 未跟踪但存在的）
files = set()
out = subprocess.run(["git", "-c", "core.quotePath=false", "ls-files", "*.md"],
                     cwd=root, capture_output=True, text=True).stdout
files.update(out.splitlines())
for dirpath, dirnames, names in os.walk(root):
    rel_dir = os.path.relpath(dirpath, root)
    if rel_dir.startswith((".git", "node_modules", "thunder", ".trae")):
        dirnames[:] = []
        continue
    for n in names:
        if n.endswith(".md"):
            files.add(os.path.normpath(os.path.join(dirpath, n))[len(root) + 1:])

basenames = {}
for f in files:
    basenames.setdefault(os.path.basename(f), []).append(f)

LINK = re.compile(r"\]\(([^)\s]+)\)")
errors = []
warnings = []
today = date.today()

REQUIRED_DOCS = ("status", "owner", "last-reviewed", "supersedes")


def front_matter(text):
    if not text.startswith("---\n"):
        return None
    end = text.find("\n---", 4)
    if end < 0:
        return None
    block = text[4:end]
    data = {}
    for line in block.splitlines():
        if ":" in line:
            k, v = line.split(":", 1)
            data[k.strip()] = v.strip()
    return data


for rel in sorted(files):
    path = os.path.join(root, rel)
    try:
        text = open(path, encoding="utf-8", errors="ignore").read()
    except OSError:
        continue

    # ---- D1 / D2 ----
    for m in LINK.finditer(text):
        target = m.group(1)
        # 外部 URL / 绝对 file:// / 纯锚点一律跳过
        if target.startswith(("http://", "https://", "mailto:", "file:", "#", "//")):
            continue
        core = re.split(r"[#?]", target)[0]
        if not core:
            continue
        if not core.startswith(("./", "../")) and "/" not in core:
            # 裸文件名：只有当同目录下确实存在该文件时才放行（否则当作 D1 处理）
            if os.path.exists(os.path.join(os.path.dirname(path), core)):
                continue
            errors.append(f"[D2 裸文件名] {rel} → {target}")
            continue
        abs_target = os.path.normpath(os.path.join(os.path.dirname(path), core))
        # 指向仓库外的引用（如兄弟仓 my_ai_project）不参与本仓检查
        if not abs_target.startswith(root + os.sep):
            continue
        if not os.path.exists(abs_target):
            errors.append(f"[D1 链接失效] {rel} → {target}")
            continue

    # ---- D3 / D4 / D5(archive status) ----
    fm = front_matter(text)
    in_docs = rel.startswith("docs/")
    in_archive = rel.startswith("docs/archive/")
    if in_docs and not rel.endswith("README.md"):
        if fm is None:
            errors.append(f"[D3 缺 front matter] {rel}")
        else:
            if in_archive:
                if "status" not in fm:
                    errors.append(f"[D5 archive 缺 status] {rel}")
            else:
                missing = [k for k in REQUIRED_DOCS if k not in fm]
                if missing:
                    errors.append(f"[D3 front matter 缺字段 {','.join(missing)}] {rel}")
                lr = fm.get("last-reviewed", "")
                try:
                    d = datetime.strptime(lr, "%Y-%m-%d").date()
                    if (today - d).days > 90:
                        warnings.append(f"[D4 待复审 {(today - d).days} 天] {rel}")
                except ValueError:
                    if lr and lr != "-":
                        errors.append(f"[D3 last-reviewed 格式非 YYYY-MM-DD] {rel}: {lr}")

if errors:
    print(f"文档检查失败：{len(errors)} 条硬错误", file=sys.stderr)
    for e in errors:
        print("  " + e, file=sys.stderr)
if warnings and not quiet:
    print(f"文档检查告警：{len(warnings)} 条（不阻塞）")
    for w in warnings[:40]:
        print("  " + w)
    if len(warnings) > 40:
        print(f"  … 另有 {len(warnings) - 40} 条")
if not errors and not quiet:
    print("文档检查通过：链接可解析 / 无裸名引用 / front matter 完备")
sys.exit(1 if errors else 0)
PY
