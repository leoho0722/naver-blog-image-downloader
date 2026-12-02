## Context

`.github/workflows/deploy-pages.yml` 目前只有一個 `deploy` job：workflow 層級授予 `contents: read`、`packages: read`、`pages: write`、`id-token: write`，job 內依序 checkout、安裝套件（`pnpm install --frozen-lockfile`，帶 `NODE_AUTH_TOKEN`）、建置、組 `pages-artifact`、`actions/configure-pages`、`actions/upload-pages-artifact`、`actions/deploy-pages`。安裝套件會執行所有相依套件的安裝腳本，這些腳本能讀到 job 擁有的全部權限。PR #39 已把 Web CI 收緊為「執行安裝腳本的 job 不帶寫入權限」，本變更讓 Pages 部署比照辦理。

查證依據（各 action 的官方 README）：`actions/deploy-pages` 建議在專用的 job 中使用，部署 job 至少需要 `pages: write` 與 `id-token: write`，README 範例只在部署 job 宣告這兩項權限，且部署 job 以 `needs: build` 等待上傳完成；`actions/upload-pages-artifact` 建議在拆成 `build`、`deploy` 兩個 job 時放在 `build` job，README 沒有要求任何 token 權限；`actions/configure-pages` 的 README 沒有說明所需權限。

## Goals / Non-Goals

**Goals:**

- 執行相依套件安裝腳本的 job 拿不到 `pages: write` 與 `id-token: write`，也不在磁碟上保存 token。
- 擁有 Pages 部署與 OIDC 權限的 job 不執行任何第三方套件的安裝腳本。
- 部署出來的內容、觸發條件與 concurrency 維持不變。

**Non-Goals:**

- 改變建置參數、`404.html` fallback 或 artifact 結構。
- 在功能分支實際部署正式 Pages。
- 其他 workflow 的可選優化。

## Decisions

### workflow 層級不授予權限，各 job 只宣告自己需要的權限

workflow 層級改為 `permissions: {}`。`build` job 宣告 `contents: read`（checkout）與 `packages: read`（從 GitHub Packages 安裝 LeoKit）；`deploy` job 宣告 `pages: write` 與 `id-token: write`。替代方案：保留 workflow 層級權限、只在 `build` job 覆寫，會讓日後新增的 job 預設繼承部署權限，不採用。

### 拆成 build 與 deploy 兩個 job

`build` job 負責 checkout（`persist-credentials: false`）、安裝、建置、組 `pages-artifact`（含 `404.html`）與 `actions/upload-pages-artifact`；`deploy` job 以 `needs: build` 等待上傳完成，沿用 `github-pages` environment 與 `url: ${{ steps.deployment.outputs.page_url }}`，只執行 `actions/configure-pages` 與 `actions/deploy-pages`。這與 `actions/deploy-pages` README 的兩個 job 範例一致，也沿用 `consolidate-ci-cd-workflows` / deploy-pages.yml 合併策略「同一個 workflow 內以多個 job 與 `needs` 串接」的做法。

### configure-pages 移到 deploy job

`actions/configure-pages` 會讀取 Pages 設定，原本與部署權限放在同一個 job。本專案的 `VITE_BASE_PATH` 寫死為 `/naver-blog-image-downloader/`，沒有使用它的輸出，所以可以放在 `deploy` job，由該 job 的 `pages: write` 涵蓋讀取權限。替代方案：留在 `build` job 並加 `pages: read`，會讓執行安裝腳本的 job 取得 Pages 權限，不採用。

## Implementation Contract

- **行為**：push 到 main（`apps/web/**` 或本檔）與 `workflow_dispatch` 時，`build` job 成功後 `deploy` job 才執行並部署；部署內容與修改前相同（`apps/web/dist` 加上複製的 `404.html`）。
- **權限**：workflow 層級為 `{}`；`build` job 只有 `contents: read`、`packages: read`；`deploy` job 只有 `pages: write`、`id-token: write`，且沒有 checkout、`pnpm install` 或其他執行第三方套件程式碼的步驟。
- **失敗模式**：`build` 失敗時 `deploy` 不執行，正式 Pages 維持上一版；`deploy` 失敗時 artifact 仍保留在該次執行，可重新執行 job。
- **驗收**：`actionlint` 對本檔沒有任何訊息；以內容檢視確認上述權限與步驟分配；PR #39 的 CI 通過（本檔在 PR 不會觸發）；合併到 main 後 Deploy Pages 的兩個 job 都成功，且正式網址可正常開啟（合併後確認，不在本變更內執行）。
- **範圍內**：`.github/workflows/deploy-pages.yml`。
- **範圍外**：其他 workflow、建置參數、版號。

## Risks / Trade-offs

- [拆 job 後的第一次實際部署要到合併 main 才會發生，PR 階段無法實測] → 依官方 README 的兩個 job 範例設定權限與步驟；合併後確認 Deploy Pages 成功，失敗時正式 Pages 維持上一版，可修正後以 `workflow_dispatch` 重跑。
- [configure-pages 所需權限在 README 中未明載] → 放在擁有 `pages: write` 的 `deploy` job；若合併後的執行顯示權限不足，再依錯誤訊息調整，不擴大 `build` job 的權限。

## Migration Plan

1. 在 `features/add-go-agent-photo-parser` 修改本檔並推送 PR #39。
2. PR #39 合併後，push 到 main 觸發 Deploy Pages，確認 `build` 與 `deploy` 兩個 job 都成功、正式網址可開啟。
3. 回復方式：revert 本檔的修改即回到單一 job 的設定。
