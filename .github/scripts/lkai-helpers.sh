#!/usr/bin/env bash
# lkai-helpers.sh：呼叫 LKAIKit 的 lkai 與把 AI 文字印到 log 的共用函式。
# 以 source 載入後使用，不直接執行：
#   source "$GITHUB_WORKSPACE/.github/scripts/lkai-helpers.sh"
#
# 使用前要先執行 .github/actions/setup-lkai（建置 lkai 並加進 PATH），並設定：
#   LKAI_PROVIDER、LKAI_MODEL   要用的供應商與模型（setup-lkai 的輸出）
#   LKAI_*_API_KEY             所選供應商的 API 金鑰，由 lkai 自己讀取；這裡不讀、不印、不放進引數
#
# 選填（要啟用 fallback 時才需要）：
#   LKAI_FALLBACK_PROVIDER、LKAI_FALLBACK_MODEL
#                              主要供應商沒有回答時改用的供應商與模型（setup-lkai 的輸出）；
#                              兩個都有值才啟用 fallback，只有其中一個或兩個都空就不啟用
#   LKAI_CODEX_ACCESS_TOKEN    codex 的 access token，由 lkai 自己讀取；這裡不讀、不印、不放進引數
#
# 寫法的限制：macOS runner（xcode-27）的 bash 是 3.2。bash 3.2 會把緊接在變數後面的中文或全形標點
# 當成變數名稱的一部分，所以變數後面緊接著這類字元時一定要寫成 ${名稱}。

# print_untrusted_text <文字>：把 AI 寫的文字（回答、lkai 轉述的錯誤訊息）印到 log。
# 在 GitHub Actions 中，前後各加一行 ::stop-commands::<token> 與 ::<token>::，文字裡就算出現
# ::error:: 之類的 workflow command 也不會被執行。token 每次隨機產生，AI 猜不到，無法提早結束保護。
# 呼叫端要把整個輸出導到同一個流（stdout 或 stderr），標記才會和文字留在一起。
print_untrusted_text() {
  local token
  if [ "${GITHUB_ACTIONS:-}" != "true" ]; then
    printf '%s\n' "$1"
    return 0
  fi
  token="$(od -An -N16 -tx1 /dev/urandom | tr -d ' \n')" || token=""
  if ! [[ "$token" =~ ^[0-9a-f]{32}$ ]]; then
    echo "::error::無法產生保護 AI 文字用的隨機 token，所以不印出 AI 的文字"
    return 1
  fi
  printf '::stop-commands::%s\n' "$token"
  printf '%s\n' "$1"
  printf '::%s::\n' "$token"
}

# run_lkai <提示詞檔案> <回答輸出檔案> [lkai 的其他選項...]
# 先以 LKAI_PROVIDER、LKAI_MODEL 送出一次對話請求，並寫出三個檔案，不印出任何內容：
#   <回答輸出檔案>        回答（lkai 的 stdout）
#   <回答輸出檔案>.err    lkai 的訊息（stderr）
#   <回答輸出檔案>.used   實際作答的供應商與模型，一行「<供應商> / <模型>」
# 多段同時送審時用這個函式，等全部結束後再依順序印出訊息：
# 同時印出的話，不同段落的 ::stop-commands:: 區塊會交錯，文字裡的 workflow command 可能被執行。
# 提示詞檔案的副檔名必須是 .txt 或 .md（lkai 的限制）。
#
# fallback 的規則：主要供應商「沒有回答」（退出碼不是 0、也不是 2），而且 LKAI_FALLBACK_PROVIDER、
# LKAI_FALLBACK_MODEL 都有值時，改用 fallback 的供應商與模型，以同一個提示詞檔案與同樣的選項重送一次。
#   - 重送前，在 <回答輸出檔案>.err 接著寫一行「主要供應商 … 失敗（退出碼 N），改用 fallback … 重送」
#     （原本內容不是以換行結尾時先補換行），fallback 的訊息再接在後面
#   - 回答輸出檔案改寫成 fallback 的回答，.used 改寫成 fallback 的供應商與模型
#   - 只重送這一次，不再嘗試其他供應商；回傳 fallback 的退出碼
# 退出碼 2（回答不完整）時不重送，因為模型已經作答；沒有設定 fallback 時行為不變，只多寫一個 .used。
#
# 回傳最後一次嘗試的 lkai 退出碼：
#   0   成功，輸出檔案是完整的回答
#   1   服務回報錯誤、逾時或回應無法解讀，輸出檔案是空的
#   2   回答不完整（例如達到輸出上限），輸出檔案是已經收到的部分
#   64  命令列的輸入不合法（例如沒有金鑰、token 已到期）
run_lkai() {
  # 提示詞檔案的路徑（第 1 個參數）
  local prompt_file="$1"
  # 回答輸出檔案的路徑（第 2 個參數）
  local output_file="$2"
  # lkai 的訊息（stderr）要寫進的檔案
  local err_file="${output_file}.err"
  # 記錄實際作答的供應商與模型的檔案
  local used_file="${output_file}.used"
  # lkai 的退出碼；先記主要嘗試的，改用 fallback 後改記 fallback 的
  local status=0
  # 主要嘗試的退出碼，寫進說明行時使用
  local primary_status
  shift 2
  lkai --provider "$LKAI_PROVIDER" --model "$LKAI_MODEL" --prompt-file "$prompt_file" \
    --output-language zh-TW "$@" >"$output_file" 2>"$err_file" || status=$?
  printf '%s / %s\n' "$LKAI_PROVIDER" "$LKAI_MODEL" >"$used_file"

  # 已經有回答（0 或 2），或沒有設定 fallback：直接回傳主要嘗試的結果
  if [ "$status" -eq 0 ] || [ "$status" -eq 2 ] || [ -z "${LKAI_FALLBACK_PROVIDER:-}" ] || [ -z "${LKAI_FALLBACK_MODEL:-}" ]; then
    return "$status"
  fi

  primary_status="$status"
  # 原本的訊息不是以換行結尾時先補一個換行，說明行才會獨立成一行
  if [ -s "$err_file" ] && [ -n "$(tail -c 1 "$err_file")" ]; then
    printf '\n' >>"$err_file"
  fi
  printf '主要供應商 %s / %s 失敗（退出碼 %s），改用 fallback %s / %s 重送\n' \
    "$LKAI_PROVIDER" "$LKAI_MODEL" "$primary_status" "$LKAI_FALLBACK_PROVIDER" "$LKAI_FALLBACK_MODEL" >>"$err_file"

  status=0
  lkai --provider "$LKAI_FALLBACK_PROVIDER" --model "$LKAI_FALLBACK_MODEL" --prompt-file "$prompt_file" \
    --output-language zh-TW "$@" >"$output_file" 2>>"$err_file" || status=$?
  printf '%s / %s\n' "$LKAI_FALLBACK_PROVIDER" "$LKAI_FALLBACK_MODEL" >"$used_file"
  return "$status"
}

# ask_lkai <提示詞檔案> <回答輸出檔案> [lkai 的其他選項...]
# 和 run_lkai 相同（也會套用 fallback，並寫出 .err 與 .used），但結束後立刻把 lkai 的訊息（stderr，
# 改用 fallback 時包含兩次嘗試的訊息與中間的說明行）經 print_untrusted_text 印到 log，
# 因為模型拒答時，裡面會有模型自己寫的文字。只送一次請求時使用。
# 回傳值與 run_lkai 相同。
ask_lkai() {
  # 提示詞檔案的路徑（第 1 個參數）
  local prompt_file="$1"
  # 回答輸出檔案的路徑（第 2 個參數）
  local output_file="$2"
  # lkai 的訊息（stderr）所在的檔案
  local stderr_file
  # run_lkai 的退出碼
  local status=0
  shift 2
  stderr_file="${output_file}.err"
  run_lkai "$prompt_file" "$output_file" "$@" || status=$?
  if [ -s "$stderr_file" ]; then
    # 印不出來（產生不了 token）時已經寫了錯誤訊息；原本的退出碼照常回傳
    print_untrusted_text "$(cat "$stderr_file")" >&2 || true
  fi
  return "$status"
}

# lkai_fallback_warning <回答輸出檔案> <請求名稱>
# 讀 <回答輸出檔案>.used（run_lkai 寫的）的第一行；它存在、不是空的，而且和 LKAI_PROVIDER / LKAI_MODEL
# 不同，代表這個請求改用了 fallback，這時在 stdout 印出一行 warning，其他情況不印。永遠回傳 0。
# .used 的值來自 setup-lkai 驗證過的設定（只含英數字與 . _ - 空白 /），所以可以直接放進 workflow command。
# 要在沒有背景工作在跑、可以印出內容的時候呼叫（例如整批結束後）。
lkai_fallback_warning() {
  # 回答輸出檔案的路徑（第 1 個參數）
  local output_file="$1"
  # 請求的名稱，例如「第 1 段」（第 2 個參數）
  local request_name="$2"
  # 實際作答的供應商與模型（.used 的第一行）
  local used=""
  [ -f "${output_file}.used" ] || return 0
  IFS= read -r used <"${output_file}.used" || true
  [ -n "$used" ] || return 0
  [ "$used" != "${LKAI_PROVIDER} / ${LKAI_MODEL}" ] || return 0
  printf '::warning::%s：主要供應商失敗，改用 fallback（%s）\n' "$request_name" "$used"
  return 0
}
