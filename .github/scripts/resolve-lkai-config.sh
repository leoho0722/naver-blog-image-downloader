#!/usr/bin/env bash
# resolve-lkai-config.sh：讀取 .github/lkai.json，算出指定用途要使用的供應商與模型，
# 以及主要供應商失敗時要改用的 fallback 供應商與模型。
# 由 .github/actions/setup-lkai 呼叫，本機也可以直接執行，用來檢查設定有沒有寫錯。
#
# 用法：bash resolve-lkai-config.sh <設定檔路徑> <用途名稱>
#   例如：bash .github/scripts/resolve-lkai-config.sh .github/lkai.json review
#
# 成功：退出碼 0，stdout 剛好四行（key=value 格式，可以直接附加到 $GITHUB_OUTPUT）：
#   provider=<供應商>
#   model=<模型>
#   fallback_provider=<fallback 供應商；設定檔沒有 fallback 時是空字串>
#   fallback_model=<fallback 模型；設定檔沒有 fallback 時是空字串>
# 失敗：退出碼 1，stderr 印出一行以 ::error:: 開頭的說明（指出要修正哪個設定），stdout 不印任何內容。
#   所有檢查都通過才會印出結果，所以失敗時 stdout 一定是空的。
#
# 設定檔的規則：
# - 最外層是物件，每個用途（例如 default、review）是一個物件，內容有 provider 與 model。
#   用途的值以 default 為底，再套上該用途有寫的欄位；用途是 default 時就是 default 本身。
# - fallback 是保留名稱，不是用途：它描述「主要供應商失敗時改用哪個供應商」，
#   以及「依主要模型查表得到的 fallback 模型」，格式如下。沒有 fallback 時，代表失敗時不改用其他供應商。
#     "fallback": { "provider": "codex", "models": { "<主要模型>": "<fallback 模型>" } }
# - fallback 的供應商與模型不能兩者都和主要的相同：改用 fallback 等於重送同一個請求，所以會失敗；只換供應商或只換模型都可以。
# - provider 只能是 anthropic、openai、google、codex（主要與 fallback 都一樣）。
# - model 必須是文字，不能是空的，只能由英文字母、數字、「.」、「_」、「-」組成。
#   這些值之後會寫進 GITHUB_OUTPUT 與 workflow 的訊息，所以不能含換行或其他特殊字元。
#
# 寫法的限制：macOS runner（xcode-27）的 bash 是 3.2。不使用關聯陣列、mapfile、${var,,} 等 bash 4 才有的功能；
# 變數後面緊接中文或全形標點時一律寫成 ${名稱}（bash 3.2 會把緊接的中文當成變數名稱的一部分）。
# 不依賴 set -e，每個會失敗的指令都明確處理。

# 讓 A-Z、a-z 這類字元範圍只比對 ASCII 字元，不受執行環境的語系影響
export LC_ALL=C
set -u

# 設定檔的路徑（第 1 個引數）
config=""

# 要使用的用途名稱（第 2 個引數）
profile=""

# json_string_content 解出來的字串內容（JSON 字串去掉前後引號的部分）
string_content=""

# require_provider、require_model_name 檢查通過後的值
checked_value=""

# escape_command_data <文字>：依 GitHub workflow command 的規則跳脫 % \r \n，
# 讓訊息只會是一行，不會被當成另一個 workflow command
escape_command_data() {
  # 要跳脫的文字
  local text="$1"
  text="${text//%/%25}"
  text="${text//$'\r'/%0D}"
  text="${text//$'\n'/%0A}"
  printf '%s' "$text"
}

# fail <訊息>：在 stderr 印出一行以 ::error:: 開頭的錯誤訊息並以退出碼 1 結束。
# 呼叫端不能把 fail 放在 $(...) 裡面，否則只會結束子 shell，整個 script 不會停止
fail() {
  printf '::error::%s\n' "$(escape_command_data "$1")" >&2
  exit 1
}

# json_string_content <JSON 文字>：判斷 JSON 文字是不是字串。
# 是字串時，把內容（去掉前後引號）存進 string_content 並回傳 0；不是字串時回傳 1。
# 引數是 jq 的 tojson 輸出，字串裡的換行、引號、NUL 等都已經被跳脫成 \n、\"、\u0000 這類文字
json_string_content() {
  # 要判斷的 JSON 文字
  local text="$1"
  case "$text" in
    \"*\")
      text=${text#\"}
      string_content=${text%\"}
      return 0
      ;;
  esac
  string_content=""
  return 1
}

# describe_value <JSON 文字>：把設定裡的值轉成可以放進錯誤訊息的說明文字（印到 stdout）。
# 沒有設定（null）印「沒有設定」；字串印「內容」；其他型態印「JSON 文字」（不是文字）
describe_value() {
  case "$1" in
    null)
      printf '沒有設定'
      ;;
    \"*\")
      # 去掉前後引號的字串內容
      local inner
      inner=${1#\"}
      inner=${inner%\"}
      printf '「%s」' "$inner"
      ;;
    *)
      printf '「%s」（不是文字）' "$1"
      ;;
  esac
}

# require_provider <設定位置說明> <JSON 文字>：檢查值是不是允許的供應商。
# 通過時把供應商存進 checked_value；不通過時以錯誤訊息結束
require_provider() {
  # 錯誤訊息中用來指出是哪個設定的說明
  local where="$1"
  # 要檢查的 JSON 文字
  local encoded="$2"
  if json_string_content "$encoded"; then
    case "$string_content" in
      anthropic | openai | google | codex)
        checked_value="$string_content"
        return 0
        ;;
    esac
  fi
  fail "${where} 只能是 anthropic、openai、google 或 codex，目前的值：$(describe_value "$encoded")"
}

# require_model_name <設定位置說明> <JSON 文字>：檢查值是不是合法的模型名稱
# （文字、不是空的、只含英文字母、數字、「.」、「_」、「-」）。
# 通過時把模型名稱存進 checked_value；不通過時以錯誤訊息結束。
# 檢查的是 jq 輸出的 JSON 文字，所以結尾的換行、NUL 這類不容易被 shell 看見的字元，
# 會以 \n、\u0000 的樣子出現而被擋下
require_model_name() {
  # 錯誤訊息中用來指出是哪個設定的說明
  local where="$1"
  # 要檢查的 JSON 文字
  local encoded="$2"
  if ! json_string_content "$encoded"; then
    fail "${where} 必須是文字，只能由英文字母、數字、「.」、「_」、「-」組成，目前的值：$(describe_value "$encoded")"
  fi
  case "$string_content" in
    '' | *[!A-Za-z0-9._-]*)
      fail "${where} 不能是空的，而且只能由英文字母、數字、「.」、「_」、「-」組成，目前的值：$(describe_value "$encoded")"
      ;;
  esac
  checked_value="$string_content"
}

# read_profile_field <欄位名稱>：讀出指定用途（以 default 為底再套上用途自己的欄位）的欄位，
# 以 JSON 文字印到 stdout（欄位不存在時是 null）
# 這裡的 // {} 只會在設定檔沒有 default 時生效：main 已先檢查過，default 不是沒有，就是物件（null、false 在 main 就會失敗）
read_profile_field() {
  jq -r --arg p "$profile" --arg f "$1" '((.default // {}) + .[$p])[$f] | tojson' "$config" 2>/dev/null
}

# read_fallback_field <欄位名稱>：讀出 fallback 物件的欄位，以 JSON 文字印到 stdout（欄位不存在時是 null）
read_fallback_field() {
  jq -r --arg f "$1" '.fallback[$f] | tojson' "$config" 2>/dev/null
}

# read_fallback_model_for <主要模型>：從 fallback.models 查出主要模型對應的 fallback 模型，
# 以 JSON 文字印到 stdout（沒有對應時是 null）
read_fallback_model_for() {
  jq -r --arg m "$1" '.fallback.models[$m] | tojson' "$config" 2>/dev/null
}

# main <設定檔路徑> <用途名稱>：依序檢查引數、設定檔、用途、主要供應商與模型、fallback，
# 全部通過才在 stdout 印出四行結果；任何一項不通過就以 fail 結束（stdout 不印任何內容）
main() {
  # 主要供應商的 JSON 文字（檢查前的原始值）
  local provider_json=""
  # 檢查通過的主要供應商
  local provider=""
  # 主要模型的 JSON 文字（檢查前的原始值）
  local model_json=""
  # 檢查通過的主要模型
  local model=""
  # fallback 供應商的 JSON 文字（檢查前的原始值）
  local fallback_provider_json=""
  # 檢查通過的 fallback 供應商；沒有設定 fallback 時是空字串
  local fallback_provider=""
  # 依主要模型查到的 fallback 模型的 JSON 文字（檢查前的原始值）
  local fallback_model_json=""
  # 檢查通過的 fallback 模型；沒有設定 fallback 時是空字串
  local fallback_model=""

  if [ "$#" -ne 2 ]; then
    fail "引數數量不對，用法：bash .github/scripts/resolve-lkai-config.sh <設定檔路徑> <用途名稱>（例如：bash .github/scripts/resolve-lkai-config.sh .github/lkai.json review）"
  fi
  config="$1"
  profile="$2"

  if ! command -v jq >/dev/null 2>&1; then
    fail "找不到 jq，無法解析 lkai 設定"
  fi
  if [ ! -f "$config" ]; then
    fail "找不到 lkai 設定檔：${config}"
  fi
  if ! jq empty "$config" >/dev/null 2>&1; then
    fail "lkai 設定檔不是合法的 JSON，請檢查格式：${config}"
  fi
  if ! jq -e -s 'length == 1 and (.[0] | type == "object")' "$config" >/dev/null 2>&1; then
    fail "lkai 設定檔最外層必須剛好是一個物件（{ ... }）：${config}"
  fi

  # fallback 保留給 fallback 設定，不是用途
  if [ "$profile" = fallback ]; then
    fail "「fallback」是保留給 fallback 設定的名稱，不能當作用途名稱，請改用 .github/lkai.json 中的其他用途（例如 default 或 review）"
  fi
  if ! jq -e --arg p "$profile" 'has($p)' "$config" >/dev/null 2>&1; then
    fail ".github/lkai.json 沒有名為「${profile}」的設定"
  fi
  # 用途與 default 都必須是物件。沒有 default 這個鍵時允許；有寫 default 時，值一定要是物件。
  # 不能用 (.default // {})：jq 的 // 會把 null、false 也換成 {}，讓錯誤的 default 被放行，等到發版解析 default 時才會失敗。
  if ! jq -e --arg p "$profile" '(.[$p] | type) == "object" and ((has("default") | not) or (.default | type) == "object")' "$config" >/dev/null 2>&1; then
    fail ".github/lkai.json 的「${profile}」設定與 default 設定都必須是物件（{ ... }）；不需要 default 時請整段刪除 default 這個鍵，不要寫成 null 或 false"
  fi

  # 主要供應商與模型
  provider_json="$(read_profile_field provider)" || fail "讀取 .github/lkai.json 的「${profile}」設定失敗"
  require_provider ".github/lkai.json 的「${profile}」設定中，provider" "$provider_json"
  provider="$checked_value"

  model_json="$(read_profile_field model)" || fail "讀取 .github/lkai.json 的「${profile}」設定失敗"
  require_model_name ".github/lkai.json 的「${profile}」設定中，model" "$model_json"
  model="$checked_value"

  # fallback（有 fallback 這個鍵才檢查）
  if jq -e 'has("fallback")' "$config" >/dev/null 2>&1; then
    if ! jq -e '.fallback | type == "object"' "$config" >/dev/null 2>&1; then
      fail ".github/lkai.json 的 fallback 必須是物件（{ ... }），內容是 provider 與 models；不需要 fallback 時請整段刪除"
    fi

    fallback_provider_json="$(read_fallback_field provider)" || fail "讀取 .github/lkai.json 的 fallback 設定失敗"
    require_provider ".github/lkai.json 的 fallback.provider" "$fallback_provider_json"
    fallback_provider="$checked_value"

    if ! jq -e '.fallback.models | type == "object"' "$config" >/dev/null 2>&1; then
      fail ".github/lkai.json 的 fallback.models 必須是物件（{ ... }），要列出每個主要模型對應的 fallback 模型"
    fi
    fallback_model_json="$(read_fallback_model_for "$model")" || fail "讀取 .github/lkai.json 的 fallback.models 失敗"
    if [ "$fallback_model_json" = null ]; then
      fail ".github/lkai.json 的 fallback.models 缺少主要模型「${model}」的對應，請在 .github/lkai.json 的 fallback.models 補上這個模型要改用的 fallback 模型"
    fi
    require_model_name ".github/lkai.json 的 fallback.models 中，「${model}」對應的 fallback 模型" "$fallback_model_json"
    fallback_model="$checked_value"

    # fallback 的供應商與模型兩者都和主要的相同時，改用 fallback 等於重送同一個請求，沒有意義，所以視為設定錯誤
    if [ "$fallback_provider" = "$provider" ] && [ "$fallback_model" = "$model" ]; then
      fail ".github/lkai.json 的「${profile}」設定中，fallback 的供應商與模型和主要的完全相同（${provider} / ${model}），改用 fallback 等於重送同一個請求；請在 .github/lkai.json 的 fallback 改用不同的供應商或模型"
    fi
  fi

  # 全部檢查都通過才印出結果
  printf 'provider=%s\n' "$provider"
  printf 'model=%s\n' "$model"
  printf 'fallback_provider=%s\n' "$fallback_provider"
  printf 'fallback_model=%s\n' "$fallback_model"
}

main "$@"
