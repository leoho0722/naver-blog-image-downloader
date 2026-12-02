## Why

PR #39 第六輪 LKAIKit 審查指出：`.github/workflows/deploy-pages.yml` 只有一個 `deploy` job，workflow 層級授予 `contents: read`、`packages: read`、`pages: write` 與 `id-token: write`，同一個 job 又以 `pnpm install --frozen-lockfile`（帶 `NODE_AUTH_TOKEN: ${{ github.token }}`）執行所有相依套件的安裝腳本。惡意或遭入侵的相依套件因此能在安裝時拿到部署正式 GitHub Pages 與申請 GitHub OIDC token 的權限。這個設定在 main 上就存在，PR #39 為了安裝 GitHub Packages 上的 LeoKit 另加了 `packages: read` 與套件 token；同一個 PR 已經以相同理由把 Web CI 收緊為「執行安裝腳本的 job 不帶寫入權限」，Pages 部署卻沒有比照，使用者決定在 PR #39 合併前一併修正。

## What Changes

- `deploy-pages.yml` 的 workflow 層級權限改為 `{}`（不授予任何權限），改由各 job 只宣告自己需要的權限。
- 拆成兩個 job：
  - `build`：權限只有 `contents: read` 與 `packages: read`；checkout 設 `persist-credentials: false`；依序安裝套件（沿用 `NODE_AUTH_TOKEN` 安裝 LeoKit）、以原本的 `VITE_BASE_PATH`、`VITE_API_BASE_URL`、`VITE_API_STAGE` 建置、組出 `pages-artifact` 並把 `index.html` 複製為 `404.html`，最後以 `actions/upload-pages-artifact` 上傳。
  - `deploy`：`needs: build`，權限只有 `pages: write` 與 `id-token: write`，沿用 `github-pages` environment 與 `page_url`；只執行 `actions/configure-pages` 與 `actions/deploy-pages`，不 checkout、不安裝任何套件。
- 觸發條件（push 到 main 的 `apps/web/**` 或本檔、`workflow_dispatch`）與 `concurrency` 設定不變。
- 沿用既有決策：`consolidate-ci-cd-workflows` / deploy-pages.yml 合併策略（同一個 workflow 內以多個 job 與 `needs` 串接，觸發條件不變）；`unify-landing-in-apps-web` / deploy-pages.yml 改以 apps/web/dist 為 artifact 根（以 `apps/web/dist` 組出 `pages-artifact` 並保留 `404.html` SPA fallback）。兩者都不被推翻。

## Non-Goals (optional)

- 不改變部署出來的內容：建置參數、`404.html` fallback、artifact 結構與 Pages 網址都維持原樣。
- 不在功能分支以 `workflow_dispatch` 實際部署：Pages 只有一個正式站點，從未合併的分支部署會把未審查的版本發到正式網址；實際部署在 PR #39 合併到 main 後才發生。
- 不調整 `web-ci.yml` 的 `format-autofix` checkout 憑證保存、`ApiError.isRetryable` 等其他可選優化。
- 不提升版號：PR #39 尚未合併，web 1.7.0 尚未發布。

## Impact

- Affected specs: none
- Affected code:
  - New: (none)
  - Modified:
    - .github/workflows/deploy-pages.yml
  - Removed: (none)
- Compatibility: no capability-level observable behavior changes；部署結果與觸發時機不變，只有執行安裝腳本的 job 不再擁有 Pages 部署與 OIDC 權限。
