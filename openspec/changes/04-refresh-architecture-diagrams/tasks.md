## 1. 準備

交辦時使用單一任務。主對話提供該項的完整需求、參考檔與可修改的路徑；共同參考為根目錄 `CLAUDE.md` 與本變更的 design。各任務中的「Luna」指當次交辦的實作者（Claude 實作 subagent，依難易度選 `haiku-max-implementer` 或 `sonnet-xhigh-implementer`）。依 design「由實作者執行 archify」，產生圖的任務中 Luna 可以執行 archify 的 `finalize` 與它的修正流程需要的指令，但不得執行 git 寫入；主對話負責審閱、git 與 GitHub 操作。repo 為公開，圖與任何紀錄都不得寫入帳號 ID、含帳號 ID 的 ARN、API ID 或網址、bucket 名稱、函式實際名稱、secret 名稱或本機絕對路徑。

- [x] 1.1 主對話從最新的 `main` 以 `git checkout -b features/refresh-architecture-diagrams` 開分支，並確認 archify 可以執行：`node ~/.agents/skills/archify/bin/archify.mjs` 的版本或說明指令能正常輸出。完成後：分支位於 `origin/main` 的最新 commit 上，archify 的版本記錄在本檔的驗收紀錄。
- [x] 1.2 [after: 1.1] Luna 依 design「外觀套用 LeoKit」「LeoKit 樣式層的產生與套用」建立 `.archify/leokit/leokit-theme.css`（LeoKit 0.1.0 的 token 值，只覆寫 `classic` 亮暗兩組的非分類變數與字型，檔頭註明版本與對應規則）與 `.archify/leokit/apply-leokit-theme.mjs`（冪等地在 HTML 的 `</head>` 前加入或取代 `<style id="leokit-theme">`，缺少預期變數時失敗而不寫入）；LeoKit 的 token 值由主對話從 Web 檢查用 Docker volume 中的 `@leoho0722/leokit/dist/tokens.css` 提供。完成後：以舊圖 `naver-system.html` 的副本（放在 scratchpad，不改 repo 中的舊圖）執行腳本兩次，第二次檔案內容不變；`node ~/.agents/skills/archify/bin/archify.mjs check <副本> --json` 回 `ok: true`；主對話以 Claude in Chrome 開啟副本，`classic` 亮暗兩組呈現 LeoKit 的背景、面板、文字、框線與字型，元件分類色與 archify 相同，切到其他三種樣式時外觀不變；對一份刪掉 `--panel` 定義的副本執行時，腳本失敗且不寫入。

## 2. 產生架構圖

- [ ] 2.1 [after: 1.1, 1.2] Luna 依 design「五張圖與類型」「資料夾與命名」「內容與畫法」「不放進圖的識別值」產生 Web 架構圖（`architecture`，slug `naver-web`，資料夾 `.archify/architecture-naver-web-<YYYYMMDD-HHMMSS>/`），內容依據 `apps/web/src` 的 `routes.tsx`、`pages/`、`lib/stores/`、`lib/api/`、`lib/config/`、`components/blog-input/`（含 `LeoKitBlogControls.tsx`），以及 `.github/workflows/deploy-pages.yml`：涵蓋頁面路由、狀態管理、API client 對 `POST /api/photos` 與 `POST /api/photos/agent` 的呼叫、「使用 AI 解析」開關（預設關閉）、LeoKit 控制項、隱私政策頁與 GitHub Pages 部署。完成後：`finalize --repo-root <repo> --quality showcase` 結束代碼為 0，validate、deliver、strict check 與 browser-check 都通過，之後以 `.archify/leokit/apply-leokit-theme.mjs` 加入 LeoKit 樣式層，`archify check --json` 回 `ok: true`；主對話以 Claude in Chrome 開啟 `naver-web.html`，確認 `classic` 亮色與暗色呈現 LeoKit 外觀且清楚可讀、文字沒有超出方框、內容與上述原始碼一致、沒有 design 所列的識別值。
- [ ] 2.2 [after: 1.1, 1.2] Luna 依 design「五張圖與類型」「資料夾與命名」「內容與畫法」「不放進圖的識別值」產生 Python Backend 架構圖（`architecture`，slug `naver-backend`），內容依據 `apps/backend/src` 的 `app.py`、`router.py`、`routes/photos.py`、`job_store/`（`job.py`、`log.py`、`package.py`、`base.py`）、`helper.py`，以及 `infra/photo-resources.yaml` 與 `infra/api-gateway.yaml` 中 Python 相關的資源：涵蓋 `POST /api/photos` 的 `download`、`status`、`package`、`package_status`，照片 bucket 的 `jobs/` 與 `packages/`、自我非同步呼叫、Playwright 擷取，以及 AI 任務完成後由 Python 打包。完成後：`finalize` 結束代碼為 0 且四項檢查通過，之後加入 LeoKit 樣式層且 `archify check --json` 回 `ok: true`；主對話以 Claude in Chrome 開啟 `naver-backend.html`，確認 `classic` 亮暗兩組呈現 LeoKit 外觀且清楚可讀、文字沒有超出方框、內容與原始碼一致、沒有識別值，且圖中沒有已移除的 `/api/whatsNew`。
- [ ] 2.3 [after: 1.1, 1.2] Luna 依 design「五張圖與類型」「資料夾與命名」「內容與畫法」「不放進圖的識別值」產生 Go AI 解析器架構圖（`architecture`，slug `naver-backend-go`），內容依據 `apps/backend-go` 的 `main.go`、`submit.go`、`worker.go`、`parser.go`、`candidates.go`、`job_store.go`、`secret.go`、`observability.go`，以及 `infra/ai-parser.yaml` 與 `infra/api-gateway.yaml` 的 AI 路由：涵蓋 `POST /api/photos/agent` 的提交與 `Idempotency-Key`、背景 worker、SmartEditor 規則與 Anthropic 模型呼叫、Secrets Manager 中的正式 Anthropic secret、S3 任務格式與 Python 的狀態查詢及打包銜接，以及只在正式環境對 AI 路由的節流。完成後：`finalize` 結束代碼為 0 且四項檢查通過，之後加入 LeoKit 樣式層且 `archify check --json` 回 `ok: true`；主對話以 Claude in Chrome 開啟 `naver-backend-go.html`，確認 `classic` 亮暗兩組呈現 LeoKit 外觀且清楚可讀、文字沒有超出方框、內容與原始碼一致、沒有識別值。
- [ ] 2.4 [after: 1.1, 1.2] Luna 依 design「五張圖與類型」「資料夾與命名」「內容與畫法」「不放進圖的識別值」產生 GitHub Workflows 圖（`workflow`，slug `naver-github-workflows`），內容依據 `.github/workflows/` 的 12 個 workflow（`backend-ci.yml`、`backend-cd.yml`、`backend-go-ci.yml`、`backend-go-cd.yml`、`deploy-backend-component.yml`、`web-ci.yml`、`web-cd.yml`、`deploy-pages.yml`、`deploy-test.yml`、`infra-ci.yml`、`pr-ai-review.yml`、`github-scripts-test.yml`）與 `infra/account-bootstrap.yaml` 的部署角色：涵蓋 PR 與 push 觸發的 CI、Backend CD 與 Backend Go CD 以 `workflow_run` 接在 CI 之後並呼叫共用部署 workflow（來源條件、版號已發布時失敗或略過、OIDC 部署角色、`production` environment、依序更新 stack、建立 tag 與 Release）、Web CD 與 Deploy Pages、手動觸發的 Deploy Test 與 `test` environment，以及 PR AI 審查。完成後：`finalize` 結束代碼為 0 且四項檢查通過，之後加入 LeoKit 樣式層且 `archify check --json` 回 `ok: true`；主對話以 Claude in Chrome 開啟 `naver-github-workflows.html`，確認 `classic` 亮暗兩組呈現 LeoKit 外觀且清楚可讀、文字沒有超出方框、觸發與先後順序和 workflow 檔一致、沒有識別值。
- [ ] 2.5 [after: 2.1, 2.2, 2.3, 2.4] Luna 依 design「五張圖與類型」「資料夾與命名」「內容與畫法」「不放進圖的識別值」產生系統總覽圖（`architecture`，slug `naver-overview`），以 2.1～2.4 的圖與 design「內容與畫法」的共用名詞為準：涵蓋使用者、Web 網站（GitHub Pages）、HTTP API 的兩條路由、Python 函式、Go AI 解析器、照片 bucket、正式 Anthropic secret、測試與正式環境的邊界，以及 GitHub Actions 經 OIDC 與 CloudFormation 部署；元件內部細節不畫。完成後：`finalize` 結束代碼為 0 且四項檢查通過，之後加入 LeoKit 樣式層且 `archify check --json` 回 `ok: true`；主對話以 Claude in Chrome 開啟 `naver-overview.html`，確認 `classic` 亮暗兩組呈現 LeoKit 外觀且清楚可讀、文字沒有超出方框、元件名稱與四張細節圖一致、沒有識別值。
- [ ] 2.6 [after: 1.1, 1.2] Luna 依 design「第 6 張：API 完整呼叫流程（只在 artifact）」「內容與畫法」「不放進圖的識別值」產生 API 完整呼叫流程圖（`sequence`，slug `naver-api-flow`，資料夾 `.archify/sequence-naver-api-flow-<YYYYMMDD-HHMMSS>/`），內容依據 `infra/api-gateway.yaml`、`apps/web/src/lib/api/`、`apps/backend/src/app.py` 與 `router.py`、`apps/backend-go/submit.go` 與 `worker.go`：涵蓋 CORS 預檢、一般擷取、AI 擷取、狀態輪詢、打包與以預先簽署網址下載 ZIP，以及 API Gateway 以 Lambda proxy 整合轉發給兩個函式、只在正式環境對 AI 路由的節流。若循序圖的 `classic` 變數與架構圖不同，Luna 可調整 `.archify/leokit/` 的樣式檔與套用腳本，讓它依圖的類型處理。完成後：`finalize --repo-root <repo> --quality showcase` 結束代碼為 0 且四項檢查通過，之後加入 LeoKit 樣式層且 `archify check --json` 回 `ok: true`；主對話以 Claude in Chrome 開啟 `naver-api-flow.html`，確認 `classic` 亮暗兩組呈現 LeoKit 外觀且清楚可讀、文字沒有超出方框、四段流程與 CORS 預檢和原始碼一致、沒有識別值與 API 網址；這張圖不進 git。

## 3. 版控整理

- [ ] 3.1 [after: 2.5, 2.6] 主對話依 design「舊圖與 .gitignore」以 `git rm` 刪除 `.archify/architecture-naver-system-20261024-120117/naver-system.html` 與 `naver-delivery.html`，並把 `.gitignore` 的 archify 白名單改為五個新資料夾中的最終 HTML（寫法比照舊的：放行資料夾、忽略資料夾內全部、放行 HTML），另放行 `.archify/leokit/`，刪除舊圖的白名單。完成後：`git status --short -- . ':!openspec'` 只列出五個新 HTML、`.archify/leokit/` 的兩個檔案、兩個刪除的舊 HTML 與 `.gitignore`；`git check-ignore` 確認五個資料夾中的 `candidate.json` 被忽略、五個 HTML 沒有被忽略，第 6 張的 `naver-api-flow.html` 與它的資料夾被忽略。

## 4. 驗收與合併

- [ ] 4.1 [after: 3.1] 主對話依 design「不放進圖的識別值」與「內容與畫法」的共用名詞，驗收 6 張圖的整體一致性與識別值：先以最終的 `.archify/leokit/` 樣式檔對 6 個 HTML 重新套用一次。完成後：對 6 個 HTML（5 張進 git、第 6 張只在本機）執行 `grep -n -E '[0-9]{12}|arn:aws|execute-api|amazonaws\.com|/Users/'`，以及搜尋 `infra/params/` 中的 bucket 名稱、API ID 與函式名稱，都沒有結果；6 個 HTML 都含 `<style id="leokit-theme">`，再對 6 個檔案執行一次套用腳本後檔案內容都不變，`archify check --json` 都回 `ok: true`；以 Claude in Chrome 依序開啟 6 張圖，總覽與細節圖的元件名稱一致，`classic` 亮暗兩組都是 LeoKit 外觀；6 個 HTML 的實際大小記錄在本檔的驗收紀錄。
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
