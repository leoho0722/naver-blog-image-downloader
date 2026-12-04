## 1. 準備

交辦時使用單一任務。主對話提供該項的完整需求、參考檔與可修改的路徑；共同參考為根目錄 `CLAUDE.md` 與本變更的 design。各任務中的「Luna」指當次交辦的實作者（Claude 實作 subagent，依難易度選 `haiku-max-implementer` 或 `sonnet-xhigh-implementer`）。依 design「由實作者執行 archify」，產生圖的任務中 Luna 可以執行 archify 的 `finalize` 與它的修正流程需要的指令，但不得執行 git 寫入；主對話負責審閱、git 與 GitHub 操作。repo 為公開，圖與任何紀錄都不得寫入帳號 ID、含帳號 ID 的 ARN、API ID 或網址、bucket 名稱、函式實際名稱、secret 名稱或本機絕對路徑。

- [x] 1.1 主對話從最新的 `main` 以 `git checkout -b features/refresh-architecture-diagrams` 開分支，並確認 archify 可以執行：`node ~/.agents/skills/archify/bin/archify.mjs` 的版本或說明指令能正常輸出。完成後：分支位於 `origin/main` 的最新 commit 上，archify 的版本記錄在本檔的驗收紀錄。
- [x] 1.2 [after: 1.1] Luna 依 design「外觀套用 LeoKit」「LeoKit 樣式層的產生與套用」建立 `.archify/leokit/leokit-theme.css`（LeoKit 0.1.0 的 token 值，只覆寫 `classic` 亮暗兩組的非分類變數與字型，檔頭註明版本與對應規則）與 `.archify/leokit/apply-leokit-theme.mjs`（冪等地在 HTML 的 `</head>` 前加入或取代 `<style id="leokit-theme">`，缺少預期變數時失敗而不寫入）；LeoKit 的 token 值由主對話從 Web 檢查用 Docker volume 中的 `@leoho0722/leokit/dist/tokens.css` 提供。完成後：以舊圖 `naver-system.html` 的副本（放在 scratchpad，不改 repo 中的舊圖）執行腳本兩次，第二次檔案內容不變；`node ~/.agents/skills/archify/bin/archify.mjs check <副本> --json` 回 `ok: true`；主對話以 Claude in Chrome 開啟副本，`classic` 亮暗兩組呈現 LeoKit 的背景、面板、文字、框線與字型，元件分類色與 archify 相同，切到其他三種樣式時外觀不變；對一份刪掉 `--panel` 定義的副本執行時，腳本失敗且不寫入。

## 2. 產生架構圖

- [x] 2.1 [after: 1.1, 1.2] Luna 依 design「五張圖與類型」「資料夾與命名」「內容與畫法」「不放進圖的識別值」產生 Web 架構圖（`architecture`，slug `naver-web`，資料夾 `.archify/architecture-naver-web-<YYYYMMDD-HHMMSS>/`），內容依據 `apps/web/src` 的 `routes.tsx`、`pages/`、`lib/stores/`、`lib/api/`、`lib/config/`、`components/blog-input/`（含 `LeoKitBlogControls.tsx`），以及 `.github/workflows/deploy-pages.yml`：涵蓋頁面路由、狀態管理、API client 對 `POST /api/photos` 與 `POST /api/photos/agent` 的呼叫、「使用 AI 解析」開關（預設關閉）、LeoKit 控制項、隱私政策頁與 GitHub Pages 部署。完成後：`finalize --repo-root <repo> --quality showcase` 結束代碼為 0，validate、deliver、strict check 與 browser-check 都通過，之後以 `.archify/leokit/apply-leokit-theme.mjs` 加入 LeoKit 樣式層，`archify check --json` 回 `ok: true`；主對話以 Claude in Chrome 開啟 `naver-web.html`，確認 `classic` 亮色與暗色呈現 LeoKit 外觀且清楚可讀、文字沒有超出方框、內容與上述原始碼一致、沒有 design 所列的識別值。
- [x] 2.2 [after: 1.1, 1.2] Luna 依 design「五張圖與類型」「資料夾與命名」「內容與畫法」「不放進圖的識別值」產生 Python Backend 架構圖（`architecture`，slug `naver-backend`），內容依據 `apps/backend/src` 的 `app.py`、`router.py`、`routes/photos.py`、`job_store/`（`job.py`、`log.py`、`package.py`、`base.py`）、`helper.py`，以及 `infra/photo-resources.yaml` 與 `infra/api-gateway.yaml` 中 Python 相關的資源：涵蓋 `POST /api/photos` 的 `download`、`status`、`package`、`package_status`，照片 bucket 的 `jobs/` 與 `packages/`、自我非同步呼叫、Playwright 擷取，以及 AI 任務完成後由 Python 打包。完成後：`finalize` 結束代碼為 0 且四項檢查通過，之後加入 LeoKit 樣式層且 `archify check --json` 回 `ok: true`；主對話以 Claude in Chrome 開啟 `naver-backend.html`，確認 `classic` 亮暗兩組呈現 LeoKit 外觀且清楚可讀、文字沒有超出方框、內容與原始碼一致、沒有識別值，且圖中沒有已移除的 `/api/whatsNew`。
- [x] 2.3 [after: 1.1, 1.2] Luna 依 design「五張圖與類型」「資料夾與命名」「內容與畫法」「不放進圖的識別值」產生 Go AI 解析器架構圖（`architecture`，slug `naver-backend-go`），內容依據 `apps/backend-go` 的 `main.go`、`submit.go`、`worker.go`、`parser.go`、`candidates.go`、`job_store.go`、`secret.go`、`observability.go`，以及 `infra/ai-parser.yaml` 與 `infra/api-gateway.yaml` 的 AI 路由：涵蓋 `POST /api/photos/agent` 的提交與 `Idempotency-Key`、背景 worker、SmartEditor 規則與 Anthropic 模型呼叫、Secrets Manager 中的正式 Anthropic secret、S3 任務格式與 Python 的狀態查詢及打包銜接，以及只在正式環境對 AI 路由的節流。完成後：`finalize` 結束代碼為 0 且四項檢查通過，之後加入 LeoKit 樣式層且 `archify check --json` 回 `ok: true`；主對話以 Claude in Chrome 開啟 `naver-backend-go.html`，確認 `classic` 亮暗兩組呈現 LeoKit 外觀且清楚可讀、文字沒有超出方框、內容與原始碼一致、沒有識別值。
- [x] 2.4 [after: 1.1, 1.2] Luna 依 design「五張圖與類型」「資料夾與命名」「內容與畫法」「不放進圖的識別值」產生 GitHub Workflows 圖（`workflow`，slug `naver-github-workflows`），內容依據 `.github/workflows/` 的 12 個 workflow（`backend-ci.yml`、`backend-cd.yml`、`backend-go-ci.yml`、`backend-go-cd.yml`、`deploy-backend-component.yml`、`web-ci.yml`、`web-cd.yml`、`deploy-pages.yml`、`deploy-test.yml`、`infra-ci.yml`、`pr-ai-review.yml`、`github-scripts-test.yml`）與 `infra/account-bootstrap.yaml` 的部署角色：涵蓋 PR 與 push 觸發的 CI、Backend CD 與 Backend Go CD 以 `workflow_run` 接在 CI 之後並呼叫共用部署 workflow（來源條件、版號已發布時失敗或略過、OIDC 部署角色、`production` environment、依序更新 stack、建立 tag 與 Release）、Web CD 與 Deploy Pages、手動觸發的 Deploy Test 與 `test` environment，以及 PR AI 審查。完成後：`finalize` 結束代碼為 0 且四項檢查通過，之後加入 LeoKit 樣式層且 `archify check --json` 回 `ok: true`；主對話以 Claude in Chrome 開啟 `naver-github-workflows.html`，確認 `classic` 亮暗兩組呈現 LeoKit 外觀且清楚可讀、文字沒有超出方框、觸發與先後順序和 workflow 檔一致、沒有識別值。
- [x] 2.5 [after: 2.1, 2.2, 2.3, 2.4] Luna 依 design「五張圖與類型」「資料夾與命名」「內容與畫法」「不放進圖的識別值」產生系統總覽圖（`architecture`，slug `naver-overview`），以 2.1～2.4 的圖與 design「內容與畫法」的共用名詞為準：涵蓋使用者、Web 網站（GitHub Pages）、HTTP API 的兩條路由、Python 函式、Go AI 解析器、照片 bucket、正式 Anthropic secret、測試與正式環境的邊界，以及 GitHub Actions 經 OIDC 與 CloudFormation 部署；元件內部細節不畫；依 design「不顯示 archify 的更新提示」，`finalize` 帶 `--no-update-notice`。完成後：`finalize` 結束代碼為 0 且四項檢查通過，HTML 不含 `data-archify-update-notice`，之後加入 LeoKit 樣式層且 `archify check --json` 回 `ok: true`；主對話以 Claude in Chrome 開啟 `naver-overview.html`，確認 `classic` 亮暗兩組呈現 LeoKit 外觀且清楚可讀、文字沒有超出方框、元件名稱與四張細節圖一致、沒有識別值。
- [x] 2.6 [after: 1.1, 1.2] Luna 依 design「第 6 張：API 完整呼叫流程（只在 artifact）」「內容與畫法」「不放進圖的識別值」產生 API 完整呼叫流程圖（`sequence`，slug `naver-api-flow`，資料夾 `.archify/sequence-naver-api-flow-<YYYYMMDD-HHMMSS>/`），內容依據 `infra/api-gateway.yaml`、`apps/web/src/lib/api/`、`apps/backend/src/app.py` 與 `router.py`、`apps/backend-go/submit.go` 與 `worker.go`：涵蓋 CORS 預檢、一般擷取、AI 擷取、狀態輪詢、打包與以預先簽署網址下載 ZIP，以及 API Gateway 以 Lambda proxy 整合轉發給兩個函式、只在正式環境對 AI 路由的節流。若循序圖的 `classic` 變數與架構圖不同，Luna 可調整 `.archify/leokit/` 的樣式檔與套用腳本，讓它依圖的類型處理。完成後：`finalize --repo-root <repo> --quality showcase` 結束代碼為 0 且四項檢查通過，之後加入 LeoKit 樣式層且 `archify check --json` 回 `ok: true`；主對話以 Claude in Chrome 開啟 `naver-api-flow.html`，確認 `classic` 亮暗兩組呈現 LeoKit 外觀且清楚可讀、文字沒有超出方框、四段流程與 CORS 預檢和原始碼一致、沒有識別值與 API 網址；這張圖不進 git。

## 3. 版控整理

- [x] 3.1 [after: 2.5, 2.6] 主對話依 design「舊圖與 .gitignore」以 `git rm` 刪除 `.archify/architecture-naver-system-20261024-120117/naver-system.html` 與 `naver-delivery.html`，並把 `.gitignore` 的 archify 白名單改為五個新資料夾中的最終 HTML（寫法比照舊的：放行資料夾、忽略資料夾內全部、放行 HTML），另放行 `.archify/leokit/`，刪除舊圖的白名單；`.gitattributes` 讓 `.archify/leokit/` 不標為產生的檔案。完成後：`git status --short --untracked-files=all -- . ':!openspec'` 只列出五個新 HTML、`.archify/leokit/` 的兩個檔案、兩個刪除的舊 HTML、`.gitignore` 與 `.gitattributes`；`git check-attr linguist-generated` 對 `.archify/leokit/` 的檔案為 unset、對五個 HTML 為 set；`git check-ignore` 確認五個資料夾中的 `candidate.json` 被忽略、五個 HTML 沒有被忽略，第 6 張的 `naver-api-flow.html` 與它的資料夾被忽略。

- [x] 3.2 [after: 2.2, 2.4, 2.6] Luna 依 design「LeoKit 樣式層的產生與套用」的交付紀錄一項，修改 `.archify/leokit/apply-leokit-theme.mjs`：寫入或確認已是最新後，若 HTML 旁有 `<檔名>.delivery.json`，改名為 `<檔名>.delivery.pre-leokit.json`（已有時取代），並在腳本註解與輸出訊息說明原因。完成後：在 scratchpad 以一份 archify 新輸出的副本與它的交付紀錄測試，套用後交付紀錄已改名、`archify check --json` 原地回 `ok: true`；沒有交付紀錄的副本照常套用；連續套用兩次 HTML 內容不變；缺少 `--panel` 的副本仍失敗且不寫入、不改名。
- [x] 3.3 [after: 2.4, 3.2] Luna 依 design「不顯示 archify 的更新提示」，以 2.1～2.4 與 2.6 各自資料夾中最終的 `candidate.json`（不修改）重新執行 `finalize <type> <candidate.json> <原本的 HTML 路徑> --repo-root <repo> --quality showcase --no-update-notice --out-dir <資料夾>/review-no-notice --json`，再以 3.2 之後的套用腳本加入 LeoKit 樣式層。完成後：5 次 `finalize` 結束代碼都為 0 且四項檢查通過；5 個 HTML 都不含 `data-archify-update-notice`、都含 `<style id="leokit-theme">`，原地 `archify check --json` 都回 `ok: true`；Luna 回報各圖重新輸出前後的大小。

## 4. 驗收與合併

- [x] 4.1 [after: 3.1, 3.3] 主對話依 design「不放進圖的識別值」與「內容與畫法」的共用名詞，驗收 6 張圖的整體一致性與識別值：先以最終的 `.archify/leokit/` 樣式檔與套用腳本對 6 個 HTML 重新套用一次。完成後：對 6 個 HTML（5 張進 git、第 6 張只在本機）執行 design Implementation Contract 中的識別值搜尋指令沒有輸出，以及依該處的做法搜尋 `infra/params/` 中的 bucket 名稱、API ID 與函式名稱，都沒有結果；6 個 HTML 都含 `<style id="leokit-theme">` 且都不含 `data-archify-update-notice`，再對 6 個檔案執行一次套用腳本後檔案內容都不變，`archify check --json` 都回 `ok: true`；以 Claude in Chrome 依序開啟 6 張圖，總覽與細節圖的元件名稱一致，`classic` 亮暗兩組都是 LeoKit 外觀；6 個 HTML 的實際大小記錄在本檔的驗收紀錄。
- [x] 4.2 [after: 4.1] 主對話依 design「Artifact 發布」發布一個 artifact「Naver Blog 圖片下載器｜架構圖」：先執行 Artifact 工具的 quickstart 並讀 artifact-design 指引，首頁以 LeoKit 的 token 呈現並列出 6 張圖的標題、說明與入口，6 個已套用 LeoKit 樣式層的 HTML 以檔案形式放在同一個 artifact；首頁與暫存檔放在 scratchpad。完成後：發布成功且 artifact 為私有；以 Claude in Chrome 開啟 artifact，首頁可進入每張圖，各圖的 `classic` 亮暗兩組是 LeoKit 外觀；首頁不含識別值；artifact 的網址只回報給使用者，不寫進 repo。
- [x] 4.3 [after: 4.1, 4.5] 主對話推送分支並開 PR，PR 說明列出五張圖與各自涵蓋的範圍。完成後：PR 的 CI 全部通過、審查沒有需要修正的問題，依使用者指示合併；PR 編號與合併 commit 記錄在本檔的驗收紀錄。
- [x] 4.4 [after: 4.2] Luna 依 design「外觀套用 LeoKit」的匯出一段與「LeoKit 樣式層的產生與套用」的檢查範圍，修改 `.archify/leokit/leokit-theme.css` 與 `apply-leokit-theme.mjs`：顏色規則同時命中 `html` 與 archify 匯出時放在 `body` 中的暫時 `div`；循序圖的泳道底色改為命中含循序圖頁面的 `html` 與其中帶 `data-theme` 的元素；必要變數改為樣式檔覆寫的變數中新舊版都有的全部變數，只在 `classic` 的兩個區塊中比對。完成後：在 scratchpad 的圖副本上，以 archify 匯出程式相同的方式（暫時 `div`）讀出的變數，`classic` 亮暗兩組都是 LeoKit 的值，`editorial` 等其他樣式仍是 archify 的值；循序圖副本的 `html` 與暫時 `div` 的 `--lane-fill` 都是 `--bg-surface` 的值；舊圖副本與新圖副本套用後原地 `archify check --json` 回 `ok: true`、再套用內容不變；刪除 `classic` 區塊中任一個必要變數（例如 `--mask`）但其他樣式仍有定義的副本，腳本結束代碼 1 且不寫入。
- [x] 4.5 [after: 4.4] 主對話以 4.4 之後的樣式檔與腳本對 6 個 HTML 重新套用，重跑 4.1 的檢查（識別值、`infra/params/` 的值、更新提示、`archify check`、冪等），以 Claude in Chrome 確認畫面上的 `classic` 亮暗兩組仍是 LeoKit 外觀，並以與匯出相同的暫時 `div` 讀出 LeoKit 的值；再以同一個 artifact 重新發布 6 個 HTML。完成後：6 個 HTML 的新大小與上述結果記錄在本檔的驗收紀錄，artifact 的新版本以 Claude in Chrome 開啟可進入各圖。

## 變更紀錄

### 外觀套用 LeoKit（2026-12-04，實作開始前）

- 使用者要求架構圖套用 LeoKit，並決定：外觀改用 LeoKit、元件分類色保留 archify、只套用預設的 `classic` 樣式。archify 沒有自訂配色的選項，所以依 design「外觀套用 LeoKit」「LeoKit 樣式層的產生與套用」在 archify 產生並通過檢查後加入樣式層（以舊圖副本實測 `archify check` 仍通過）。
- 新增 1.2（樣式檔與套用腳本）；2.1～2.4 改接在 1.1 與 1.2 之後，各產圖任務與 4.1 的完成條件加上樣式層、`archify check` 與 `classic` 亮暗外觀的檢查；3.1 的白名單加入 `.archify/leokit/`。
- 沒有取消任何任務，也沒有已完成的任務。

### 第 6 張圖與 artifact（2026-12-04，實作開始前）

- 使用者要求同時以 archify 發布成 artifact，並另畫第 6 張「API 完整呼叫流程」，只出現在 artifact、不進 git；進 git 的仍是總覽加四張細節共 5 張；6 張發布在同一個 artifact，首頁列出所有圖；第 6 張也套用 LeoKit 外觀。
- proposal 的範圍外原本寫「不發布成網站或 Artifact」，依這次的需求改為「不發布成網站、repo 不記錄 artifact 網址」。
- 新增 2.6（第 6 張）與 4.2（發布 artifact）；原 4.2（開 PR）改為 4.3；3.1 改接在 2.5 與 2.6 之後並確認第 6 張被忽略；4.1 改為以最終樣式檔重新套用 6 張後檢查。
- 沒有取消任何任務，也沒有已完成的任務。

## 驗收紀錄

### 1.1 開分支（2026-12-04）

- 以 `git checkout -b features/refresh-architecture-diagrams origin/main` 從 `6bb1626` 開分支。
- archify 位於 `~/.agents/skills/archify`，套件版本 3.3.2（`package.json`；CLI 沒有 `--version`，`--help` 與 `check` 都能正常執行）；Node v26.13.1。

### 1.2 LeoKit 樣式層與套用腳本（2026-12-04）

- 由 `sonnet-xhigh-implementer` 建立 `.archify/leokit/leokit-theme.css`（LeoKit 0.1.0 的值，只覆寫 `classic` 亮暗兩組的 19 個非分類變數與字型，顏色包在 `@media not print` 中）與 `.archify/leokit/apply-leokit-theme.mjs`（只用 Node 內建模組；先檢查 `--panel`、`--arrow`、`--toolbar-bg`、`--text`，多個檔案時全部檢查通過才寫入；冪等，內容不變時不重寫）。與 design 原表格不同之處已寫回 design：`--mask` 改用 `--bg-surface`、`--lane-stroke` 改用 `--border-default`（主對話以 Chrome 檢查後調深）、列印排除、圖內文字用 `--font-mono`。
- 實作者驗證（scratchpad 中的舊圖副本）：連續套用兩次後 sha256 相同；`archify check --json` 回 `ok: true`；刪掉 `--panel` 的副本執行時結束代碼 1 且檔案不變；沒有參數、檔案不存在、找不到 `</head>` 都明確失敗；`node --check` 通過。
- 主對話以 Claude in Chrome（本機 HTTP 伺服器）檢查：`classic` 亮暗兩組呈現 LeoKit 的背景、面板、文字、框線與字型，元件分類色與 archify 相同，元件後方的箭頭被遮住，邊標籤清楚，圖內文字沒有超出方框；切換到 `signal-flow`、`blueprint`、`editorial` 後，`--panel`、`--text`、`--arrow`、`--lane-stroke`、`--bg` 與字型都和原圖逐一相同。調深 `--lane-stroke` 後重新套用，`archify check` 仍回 `ok: true`。

### 2.3 Go AI 解析器架構圖（2026-12-04）

- 由 `sonnet-xhigh-implementer` 產生 `.archify/architecture-naver-backend-go-20261204-074418/naver-backend-go.html`：14 個元件（Web 網站、HTTP API、AI 路由節流、Python 函式、Go 的 Lambda 入口、提交入口、派送器、背景 worker、解析器、SmartEditor 規則、Anthropic API、Naver 部落格、正式 Anthropic secret、照片 bucket）、17 條關係與 6 張說明卡片，39 筆原始碼引用在 `d57e917` 驗證。第 1 次 finalize 以自動版面在 validate 失敗（畫布過寬、字級過小），改為手動座標後通過；最終一次 validate、deliver、strict check、browser-check 都通過。
- 加入 LeoKit 樣式層後連續套用兩次結果相同；finalize 在 HTML 旁產生的交付紀錄 `<slug>.delivery.json` 記錄的是套用前的雜湊，所以 `archify check` 回報 `delivery/provenance-mismatch`；實作者把它改名為 `.delivery.pre-leokit.json`（不進 git）後 `check` 回 `ok: true`。這個步驟將統一寫進套用腳本（見 3.2）。
- 識別值：`arn:aws`、`execute-api`、`amazonaws.com`、`/Users/`、bucket 名稱、secret 與環境變數名稱都是 0 筆。`[0-9]{12}` 的 9 筆是 SVG 座標的小數與字型授權註記中的雜湊片段，以前後不接數字或字母的寫法為 0 筆；函式名稱與 repo 名稱相同，只出現在 repo 網址與原始碼引用連結中。
- 主對話以 Claude in Chrome 檢查：`classic` 亮暗兩組都是 LeoKit 外觀，元件、關係、節流與 secret 的畫法和原始碼一致，說明卡片與節點索引清楚可讀，沒有文字超出方框。
- archify 回報可更新到 3.3.4（目前 3.3.2）並提供 Code Analysis，依 design 都沒有執行。

### 2.1 Web 架構圖（2026-12-04）

- 由 `sonnet-xhigh-implementer` 產生 `.archify/architecture-naver-web-20261204-074316/naver-web.html`：3 個邊界（使用者的瀏覽器、GitHub Actions 的 Deploy Pages、AWS 後端）、25 個元件、29 條關係與 6 張說明卡片（頁面與路由、Zustand 狀態管理、使用 AI 解析開關、API client、LeoKit 控制項、GitHub Pages 部署），48 筆原始碼引用在 `d57e917` 驗證。環境變數只寫名稱（`VITE_API_BASE_URL` 等）。
- 第 1 次 finalize 以自動版面通過但有 10 個交叉；依 archify 的修正流程改為手動座標的樹狀分層後交叉為 0。為避免交叉刪掉 2 條關係（HomePage 讀取擷取狀態、build job 注入 API 網址變數），改寫進對應的說明卡片與元件副標。圖例字樣改為「頁面與介面（瀏覽器內）」等，避免把瀏覽器內的 store 標成後端。最終一次 validate、deliver、strict check、browser-check 都通過。
- 加入 LeoKit 樣式層後連續套用兩次結果相同；與 2.3 相同，交付紀錄 `naver-web.delivery.json` 使原地 `archify check` 回報 `delivery/provenance-mismatch`，複製到沒有交付紀錄的位置檢查回 `ok: true`（交付紀錄的處理統一寫進套用腳本，見 3.2）。
- 識別值：`arn:aws`、`execute-api`、`amazonaws.com`、`/Users/` 都是 0 筆；`[0-9]{12}` 的 13 筆是 SVG 座標小數與字型授權註記中的雜湊片段，以前後不接數字或字母的寫法為 0 筆。
- 主對話以 Claude in Chrome 檢查：`classic` 亮暗兩組都是 LeoKit 外觀，路由、store、API 呼叫與 AI 開關的畫法和原始碼一致，工具列與說明卡片清楚可讀，沒有文字超出方框。

### 2.6 API 完整呼叫流程（2026-12-04）

- 由 `sonnet-xhigh-implementer` 產生 `.archify/sequence-naver-api-flow-20261204-074725/naver-api-flow.html`（不進 git）：6 位參與者（Web 網站、HTTP API、Python 函式、照片 bucket、Go AI 解析器、Anthropic API）、5 個階段（CORS 預檢、一般擷取、AI 擷取、狀態輪詢、打包與下載）、38 則訊息與 4 張說明卡片，17 筆原始碼引用在 `d57e917` 驗證，引用以 `local-only` 呈現（不產生 GitHub 連結）。最終一次 validate、deliver、strict check、browser-check 都通過；中途重跑因輸出路徑已有前一次的瀏覽器檢查證據回報 `viewer/evidence-path-conflict`，改用新的 `--out-dir` 後通過。
- 循序圖不支援自己呼叫自己的訊息，兩個函式「以 Event 非同步呼叫自己」寫在 `202` 訊息的說明，背景處理以虛線箭頭、獨立的活動條與說明卡片表達。
- 實作者修改 `.archify/leokit/leokit-theme.css`：明確指定 `--edge-label`（暗色對比由 4.13:1 提升到 7.8:1），並讓循序圖的泳道底色與 `--mask` 相同；`apply-leokit-theme.mjs` 只改註解。發現 archify 3.3.2 的所有類型都是暗色 36、亮色 37 個變數，差異來自版本而非類型。以舊圖副本重新驗證冪等、`check` 回 `ok: true`、缺少 `--panel` 時失敗且不寫入；舊圖套用新舊樣式檔的差異只有沒被使用的變數與不會命中的循序圖規則。design 已寫回。
- 識別值：`arn:aws`、`execute-api`、`amazonaws.com`、`/Users/` 都是 0 筆，沒有 API 網址；`infra/params/` 中的 API ID、bucket、函式、角色與政策名稱都是 0 筆（函式名稱與 repo 名稱相同，只出現在 repo 標籤）。
- 主對話以 Claude in Chrome 檢查：`classic` 亮暗兩組都是 LeoKit 外觀，循序圖泳道內的文字底色與泳道一致，CORS 預檢由 API Gateway 直接回應、兩條路由以 Lambda proxy 2.0 轉發、正式環境只對 AI 路由節流、以預先簽署網址直接從照片 bucket 下載 ZIP，都與原始碼一致。

### 交付紀錄與識別值搜尋的調整（2026-12-04，2.1、2.3、2.6 完成後）

- 三位實作者都發現：`finalize` 產生的交付紀錄 `<slug>.delivery.json` 使加入樣式層後的原地 `archify check` 回報 `delivery/provenance-mismatch`。design 改為由套用腳本把交付紀錄改名，新增任務 3.2，4.1 改為在 3.2 之後。
- 單純的 `[0-9]{12}` 會誤判 SVG 座標小數與字型授權註記中的雜湊；正式 Python 函式名稱與 repo 名稱相同。design 的 Implementation Contract 改為不誤判的搜尋指令與搜尋函式名稱前先移除 repo 路徑，4.1 改為引用該處。

### 2.2 Python Backend 架構圖（2026-12-04）

- 由 `sonnet-xhigh-implementer` 產生 `.archify/architecture-naver-backend-20261204-074316/naver-backend.html`：1 個邊界（Python 函式，Lambda 容器映像、2048 MB、逾時 120 秒）、16 個元件、22 條關係與 4 張說明卡片（路由與動作、非同步自呼叫、照片 bucket、AI 任務），35 個原始碼區段在 `d57e917` 驗證。4 次 finalize 都通過；第 1 次自動版面有 6 處交叉，改為把 S3 存取合成 `job_store/` 一個節點、Naver 拆成文章頁與圖片主機兩個外部節點並固定全部座標後交叉為 0。自我非同步呼叫畫成動作到 worker 的虛線，`app.py` 依 `_async_worker` 與 `_worker_type` 分派寫在說明。圖中沒有 `/api/whatsNew`。
- 加入 LeoKit 樣式層後連續套用兩次結果相同；實作者把交付紀錄移到 `pre-leokit/naver-backend.delivery.json` 後原地 `archify check` 回 `ok: true`（3.2 之後統一由套用腳本處理）。
- 識別值：`arn:aws`、`execute-api`、`amazonaws.com`、`/Users/` 都是 0 筆；`infra/params/` 的 29 個值中，bucket、API ID、API、角色、政策與 ECR 名稱都是 0 筆，函式名稱只出現在 repo 網址與 repo 標籤。
- 主對話以 Claude in Chrome 檢查：`classic` 亮暗兩組都是 LeoKit 外觀，四個動作、兩個背景 worker、`jobs/` 與 `packages/` 的 1 天到期、預先簽署網址 1 小時與 Go AI 解析器寫入 `jobs/` 的畫法和原始碼一致，沒有文字超出方框。
- 實作者指出：archify 3.3.2 在 HTML 中嵌入靜態的「Archify 3.3.4 可用」更新提示（`data-archify-update-notice`），舊圖沒有；這個 HTML 進 git 後提示會過期，待使用者決定處理方式。

### 不顯示 archify 的更新提示（2026-12-04，2.2 完成後）

- 2.2 的實作者指出 archify 3.3.2 在 HTML 頁首嵌入靜態的「Archify 3.3.4 可用」提示，已完成的 5 張圖都有，舊圖沒有。使用者決定不更新 archify，重新輸出時以 `--no-update-notice` 關閉提示。design 新增「不顯示 archify 的更新提示」；2.5 的完成條件加上這個參數；新增 3.3 以現有候選檔重新輸出已完成的 5 張圖；4.1 改為在 3.3 之後並檢查 6 張圖都沒有提示。

### 2.4 GitHub Workflows 圖（2026-12-04）

- 由 `sonnet-xhigh-implementer` 產生 `.archify/workflow-naver-github-workflows-20261204-075349/naver-github-workflows.html`：9 條泳道（觸發事件、CI 檢查、CD 接續、共用部署 workflow、Web CI 與 Web CD、Deploy Pages、Deploy Test、只檢查的 Infra CI 與 GitHub Scripts Test、PR AI 審查）、50 個節點、43 條關係與 4 張說明卡片，72 筆原始碼引用在 `d57e917` 驗證。共用部署 workflow 畫出來源條件、build／deploy／release 三個 job、版號已發布時 Backend 失敗而 Go 略過、版號必須等於 main 宣告的版號、`production` environment、OIDC 角色 `naver-deploy-prod`、推送映像與以 `naver-cfn-exec-prod` 依序更新 stack、Release Notes、tag 與 Release；兩個元件的 stack 清單差異寫在說明卡片。為避免關係線繞路，泳道標題寫短、job 以 job id 為標籤（顯示名稱放在原始碼引用的說明）。4 次 finalize 中第 2 次因輸出路徑已有前一次的瀏覽器檢查證據回報 `viewer/evidence-path-conflict`，改用新的 `--out-dir` 後通過；最終一次 validate、deliver、strict check、browser-check 都通過。
- LeoKit 樣式層：workflow 類型的 `classic` 有全部預期變數，套用成功且再套用一次內容不變；實作者把交付紀錄移到 `review-4/` 後原地 `archify check` 回 `ok: true`。
- 識別值：`arn:aws`、`execute-api`、`amazonaws.com`、`/Users/` 都是 0 筆；`[0-9]{12}` 只有字型授權註記中的雜湊片段。圖中只有 secret 名稱（`AWS_ACCOUNT_ID`、`LKAI_*`）、角色名稱與 stack 名稱，都已寫在公開的 repo 中。
- 主對話以 Claude in Chrome 檢查：`classic` 亮暗兩組都是 LeoKit 外觀，泳道、分支與先後順序清楚可讀，沒有文字超出方框；抽查 Deploy Pages 的觸發（push 到 main 的 `apps/web/**` 或手動）、Deploy Test 的 `test` environment、Backend CD 的 `on_tag_exists: fail`、PR AI Review 的 `pull_request` 事件類型，與 workflow 檔一致。

### 3.2 套用腳本處理交付紀錄（2026-12-04）

- 由 `haiku-max-implementer` 修改 `.archify/leokit/apply-leokit-theme.mjs`：新增 `deliveryRecordPaths` 與 `renameDeliveryRecord`，寫入成功或確認已是最新後，把同資料夾的 `<檔名>.delivery.json` 改名為 `<檔名>.delivery.pre-leokit.json`（已有時取代）並印出原因；副檔名比對用 `/\.html?$/i`，與 archify 決定交付紀錄檔名的規則相同。檢查失敗時不寫入也不改名；改名失敗時回報錯誤、結束代碼 1，HTML 不回復，重新執行即可完成改名。檔頭補上交付紀錄的說明與副作用。
- 實作者發現交付紀錄綁定 `finalize` 當下的絕對路徑：複製到別處的 HTML 即使內容相同，`check` 也回報 `delivery/provenance-invalid`，所以套用與 `check` 都要在原地進行。測試改用 archify 範例在 scratchpad 原地 `finalize` 的新輸出。
- 驗證（scratchpad）：舊版腳本套用後原地 `check` 回報 `delivery/provenance-mismatch`；新版套用後交付紀錄已改名、原地 `check` 回 `ok: true`；再套用一次「已是最新」且內容不變；新的交付紀錄會取代舊的改名檔；沒有交付紀錄時照常套用；缺少 `--panel`（單檔或與正常檔一起）時結束代碼 1，HTML 與交付紀錄都不變；檔案不存在、找不到 `</head>`、沒有參數都依原本的結束代碼失敗；改名目標被資料夾佔住時回報 `EISDIR`，移除後重跑完成；新舊腳本對同一份輸入產生的 HTML 位元相同；`node --check` 通過。主對話審閱了程式碼差異。

### 3.3 關閉更新提示重新輸出（2026-12-04）

- 由 `haiku-max-implementer` 以 5 個資料夾中的 `candidate.json`（`finalize` 前後 sha256 相同）重新執行 `finalize ... --no-update-notice --out-dir <資料夾>/review-no-notice`，輸出到原本的 HTML 路徑，再以 3.2 之後的腳本套用 LeoKit 樣式層。5 次 `finalize` 結束代碼都為 0，validate、deliver、strict check、browser-check 都通過。
- 與重新輸出前（去掉樣式層的版本）比對：5 張都只少了更新提示的區段（樣式、標記與腳本，約 6.7 KB），SVG 完全相同，沒有時間或收據編號的差異。
- 套用後交付紀錄都已改名，原地 `archify check --json` 都回 `ok: true`；5 個 HTML 都不含 `data-archify-update-notice`、都含一個 `<style id="leokit-theme">`，再套用一次都是「已是最新」。主對話複核計數，並以 Claude in Chrome 確認頁首已沒有提示。
- 大小（重新輸出前 → 套用後，bytes）：`naver-web` 1,036,910 → 1,030,168；`naver-backend` 1,011,050 → 1,004,308；`naver-backend-go` 1,006,704 → 999,962；`naver-github-workflows` 1,056,319 → 1,049,577；`naver-api-flow` 993,978 → 987,236。
- `naver-backend-go` 與 `naver-web` 旁原有的舊交付紀錄被新紀錄取代（依 design，舊紀錄對應的是已不存在的 HTML），舊內容備份在 scratchpad。各資料夾根目錄的舊收據保留在本機，不進 git。

### 2.5 系統總覽圖（2026-12-04）

- 由 `sonnet-xhigh-implementer` 產生 `.archify/architecture-naver-overview-20261204-082039/naver-overview.html`（帶 `--no-update-notice`）：2 個邊界（正式環境、測試環境，各含 HTTP API、Python 函式、Go AI 解析器、照片 bucket、Anthropic secret、CloudFormation 執行角色、OIDC 部署角色）、24 個元件、26 條關係與 3 張說明卡片（環境邊界、請求路徑、部署路徑），60 筆原始碼引用在 `d57e917` 驗證。一開始就以手動座標排版，2 次 finalize 都通過且交叉為 0。環境劃分依模板的 `Environment` 參數與 `infra/params/` 的 `prod-*`、`test-*` 參數檔：測試環境也有 Go AI 解析器與獨立的照片 bucket，測試沒有 GitHub Pages 網站，以本機 Web 預覽連測試 API（`infra/README.md`）。
- 加入 LeoKit 樣式層時新版腳本自動把交付紀錄改名，原地 `archify check` 回 `ok: true`；不含更新提示；design 的識別值搜尋沒有輸出，`infra/params/` 的值在移除 repo 路徑後 0 筆。
- 取捨：CloudFormation 執行角色沒有畫到資源的線（排不進不交叉的版面），更新的 stack 寫在標籤與卡片；多畫了與正式對稱的「測試 Anthropic secret」與「Web 預覽」。主對話接受。
- 名稱一致性：總覽與 Python 圖寫「Naver Blog」，Go 圖寫「Naver 部落格」。由 `haiku-max-implementer` 把 Go 圖候選檔的該節點標籤改為「Naver Blog」（候選檔只差這一行），以 `--no-update-notice --out-dir review-naver-label` 重新輸出並套用樣式層：finalize 四項檢查通過；與修改前比對，把舊 HTML 的 4 處「Naver 部落格」換成「Naver Blog」後與新輸出位元相同；原地 `check` 回 `ok: true`，`naver-backend-go.html` 為 999,942 bytes。
- 主對話以 Claude in Chrome 檢查：`classic` 亮暗兩組都是 LeoKit 外觀，兩個環境的邊界、兩條路由、OIDC 與 CloudFormation 的部署路徑和模板與 workflow 一致，元件名稱與四張細節圖一致，沒有文字超出方框。

### 3.1 舊圖與 .gitignore（2026-12-04）

- 以 `git rm` 刪除 `naver-system.html` 與 `naver-delivery.html`；`.gitignore` 的白名單改為五個新資料夾中的最終 HTML 並放行 `.archify/leokit/`，註明第 6 張不放行；`.gitattributes` 加上 `.archify/leokit/** -linguist-generated`（design 已寫回）。
- `git status --short --untracked-files=all -- . ':!openspec'` 只列出 2 個刪除的舊 HTML、`.gitattributes`、`.gitignore`、5 個新 HTML 與 `.archify/leokit/` 的 2 個檔案；`git check-ignore` 確認總覽與 Web 的 `candidate.json`、第 6 張的 HTML 與資料夾、Go 的交付紀錄都被忽略；`git check-attr linguist-generated` 對 `.archify/leokit/leokit-theme.css` 為 unset、對 `naver-web.html` 為 set。

### 4.1 整體驗收（2026-12-04）

- 以最終的 `.archify/leokit/leokit-theme.css` 與 `apply-leokit-theme.mjs` 對 6 個 HTML 重新套用：6 個都是「已是最新」（結束代碼 0），再套用一次 6 個檔案的 sha256 都相同。
- design Implementation Contract 的識別值搜尋（perl）對 6 個 HTML 沒有輸出。`infra/params/` 的 36 個字串（排除 `prod`、`test`、`default`、`/`、`/service-role/`）在移除 repo 路徑後搜尋：參數值 0 筆；總覽命中的 1 筆是參數鍵名 `Environment`（模板的參數名稱，出現在「以參數 Environment 區分」的說明），不是識別值。
- 6 個 HTML 都含一個 `<style id="leokit-theme">`、都不含 `data-archify-update-notice`，原地 `archify check --json` 都回 `ok: true`。
- Claude in Chrome（本機 HTTP 伺服器）：6 張圖的 `classic` 亮色都是 `--bg #f5f6f8`、`--panel #ffffff`、`--text #14171a`、`--arrow #7e858f`，暗色都是 `#0e1116`、`#161a20`、`#ebeef2`、`#737c88`（LeoKit 0.1.0）；切到 `editorial` 時是 archify 原本的值。各圖已在 2.1～2.6 逐張審閱亮暗兩組。
- 名稱一致性（以 6 個候選檔的節點名稱比對）：Web 網站、HTTP API、Python 函式、Go AI 解析器、照片 bucket、正式 Anthropic secret、Anthropic API、Naver Blog、Backend CD、Backend Go CD、共用部署 workflow 在出現的圖中寫法相同；Python 圖的「Naver Blog 文章頁」「Naver 圖片主機」是更細的拆分，Web 圖把 GitHub Pages 畫成獨立節點、總覽併入 Web 網站的副標。
- 實際大小（bytes）：`naver-overview.html` 1,029,889；`naver-web.html` 1,030,168；`naver-backend.html` 1,004,308；`naver-backend-go.html` 999,942；`naver-github-workflows.html` 1,049,577；`naver-api-flow.html`（只在本機與 artifact）987,236。進 git 的 5 個合計 5,113,884。

### 4.2 Artifact 發布（2026-12-04）

- 依 design「Artifact 發布」先執行 Artifact 工具的 quickstart 並依其頁面設計指引，在 scratchpad 寫首頁：以 LeoKit 0.1.0 的 token（畫布、面板、文字、框線、品牌藍與字型，亮暗兩組）呈現，上方是可點選的系統圖（使用者、Web 網站、HTTP API、Python 函式、Go AI 解析器、照片 bucket、GitHub Actions，元件框線沿用 archify 的分類色，滑過卡片時標出該圖涵蓋的範圍），下方是 6 張圖的卡片（標題、類型、說明、元件與引用數、入口），第 6 張標明只在 artifact。6 個已套用 LeoKit 樣式層的 HTML 以 `diagrams/` 下的檔案放在同一個 artifact。
- 發布前以 design 的識別值搜尋（另加 `/private/tmp`）檢查首頁與 6 個檔案，沒有輸出。發布成功，artifact 為私有；網址只回報給使用者，不寫進 repo。第 2 版移除首頁系統圖中太靠近方框的「HTTPS」標籤。
- 以 Claude in Chrome 開啟 artifact：首頁的系統圖與 6 張卡片完整顯示；從卡片進入 Go AI 解析器與 API 完整呼叫流程，圖可正常開啟，`classic` 暗色與亮色都是 LeoKit 外觀。

### review 後修正匯出與必要變數檢查（2026-12-04，4.2 完成後）

- `/spectra-review` 指出：圖工具列匯出的 SVG 不是 LeoKit 配色（archify 從暫時的 `div` 讀變數，樣式檔只寫在 `html` 上）；循序圖匯出時泳道底色變回色塊；套用腳本的必要變數檢查只查 4 個且在整份 HTML 中找。`/spectra-verify` 也建議只在 `classic` 區塊中比對。使用者決定兩個都修。主對話讀 archify 的匯出程式確認原因：`@media not print` 不影響暫時 `div` 的計算樣式，不需要改。design 已補上匯出與檢查範圍；新增 4.4（修改樣式檔與腳本）與 4.5（重新套用、重跑驗收、重新發布 artifact），4.3 改為在 4.5 之後。4.1 與 4.2 的紀錄保留，4.5 補上新的結果。
- `/spectra-verify` 另指出 proposal 與 design 的完成條件漏列 `.gitattributes`，已補上。

### 4.4 匯出時的 LeoKit 配色與必要變數檢查（2026-12-04）

- 由 `sonnet-xhigh-implementer` 修改 `.archify/leokit/leokit-theme.css`：亮色選擇器改為 `[data-theme="light"]:is(:not([data-preset]), [data-preset="classic"])`、暗色改為 `:is(html:not([data-theme]), [data-theme="dark"]):is(:not([data-preset]), [data-preset="classic"])`（權重 (0,2,0)／(0,2,1)，高於 archify 的 (0,1,0)），同時命中 `html` 與 archify 匯出時放在 `body` 中的暫時 `div`；循序圖的泳道底色改為命中 `html:has(svg[data-motion-choreography="sequence"])` 本身與其中帶 `data-theme` 的元素，刪除原本寫在 `svg` 上的規則；`@media not print` 與字型規則不變。
- 修改 `apply-leokit-theme.mjs`：必要變數改為從樣式檔亮色基本規則推算（19 個，例外 `--edge-label`），只在 HTML 最外層、選擇器正好是 `:root, [data-theme="dark"]` 與 `[data-theme="light"]` 的區塊比對，錯誤訊息指出缺少的區塊與變數；樣式檔的亮色選擇器若改了而腳本的 `LIGHT_RULE_SELECTOR` 沒跟著改，結束代碼 1 並說明。其他行為不變。
- 實作者驗證（scratchpad 副本）：套用、冪等、`archify check` 回 `ok: true`；以暫時 `div` 讀出的 `classic` 亮暗兩組是 LeoKit 的值、其他三種樣式與沒有樣式層時逐一相同；循序圖 `html` 與暫時 `div` 的 `--lane-fill` 為 `#ffffff`／`#161a20`；畫面上全部元素的顏色與字型計算值和修改前相同（循序圖只差 `html` 上的 `--lane-fill`，即本次修正）；刪除 `classic` 暗色或亮色區塊的 `--mask`（其他樣式仍有定義）時結束代碼 1 且不寫入；舊版輸出副本照常套用。主對話審閱了程式碼差異。匯出 SVG 的字型由 archify 固定為 JetBrains Mono，不在本次範圍。

### 4.5 重新套用、驗收與重新發布（2026-12-04）

- 以 4.4 之後的樣式檔與腳本對 6 個 HTML 重新套用：6 個都「已套用」，再套用一次 6 個都「已是最新」且 sha256 相同。識別值搜尋（另加 `/private/tmp`）沒有輸出；`infra/params/` 的 12 個參數值（排除一般字串）在 6 個 HTML 中都是 0 筆；6 個都不含更新提示、都含一個樣式層，原地 `archify check --json` 都回 `ok: true`。
- Claude in Chrome：6 張圖以 archify 匯出相同方式建立的暫時 `div` 讀出 `classic` 亮色 `#f5f6f8`、`#ffffff`、`#14171a`、`#7e858f`，暗色 `#0e1116`、`#161a20`、`#ebeef2`、`#737c88`，`editorial` 為 archify 原值；循序圖的 `html` 與暫時 `div` 的 `--lane-fill` 亮暗為 `#ffffff`／`#161a20`，其他圖為 `#eceef2`／`#232935`；畫面外觀與修改前相同。
- 大小（bytes）：`naver-overview.html` 1,033,332；`naver-web.html` 1,033,611；`naver-backend.html` 1,007,751；`naver-backend-go.html` 1,003,385；`naver-github-workflows.html` 1,053,020；`naver-api-flow.html`（只在本機與 artifact）990,679。進 git 的 5 個合計 5,131,099。
- 以同一個 artifact 重新發布（第 3 版）6 個 HTML；以 Claude in Chrome 開啟，從首頁系統圖點選「Python 函式」可進入 Python Backend 圖，外觀為 LeoKit。

### PR #50 的 LKAIKit 審查（2026-12-04）

- LKAIKit 的結論為「有建議修正的問題」：1 則 🟡 指出 `.archify/leokit/` 的樣式檔與套用腳本沒有被送審（審查依 base 分支的 `.gitattributes` 判斷自動產生的檔案，本 PR 新增的 `-linguist-generated` 例外尚未生效），另有 5 則 🟢 可選優化。使用者決定先把 `.gitattributes` 的例外以 PR #51 單獨合併，再把本分支 rebase 到新的 `main` 重新審查；5 則 🟢 全部採納。
- 採納的 🟢：`.gitignore` 對 `.archify/leokit/` 改為只放行兩個檔案；design 的識別值搜尋改為也能抓到句尾接句點的 12 位數字，並把 `/private/tmp` 寫進 Implementation Contract；design 的 Risks 補上每次重新產生使 git 歷史增加約 5 MB 的取捨；2.1 與 2.3 紀錄的「見 4.1 前的處理」改為「見 3.2」；design「不放進圖的識別值」寫明禁止的是 Secrets Manager 的 secret 名稱，GitHub Actions secret 的鍵名、IAM 角色名稱與 stack 名稱可以出現。

### 4.3 PR 與合併（2026-12-04）

- 推送 `features/refresh-architecture-diagrams` 並開 PR #50。GitHub Actions 當時效能降低，PR AI Review 在開 PR 約 18 分鐘後才觸發；第一輪 LKAIKit 為「有建議修正的問題」（`.archify/leokit/` 的兩個檔案因 base 的 `.gitattributes` 被當成自動產生而略過，另有 5 則 🟢），處理方式見上方「PR #50 的 LKAIKit 審查」。
- 依使用者決定先開 PR #51 只合併 `.gitattributes` 的例外（LKAIKit 🟢 沒有擋合併的問題，squash 合併為 `cf372ad`），再把本分支 rebase 到新的 `main`（沒有衝突，`.gitattributes` 的修改已在 `main`）並以 `--force-with-lease` 推送。第二輪 LKAIKit 送審 7 個檔案（含樣式檔與套用腳本），結論為「🟢 沒有擋合併的問題」，原本的 🟡 留言由審查工具收掉，PR 狀態為 CLEAN。
- 依使用者指示 squash 合併 PR #50，合併 commit 為 `5bfc194`（2026-12-04）。兩次合併都沒有在 `main` 觸發任何 workflow，與 design 的預期相同。
- 第二輪 LKAIKit 的 🟢 可選優化：design 第 95 與 107 行的選擇器描述停在 4.4 之前，已在封存前修正（本紀錄所在的 commit）。其餘 4 則記為後續事項，不在本變更處理：套用腳本檔頭「全有或全無」只涵蓋檢查階段（寫入或改名失敗不會回復已處理的檔案，可改為先寫暫存檔再取代）；為 CSS 區塊解析與變數檢查加上 `node:test` 測試；必要變數改取亮暗兩條基本規則的聯集或在不一致時報錯；樣式檔是否含 `</style` 的檢查移到讀完樣式檔後只做一次。
