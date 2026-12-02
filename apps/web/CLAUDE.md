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
pnpm dev          # 啟動開發伺服器
pnpm build        # TypeScript 檢查 + 建置靜態檔
pnpm test         # 執行所有單元測試
pnpm test:watch   # 監聽模式執行測試
pnpm preview      # 預覽建置結果
pnpm format       # Prettier 格式化所有原始碼
pnpm format:check # 檢查格式是否正確（CI 用）
```

## CI/CD（GitHub Actions）

- **Web CI**（`.github/workflows/web-ci.yml`）：當 `apps/web/**` 有變動時觸發，執行 TypeScript 型別檢查、單元測試、Vite build、Prettier 格式檢查。PR 事件下格式不符會自動 `prettier --write` 並 commit 回 PR branch；`push` 事件下直接 fail。
- **Web CD**（`.github/workflows/web-cd.yml`）：Web CI 成功後透過 `workflow_run` 觸發，僅負責版號管理與發版。**只處理本 repo 推送到 `main` 的 commit**：`version` 與 `release` 兩個 job 都要求 Web CI 成功、由 `push` 觸發、`head_repository` 是本 repo（不是 fork）、`head_branch` 是 `main`，並在 checkout `head_sha` 後以 `git merge-base --is-ancestor` 確認該 commit 是 `origin/main` 的祖先，否則 job 失敗。所以 fork 的 PR 就算從名為 `main` 的分支發出、CI 也成功，都不會發版。
  1. 確認 commit 位於 `main`（上述來源檢查）
  2. 從 `apps/web/package.json` 讀取 `version`，組成 `web-v<semver>` tag
  3. 若該 tag 已存在即跳過（版號未更新）
  4. 取得自上次 tag 以來的 commit 記錄
  5. 在 macOS runner 以 LKAIKit 的 `lkai`（供應商與模型設定於 `.github/lkai.json`）生成正體中文 Release Notes（fallback: 原始 commit log）
  6. 建立 git tag `web-v<semver>` 並 push
  7. 發布 GitHub Release（title = `Web v<semver>`）
- **Deploy Pages**（`.github/workflows/deploy-pages.yml`）：當 `apps/web/**` 有變動時觸發，負責 build + 部署：
  1. `pnpm install` → `pnpm build`（`VITE_BASE_PATH=/naver-blog-image-downloader/`）
  2. `apps/web/dist/` 整個複製為 `pages-artifact/`，並把 `index.html` 複製為 `404.html` 作為 SPA routing fallback（舊 URL 的 redirect 也靠這條路徑生效）
  3. 上傳 `pages-artifact/` 並部署至 GitHub Pages（build artifacts 不進 git）

**GitHub Secrets**（需手動設定於 monorepo）：`VITE_API_BASE_URL`、`VITE_API_STAGE`、`LKAI_ANTHROPIC_API_KEY`

**發版流程**：修改 `apps/web/package.json` 的 `version` → 經 PR merge 到 main → Web CI 綠 → Web CD 建立 tag + release；同時 Deploy Pages 自動 build + 部署。

## 開發規範

1. **環境變數**：以 `VITE_` 前綴暴露至客戶端，定義於 `.env`（參考 `.env.example`）。
2. **API 整合**：所有 API 呼叫透過 `lib/api/client.ts` 的 `apiPost()` 封裝，內建 timeout、retry、雙層 JSON 解析。
3. **CORS 注意**：Naver 圖片 URL 僅可用 `<img>` 顯示，不可用 `fetch()` 下載。圖片下載一律透過後端打包服務（`action: "package"`）。
4. **測試檔案**：放在 `src/__tests__/` 下，鏡射 `src/` 目錄結構，命名 `{module}.test.ts` / `{Component}.test.tsx`。
5. **浮層**：阻擋式對話框一律用原生 `<dialog>` + `useModalDialog()`（`showModal()` 開啟、關閉按鈕呼叫回傳的 `close()`），不要再用 `createPortal` + `role="dialog"` 手刻焦點與 Esc；非阻擋式下拉面板用原生 `popover`。
6. **主題**：不要在 `<html>` 加 `.dark` class；需要分亮暗的非色彩樣式用 Tailwind `dark:` 變體（已改為以 `--color-scheme` style query 判斷）。
