## 1. 收緊權限並推送

主對話直接修改；共同參考為根目錄 `CLAUDE.md`、`apps/web/CLAUDE.md` 與本變更的 proposal、design。註解使用正體中文白話。版號不提升。

- [x] 1.1 落實 design 的「workflow 層級不授予權限，各 job 只宣告自己需要的權限」「拆成 build 與 deploy 兩個 job」「configure-pages 移到 deploy job」，修改 `.github/workflows/deploy-pages.yml`。完成後：workflow 層級 `permissions: {}`；`build` job 只有 `contents: read` 與 `packages: read`，checkout 設 `persist-credentials: false`，安裝、建置（`VITE_BASE_PATH`、`VITE_API_BASE_URL`、`VITE_API_STAGE` 與修改前相同）、組 `pages-artifact` 並複製 `404.html`、以 `actions/upload-pages-artifact` 上傳 `pages-artifact`；`deploy` job 以 `needs: build` 執行，只有 `pages: write` 與 `id-token: write`，沿用 `github-pages` environment 與 `page_url`，只含 `actions/configure-pages` 與 `actions/deploy-pages`；觸發條件與 concurrency 不變。驗證：`actionlint` 對本檔沒有任何訊息；以內容檢視確認 `deploy` job 沒有 checkout、`pnpm` 或其他執行第三方套件程式碼的步驟，`build` job 沒有 `pages` 或 `id-token` 權限。
- [x] 1.2 [after: 1.1] 主對話把修改 commit 到 `features/add-go-agent-photo-parser` 並 push 到 PR #39。完成後：推送前確認差異不含帳號 ID、ARN、測試 API 網址或 token；PR #39 的 Web CI、Backend CI、Backend Go CI 與 LKAIKit Review 檢查都通過；LKAIKit 對 `.github/workflows/deploy-pages.yml` 這則意見的追蹤結果寫回驗收紀錄。

## 2. 合併後確認

- [x] 2.1 [after: 1.2] 使用者或後續 session 在 PR #39 合併到 main 後確認實際部署。完成後：該次 push 觸發的 Deploy Pages 中 `build` 與 `deploy` 兩個 job 都成功，`deploy` job 的 `page_url` 可正常開啟網站首頁；失敗時記錄錯誤訊息並依 design 的風險處理調整，不擴大 `build` job 的權限。結果寫回驗收紀錄後再封存本變更。

## 主對話驗證紀錄

### 1.1 收緊權限（2026-12-01）

- `actionlint .github/workflows/deploy-pages.yml` 沒有任何訊息。
- 內容檢視：workflow 層級為 `permissions: {}`；`build` job 只有 `contents: read`、`packages: read`，checkout 設 `persist-credentials: false`，沒有 `pages` 或 `id-token` 權限；`deploy` job 只有 `pages: write`、`id-token: write`，排除註解後的步驟只有 `actions/configure-pages` 與 `actions/deploy-pages`，沒有 checkout、`pnpm` 或 `run`。
- 差異中建置參數（`VITE_BASE_PATH`、`VITE_API_BASE_URL`、`VITE_API_STAGE`）、`404.html` 複製、artifact 路徑、觸發條件與 concurrency 都沒有變動。

### 1.2 commit 與 PR #39 CI（2026-12-02）

- commit `0c7a5d1`（`ci(web): Pages 部署拆成唯讀建置與部署兩個 job`）推送到 `features/add-go-agent-photo-parser`；推送前確認差異不含帳號 ID、ARN、測試 API 網址或 token。
- PR #39 檢查：Build, Test & Format、Lint & Format Check、Python Unit Tests、Format, Vet & Test、LKAIKit Review 全部通過；Auto-fix Formatting (PR only) 為 skipping。Deploy Pages 只在 push 到 main 時觸發，PR 階段不執行。
- LKAIKit 第七輪追蹤：`.github/workflows/deploy-pages.yml` 這則確認已修正並收掉；本輪沒有新的 🟡 或 🔴 inline 意見。未收掉的仍是 `boto3` 版本下限與測試 API 節流（使用者決定不在 PR #39 處理）。

### 2.1 合併後確認實際部署（2026-12-02）

- PR #39 以 squash 合併為 main 的 `cccf85a`；該次 push 觸發的 Deploy Pages（run 46689946110）中，`Build Pages artifact` 與 `Deploy to GitHub Pages` 兩個 job 都成功，github-pages environment 最新部署的 sha 為 `cccf85a`。
- `page_url`（`https://leoho0722.github.io/naver-blog-image-downloader/`）回 HTTP 200，標題為「Naver Blog 照片下載器」；SPA 路由 `/app` 由 `404.html` fallback 回應同一個應用程式（HTTP 404、標題相同），與修改前的行為一致。
- 部署權限沒有不足的錯誤，`configure-pages` 在 `deploy` job 以 `pages: write` 正常執行，不需調整權限。
- 另確認正式站載入的 2 個 JS 檔都不含 AI 端點字樣（AI 解析只在測試版），同次合併觸發的 Backend CD 與 Web CD 成功，建立 `backend-v1.6.0` 與 `web-v1.7.0` Release。
