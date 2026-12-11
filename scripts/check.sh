#!/usr/bin/env bash
# 本地等价 CI：与 .github/workflows/ci.yml 跑同一套检查，推送前先把问题挡在本地。
#
# 用法：
#   bash scripts/check.sh          # 全量（默认）
#   bash scripts/check.sh --fast   # 只做格式 / vet / 编译，跳过测试
#
# 退出码非 0 就表示没过，别推。
set -euo pipefail

fast=0
case "${1:-}" in
  --fast) fast=1 ;;
  "") ;;
  *) echo "未知参数: $1（可用：--fast）" >&2; exit 1 ;;
esac

cd "$(dirname "$0")/.."

step() { printf '\n\033[1m== %s\033[0m\n' "$1"; }
ok()   { printf '   \033[32m✓\033[0m %s\n' "$1"; }

step "gofmt"
unformatted=$(gofmt -l $(git ls-files '*.go'))
if [ -n "$unformatted" ]; then
  echo "以下文件未格式化，跑 gofmt -w 修正：" >&2
  echo "$unformatted" >&2
  exit 1
fi
ok "格式干净"

step "go vet"
go vet ./...
ok "vet 通过"

step "go build"
go build ./...
ok "编译通过"

if [ "$fast" -eq 0 ]; then
  step "go test"
  go test ./...
  ok "Go 测试通过"

  step "Web UI 测试"
  if ! command -v node >/dev/null 2>&1; then
    echo "   跳过：没有 node"
  elif ! compgen -G "server/webui/test/*.test.mjs" >/dev/null; then
    echo "   跳过：没有测试文件"
  else
    node --test server/webui/test/*.test.mjs
    ok "Web UI 测试通过"
  fi
fi

printf '\n\033[32m全部检查通过\033[0m\n'
