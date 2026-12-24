## Context

四個有自動修正的 CI（Backend、Backend Go、Infra、Web）都是「檢查 job 加上只在 PR 執行的修正 job」。四條發版線的部署在共用的 `deploy-component.yml`（Web 除外），測試部署在 `deploy-test.yml`。這些 workflow 的規則都由 `infra/contract/workflows` 的 Go 測試看守。

相關的既有決定（以 `spectra decisions` 查詢）：

- `align-infra-ci-tooling` 的「Infra CI 改成檢查 job 與 PR 專用的修正 job」：檢查與修正分成兩個 job，這個結構保留。當時檢查 job 最後一步叫 Fail if unformatted and cannot be auto-fixed，本 repo 的 PR 會維持通過；#197 要求改成一律失敗，由下面的決策處理。
- `02-push-autofix-with-app-token`：修正以 GitHub App 的 token 推送，推回的 commit 會觸發新的 run。改成檢查失敗之後，靠這一點讓 PR 重新變綠。
- `move-photo-bucket-to-storage-stack` 的 Non-Goals 把「略過說明與 Release Notes 路徑按模板拆開」留到之後，就是這次的範圍。
- `stream-package-zip-and-ci-followups` 的「build job 以 tomllib 再讀一次 Python 版號」：做法沿用，只補上結尾換行的處理。

## Goals / Non-Goals

**Goals:**

- PR 上的檢查結果如實反映格式問題與觸發的 commit。
- 修正 job 只推回格式修正。
- stack 不存在時，部署在推送映像之前就停下來。
- 主 spec 的文字和實作一致。

**Non-Goals:**

- 不在 GitHub 設定必要檢查。這次只讓結果正確，要不要設由使用者另外決定。
- 不把 Platform CD 拆成兩條發版線。一次 bump 仍會同時部署兩份平台模板，`infra/README.md` 保留「bump 之前先確認 bucket 有沒有未發布的變更」這個步驟。
- 不讓 CD 建立正式 stack。首次建立與匯入照舊在本機做。
- 不改任何 CloudFormation 模板、參數檔或執行中的程式。

## Decisions

### 格式不符時檢查 job 一律失敗，修正 job 以 !cancelled() 接續

檢查 job 最後一步的條件只留「檢查失敗」，步驟改名為 `Fail if unformatted`（Backend CI 是 `Fail if Ruff issues were found`）。四個修正 job 的 `if` 最前面加上 `!cancelled() &&`：沒有寫狀態函式時，GitHub 會隱含 `success()`，檢查 job 失敗後修正 job 就永遠被略過。

修正 job 讀得到 `format_failed` 的依據：GitHub runner 在 job 結束時計算 outputs，不看 job 成敗（`actions/runner` 的 `JobExtension.cs`）。這是讀原始碼得到的，所以合併前要在 PR 上實測一次。

- 不採用「檢查 job 維持通過，另外加一個彙整 job」：多一個 job，而且彙整 job 要等修正 job 結束才有結果。
- 不採用 `always()`：run 被取消時修正 job 也會執行，舊的 run 可能推回過時的修正。

### 修正 job 以明確的範圍暫存，其他變更一律失敗

推回之前多一個步驟：`git add -u -- <範圍>` 只暫存已在版控裡的檔案，接著 `git status --porcelain --untracked-files=all` 除了「已暫存的修改」以外還有其他行時就失敗。

- 範圍是 Backend `'*.py'`、Backend Go 與 Infra `'*.go'`、Web `src`，都相對於 job 的工作目錄。
- 不寫 `'*.pyi'`：repo 沒有這種檔案，`git add` 比對不到任何檔案時會以 128 結束。
- `git status` 的結果先存進變數再比對。GitHub 沒有指定 `shell` 時不開 `pipefail`，直接接管線會把失敗當成沒有變更。

### Web CI 檢查觸發的 commit，格式問題在 main 端時要先合併 main

Web CI 的測試、建置與格式檢查在同一個 job，刪掉 `ref` 之後三者都檢查合併後的 commit。只有 `main` 端的檔案格式不符時，修正 job 在 PR 分支上沒有東西可修，PR 會維持紅燈，要先把 `main` 合併進來；檢查 job 的錯誤訊息寫明這個做法。訊息不寫成「`main` 的檔案格式不符」：檢查 job 用合併後的 lockfile 安裝 Prettier，修正 job 用 PR 分支的，`main` 升級 Prettier 之後也會出現檢查失敗、修正 job 卻沒有東西可修的情況。

- 不採用「把 Web 的格式檢查拆成獨立 job」：多裝一次 pnpm 依賴，而且 `main` 上的格式由推送到 `main` 的 Web CI 看守，這種情況很少。

### Web 版號以標準函式庫的 python3 數頂層的 version

JSON 解析器對重複的鍵只留最後一個，只比兩次讀到的值看不出來。以 `python3 -I -c` 加上 `object_pairs_hook=list` 讀出頂層所有的鍵，數 `version` 有幾個。跳脫寫法（`"\u0076ersion"`）會先還原，所以算同一個鍵。

- 不採用 Node.js：`JSON.parse` 沒有辦法看到重複的鍵，要自己寫解析器。
- 兩個交叉比對步驟都在輸出的最後加一個句點，取值後再去掉，保留結尾的換行。

### 部署前以 describe-stacks 確認 stack 存在

在取得 AWS 憑證之後、登入 ECR 之前，對每個要更新的 stack 執行 `aws cloudformation describe-stacks`，只取 `StackStatus`。狀態是 `REVIEW_IN_PROGRESS`（只有變更集）時當成不存在，因為 `aws cloudformation deploy` 遇到它也是走建立。

- 正式與測試的部署角色都已有 `cloudformation:DescribeStacks`，不必改權限。
- 檢查放在共用的 deploy job，三條後端發版線的四個正式 stack 都適用。只檢查 `prod-photo-storage` 反而要在共用 workflow 加特例。
- 測試環境的四個 stack 也逐一檢查。它們第一次都依序在本機建立，因為其中三個（`photo-resources` 以外）建立時要給受保護的參數。`test-photo-storage` 不存在時，部署會多出一個沒有 CORS 的新 bucket，後面的 stack 通常接著失敗；只有 `test-api-gateway` 不存在時，會多出一個沒有 CORS 的新 API，而且部署顯示成功。另外兩個一起檢查，不必為每個 stack 分別說明理由。

### Platform CD 的路徑按檔案列出，並看守沒有漏列

`skip_notice_paths` 改成四個檔案，Release Notes 的路徑改成七個（兩份模板、`VERSION` 與四個參數檔）。看守測試確認 `infra/platform` 底下的每個檔案都列在 Release Notes 的路徑裡，之後新增檔案卻漏列時會失敗。

### spec 文字以實作為準

- 三份元件規格的 warning 條件補上「release tag 所在的 commit 是驗證的 commit 的祖先」，和共用規格與 `deploy-component.yml` 的判斷相同。
- 「只改合約測試」「只改平台參數檔」「只改部署內容以外的檔案」三個情境補上前提：上一個 commit 的部署內容沒有未發布的變更。
- 部署前再檢查一次的時間點，寫成「重新取得 `main`」那一刻。之後才合併的情況由需求「Deployment gates decide on one snapshot of main」規範。
- #139 的第 3 項（只重跑 release 時的比較基準）已由 PR #214 的需求「Releases refuse a re-run of only the release」取代，不再處理。

## Implementation Contract

- **看得到的行為**：spec 的情境與範例表。
- **看守**：每一項都有會失敗的測試；workflow 的腳本以臨時 repo 或假的 `aws` 實際執行，不只比對文字。
- **範圍內**：proposal 的 Impact 列出的檔案。
- **範圍外**：CloudFormation 模板、參數檔、四個元件的程式與版號、GitHub 的分支保護設定。

## Risks / Trade-offs

- [PR 會先看到紅燈] → 檢查 job 用一則訊息涵蓋所有情況：本 repo 的 PR 會自動修正並推回，等新的 run；其他情況（fork 的 PR、推送到 `main`、手動執行）在本機執行格式化指令後重新提交。Web 再加一句：修正 job 沒有推回時，先把 `main` 合併到 PR 分支。不拆成多個條件不同的步驟，因為失敗步驟要是檢查 job 的最後一步，條件也只留「檢查失敗」。`infra/README.md` 一起說明。
- [修正 job 讀不到失敗 job 的 output] → 合併前在 PR 上實測；不成立時改成由修正 job 自己再檢查一次格式。這個備案會讓檢查 job 因為測試等其他原因失敗時，修正 job 也執行，和 spec 的規定相反，所以採用之前要先以 `/spectra-ingest` 修改那條規定，並一起改 `autofix_rules_test.go` 的看守。
- [Web 的安裝步驟改到已在版控裡的檔案，以前會被悄悄推回，之後修正 job 會失敗] → 失敗訊息列出檔案，這正是要看到的情況。
- [正式 stack 日後想由 CD 首次建立時會被擋下] → 錯誤訊息與 `infra/README.md` 都寫明先在本機建立或匯入。

## Migration Plan

單一 PR，合併後立即生效，不部署任何元件。要復原時 revert 這個 PR。
