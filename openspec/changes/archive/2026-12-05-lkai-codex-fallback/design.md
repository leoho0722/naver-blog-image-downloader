## Context

CI/CD 有兩個地方用 LKAIKit 的 `lkai` 呼叫 AI：

- PR AI Review（`.github/workflows/pr-ai-review.yml`）：`run-review.sh` 以 `run_lkai` 分批並行送出各段、以 `ask_lkai` 送出彙整請求，供應商與模型來自 `.github/lkai.json` 的 `review` 設定（`anthropic / claude-opus-5-5`），標題以 `--model-label` 寫出。
- Release Notes（`.github/actions/generate-release-notes`）：Web CD 與兩條後端 CD（經 `deploy-backend-component.yml`）的 release job 以 `ask_lkai` 撰寫，使用 `default` 設定（`anthropic / claude-sonnet-5-5`），失敗時改用 commit 記錄。

兩者都經 `.github/actions/setup-lkai` 建置 lkai（以 SHA 固定 LKAIKit 0.1.1）並讀出供應商與模型；金鑰以環境變數交給 lkai（`LKAI_ANTHROPIC_API_KEY` 等三個）。2026-12-05 Anthropic 額度用完後，PR #55 的封存 commit 上 PR AI Review 送出請求約 0.3 秒就以退出碼 1 失敗（run 47488707396 實測，訊息「Your credit balance is too low」），審查不完整；同一天 Backend CD 與 Web CD 的 Release Notes 也改用了 commit 記錄。

LKAIKit 0.2.0（tag `0.2.0` → `5bc42f337464aa304591243e0042692635a02e8a`）新增 `--provider codex`：憑證是 Codex `~/.codex/auth.json` 的 `tokens.access_token`，以環境變數 `LKAI_CODEX_ACCESS_TOKEN` 傳入；token 從發出起最多約 10 天到期，到期或 5 分鐘內到期時 lkai 在送出前以退出碼 64 拒絕；lkai 不讀也不更新 refresh token。lkai 的退出碼：0 成功、1 服務錯誤／逾時／回應無法解讀、2 回答不完整、64 輸入不合法（README「`lkai` 命令列工具」一節）。0.2.0 的 composite action 輸出（`path`、`version`）和 0.1.1 相同。

先前的相關決策：`pr-ai-review-chunked-inline` 的「多段並行送審並延後印出 lkai 訊息」要求並行送審時 `run_lkai` 不印任何內容、整批結束後才依序印出，這次的 fallback 必須維持這個限制；同一個 change 的 Non-Goals「不改動 Release Notes 流程」是那個 change 自己的範圍限制，這次可以修改。

## Goals / Non-Goals

**Goals:**

- Anthropic 呼叫失敗（沒有收到回答）時，PR AI Review 的每一段與彙整請求、以及 Release Notes，自動改用 Codex 重送一次，模型依對應表選擇。
- 實際作答的供應商與模型在 review 標題、Release Notes 結尾與 log 中都看得出來，改用 fallback 時有 workflow warning。
- 設定錯誤（供應商不支援、模型名稱不合法、缺少對應的 fallback 模型）在建置 lkai 之前就失敗，不送出任何請求。
- 新增的設定解析與 fallback 邏輯有單元測試，在 GitHub Scripts Test 執行。

**Non-Goals:**

- 不自動更新 token，也不在到期前提醒：lkai 不讀 refresh token；到期後 fallback 以退出碼 64 失敗，行為等同沒有 fallback。需要時另開 change 做到期提醒。
- 不改用 self-hosted runner：LKAIKit README 寫明從 GitHub-hosted runner 呼叫 Codex 端點會不會被擋還沒有驗證，這次以 PR 驗收確認，被擋時再評估（2026-12-05 PR #56 的 run 47524313160 已確認沒有被擋）。
- 不以 OpenAI API 金鑰（`--provider openai`）當 fallback：使用者 2026-12-05 選擇照原需求使用 Codex。
- 不鏈接第三個供應商，fallback 只有一層。
- 不改變審查結果的判定規則：只改變「一個請求何時算失敗」，段落失敗、彙整失敗的後續處理照舊。
- 不升版：後端、Web 與 Backend Go 的版號都不變，見決策「只調整 workflow，不升版」。
- 不修改 `apps/` 底下的文件：改到 `apps/backend` 底下的檔案會觸發 Backend CI，Backend CD 在版號沒有 bump 時會失敗。元件文件的 GitHub 設定清單（目前只列 `LKAI_ANTHROPIC_API_KEY`）之後和下一次元件改動一起補上 `LKAI_CODEX_ACCESS_TOKEN`。
- Claude 不讀取 `~/.codex/auth.json`、不代為設定 secret：access token 是使用者 ChatGPT 帳號的憑證，由使用者自己執行設定指令。

## Decisions

### 在公開 repo 使用 Codex access token（使用者已接受風險）

這個 repo 是公開 repo，LKAIKit README 寫明 Codex access token「只用在私有 repo 的 CI」（Codex 的 CI 文件要求 ChatGPT 登入不要用在公開或開源的 repo）。2026-12-05 提出三個選項：改用 OpenAI API 金鑰、照原需求用 Codex、先把 repo 改成私有（免費方案的私有 repo 不能用 GitHub Pages，macOS runner 以 10 倍扣免費分鐘數）。使用者選擇照原需求用 Codex，接受 OpenAI 可能修改或封鎖端點、token 約每 10 天要手動更新。secret 只傳給呼叫 lkai 的步驟；fork 的 PR 拿不到 repository secret。

### fallback 設定以主要模型對應 fallback 模型

`.github/lkai.json` 新增保留鍵 `fallback`，不是用途設定：

```json
"fallback": {
    "provider": "codex",
    "models": {
        "claude-opus-5-5": "gpt-6.2-astra",
        "claude-sonnet-5-5": "gpt-6.2-sol"
    }
}
```

fallback 模型由主要模型查表取得，而不是在每個用途各寫一份：換某個用途的主要模型時，若忘了補對應，設定檢查直接失敗並指出缺少哪個模型，不會靜默地改用不相稱的模型。沒有 `fallback` 鍵時沒有 fallback，行為和現在相同。供應商白名單加上 `codex`（主要與 fallback 都適用）；模型名稱只允許英數字與 `.`、`_`、`-`，因為它會寫進 `GITHUB_OUTPUT` 與 workflow warning。fallback 組合（供應商與查表得到的模型）不得和主要組合完全相同（2026-12-05 依 PR #56 的 AI 審查補上）：相同時重送的是同一個請求，而且 `lkai_fallback_warning` 以「`.used` 和主要組合不同」判斷是否改用了 fallback，實際重送了也不會發出 warning；設定檢查直接拒絕這種設定。

### 只在沒有收到回答時改用 fallback，而且只重送一次

主要供應商的退出碼不是 0 也不是 2 時改用 fallback：1 涵蓋額度用完、速率限制、服務過載與逾時；64 涵蓋主要供應商的金鑰沒有設定（例如之後移除 Anthropic 金鑰），真正的命令列錯誤在 fallback 也會以 64 失敗，只多花不到一秒。退出碼 2 表示主要供應商有回應、只是回答不完整，不重送：呼叫端已有處理（段落算失敗、Release Notes 改用 commit 記錄），重送會讓成本加倍而模型的輸出上限問題通常一樣存在。fallback 也失敗時，以 fallback 的退出碼作為結果，不再嘗試其他供應商。

### fallback 在 run_lkai 內完成，並記錄實際使用的供應商與模型

fallback 放在 `lkai-helpers.sh` 的 `run_lkai`，PR AI Review 與 Release Notes 共用。`run_lkai` 維持「不印出任何內容」：主要與 fallback 兩次的 stderr 依序合併寫進 `<輸出檔>.err`，中間夾一行說明改用 fallback 的原因；實際作答（最後一次嘗試）的「供應商 / 模型」寫進 `<輸出檔>.used`。呼叫端在可以印出時才以 `lkai_fallback_warning` 發出 warning。這樣並行送審的 `::stop-commands::` 區塊仍不會交錯（延續「多段並行送審並延後印出 lkai 訊息」）。

### 標題的模型標籤由 build-review 依有效結果組出

2026-12-05 verify 與 review 發現：原本 `run-review.sh` 以 lkai 退出碼 0 認定成功、以 `lkai_join_used_labels` 組出標籤，但主 spec 規定回答沒有合格 JSON 時該段算失敗（Scenario「Answer without a valid JSON block fails the chunk」），`review.mjs` 也只採用格式正確的段落與解析成功的彙整。兩邊認定不一致時，退出碼 0 但格式不合格的 fallback 回答會被列進標題，沒有任何有效結果時也不會退回主要組合。改由 `ai-review.mjs build-review` 讀取各請求的 `.used`，並以 `review.mjs` 判斷段落與彙整是否有效的同一套結果決定要列入哪些組合：「成功」只有一種定義，標籤的組法也能用 `review.test.mjs` 測試。`run-review.sh` 不再判斷退出碼，`lkai_join_used_labels` 沒有呼叫端，一併移除。

### 設定解析抽成可測試的 script

`setup-lkai` 原本在 action 裡直接以 jq 解析設定。加上 fallback 後分支變多（保留名稱、白名單、模型格式、查表），抽成 `.github/scripts/resolve-lkai-config.sh`，由 `node:test` 以暫存設定檔測試；action 只負責呼叫它並把結果寫進 `GITHUB_OUTPUT`。

### 只調整 workflow，不升版

使用者決定（2026-12-05，取代 propose 時「比照 #30 升後端與 Web 的 patch 版」的計畫）：這次只調整 workflow，沒有改到 Web 與 Backend 的原始碼，所以三個元件都不升版。改動只有 `.github/` 底下的檔案、`infra/contract/workflows` 的看守測試與根目錄 `README.md`：Backend CI 與 Web CI 的路徑篩選都不包含這些路徑，合併後不會觸發 Backend CD 與 Web CD；Backend Go CI 會因 `infra/contract/**` 觸發，Backend Go CD 在 `VERSION` 沒有 bump 時只略過並輸出 notice。只改 PR AI Review 的 #35、#36 也沒有升版。代價是合併後不會發版，Release Notes 的 fallback 要到下一次發版才實際跑到；`run_lkai` 的 fallback 是 PR AI Review 與 Release Notes 共用的，由這個 PR 的 PR AI Review 實際驗證。

## Implementation Contract

**行為**

- 主要供應商成功：和現在完全相同，只多寫一個 `<輸出檔>.used`。
- 主要供應商沒有回答（退出碼不是 0、2）且有設定 fallback：以同一個提示詞檔與同一組 lkai 選項，改用 fallback 的供應商與模型重送一次；回傳 fallback 的退出碼，輸出檔是 fallback 的回答。
- PR AI Review：每段結束後的 log 照舊印出「第 n 段：lkai 退出碼 X」；改用 fallback 的段落另外發出 warning「第 n 段：主要供應商失敗，改用 fallback（codex / gpt-6.2-astra）」，彙整請求同樣發出 warning；review 標題列出取得有效結果的段落與被採用的彙整實際使用的組合（依送出順序去重，以「、」串接），沒有任何有效結果時顯示主要組合。
- Release Notes：成功時結尾寫出實際使用的供應商與模型；改用 fallback 時發出 warning；兩次都失敗時照舊改用 commit 記錄並發出原本的 warning。

**介面**

- `.github/lkai.json`：如上「fallback 設定以主要模型對應 fallback 模型」。
- `bash .github/scripts/resolve-lkai-config.sh <設定檔> <用途>`：成功時以退出碼 0 在 stdout 印出四行 `provider=…`、`model=…`、`fallback_provider=…`、`fallback_model=…`（沒有 fallback 時後兩行的值是空字串）；失敗時在 stderr 印出 `::error::` 開頭、指出要修正哪個設定的訊息，以退出碼 1 結束，stdout 不印任何內容。檢查項目與 spec「Model configuration is validated before any request」一致。bash 3.2 相容。
- `.github/actions/setup-lkai`：先執行上述 script（建置 lkai 之前），輸出 `provider`、`model`、`fallback_provider`、`fallback_model`、`version`；LKAIKit 改以 `5bc42f337464aa304591243e0042692635a02e8a # 0.2.0` 固定；註解的金鑰清單加上 `codex：LKAI_CODEX_ACCESS_TOKEN`。
- `lkai-helpers.sh`：
  - 新增選填環境變數 `LKAI_FALLBACK_PROVIDER`、`LKAI_FALLBACK_MODEL`（兩者都有值才啟用 fallback）。
  - `run_lkai <提示詞檔> <輸出檔> [選項…]`：行為如上；`<輸出檔>.err` 是主要嘗試的 stderr，改用 fallback 時接著一行「主要供應商 <組合> 失敗（退出碼 N），改用 fallback <組合> 重送」與 fallback 的 stderr；`<輸出檔>.used` 是一行「<供應商> / <模型>」；不印出任何內容。
  - `ask_lkai`：對外行為不變（呼叫 `run_lkai` 後印出 `.err`）。
  - 新增 `lkai_fallback_warning <輸出檔> <請求名稱>`：`.used` 和主要組合不同時，印出一行 `::warning::<請求名稱>：主要供應商失敗，改用 fallback（<組合>）`；相同或沒有 `.used` 時不印。
- `pr-ai-review.yml` 的「分段送審」步驟 env 加上 `LKAI_FALLBACK_PROVIDER`、`LKAI_FALLBACK_MODEL`（setup-lkai 的輸出）與 `LKAI_CODEX_ACCESS_TOKEN: ${{ secrets.LKAI_CODEX_ACCESS_TOKEN }}`；其他步驟不拿到這個 secret。
- `pr-ai-review.yml` 的 job `timeout-minutes` 由 60 調為 90，容納主要供應商逾時後改用 fallback 的最長耗時（估算見 Risks）。
- `generate-release-notes`：新增選填 input `codex_access_token`；生成步驟 env 加上 fallback 兩個變數與 `LKAI_CODEX_ACCESS_TOKEN`；action 的 `provider`、`model` 輸出改述為「設定的主要供應商、模型」。
- Web CD 傳入 `codex_access_token: ${{ secrets.LKAI_CODEX_ACCESS_TOKEN }}`；`deploy-backend-component.yml` 的 `workflow_call.secrets` 新增選填的 `LKAI_CODEX_ACCESS_TOKEN`，只有 release job 讀取並傳給 action；`backend-cd.yml` 與 `backend-go-cd.yml` 以同名運算式指名傳入。
- `github-scripts-test.yml` 以 `node --test '.github/scripts/*.test.mjs' '.github/scripts/ai-review/*.test.mjs'` 執行兩層的測試；pull_request 與 push 的路徑篩選除了 `.github/scripts/**` 也包含 `.github/lkai.json`，只改設定檔的 PR 也會執行設定檔測試。
- `ai-review.mjs build-review`：`--model-label` 的意義改為「沒有有效結果時顯示的主要組合」（`run-review.sh` 傳入 `${LKAI_PROVIDER} / ${LKAI_MODEL}`）；依段落順序讀取有效段落的 `<results>/chunk-<n>.out.used`，彙整結果被採用時再讀 `<彙整輸出檔>.used`，各取第一行、略過不存在或空的檔案、依順序去重後以「、」串接成標籤；結果為空時使用 `--model-label`。標籤組法是 `review.mjs`（或同目錄模組）的純函式，讀檔在 `ai-review.mjs`。

**失敗模式**

- 設定錯誤：setup-lkai 在建置前失敗，PR AI Review 不收集、不規劃、不發布；Release Notes 所在的 release job 失敗（和現在設定錯誤時相同）。
- token 沒有設定、到期或被拒：fallback 以退出碼 64 或 1 失敗，log 印出 lkai 的訊息（到期時含 UTC 到期時間）；結果等同沒有 fallback。
- 實際作答的組合只由 `.used` 判斷；`.used` 遺失時 warning 不印，標籤略過那一筆，全部略過時標題顯示主要組合。

**驗收**

- `node --test '.github/scripts/*.test.mjs' '.github/scripts/ai-review/*.test.mjs'` 通過；在本機另以 macOS 內建的 `/bin/bash`（3.2）執行 lkai 相關測試也通過。
- `actionlint` 沒有錯誤；`infra/contract` 的 `go test ./...` 通過。
- 這個 change 的 PR 上，PR AI Review 在 Anthropic 額度用完的情況下改用 Codex 完成審查：log 有改用 fallback 的 warning，review 標題顯示 `codex / gpt-6.2-astra`。

**範圍**

- 範圍內：上述設定、共用函式、PR AI Review 與 Release Notes 的接線、看守測試的 secret 清單、根目錄 `README.md`。
- 範圍外：Non-Goals 所列各項（含版號與 `apps/` 底下的文件）；review.mjs 的標題格式（`### 🤖 LKAIKit Review（<標籤>）` 不變；標籤改由 build-review 依有效結果組出，屬範圍內）；審查提示詞與判定規則。

## Risks / Trade-offs

- [公開 repo 使用 ChatGPT 登入的 token，違反 Codex 對 CI 的要求，OpenAI 可能修改或封鎖端點] -> 使用者 2026-12-05 已知並接受；被封鎖時 fallback 失敗，結果等同沒有 fallback。
- [token 代表使用者的 ChatGPT 帳號登入，範圍比 API 金鑰大] -> 只傳給呼叫 lkai 的步驟；fork 的 PR 拿不到 secret；GitHub 會在 log 中遮蔽 secret 的值。PR AI Review 會執行 PR 分支上的 script，來自本 repo 的 PR 作者因此讀得到它，和目前的 Anthropic 金鑰相同（這類作者本來就有寫入權限）。
- [token 最多約 10 天到期] -> lkai 到期前 5 分鐘起以退出碼 64 拒絕，log 寫出到期時間；README 寫明更新方式；到期期間 PR AI Review 審查不完整、Release Notes 改用 commit 記錄。
- [主要供應商逾時才改用 fallback 時，單一請求最長耗時加倍] -> 段落 300 秒、彙整 300 秒、Release Notes 180 秒各變成兩倍（依 lkai 的 `--timeout` 推算的上限）；額度用完時主要供應商約 0.3 秒就回錯誤（run 47488707396 實測），實際只多一次 fallback 的時間。Release job 的 `timeout-minutes: 30` 足以容納 Release Notes 的 6 分鐘上限。PR AI Review 每批最多同時送 3 段，最長耗時從每批 5 分鐘變成 10 分鐘，彙整請求同樣從 5 分鐘變成 10 分鐘：12 段約為 4 批 × 10 分鐘 + 彙整 10 分鐘 = 50 分鐘，再加上建置 lkai 與收集、規劃、發布的時間（估算，依 `--timeout` 推算，沒有實測；以實際 run 的步驟耗時確認），會逼近原本 job 的 `timeout-minutes: 60`，被取消時連已取得的結果都發不出去。因此調為 90（依同樣的估算，約可容納 21 段）；超過 6 段時本來就會提醒拆小 PR。
- [CI 與使用者自己的 Codex 共用 ChatGPT 方案額度] -> 額度用完時 lkai 回報額度錯誤（退出碼 1），fallback 失敗。
- [`gpt-6.2-astra`、`gpt-6.2-sol` 是否在使用者方案中可用尚未驗證] -> PR 驗收時以實際審查確認；不可用時服務回報錯誤，只需修改對應表。2026-12-05 run 47524313160 已確認 `gpt-6.2-astra` 可用；`gpt-6.2-sol` 只用在 Release Notes，要等之後發版、而且 Anthropic 失敗時才會實際呼叫，目前仍未驗證。

## Migration Plan

1. 合併前，使用者在登入 Codex 的電腦執行 `codex` 更新 `~/.codex/auth.json`，再於這個 repo 的資料夾執行 `jq -r .tokens.access_token ~/.codex/auth.json | gh secret set LKAI_CODEX_ACCESS_TOKEN`。
2. 這個 change 的 PR 觸發 PR AI Review，以 PR 分支上的新流程實際驗證 fallback。
3. 合併後不會發版（沒有升版，Backend CI 與 Web CI 也不會觸發）。下一次 Backend 或 Web 發版時，觀察 Release Notes 結尾寫出的實際組合；Anthropic 仍沒有額度時應為 `codex / gpt-6.2-sol`。
4. 回復：從 `.github/lkai.json` 移除 `fallback` 即回到單次嘗試，不需還原程式。
