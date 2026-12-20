# Web 開發指引

> 共用規範（正體中文註解、Conventional Commits、版號管理、Spectra SDD）請參閱 monorepo root [CLAUDE.md](../../CLAUDE.md)。

## 技術棧

- **框架**：Vite + React 19 + TypeScript
- **路由**：React Router v7（`createBrowserRouter`，手動定義）
- **狀態管理**：Zustand（store + actions 模式）
- **樣式**：Tailwind CSS 4 + CSS custom properties（M3 色彩系統，`light-dark()` 定義亮暗兩組色值，主題由 `<meta name="color-scheme">` 控制）
- **i18n**：react-i18next（4 語系：zh-TW / en / ja / ko）
- **測試**：Vitest + React Testing Library + MSW
- **格式化**：Prettier

## 專案結構

```text
src/
├── pages/
│   └── LandingPage / HomePage / GalleryPage / PrivacyPolicyPage / NotFoundPage
├── components/
│   ├── layout/             — PublicLayout（承載 landing/privacy/404）、AppLayout（承載 Web SPA）
│   ├── intro/              — 公開頁面共用元件（IntroNav、IntroFooter、FeatureCard）
│   ├── blog-input、gallery、download、settings、onboarding、privacy
├── lib/
│   ├── api/                — API client + 型別定義
│   ├── stores/             — Zustand stores
│   ├── services/           — 純函式服務（url-validator、blog-id）
│   ├── hooks/              — React hooks（use-polling、use-clipboard、use-page-meta、use-modal-dialog、use-color-scheme）
│   ├── polyfills/          — 依功能偵測按需載入的 polyfill（popover）
│   ├── i18n/               — react-i18next 設定 + 四語系 JSON（含 intro.*、notFound.*、privacy.* namespace）
│   └── config/             — 環境設定（API URL、隱私政策、footer 連結）
└── __tests__/              — 單元測試（鏡射 src/ 結構）
public/                     — favicon、PWA icon 與 manifest
```

## 路由（React Router v7）

單一 `createBrowserRouter` tree，`basename` 讀 `import.meta.env.BASE_URL`：

- `/` → `LandingPage`（PublicLayout）
- `/privacy` → `PrivacyPolicyPage`（PublicLayout）
- `/app` → `HomePage`（AppLayout）
- `/app/gallery/:blogId` → `GalleryPage`（AppLayout）
- `*` → `NotFoundPage`（PublicLayout）

**舊 URL redirect（`<Navigate replace>`）**：

| 舊路徑 | 導向 |
|--------|------|
| `/web`、`/intro/web`、`/intro/mobile` | `/` |
| `/web/app`、`/app/web` | `/app` |
| `/web/app/gallery/:blogId`、`/app/web/gallery/:blogId` | `/app`（不帶 blogId，冷啟無法還原 gallery 狀態） |

## 常用指令

```bash
pnpm dev --port 4173 --strictPort      # 啟動開發伺服器（本機連測試 API，必須用 4173 連接埠，見「開發規範」的環境變數）
pnpm build                             # TypeScript 檢查 + 建置靜態檔
pnpm test                              # 執行所有單元測試
pnpm test:watch                        # 監聽模式執行測試
pnpm preview --port 4173 --strictPort  # 預覽建置結果（同上，必須用 4173 連接埠）
pnpm format                            # Prettier 格式化所有原始碼
pnpm format:check                      # 檢查格式是否正確（CI 用）
```

**工具版本只寫一處**：Node 的主版號寫在 `apps/web/.node-version`，pnpm 的版本寫在 `package.json` 的 `packageManager` 欄位；Web CI 與 Deploy Pages 都從這兩處讀，workflow 裡不寫版本。要升級 Node 或 pnpm，只改這兩處。pnpm 10 以上的本機 pnpm 看到 `packageManager` 時，會自動切換到它指定的版本（第一次需要網路下載），不必自己安裝指定版本。這兩個檔案都在 `apps/web` 底下，改了算部署內容，要 bump 版號才會上線（見下方「發版流程」）。

## CI/CD（GitHub Actions）

- **Web CI**（`.github/workflows/web-ci.yml`）：當 `apps/web/**`、`contracts/job/**` 或 `.github/workflows/web-ci.yml` 有變動時觸發（push 到 `main` 與目標為 `main` 的 PR），也可以手動執行。執行 TypeScript 型別檢查、單元測試、Vite build、Prettier 格式檢查。`contracts/job/**` 是因為網址檢查（`url-validator`）的單元測試會讀取 `contracts/job/blog_urls.json`，三邊共用的網址案例都在那份檔案裡。`contracts/job` 不在 Web 的部署內容裡，只改它時 Web CD 會依版號關卡略過、不部署網站，不需要升 Web 的版號。格式不符時，來自本 repo 的 PR 會由修正 job（`format-autofix`）以 GitHub App 的安裝 token 執行 `prettier --write`（`pnpm format`），並以 App 的 bot 身分 commit 推回 PR branch，推回的 commit 會觸發 CI；`push`、手動執行與來自 fork 的 PR 格式不符時直接 fail（fork 的 PR 拿不到 App 的私鑰，修正推不回 fork）。App 與 repo 設定（變數 `AUTOFIX_APP_CLIENT_ID`、secret `AUTOFIX_APP_PRIVATE_KEY`）見 [`infra/README.md`](../../infra/README.md) 的「GitHub App 與 repo 設定」。
- **Web CD**（`.github/workflows/web-cd.yml`）：Web CI 成功後透過 `workflow_run` 觸發，負責版號關卡、部署 GitHub Pages 與發版。**只處理本 repo 推送到 `main` 的 commit**：`version`、`pages`、`release` 三個 job 都要求 Web CI 成功、由 `push` 觸發、`head_repository` 是本 repo（不是 fork）、`head_branch` 是 `main`，並在 checkout `head_sha` 後以 `git merge-base --is-ancestor` 確認該 commit 是 `origin/main` 的祖先（確認步驟在 `version` job、Deploy Pages 的 `build` job 與發版流程的 `release` job），否則 job 失敗。所以 fork 的 PR 就算從名為 `main` 的分支發出、CI 也成功，都不會部署或發版。三個 job 依序是：
  1. `version`：確認 commit 位於 `main`；從 `apps/web/package.json` 讀取頂層的 `version`（另以 Node.js 讀一次交叉比對，兩種讀法不同就失敗），組成 `web-v<semver>` tag，判斷它是否已存在
     - tag 已存在（版號未更新）：`pages` 與 `release` 都略過，網站不更新，Web CD 仍是成功；run 的註記會輸出 notice，註明自該 tag 以來 `apps/web` 有沒有變更，部署內容有變更時另有 warning 列出還沒部署的檔案（要再 bump 版號才會上線）
     - tag 不存在（要部署）：版號必須是 `main` 目前宣告的版號，部署內容也必須和 `origin/main` 相同，不符就失敗（較新 commit 的 run 會部署這個版號）
  2. `pages`：呼叫 Deploy Pages，建置並部署 GitHub Pages
  3. `release`（`pages` 成功才執行）：呼叫 `.github/workflows/release-component.yml`，在 macOS runner 以 LKAIKit 的 `lkai`（供應商與模型設定於 `.github/lkai.json`）生成正體中文 Release Notes（fallback: 原始 commit log），涵蓋自上一個 `web-v` tag 以來 `apps/web` 的 commit；建立 tag 之前再比對一次部署內容和 `main`，最後建立 git tag `web-v<semver>` 並發布 GitHub Release（title = `Web v<semver>`）

  `pages` 失敗時不會建立 tag 與 Release，網站維持原本的內容。**部署內容**是 `apps/web` 扣掉 `apps/web/src/__tests__`、`apps/web/CLAUDE.md` 與 `apps/web/.env.example`：只改這三處不算部署內容，不需要 bump，也不會有「還沒部署」的 warning。
- **Deploy Pages**（`.github/workflows/deploy-pages.yml`）：**只由 Web CD 的 `pages` job 呼叫**（`workflow_call`），push 到 `main` 不會直接部署它，也沒有手動執行的入口（手動執行會繞過版號關卡，讓沒有對應 tag 的內容上線）。負責 build + 部署，建置的是 Web CI 驗證過的那個 commit（先確認它位於 `main`）：
  1. `pnpm install` → `pnpm build`（`VITE_BASE_PATH=/naver-blog-image-downloader/`；`VITE_API_BASE_URL`、`VITE_API_STAGE` 由 Web CD 以同名的 secret 傳入）
  2. `apps/web/dist/` 整個複製為 `pages-artifact/`，並把 `index.html` 複製為 `404.html` 作為 SPA routing fallback（舊 URL 的 redirect 也靠這條路徑生效）
  3. 上傳 `pages-artifact/` 並部署至 GitHub Pages（build artifacts 不進 git）

**GitHub Secrets**（需手動設定於 monorepo）：`VITE_API_BASE_URL`、`VITE_API_STAGE`（建置網站用，不在 repo 裡，不算部署內容：改了要重新發版才會生效）、四個 `LKAI_*`（`LKAI_ANTHROPIC_API_KEY`、`LKAI_OPENAI_API_KEY`、`LKAI_GEMINI_API_KEY`、`LKAI_CODEX_ACCESS_TOKEN`，撰寫 Release Notes 用，都是選填）、`AUTOFIX_APP_PRIVATE_KEY`（Web CI 修正 job 用的 GitHub App 私鑰）。另需設定 repo 變數 `AUTOFIX_APP_CLIENT_ID`（GitHub App 的 Client ID），兩者詳見 [`infra/README.md`](../../infra/README.md) 的「GitHub App 與 repo 設定」。

**發版流程**：bump `apps/web/package.json` 的 `version` → 經 PR merge 到 main → Web CI 綠 → Web CD 部署 GitHub Pages，再建立 tag 與 Release。**沒有 bump 的修改不會上線**：Web CD 會略過、網站不更新，只在 run 的註記輸出 notice 與 warning，所以任何會進到建置結果的修改（部署內容，見上方 Web CD）都要 bump 版號。重新部署要到 Web CD 那次 run 的頁面選「Re-run all jobs」（「Re-run failed jobs」會沿用第一次執行的版號判斷，Deploy Pages 會拒絕；重跑只適用版號還沒有 tag 的 run，已發布的版號要再修正就再 bump）；改了 `VITE_API_*` secret 也要重新發版才會生效。詳見 [`infra/README.md`](../../infra/README.md) 的「Web CD」。

## 開發規範

1. **環境變數**：以 `VITE_` 前綴暴露至客戶端，定義於 `.env`（參考 `.env.example`）。**本機的 `.env` 一律填測試環境的 API**：正式 API 的 CORS 只允許 GitHub Pages 的來源（`https://leoho0722.github.io`），本機網頁直接連正式 API 會被瀏覽器擋下，畫面會顯示成網路錯誤。
   - `VITE_API_BASE_URL` 填測試 API 的基底網址 `https://<測試 API ID>.execute-api.ap-northeast-1.amazonaws.com`（不含 stage），`VITE_API_STAGE` 填 `test`。
   - 測試 API ID 只從 `test-api-gateway` stack 的 Outputs 取得（指令見 [`infra/README.md`](../../infra/README.md) 的「以 Web 預覽連到測試 API」），不要寫進 repo、PR 或公開的 log。
   - 測試 API 只放行 `http://localhost:4173`，所以 `pnpm dev` 與 `pnpm preview` 都要加 `--port 4173 --strictPort`：`--strictPort` 讓連接埠被占用時直接失敗，不會悄悄換到別的連接埠、再被 CORS 擋下。
   - `--strictPort` 只會發現「同一個位址」的 4173 被占用。本機的預覽容器 `naver-web-test-preview` 只占 `127.0.0.1:4173`，這時在主機執行 `pnpm dev` 會改綁 `[::1]:4173` 而照樣啟動，瀏覽器開 `http://localhost:4173` 可能連到預覽容器、看到的不是開發中的程式（來源相同，CORS 不會擋，所以不容易發現）。在主機執行 `pnpm dev` 或 `pnpm preview` 之前，也要先停止預覽容器。
   - `pnpm preview` 預覽的是 `pnpm build` 當下讀到的 `.env`，改了 `.env` 之後要重新 build；`pnpm dev` 則是啟動時讀取。
   - 在 Dev Container 裡執行時，瀏覽器連的是主機端轉送的連接埠：主機的 4173 也必須空著（例如先停止本機的預覽容器 `naver-web-test-preview`），否則轉送可能改用別的連接埠，來源對不上而被 CORS 擋下；請確認瀏覽器網址列是 `http://localhost:4173`。
   - 以 `docker run -p 127.0.0.1:4173:4173` 自己起容器時，改用 `pnpm dev --host 0.0.0.0 --port 4173 --strictPort`（預覽則是 `pnpm preview --host 0.0.0.0 --port 4173 --strictPort`），主機才連得到。
2. **API 整合**：所有 API 呼叫透過 `lib/api/client.ts` 的 `apiGet()` 與 `apiPost()` 封裝，內建 timeout（30 秒）、retry、雙層 JSON 解析。「唯讀」由 HTTP 方法表達，`apiPost` 沒有 `readOnly` 選項：
   - `apiGet<T>(path)`：唯讀查詢。不帶請求內容、不設定任何請求標頭（包括 `Content-Type`），瀏覽器把它當成簡單請求，不送 CORS 預檢（`OPTIONS`）。遇到網路錯誤、逾時或 HTTP 502、503、504 時自動重送，最多嘗試 3 次（含第一次，退避 1 秒、2 秒），仍失敗就丟出 `ApiError`。
   - `apiPost<T>(path, body, options?: { headers })`：只有帶 `Idempotency-Key` 標頭的請求，才會在網路錯誤、逾時或 HTTP 502、503、504 時以同一把鍵自動重送（上限同上）；沒帶鍵的請求只送一次，避免重複建立任務或打包。後端 3.0.0（#69）起，任務服務也依這把鍵去重 `POST /api/photos`，一般任務的重送不會再多建立一個任務。
   - `lib/api/photos.ts` 的五個函式各自對應的路由與重送規則：
     - `submitJob` → `POST /api/photos`（任務服務），內容只有 `{"blog_url"}`、不帶 `action`，帶新的 `Idempotency-Key`，網路錯誤、逾時或 502–504 時用同一把鍵重送。
     - `submitAiPhotoJob` → `POST /api/photos/agent`（Go 函式），帶新的 `Idempotency-Key`，重送規則同上。
     - `checkJobStatus` → `GET /api/jobs/{job_id}`（任務服務），用 `apiGet`，會重送。
     - `requestPackage` → `POST /api/packages`（打包服務），內容 `{"job_id"}`、選了照片時加 `"indices"`，不帶鍵，只送一次。
     - `checkPackageStatus` → `GET /api/packages/{package_id}`（打包服務），用 `apiGet`，會重送。
   - 舊的 action（`status`、`package`、`package_status`、`download`）已在後端 3.0.0（#69）移除：1.8.2 以前的舊頁面送出帶 `action` 的請求會得到 HTTP 400；現在的 Web 不再送出。
3. **CORS 注意**：Naver 圖片 URL 僅可用 `<img>` 顯示，不可用 `fetch()` 下載。圖片下載一律透過後端打包服務（`POST /api/packages`）。
4. **測試檔案**：放在 `src/__tests__/` 下，鏡射 `src/` 目錄結構，命名 `{module}.test.ts` / `{Component}.test.tsx`。
5. **浮層**：阻擋式對話框一律用原生 `<dialog>` + `useModalDialog()`（`showModal()` 開啟、關閉按鈕呼叫回傳的 `close()`），不要再用 `createPortal` + `role="dialog"` 手刻焦點與 Esc；非阻擋式下拉面板用原生 `popover`。
6. **主題**：不要在 `<html>` 加 `.dark` class；需要分亮暗的非色彩樣式用 Tailwind `dark:` 變體（已改為以 `--color-scheme` style query 判斷）。
