# Web 開發指引

> 共用規範（註解、版號、Spectra、Dev Container）見根目錄 [AGENTS.md](../../AGENTS.md)。
> 路由見 `src/routes.tsx`（舊路徑沒有轉址，和其他不存在的路徑一樣顯示 404 頁面），五個 API 函式對應的路由與重送規則見 `src/lib/api/photos.ts` 的檔案說明。行為的規格以 `openspec/specs/` 的 `web-*` 為準。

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

**工具版本只寫一處**：Node 的主版號寫在 `apps/web/.node-version`，pnpm 的版本寫在 `package.json` 的 `packageManager` 欄位；Web CI 與 Deploy Web 都從這兩處讀，workflow 裡不寫版本。要升級 Node 或 pnpm，只改這兩處。pnpm 10 以上的本機 pnpm 看到 `packageManager` 時，會自動切換到它指定的版本（第一次需要網路下載），不必自己安裝指定版本。這兩個檔案都在 `apps/web` 底下，改了算部署內容，要 bump 版號才會上線（見下方 CI/CD 的「沒有 bump 就不會上線」）。

## CI/CD（GitHub Actions）

觸發條件、來源檢查、權限與重跑方式見 [`infra/README.md`](../../infra/README.md) 的「workflow 一覽」與「Web CD：部署網站到 S3 並建立 tag 與 Release」。開發時要記得：

- **Web CI**（`web-ci.yml`）：`apps/web/**` 或 `contracts/job/**` 有變動時執行型別檢查、單元測試、Vite build 與 Prettier 格式檢查（`url-validator` 的測試會讀 `contracts/job/blog_urls.json`）。檢查的是 PR 和 `main` 合併後的內容。格式不符時一律失敗；來自本 repo 的 PR 會接著由修正 job 執行 `pnpm format`，以 GitHub App 推回 `src/` 的修正，推回的 commit 會重新執行 CI。修正 job 沒有推回任何修正時，先把 `main` 合併到 PR 分支。
- **沒有 bump 就不會上線**：網站只由 Web CD 部署（push 到 `main` 不會直接部署）。`apps/web/package.json` 的版號已有 `web-v<version>` tag 時 Web CD 會略過，網站不更新。部署內容是 `apps/web` 扣掉 `src/__tests__`、`CLAUDE.md` 與 `.env.example`；`.node-version`、`package.json`、`vite.config.ts` 這類設定也算。
- **正式網站的 API 位置寫在 `deploy-web.yml`**（`VITE_API_BASE_URL: /`），不是 secret；`web-ci.yml` 的測試與建置使用同一個值。程式不能寫死 API Gateway 的網址：建置結果出現 `execute-api` 時不會部署。
- **重新部署**：在 Web CD 那次 run 選「Re-run all jobs」（「Re-run failed jobs」會沿用第一次的版號判斷而被拒絕），只適用版號還沒有 tag 的 run；已發布的版號要再修正就再 bump。

## 開發規範

1. **環境變數**：以 `VITE_` 前綴暴露至客戶端，定義於 `.env`（參考 `.env.example`）。**本機的 `.env` 一律填測試環境的 API**：正式 API 的 CORS 只允許網站自己的來源（`https://naver-blog.leoho.app`），本機網頁直接連正式 API 會被瀏覽器擋下，畫面會顯示成網路錯誤。
   - `VITE_API_BASE_URL` 必填；`VITE_API_STAGE` 選填，有值時接在基底網址後面。正式網站以 `VITE_API_BASE_URL=/` 建置，代表 API 在網站自己的網域（`https://naver-blog.leoho.app/api/...`），值寫在 `deploy-web.yml`。
   - 本機的 `VITE_API_BASE_URL` 填測試 API 的基底網址 `https://<測試 API ID>.execute-api.ap-northeast-1.amazonaws.com`（不含 stage），`VITE_API_STAGE` 填 `test`。
   - 測試 API ID 只從 `test-api-gateway` stack 的 Outputs 取得（指令見 [`infra/README.md`](../../infra/README.md) 的「以 Web 預覽連到測試 API」），不要寫進 repo、PR 或公開的 log。
   - 測試 API 只放行 `http://localhost:4173`，所以 `pnpm dev` 與 `pnpm preview` 都要加 `--port 4173 --strictPort`：`--strictPort` 讓連接埠被占用時直接失敗，不會悄悄換到別的連接埠、再被 CORS 擋下。
   - `--strictPort` 只會發現「同一個位址」的 4173 被占用。本機的預覽容器 `naver-web-test-preview` 只占 `127.0.0.1:4173`，這時在主機執行 `pnpm dev` 會改綁 `[::1]:4173` 而照樣啟動，瀏覽器開 `http://localhost:4173` 可能連到預覽容器、看到的不是開發中的程式（來源相同，CORS 不會擋，所以不容易發現）。在主機執行 `pnpm dev` 或 `pnpm preview` 之前，也要先停止預覽容器。
   - `pnpm preview` 預覽的是 `pnpm build` 當下讀到的 `.env`，改了 `.env` 之後要重新 build；`pnpm dev` 則是啟動時讀取。
   - 在 Dev Container 裡執行時，瀏覽器連的是主機端轉送的連接埠：主機的 4173 也必須空著（例如先停止本機的預覽容器 `naver-web-test-preview`），否則轉送可能改用別的連接埠，來源對不上而被 CORS 擋下；請確認瀏覽器網址列是 `http://localhost:4173`。
   - 以 `docker run -p 127.0.0.1:4173:4173` 自己起容器時，改用 `pnpm dev --host 0.0.0.0 --port 4173 --strictPort`（預覽則是 `pnpm preview --host 0.0.0.0 --port 4173 --strictPort`），主機才連得到。
2. **API 整合**：所有 API 呼叫透過 `lib/api/client.ts` 的 `apiGet()` 與 `apiPost()` 封裝，內建 timeout（30 秒，從送出算到內容讀完）、retry、雙層 JSON 解析。「唯讀」由 HTTP 方法表達，`apiPost` 沒有 `readOnly` 選項：
   - `apiGet<T>(path)`：唯讀查詢。不帶請求內容、不設定任何請求標頭（包括 `Content-Type`），瀏覽器把它當成簡單請求，不送 CORS 預檢（`OPTIONS`）。遇到網路錯誤、逾時或 HTTP 502、503、504 時自動重送，最多嘗試 3 次（含第一次，退避 1 秒、2 秒），仍失敗就丟出 `ApiError`。
   - `apiPost<T>(path, body, options?: { headers })`：只有帶 `Idempotency-Key` 標頭的請求，才會在網路錯誤、逾時或 HTTP 502、503、504 時以同一把鍵自動重送（上限同上）；沒帶鍵的請求只送一次，避免重複建立任務或打包。任務服務與 Go 函式都依這把鍵去重，同一把鍵重送不會多建立一個任務。
3. **CORS 注意**：Naver 圖片 URL 僅可用 `<img>` 顯示，不可用 `fetch()` 下載。圖片下載一律透過後端打包服務（`POST /api/packages`）。
4. **測試檔案**：放在 `src/__tests__/` 下，鏡射 `src/` 目錄結構，命名 `{module}.test.ts` / `{Component}.test.tsx`。
5. **浮層**：阻擋式對話框一律用原生 `<dialog>` + `useModalDialog()`（`showModal()` 開啟、關閉按鈕呼叫回傳的 `close()`；還不能關閉的階段除了 `onCancel` 還要給 `shouldReopen`，因為有些瀏覽器連按 Esc 會直接關閉），不要再用 `createPortal` + `role="dialog"` 手刻焦點與 Esc；非阻擋式下拉面板用原生 `popover`。
6. **主題**：亮暗由 `<meta name="color-scheme">` 控制，不要在 `<html>` 加 `.dark` class。顏色在 `src/index.css` 以 `light-dark()` 一行定義兩個值；需要分亮暗的非色彩樣式用 Tailwind 的 `dark:` 變體，它依 `--color-scheme` 判斷。
7. **瀏覽器支援**：最低版本寫在 `browser-targets.ts`（Chrome 與 Edge 111、Safari 與 iOS 16.4、Firefox 128），由 `vite.config.ts` 的 `build.target` 使用；要調整時和 `web-app-foundation` spec 一起改。建置時依它把 `light-dark()` 改寫成舊瀏覽器也看得懂的寫法，`src/__tests__/build/browser-support.test.ts` 會檢查輸出。`pnpm dev` 不會改寫，要用舊瀏覽器看畫面時改用 `pnpm build` 加 `pnpm preview`。
8. **多語系文字**：`src/lib/i18n/messages/` 的 zh-TW、en、ja、ko 四個檔案要一起改。看守測試只比對 `intro.*`、`notFound.*` 與 `privacy.*` 的鍵，其他文字漏改不會被擋下。`privacy.*` 另外由 `src/__tests__/lib/i18n/privacy-parity.test.ts` 檢查內容（每個語系必要的句子與連結、段落數、不能出現的字），改到這些句子時要一起更新它的 `PRIVACY_CONTENT_CASES`。
9. **LeoKit**（`@leoho0722/leokit`，GitHub Packages 的私有套件）：
   - 只有網址輸入區塊使用，都包在 `src/components/blog-input/LeoKitBlogControls.tsx`。它的元件是原生 DOM 元素，不是 React 元件，由 effect 放進容器並同步狀態。
   - LeoKit 的樣式原本是給整個頁面用的，`leokit-scope-plugin.ts` 在建置時把每條規則限定在 `.leokit-blog-controls` 容器內。要在別的區塊使用 LeoKit，要先調整這個範圍，否則元件不會有樣式。
   - 安裝需要 `NODE_AUTH_TOKEN`，做法見根目錄 [README.md](../../README.md) 的「安裝 GitHub Packages 的 LeoKit」。沒有安裝時，`pnpm build` 與 `BlogInputForm.test.tsx` 會因為找不到套件而失敗，`pnpm dev` 啟動得了但每個頁面都載入失敗，無法直接在本機用瀏覽器驗證（本機已有裝好套件的 Docker volume `naver-web-preview-nm` 時，改用 `verify` skill，不需要設定 `NODE_AUTH_TOKEN`；建立與更新方式見該 skill 的「啟動網站」）；不要自行拿其他憑證代替。
10. **瀏覽器實測**：改到畫面或互動時，完成前要依 `verify` skill（`.claude/skills/verify/SKILL.md`）啟動網站，並在瀏覽器實際操作，範圍依改動決定；單元測試抓不到破版、語系文字顯示錯誤與實際的路由跳轉。無法用瀏覽器驗證時（例如 `verify` skill 啟動失敗），在回報與 PR 寫明哪些沒有驗證。
