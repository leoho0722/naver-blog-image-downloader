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

**工具版本只寫一處**：Node 的主版號寫在 `apps/web/.node-version`，pnpm 的版本寫在 `package.json` 的 `packageManager` 欄位；Web CI 與 Deploy Pages 都從這兩處讀，workflow 裡不寫版本。要升級 Node 或 pnpm，只改這兩處。pnpm 10 以上的本機 pnpm 看到 `packageManager` 時，會自動切換到它指定的版本（第一次需要網路下載），不必自己安裝指定版本。這兩個檔案都在 `apps/web` 底下，改了算部署內容，要 bump 版號才會上線（見下方 CI/CD 的「沒有 bump 就不會上線」）。

## CI/CD（GitHub Actions）

觸發條件、來源檢查、權限與重跑方式見 [`infra/README.md`](../../infra/README.md) 的「workflow 一覽」與「Web CD：部署 GitHub Pages 並建立 tag 與 Release」。開發時要記得：

- **Web CI**（`web-ci.yml`）：`apps/web/**` 或 `contracts/job/**` 有變動時執行型別檢查、單元測試、Vite build 與 Prettier 格式檢查（`url-validator` 的測試會讀 `contracts/job/blog_urls.json`）。本 repo 的 PR 格式不符時，修正 job 會以 GitHub App 執行 `pnpm format` 並推回 PR 分支；fork 的 PR 與 push 格式不符時直接失敗。
- **沒有 bump 就不會上線**：網站只由 Web CD 部署（push 到 `main` 不會直接部署）。`apps/web/package.json` 的版號已有 `web-v<version>` tag 時 Web CD 會略過，網站不更新。部署內容是 `apps/web` 扣掉 `src/__tests__`、`CLAUDE.md` 與 `.env.example`；`.node-version`、`package.json`、`vite.config.ts` 這類設定也算。
- **建置用的 `VITE_API_BASE_URL`、`VITE_API_STAGE` 來自 GitHub secret**，不在 repo 裡；改了 secret 要再發一版才會生效。
- **重新部署**：在 Web CD 那次 run 選「Re-run all jobs」（「Re-run failed jobs」會沿用第一次的版號判斷而被拒絕），只適用版號還沒有 tag 的 run；已發布的版號要再修正就再 bump。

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
   - `apiPost<T>(path, body, options?: { headers })`：只有帶 `Idempotency-Key` 標頭的請求，才會在網路錯誤、逾時或 HTTP 502、503、504 時以同一把鍵自動重送（上限同上）；沒帶鍵的請求只送一次，避免重複建立任務或打包。任務服務與 Go 函式都依這把鍵去重，同一把鍵重送不會多建立一個任務。
   - `lib/api/photos.ts` 的五個函式各自對應的路由與重送規則：
     - `submitJob` → `POST /api/photos`（任務服務），內容只有 `{"blog_url"}`、不帶 `action`，帶新的 `Idempotency-Key`，網路錯誤、逾時或 502–504 時用同一把鍵重送。
     - `submitAiPhotoJob` → `POST /api/photos/agent`（Go 函式），帶新的 `Idempotency-Key`，重送規則同上。
     - `checkJobStatus` → `GET /api/jobs/{job_id}`（任務服務），用 `apiGet`，會重送。
     - `requestPackage` → `POST /api/packages`（打包服務），內容 `{"job_id"}`、選了照片時加 `"indices"`，不帶鍵，只送一次。
     - `checkPackageStatus` → `GET /api/packages/{package_id}`（打包服務），用 `apiGet`，會重送。
3. **CORS 注意**：Naver 圖片 URL 僅可用 `<img>` 顯示，不可用 `fetch()` 下載。圖片下載一律透過後端打包服務（`POST /api/packages`）。
4. **測試檔案**：放在 `src/__tests__/` 下，鏡射 `src/` 目錄結構，命名 `{module}.test.ts` / `{Component}.test.tsx`。
5. **浮層**：阻擋式對話框一律用原生 `<dialog>` + `useModalDialog()`（`showModal()` 開啟、關閉按鈕呼叫回傳的 `close()`），不要再用 `createPortal` + `role="dialog"` 手刻焦點與 Esc；非阻擋式下拉面板用原生 `popover`。
6. **主題**：不要在 `<html>` 加 `.dark` class；需要分亮暗的非色彩樣式用 Tailwind `dark:` 變體（已改為以 `--color-scheme` style query 判斷）。
