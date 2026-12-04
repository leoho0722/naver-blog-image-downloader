## 1. 準備

交辦時使用單一任務。主對話提供該項的完整需求、參考檔與可修改的路徑；共同參考為根目錄 `CLAUDE.md` 與本變更的 design。各任務中的「Luna」指當次交辦的實作者（Claude 實作 subagent，依難易度選 `haiku-max-implementer` 或 `sonnet-xhigh-implementer`）。依 design「由實作者執行 archify」，產生圖的任務中 Luna 可以執行 archify 的 `finalize` 與它的修正流程需要的指令，但不得執行 git 寫入；主對話負責審閱、git 與 GitHub 操作。repo 為公開，圖與任何紀錄都不得寫入帳號 ID、含帳號 ID 的 ARN、API ID 或網址、bucket 名稱、函式實際名稱、secret 名稱或本機絕對路徑。

- [x] 1.1 主對話從最新的 `main` 以 `git checkout -b features/refresh-architecture-diagrams` 開分支，並確認 archify 可以執行：`node ~/.agents/skills/archify/bin/archify.mjs` 的版本或說明指令能正常輸出。完成後：分支位於 `origin/main` 的最新 commit 上，archify 的版本記錄在本檔的驗收紀錄。
- [x] 1.2 [after: 1.1] Luna 依 design「外觀套用 LeoKit」「LeoKit 樣式層的產生與套用」建立 `.archify/leokit/leokit-theme.css`（LeoKit 0.1.0 的 token 值，只覆寫 `classic` 亮暗兩組的非分類變數與字型，檔頭註明版本與對應規則）與 `.archify/leokit/apply-leokit-theme.mjs`（冪等地在 HTML 的 `</head>` 前加入或取代 `<style id="leokit-theme">`，缺少預期變數時失敗而不寫入）；LeoKit 的 token 值由主對話從 Web 檢查用 Docker volume 中的 `@leoho0722/leokit/dist/tokens.css` 提供。完成後：以舊圖 `naver-system.html` 的副本（放在 scratchpad，不改 repo 中的舊圖）執行腳本兩次，第二次檔案內容不變；`node ~/.agents/skills/archify/bin/archify.mjs check <副本> --json` 回 `ok: true`；主對話以 Claude in Chrome 開啟副本，`classic` 亮暗兩組呈現 LeoKit 的背景、面板、文字、框線與字型，元件分類色與 archify 相同，切到其他三種樣式時外觀不變；對一份刪掉 `--panel` 定義的副本執行時，腳本失敗且不寫入。

## 2. 產生架構圖

- [x] 2.1 [after: 1.1, 1.2] Luna 依 design「五張圖與類型」「資料夾與命名」「內容與畫法」「不放進圖的識別值」產生 Web 架構圖（`architecture`，slug `naver-web`，資料夾 `.archify/architecture-naver-web-<YYYYMMDD-HHMMSS>/`），內容依據 `apps/web/src` 的 `routes.tsx`、`pages/`、`lib/stores/`、`lib/api/`、`lib/config/`、`components/blog-input/`（含 `LeoKitBlogControls.tsx`），以及 `.github/workflows/deploy-pages.yml`：涵蓋頁面路由、狀態管理、API client 對 `POST /api/photos` 與 `POST /api/photos/agent` 的呼叫、「使用 AI 解析」開關（預設關閉）、LeoKit 控制項、隱私政策頁與 GitHub Pages 部署。完成後：`finalize --repo-root <repo> --quality showcase` 結束代碼為 0，validate、deliver、strict check 與 browser-check 都通過，之後以 `.archify/leokit/apply-leokit-theme.mjs` 加入 LeoKit 樣式層，`archify check --json` 回 `ok: true`；主對話以 Claude in Chrome 開啟 `naver-web.html`，確認 `classic` 亮色與暗色呈現 LeoKit 外觀且清楚可讀、文字沒有超出方框、內容與上述原始碼一致、沒有 design 所列的識別值。
- [x] 2.2 [after: 1.1, 1.2] Luna 依 design「五張圖與類型」「資料夾與命名」「內容與畫法」「不放進圖的識別值」產生 Python Backend 架構圖（`architecture`，slug `naver-backend`），內容依據 `apps/backend/src` 的 `app.py`、`router.py`、`routes/photos.py`、`job_store/`（`job.py`、`log.py`、`package.py`、`base.py`）、`helper.py`，以及 `infra/photo-resources.yaml` 與 `infra/api-gateway.yaml` 中 Python 相關的資源：涵蓋 `POST /api/photos` 的 `download`、`status`、`package`、`package_status`，照片 bucket 的 `jobs/` 與 `packages/`、自我非同步呼叫、Playwright 擷取，以及 AI 任務完成後由 Python 打包。完成後：`finalize` 結束代碼為 0 且四項檢查通過，之後加入 LeoKit 樣式層且 `archify check --json` 回 `ok: true`；主對話以 Claude in Chrome 開啟 `naver-backend.html`，確認 `classic` 亮暗兩組呈現 LeoKit 外觀且清楚可讀、文字沒有超出方框、內容與原始碼一致、沒有識別值，且圖中沒有已移除的 `/api/whatsNew`。
- [x] 2.3 [after: 1.1, 1.2] Luna 依 design「五張圖與類型」「資料夾與命名」「內容與畫法」「不放進圖的識別值」產生 Go AI 解析器架構圖（`architecture`，slug `naver-backend-go`），內容依據 `apps/backend-go` 的 `main.go`、`submit.go`、`worker.go`、`parser.go`、`candidates.go`、`job_store.go`、`secret.go`、`observability.go`，以及 `infra/ai-parser.yaml` 與 `infra/api-gateway.yaml` 的 AI 路由：涵蓋 `POST /api/photos/agent` 的提交與 `Idempotency-Key`、背景 worker、SmartEditor 規則與 Anthropic 模型呼叫、Secrets Manager 中的正式 Anthropic secret、S3 任務格式與 Python 的狀態查詢及打包銜接，以及只在正式環境對 AI 路由的節流。完成後：`finalize` 結束代碼為 0 且四項檢查通過，之後加入 LeoKit 樣式層且 `archify check --json` 回 `ok: true`；主對話以 Claude in Chrome 開啟 `naver-backend-go.html`，確認 `classic` 亮暗兩組呈現 LeoKit 外觀且清楚可讀、文字沒有超出方框、內容與原始碼一致、沒有識別值。
- [ ] 2.4 [after: 1.1, 1.2] Luna 依 design「五張圖與類型」「資料夾與命名」「內容與畫法」「不放進圖的識別值」產生 GitHub Workflows 圖（`workflow`，slug `naver-github-workflows`），內容依據 `.github/workflows/` 的 12 個 workflow（`backend-ci.yml`、`backend-cd.yml`、`backend-go-ci.yml`、`backend-go-cd.yml`、`deploy-backend-component.yml`、`web-ci.yml`、`web-cd.yml`、`deploy-pages.yml`、`deploy-test.yml`、`infra-ci.yml`、`pr-ai-review.yml`、`github-scripts-test.yml`）與 `infra/account-bootstrap.yaml` 的部署角色：涵蓋 PR 與 push 觸發的 CI、Backend CD 與 Backend Go CD 以 `workflow_run` 接在 CI 之後並呼叫共用部署 workflow（來源條件、版號已發布時失敗或略過、OIDC 部署角色、`production` environment、依序更新 stack、建立 tag 與 Release）、Web CD 與 Deploy Pages、手動觸發的 Deploy Test 與 `test` environment，以及 PR AI 審查。完成後：`finalize` 結束代碼為 0 且四項檢查通過，之後加入 LeoKit 樣式層且 `archify check --json` 回 `ok: true`；主對話以 Claude in Chrome 開啟 `naver-github-workflows.html`，確認 `classic` 亮暗兩組呈現 LeoKit 外觀且清楚可讀、文字沒有超出方框、觸發與先後順序和 workflow 檔一致、沒有識別值。
- [ ] 2.5 [after: 2.1, 2.2, 2.3, 2.4] Luna 依 design「五張圖與類型」「資料夾與命名」「內容與畫法」「不放進圖的識別值」產生系統總覽圖（`architecture`，slug `naver-overview`），以 2.1～2.4 的圖與 design「內容與畫法」的共用名詞為準：涵蓋使用者、Web 網站（GitHub Pages）、HTTP API 的兩條路由、Python 函式、Go AI 解析器、照片 bucket、正式 Anthropic secret、測試與正式環境的邊界，以及 GitHub Actions 經 OIDC 與 CloudFormation 部署；元件內部細節不畫；依 design「不顯示 archify 的更新提示」，`finalize` 帶 `--no-update-notice`。完成後：`finalize` 結束代碼為 0 且四項檢查通過，HTML 不含 `data-archify-update-notice`，之後加入 LeoKit 樣式層且 `archify check --json` 回 `ok: true`；主對話以 Claude in Chrome 開啟 `naver-overview.html`，確認 `classic` 亮暗兩組呈現 LeoKit 外觀且清楚可讀、文字沒有超出方框、元件名稱與四張細節圖一致、沒有識別值。
- [x] 2.6 [after: 1.1, 1.2] Luna 依 design「第 6 張：API 完整呼叫流程（只在 artifact）」「內容與畫法」「不放進圖的識別值」產生 API 完整呼叫流程圖（`sequence`，slug `naver-api-flow`，資料夾 `.archify/sequence-naver-api-flow-<YYYYMMDD-HHMMSS>/`），內容依據 `infra/api-gateway.yaml`、`apps/web/src/lib/api/`、`apps/backend/src/app.py` 與 `router.py`、`apps/backend-go/submit.go` 與 `worker.go`：涵蓋 CORS 預檢、一般擷取、AI 擷取、狀態輪詢、打包與以預先簽署網址下載 ZIP，以及 API Gateway 以 Lambda proxy 整合轉發給兩個函式、只在正式環境對 AI 路由的節流。若循序圖的 `classic` 變數與架構圖不同，Luna 可調整 `.archify/leokit/` 的樣式檔與套用腳本，讓它依圖的類型處理。完成後：`finalize --repo-root <repo> --quality showcase` 結束代碼為 0 且四項檢查通過，之後加入 LeoKit 樣式層且 `archify check --json` 回 `ok: true`；主對話以 Claude in Chrome 開啟 `naver-api-flow.html`，確認 `classic` 亮暗兩組呈現 LeoKit 外觀且清楚可讀、文字沒有超出方框、四段流程與 CORS 預檢和原始碼一致、沒有識別值與 API 網址；這張圖不進 git。

## 3. 版控整理

- [ ] 3.1 [after: 2.5, 2.6] 主對話依 design「舊圖與 .gitignore」以 `git rm` 刪除 `.archify/architecture-naver-system-20261024-120117/naver-system.html` 與 `naver-delivery.html`，並把 `.gitignore` 的 archify 白名單改為五個新資料夾中的最終 HTML（寫法比照舊的：放行資料夾、忽略資料夾內全部、放行 HTML），另放行 `.archify/leokit/`，刪除舊圖的白名單。完成後：`git status --short -- . ':!openspec'` 只列出五個新 HTML、`.archify/leokit/` 的兩個檔案、兩個刪除的舊 HTML 與 `.gitignore`；`git check-ignore` 確認五個資料夾中的 `candidate.json` 被忽略、五個 HTML 沒有被忽略，第 6 張的 `naver-api-flow.html` 與它的資料夾被忽略。

- [ ] 3.2 [after: 2.2, 2.4, 2.6] Luna 依 design「LeoKit 樣式層的產生與套用」的交付紀錄一項，修改 `.archify/leokit/apply-leokit-theme.mjs`：寫入或確認已是最新後，若 HTML 旁有 `<檔名>.delivery.json`，改名為 `<檔名>.delivery.pre-leokit.json`（已有時取代），並在腳本註解與輸出訊息說明原因。完成後：在 scratchpad 以一份 archify 新輸出的副本與它的交付紀錄測試，套用後交付紀錄已改名、`archify check --json` 原地回 `ok: true`；沒有交付紀錄的副本照常套用；連續套用兩次 HTML 內容不變；缺少 `--panel` 的副本仍失敗且不寫入、不改名。
- [ ] 3.3 [after: 2.4, 3.2] Luna 依 design「不顯示 archify 的更新提示」，以 2.1～2.4 與 2.6 各自資料夾中最終的 `candidate.json`（不修改）重新執行 `finalize <type> <candidate.json> <原本的 HTML 路徑> --repo-root <repo> --quality showcase --no-update-notice --out-dir <資料夾>/review-no-notice --json`，再以 3.2 之後的套用腳本加入 LeoKit 樣式層。完成後：5 次 `finalize` 結束代碼都為 0 且四項檢查通過；5 個 HTML 都不含 `data-archify-update-notice`、都含 `<style id="leokit-theme">`，原地 `archify check --json` 都回 `ok: true`；Luna 回報各圖重新輸出前後的大小。

## 4. 驗收與合併

- [ ] 4.1 [after: 3.1, 3.3] 主對話依 design「不放進圖的識別值」與「內容與畫法」的共用名詞，驗收 6 張圖的整體一致性與識別值：先以最終的 `.archify/leokit/` 樣式檔與套用腳本對 6 個 HTML 重新套用一次。完成後：對 6 個 HTML（5 張進 git、第 6 張只在本機）執行 design Implementation Contract 中的識別值搜尋指令沒有輸出，以及依該處的做法搜尋 `infra/params/` 中的 bucket 名稱、API ID 與函式名稱，都沒有結果；6 個 HTML 都含 `<style id="leokit-theme">` 且都不含 `data-archify-update-notice`，再對 6 個檔案執行一次套用腳本後檔案內容都不變，`archify check --json` 都回 `ok: true`；以 Claude in Chrome 依序開啟 6 張圖，總覽與細節圖的元件名稱一致，`classic` 亮暗兩組都是 LeoKit 外觀；6 個 HTML 的實際大小記錄在本檔的驗收紀錄。
- [ ] 4.2 [after: 4.1] 主對話依 design「Artifact 發布」發布一個 artifact「Naver Blog 圖片下載器｜架構圖」：先執行 Artifact 工具的 quickstart 並讀 artifact-design 指引，首頁以 LeoKit 的 token 呈現並列出 6 張圖的標題、說明與入口，6 個已套用 LeoKit 樣式層的 HTML 以檔案形式放在同一個 artifact；首頁與暫存檔放在 scratchpad。完成後：發布成功且 artifact 為私有；以 Claude in Chrome 開啟 artifact，首頁可進入每張圖，各圖的 `classic` 亮暗兩組是 LeoKit 外觀；首頁不含識別值；artifact 的網址只回報給使用者，不寫進 repo。
- [ ] 4.3 [after: 4.1] 主對話推送分支並開 PR，PR 說明列出五張圖與各自涵蓋的範圍。完成後：PR 的 CI 全部通過、審查沒有需要修正的問題，依使用者指示合併；PR 編號與合併 commit 記錄在本檔的驗收紀錄。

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
- 加入 LeoKit 樣式層後連續套用兩次結果相同；finalize 在 HTML 旁產生的交付紀錄 `<slug>.delivery.json` 記錄的是套用前的雜湊，所以 `archify check` 回報 `delivery/provenance-mismatch`；實作者把它改名為 `.delivery.pre-leokit.json`（不進 git）後 `check` 回 `ok: true`。這個步驟將統一寫進套用腳本（見 4.1 前的處理）。
- 識別值：`arn:aws`、`execute-api`、`amazonaws.com`、`/Users/`、bucket 名稱、secret 與環境變數名稱都是 0 筆。`[0-9]{12}` 的 9 筆是 SVG 座標的小數與字型授權註記中的雜湊片段，以前後不接數字或字母的寫法為 0 筆；函式名稱與 repo 名稱相同，只出現在 repo 網址與原始碼引用連結中。
- 主對話以 Claude in Chrome 檢查：`classic` 亮暗兩組都是 LeoKit 外觀，元件、關係、節流與 secret 的畫法和原始碼一致，說明卡片與節點索引清楚可讀，沒有文字超出方框。
- archify 回報可更新到 3.3.4（目前 3.3.2）並提供 Code Analysis，依 design 都沒有執行。

### 2.1 Web 架構圖（2026-12-04）

- 由 `sonnet-xhigh-implementer` 產生 `.archify/architecture-naver-web-20261204-074316/naver-web.html`：3 個邊界（使用者的瀏覽器、GitHub Actions 的 Deploy Pages、AWS 後端）、25 個元件、29 條關係與 6 張說明卡片（頁面與路由、Zustand 狀態管理、使用 AI 解析開關、API client、LeoKit 控制項、GitHub Pages 部署），48 筆原始碼引用在 `d57e917` 驗證。環境變數只寫名稱（`VITE_API_BASE_URL` 等）。
- 第 1 次 finalize 以自動版面通過但有 10 個交叉；依 archify 的修正流程改為手動座標的樹狀分層後交叉為 0。為避免交叉刪掉 2 條關係（HomePage 讀取擷取狀態、build job 注入 API 網址變數），改寫進對應的說明卡片與元件副標。圖例字樣改為「頁面與介面（瀏覽器內）」等，避免把瀏覽器內的 store 標成後端。最終一次 validate、deliver、strict check、browser-check 都通過。
- 加入 LeoKit 樣式層後連續套用兩次結果相同；與 2.3 相同，交付紀錄 `naver-web.delivery.json` 使原地 `archify check` 回報 `delivery/provenance-mismatch`，複製到沒有交付紀錄的位置檢查回 `ok: true`（交付紀錄的處理統一寫進套用腳本，見 4.1 前的處理）。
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
