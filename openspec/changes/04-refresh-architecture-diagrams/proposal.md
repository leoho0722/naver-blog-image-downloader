## Why

`.archify/architecture-naver-system-20261024-120117/` 的兩張架構圖（`naver-system.html` 執行架構、`naver-delivery.html` 建置部署與發版）是 2026-10-24 產生的，早於下列變更，內容已過時：

- `add-go-agent-photo-parser` 加入的 Go AI 解析器（`apps/backend-go`）。
- `01-manage-all-environments-with-cloudformation` 的 CloudFormation 模板、帳戶基礎 stack 與 GitHub OIDC CD。
- `02-launch-ai-parser-in-production` 的正式 AI 路由、Backend Go CD 與共用部署 workflow `deploy-backend-component.yml`。
- `03-remove-whats-new` 移除的 `POST /api/whatsNew`。

讀者照舊圖理解系統會得到錯誤的認識。現在 01～03 都已合併並封存，架構穩定下來，適合一次更新。

## What Changes

- 以 archify 依 repo 的程式碼、模板與 workflow（code-backed）產生五張架構圖，取代舊的兩張：
  - **總覽**：Web、Python Backend、Go Backend、AWS 資源與 GitHub Actions 如何串接。
  - **Web**：`apps/web` 的頁面路由、狀態管理、API client、「使用 AI 解析」開關、LeoKit 控制項、隱私政策與 GitHub Pages 部署。
  - **Backend**：`apps/backend` 的 Python Lambda，`POST /api/photos` 的 `download`、`status`、`package`、`package_status`，S3 的 `jobs/` 與 `packages/`，自我非同步呼叫與 Playwright 擷取。
  - **Go Backend**：`apps/backend-go` 的 `POST /api/photos/agent` 提交、`Idempotency-Key`、背景 worker、Anthropic 模型呼叫、Secrets Manager，以及與 Python 打包銜接的 S3 任務格式。
  - **GitHub Workflows**：各 CI、Backend CD 與 Backend Go CD 經共用部署 workflow、Web CD、Deploy Pages、Deploy Test、Infra CI、PR AI 審查，以及 OIDC 與 `production`／`test` environment。
- 五張圖的外觀套用 LeoKit（2026-12-04 使用者決定）：archify 沒有自訂配色的選項，所以在 archify 產生並通過檢查後，以一支套用腳本在 HTML 加入 LeoKit 樣式層，只覆寫預設 `classic` 樣式的亮暗兩組：背景、面板、文字、框線、格線、箭頭、工具列、字型與強調色改用 LeoKit 0.1.0 的 token，元件分類色保留 archify 的；`signal-flow`、`blueprint`、`editorial` 維持 archify 原樣。樣式與腳本放在 `.archify/leokit/`。
- 另以 archify 產生第 6 張「API 完整呼叫流程」（`sequence` 類型）：瀏覽器怎麼呼叫 API、CORS 預檢、HTTP API 的 stage、路由與節流，API Gateway 怎麼以 Lambda proxy 整合轉發給 Python 函式與 Go AI 解析器，以及背景非同步呼叫、狀態輪詢、打包與下載。這張圖只出現在 artifact，不進 git（2026-12-04 使用者決定）。
- 把 6 張套用 LeoKit 外觀的圖發布成一個 Claude Artifact：首頁以 LeoKit 風格列出各張圖的說明與入口，每張圖是同一個 artifact 中的檔案；artifact 預設只有使用者看得到，是否分享由使用者決定。
- 刪除舊的兩張架構圖（git 歷史保留）。
- `.gitignore` 的白名單改為只讓五張新圖的最終 HTML 進版控，archify 的中間檔（候選 JSON、瀏覽器檢查報告、截圖、含本機絕對路徑的檔案）留在本機。

## Non-Goals

- 不修改任何程式、模板或 workflow；圖只描述現況。
- 不 bump 任何元件的版號：`.archify/` 不屬於 backend、backend-go 或 web 任何一個元件。
- 不更新 Spectra 設定中仍寫「兩個元件」的專案說明，也不更新 README 的文字架構說明；留給之後的文件 change。
- 不發布成網站，也不在 README 加入圖或 artifact 的連結；artifact 只在使用者的帳號中私有發布，repo 中不記錄它的網址。
- 不做 archify 的 Code Analysis（架構健康檢查）。
- 不改 archify 本身，也不把 LeoKit 套用到 `classic` 以外的三種樣式或元件分類色。

## Impact

- Affected specs: none
- Affected code:
  - New: `.archify/` 下五個圖的資料夾中的最終 HTML（資料夾名稱由 archify 依產生時間決定，格式為 `.archify/<type>-<slug>-<YYYYMMDD-HHMMSS>/<slug>.html`）；.archify/leokit/leokit-theme.css；.archify/leokit/apply-leokit-theme.mjs
  - Modified: .gitignore、.gitattributes
  - Removed: .archify/architecture-naver-system-20261024-120117/naver-system.html、.archify/architecture-naver-system-20261024-120117/naver-delivery.html
- Compatibility: no capability-level observable behavior changes
