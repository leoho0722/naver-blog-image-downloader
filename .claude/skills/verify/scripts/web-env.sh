#!/usr/bin/env bash
# 啟動或停止瀏覽器實測用的網站與假 API。
# 網站：http://localhost:4173，假 API：http://localhost:4174，都只開放本機連線。
#
# 用法（在要驗證的 checkout 根目錄執行）：
#   web-env.sh start    啟動並等到網站可用
#   web-env.sh logs     顯示網站與假 API 的紀錄
#   web-env.sh stop     移除這支腳本建立的容器
set -euo pipefail

# 這支腳本建立的容器名稱；stop 只會移除這一個。
CONTAINER=naver-web-verify
# 已安裝 LeoKit 的套件區，和本機的預覽容器共用。
MODULES_VOLUME=naver-web-preview-nm

fail() {
  echo "錯誤：$1" >&2
  exit 1
}

# OrbStack 卡住時 docker 指令不會回應，所以每個指令都設上限。
run_docker() {
  perl -e 'alarm 60; exec @ARGV' docker "$@"
}

start() {
  local root image modules_check
  root=$(git rev-parse --show-toplevel)
  [ -f "$root/apps/web/package.json" ] || fail "請在 naver-blog-image-downloader 的 checkout 內執行"

  if run_docker container inspect "$CONTAINER" >/dev/null 2>&1; then
    fail "容器 $CONTAINER 已存在，可能有其他工作正在實測；確認沒有人在用再執行 stop"
  fi
  # 以有沒有輸出判斷：只有其中一個連接埠被占用時，lsof 的結束碼仍是失敗。
  if [ -n "$(lsof -nP -iTCP:4173 -iTCP:4174 -sTCP:LISTEN 2>/dev/null || true)" ]; then
    fail "4173 或 4174 已被占用，先確認是誰在使用，不要直接結束別人的程序"
  fi

  image=$(run_docker images --format '{{.Repository}}:{{.Tag}}' | grep -m1 '^vsc-naver-blog-image-downloader-' || true)
  [ -n "$image" ] || fail "找不到這個 repo 的 Dev Container 映像，先在編輯器建立 Dev Container"
  run_docker volume inspect "$MODULES_VOLUME" >/dev/null 2>&1 ||
    fail "找不到套件區 $MODULES_VOLUME，需要由使用者建立，做法見 verify skill 的「啟動網站」"

  # 掛載點要先存在，docker 才能把套件區掛到唯讀的原始碼底下。
  mkdir -p "$root/apps/web/node_modules"

  run_docker run -d --rm --name "$CONTAINER" --user root \
    -p 127.0.0.1:4173:4173 -p 127.0.0.1:4174:4174 \
    -v "$root:/repo:ro" -v "$MODULES_VOLUME:/repo/apps/web/node_modules" \
    -w /repo/apps/web \
    -e VITE_API_BASE_URL=http://localhost:4174 -e VITE_API_STAGE= \
    --entrypoint bash "$image" -c '
      node /repo/.claude/skills/verify/scripts/mock-api.mjs &
      exec node_modules/.bin/vite --host 0.0.0.0 --port 4173 --strictPort
    ' >/dev/null

  modules_check=$(run_docker exec "$CONTAINER" sh -c '
    [ -f node_modules/@leoho0722/leokit/package.json ] || echo "套件區沒有 LeoKit"
    cmp -s pnpm-lock.yaml node_modules/.pnpm/lock.yaml || echo "套件區和 pnpm-lock.yaml 不一致"
  ')
  if [ -n "$modules_check" ]; then
    stop
    fail "$modules_check；需要由使用者更新套件區，做法見 verify skill 的「啟動網站」"
  fi

  for _ in $(seq 1 30); do
    if curl -fsS -o /dev/null http://localhost:4173/ 2>/dev/null &&
      curl -fsS -o /dev/null http://localhost:4174/images/photo-1.svg 2>/dev/null; then
      echo "網站：http://localhost:4173（原始碼：$root）"
      return
    fi
    sleep 1
  done
  run_docker logs --tail 40 "$CONTAINER" >&2 || true
  stop
  fail "30 秒內沒有啟動完成，紀錄如上"
}

stop() {
  run_docker rm -f "$CONTAINER" >/dev/null 2>&1 || true
  echo "已移除 $CONTAINER"
}

case "${1:-}" in
start) start ;;
logs) run_docker logs --tail 60 "$CONTAINER" ;;
stop) stop ;;
*) fail "用法：web-env.sh start | logs | stop" ;;
esac
