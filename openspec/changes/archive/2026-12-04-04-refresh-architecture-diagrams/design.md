## Context

- 舊圖：`.archify/architecture-naver-system-20261024-120117/` 的 `naver-system.html`（標題「Naver Blog 圖片下載器｜執行架構」）與 `naver-delivery.html`（「Naver Blog 圖片下載器｜建置、部署與發版」），兩張都是 archify 的 `architecture` 類型，產生於 2026-10-24，每張約 0.8 MB。
- 版控：`.gitignore` 先忽略整個 `.archify/`，再以白名單只放行上面兩個 HTML（註解說明：中間檔含本機絕對路徑，只留在本機）；`.gitattributes` 把 `.archify/**` 標為 `linguist-generated`，所以 PR 的 AI 審查會略過這些檔案。
- 現況架構（01～03 之後）：
  - `apps/web`：Vite + React 19，頁面為 `LandingPage`、`HomePage`、`GalleryPage`、`PrivacyPolicyPage`、`NotFoundPage`，以 GitHub Pages 部署。
  - `apps/backend`：Python Lambda，只剩 `POST /api/photos`。
  - `apps/backend-go`：Go AI 解析器，路由 `POST /api/photos/agent`。
  - `infra/`：四份 CloudFormation 模板與七個參數檔。
  - `.github/workflows/`：12 個 workflow，包括 CI、三條 CD、共用部署 workflow、Deploy Pages、Deploy Test 與 PR AI 審查。
- archify（`~/.agents/skills/archify`，版本 3.3）：
  - 每張圖放在自己的 `.archify/<type>-<slug>-<YYYYMMDD-HHMMSS>/`，內含候選檔 `candidate.json` 與輸出 `<slug>.html`。
  - 以 `node <archify>/bin/archify.mjs finalize <type> <candidate.json> <output.html> --repo-root <repo> --quality showcase --json` 一次完成驗證、輸出、嚴格檢查與真實瀏覽器檢查；非零結束代碼一律代表失敗，依其 delivery contract 修正後重跑。
  - 依程式碼畫圖時，要先讀它的 `references/repository-authoring.md` 與 `references/authoring-defaults.md`。

- archify 的外觀：候選檔沒有自訂配色、字型或 CSS 的欄位，`meta.visual_preset` 只能是 `classic`（預設）、`signal-flow`、`blueprint`、`editorial`。產生的 HTML 以 CSS 變數控制顏色：`classic` 定義在 `:root, [data-theme="dark"]` 與 `[data-theme="light"]`，共 33 個變數（以舊圖 `naver-system.html` 實測），其他樣式定義在 `[data-preset="…"][data-theme="…"]`。2026-12-04 以舊圖副本實測：在 `</head>` 前加入 `<style id="leokit-theme">` 覆寫 `classic` 的變數後，`node bin/archify.mjs check <html> --json` 仍回 `ok: true`。
- LeoKit：`@leoho0722/leokit` 0.1.0 的 `dist/tokens.css` 以 `:root, [data-theme="light"]` 與 `[data-theme="dark"]` 定義語意 token（`--bg-*`、`--text-*`、`--border-*`、`--brand*`、`--success*`、`--warning*`、`--danger*`、陰影），另在 `:root` 定義 `--font-display`、`--font-sans`、`--font-mono`、間距與圓角。套件發布在 GitHub Packages（restricted），本機只在 Web 檢查用的 Docker volume 中有安裝；正式網站的建置已公開包含這些 token 的值。

需要 design 的原因：五張圖要有一致的命名、畫法與識別值規則，而且產生方式（由 archify 執行驗證與瀏覽器檢查）和一般實作任務不同。

## Goals / Non-Goals

**Goals:**

- 五張圖的內容都能在 repo 的程式碼、模板或 workflow 中找到依據，並描述 01～03 之後的現況。
- 五張圖使用一致的元件名稱，讀者在總覽與細節圖之間切換時對得上。
- 只有五張最終 HTML 進版控，舊圖刪除。

**Non-Goals:**

- 不修改程式、模板、workflow 或任何元件的版號。
- 不更新 Spectra 設定與 README 的文字說明，不發布成網站，不做 archify 的 Code Analysis。
- 第 6 張「API 完整呼叫流程」與 artifact 首頁不進 git。
- 不清理本機 `.archify/` 下已被忽略的舊中間檔（`site-naver-architecture-20261024-122000/`、`naver-architecture-site.tar.gz` 與舊資料夾內的中間檔）；它們不在版控中，由使用者自行決定。

## Decisions

### 五張圖與類型

| 圖 | archify 類型 | slug | 標題 |
| --- | --- | --- | --- |
| 總覽 | `architecture` | `naver-overview` | Naver Blog 圖片下載器｜系統總覽 |
| Web | `architecture` | `naver-web` | Naver Blog 圖片下載器｜Web |
| Backend | `architecture` | `naver-backend` | Naver Blog 圖片下載器｜Python Backend |
| Go Backend | `architecture` | `naver-backend-go` | Naver Blog 圖片下載器｜Go AI 解析器 |
| GitHub Workflows | `workflow` | `naver-github-workflows` | Naver Blog 圖片下載器｜GitHub Workflows |

GitHub Workflows 用 `workflow`，因為 archify 的類型對照把 CI/CD 歸在 workflow，能表達觸發、條件、依序更新的 stack 與失敗分支；其餘四張描述元件與它們的關係，用 `architecture`。替代方案：全部用 `architecture`，但 CI/CD 的先後順序與條件（來源條件、版號已發布時略過）在元件圖中表達不清楚。

### 資料夾與命名

每張圖一個資料夾 `.archify/<type>-<slug>-<YYYYMMDD-HHMMSS>/`，時間在開始畫該張圖時選定一次，修正時沿用同一個資料夾；最終檔為 `<slug>.html`。五個資料夾分開，讓各張圖可以平行產生，瀏覽器檢查的輸出也不會互相覆蓋。

### 內容與畫法

- 依程式碼畫圖：`finalize` 一律帶 `--repo-root` 指向 repo 根目錄，候選檔附上原始碼依據（檔案路徑，必要時加符號名稱）。
- 文字用正體中文；程式碼識別字、路由、檔名與 AWS 服務名稱保留原文。
- 品質等級 `showcase`（archify 的預設）。
- 共用名詞（五張圖都用同一個說法）：Web 網站、Python 函式（`apps/backend`）、Go AI 解析器（`apps/backend-go`）、HTTP API（API Gateway）、照片 bucket（S3，前綴 `jobs/` 與 `packages/`）、正式 Anthropic secret（Secrets Manager）、測試環境與正式環境、GitHub Actions、OIDC 部署角色、CloudFormation 執行角色。
- 總覽只畫元件之間的串接與兩個環境的邊界；各元件內部的細節留給細節圖。總覽最後畫，名稱與細節圖對齊。

### 不放進圖的識別值

圖中不得出現帳號 ID、含帳號 ID 的 ARN、API ID 或網址、bucket 名稱、Lambda 函式的實際名稱、Secrets Manager 中 secret 的名稱或 ARN，以及本機絕對路徑（例如 `/Users/`）。資源一律用上面的共用名詞稱呼。GitHub Actions secret 的鍵名（例如 `AWS_ACCOUNT_ID`、`LKAI_*`，不含值）、IAM 角色名稱（例如 `naver-deploy-prod`）與 stack 名稱已寫在公開的 workflow 與模板中，可以出現（2026-12-04 依 PR 審查補充）。

### 由實作者執行 archify

每張圖交給一位 `sonnet-xhigh-implementer`：讀 archify 的 `SKILL.md` 與上述 references，依程式碼寫候選檔，執行 `finalize` 並依失敗的檢查修正，直到成功。這是本變更的例外：`finalize` 就是產生圖的步驟，所以實作者可以執行它（以及 archify 修正流程需要的指令），但仍不得執行 git 寫入。主對話負責審閱：以 Claude in Chrome 開啟最終 HTML，檢查亮色與暗色主題，對照程式碼確認內容，並檢查識別值。

替代方案：主對話自己以 archify skill 畫五張圖。工作量大，五張圖也無法平行；分給實作者後，主對話專心審閱。

### 不顯示 archify 的更新提示

2026-12-04 使用者決定：archify 3.3.2 在可更新時，會在輸出的 HTML 頁首嵌入固定的「Archify 3.3.4 可用，複製更新指令」提示（`data-archify-update-notice`）。圖進 git 後提示不會消失，archify 更新後就過時；舊圖沒有這個提示。所以本變更的每張圖都以 `finalize ... --no-update-notice` 輸出（archify 規定只有使用者明確要求時才能略過提醒）。已完成的 2.1～2.4 與 2.6 以各自資料夾中最終的 `candidate.json` 重新執行 `finalize`（帶新的 `--out-dir`，候選檔不變，所以圖的內容不變），再重新套用 LeoKit 樣式層；2.5 一開始就帶這個參數。本變更不更新 archify（維持 3.3.2），要不要更新另外決定。

替代方案：
- 先更新 archify 到 3.3.4 再重新輸出：需要下載安裝，新版輸出可能不同，6 張圖都要重新審閱。
- 保留提示：每次開啟都會顯示一個會過時的版本提示。
- 直接從 HTML 刪掉提示元素：修改 archify 的輸出結構，可能影響它的腳本與檢查。

### 外觀套用 LeoKit

2026-12-04 使用者決定：圖的外觀改用 LeoKit，只套用預設的 `classic` 樣式（亮暗兩組），元件分類色保留 archify 的。

`classic` 的 33 個變數分兩類處理：

| archify 變數 | 處理方式 | 對應的 LeoKit token（亮暗各取該主題的值） |
| --- | --- | --- |
| `--bg`、`--canvas-dot`、`--grid`、`--mask` | 改用 LeoKit | 畫布 `--bg-canvas`；點與格線取 `--border-subtle`；遮罩取 `--bg-surface`（`--mask` 是畫在半透明元件填色後方、遮住箭頭的不透明底色，不能用半透明的 `--bg-scrim`；1.2 實作時依 archify 原始碼修正） |
| `--panel`、`--panel-border`、`--lane-fill`、`--lane-stroke` | 改用 LeoKit | 面板 `--bg-surface`、框線 `--border-default`；泳道 `--bg-subtle` 與 `--border-default`（`--border-subtle` 在白底上太淡，1.2 以 Chrome 檢查後調深，接近 archify 原本的深淺） |
| `--text`、`--text-muted`、`--text-dim`、`--text-faint` | 改用 LeoKit | `--text-primary`、`--text-secondary`、`--text-tertiary`、`--text-tertiary` |
| `--arrow`、`--arrow-emphasis` | 改用 LeoKit | 一般箭頭 `--border-control`；強調箭頭 `--brand` |
| `--toolbar-bg`、`--toolbar-border`、`--toolbar-text`、`--toolbar-hover`、`--toolbar-menu-bg` | 改用 LeoKit | `--bg-elevated`、`--border-default`、`--text-primary`、`--bg-subtle`、`--bg-elevated` |
| `--edge-label` | 改用 LeoKit | `--text-secondary`。archify 3.3.x 才有這個變數（訊息與邊的文字），暗色原本指向 `--arrow`，換成 LeoKit 的箭頭色後對比只有 4.13:1，所以明確指定（2.6 實作時加入，暗色對比 7.8:1） |
| 循序圖的 `--lane-fill` | 改用 LeoKit | `--bg-surface`（與 `--mask` 相同），只命中含循序圖的頁面：`html:has(svg[data-motion-choreography="sequence"])` 本身與其中帶 `data-theme` 的元素（4.4 由原本寫在 `svg` 上改為此寫法，見下方「匯出」）。循序圖的訊息文字都在泳道內，底下有 `--mask` 色的不透明底；泳道用 `--bg-subtle` 時文字底色會變成一塊塊色塊（2.6 實作時加入） |
| `--arrow-dashed`、`--arrow-security`、`--reader-accent` | 保留 archify | 不覆寫：由分類色衍生（背景處理、安全或預檢訊息的箭頭與亮色的小字強調） |
| 7 種元件類型（`frontend`、`backend`、`database`、`cloud`、`security`、`messagebus`、`external`）的 `-fill` 與 `-stroke`，共 14 個 | 保留 archify | 不覆寫 |

archify 3.3.2 的輸出（不分圖的類型）在 `classic` 暗色有 36 個、亮色 37 個變數，比舊圖（33 個）多 `--edge-label`、`--arrow-dashed`、`--arrow-security` 與亮色的 `--reader-accent`；差異來自 archify 版本，不是圖的類型，所以套用腳本不需要依類型處理，類型專屬的規則寫在樣式檔並以 svg 的屬性限定。

上表是起始對應；實作時以 Claude in Chrome 檢查亮暗兩組的對比與可讀性，必要時在同一組 LeoKit token 中調整（例如改用 `--border-strong`），並把最終對應寫在樣式檔的註解中。

字型：HTML 介面（標題、副標、工具列、說明面板）改用 LeoKit 的 `--font-sans`，程式碼與路徑類文字用 `--font-mono`。archify 依它自己的等寬字型（JetBrains Mono）計算方框大小，所以圖內（SVG）文字用 LeoKit 的 `--font-mono`（字寬與 JetBrains Mono 相近，清單中也含它），不用比例字型的 `--font-sans`；樣式檔把這段寫成獨立、可刪除的一段。1.2 以 Chrome 檢查舊圖副本沒有文字超出方框，保留；之後某張圖若有溢出，刪除那一段，圖內回到 archify 原字型。

列印：顏色覆寫包在 `@media not print` 中。archify 的列印樣式會把整頁改回亮色，若不排除列印，從暗色主題列印時會把 LeoKit 的暗色帶到紙上。

選擇器只命中 `classic`：亮色為 `[data-theme="light"]:is(:not([data-preset]), [data-preset="classic"])`，暗色為 `:is(html:not([data-theme]), [data-theme="dark"]):is(:not([data-preset]), [data-preset="classic"])`（4.4 起不限定 `html`，原因見下方「匯出」）；其他三種樣式的選擇器帶 `[data-preset="…"]`，不受影響。

匯出（2026-12-04 review 後補充）：圖工具列的 SVG 匯出不讀畫面上 `html` 的值，而是在 `body` 中放一個暫時的 `div`（帶 `data-theme` 與 `data-preset`，`html` 沒有指定樣式時為 `classic`），從它讀取顏色變數再寫進匯出檔；點陣圖匯出則讀 `html` 的值。所以 LeoKit 的規則必須同時命中 `html` 與這個 `div`：亮色選擇器為 `[data-theme="light"]:is(:not([data-preset]), [data-preset="classic"])`，暗色為 `:is(html:not([data-theme]), [data-theme="dark"]):is(:not([data-preset]), [data-preset="classic"])`，權重仍高於 archify 的單一屬性選擇器。循序圖的泳道底色不再寫在 `svg` 上，改為在含循序圖的頁面（`html:has(svg[data-motion-choreography="sequence"])`）命中 `html` 本身與其中帶 `data-theme` 的元素，匯出與畫面才一致。`@media not print` 維持：暫時的 `div` 在螢幕媒體下計算樣式，不受影響。

替代方案：
- 修改 archify 本身加入自訂主題：不屬於本 repo，也會在 archify 更新時遺失。
- 選用 archify 的其他樣式（例如 `editorial`）：都不是 LeoKit 的配色。
- 全部對應 LeoKit 語意色：LeoKit 只有品牌藍、成功綠、警告橘、危險紅四種色相，七種元件類型中會有三種只能用中性色，使用者選擇保留 archify 的分類色。

### LeoKit 樣式層的產生與套用

- `.archify/leokit/leokit-theme.css`：上表的對應，值直接寫 LeoKit 0.1.0 的 token 值（不依賴執行時載入 LeoKit），檔頭註明 LeoKit 版本與對應規則；正體中文註解。
- `.archify/leokit/apply-leokit-theme.mjs`：Node 腳本，參數為一個或多個 archify 輸出的 HTML。對每個檔案：
  - 確認 HTML 中有 `classic` 預期的變數，缺少時失敗並說明 archify 的輸出可能已改版，不寫入。檢查範圍（2026-12-04 review 後補充）：樣式檔覆寫的變數中，archify 新舊版都有的全部變數（只有 archify 3.3.x 才有的 `--edge-label` 除外），而且只在 `classic` 的兩個區塊（`:root, [data-theme="dark"]` 與 `[data-theme="light"]`）中比對；原本只查 4 個變數又在整份 HTML 中找，archify 改版時大部分改名都擋不下來。
  - 以 `<style id="leokit-theme">…</style>` 加在 `</head>` 前；已有同 id 的區塊時整段取代，所以重複執行結果相同（冪等）。
  - 只讀寫指定的檔案，不連網、不需要 LeoKit 套件。
  - 交付紀錄：`finalize` 在 HTML 旁產生 `<slug>.delivery.json`，記錄交付當下 HTML 的雜湊；加入樣式層後內容不同，`archify check` 會回報 `delivery/provenance-mismatch`。套用腳本在寫入（或確認已是最新）後，若同一資料夾有 `<檔名>.delivery.json`，把它改名為 `<檔名>.delivery.pre-leokit.json`（已有同名檔時取代），保留交付紀錄供查閱，也讓 `check` 檢查加入樣式層後的檔案。兩個檔案都不進 git。副作用：加入樣式層後無法再用 `visual-check --require-provenance`。2.1、2.3、2.6 實作時發現，舊圖副本旁沒有這個檔案，所以 1.2 沒有遇到。
- 每張圖的流程：archify `finalize` 成功 → 執行套用腳本 → `node <archify>/bin/archify.mjs check <html> --json` 回 `ok: true`。之後若重新執行 `finalize` 修正圖，必須重新套用，且要帶新的 `--out-dir`（輸出路徑已有前一次的瀏覽器檢查證據時，archify 會回報 `viewer/evidence-path-conflict`）。

### 第 6 張：API 完整呼叫流程（只在 artifact）

2026-12-04 使用者決定：另畫一張 API 完整呼叫流程，只出現在 artifact，不進 git；也套用 LeoKit 外觀。

- 類型 `sequence`（archify 的類型對照把 API 呼叫鏈、請求生命週期與非同步追蹤歸在 sequence），slug `naver-api-flow`，標題「Naver Blog 圖片下載器｜API 完整呼叫流程」，資料夾 `.archify/sequence-naver-api-flow-<YYYYMMDD-HHMMSS>/`；`.gitignore` 不放行這個資料夾。
- 參與者：使用者的瀏覽器（Web 網站）、HTTP API（API Gateway 的 stage 與路由）、Python 函式、Go AI 解析器、照片 bucket、Anthropic API。
- 內容依據 `infra/api-gateway.yaml`（stage、路由、Lambda proxy 整合與 payload 格式、呼叫權限、CORS、只在正式環境對 AI 路由的節流）、`apps/web/src/lib/api/`（請求的組成、`Idempotency-Key`、重試與輪詢）、`apps/backend/src/app.py` 與 `router.py`（Lambda 收到的事件如何分派、自我非同步呼叫）、`apps/backend-go/submit.go` 與 `worker.go`（提交與背景 worker 的非同步呼叫）。
- 至少畫出四段：一般擷取（`POST /api/photos` 的 `download` 到背景處理）、AI 擷取（`POST /api/photos/agent` 到背景 worker 與模型呼叫）、狀態輪詢（`status`），以及打包與下載（`package`、`package_status`，再以預先簽署的網址從照片 bucket 下載 ZIP）。CORS 預檢由 API Gateway 直接回應、不進 Lambda，也要畫出來。
- 不得出現 design「不放進圖的識別值」所列的值，也不畫出 API 網址。

### Artifact 發布

- 以 Artifact 工具發布一個 artifact，標題「Naver Blog 圖片下載器｜架構圖」：首頁是一個 HTML 頁面，以 LeoKit 的 token 呈現（背景、文字、框線、字型、品牌色與亮暗主題），列出 6 張圖的標題、一兩句說明與入口；6 張已套用 LeoKit 樣式層的 archify HTML 以檔案形式放在同一個 artifact 中。
- 首頁與發布用的暫存檔放在 scratchpad，不進 repo；repo 中也不記錄 artifact 的網址。
- 發布前依 Artifact 工具的規則先執行 quickstart、讀 artifact-design 指引；發布前確認 6 個檔案與首頁都不含識別值。artifact 預設私有，分享由使用者決定。
- 之後圖有變更時，以同一個 artifact 重新發布（republish），不另建新的 artifact。

### 舊圖與 .gitignore

以 `git rm` 刪除兩張舊圖；`.gitignore` 的白名單改成五個新資料夾中的最終 HTML，寫法比照舊的（先放行資料夾、再忽略資料夾內全部、最後放行 HTML），另放行 `.archify/leokit/`（只有樣式檔與套用腳本）；舊圖的白名單刪除。

`.gitattributes` 把 `.archify/**` 標為 `linguist-generated`，GitHub 的 PR 差異預設會收合這類檔案；`.archify/leokit/` 是手寫的樣式檔與腳本，需要審閱，所以加上 `.archify/leokit/** -linguist-generated` 排除（3.1 實作時加入）。

## Implementation Contract

- 完成後，`.archify/` 下有五個新資料夾，各自的 `<slug>.html` 由 `finalize` 成功產生；實作者回報的 finalize 結果中，validate、deliver、strict check 與 browser-check 都通過。
- 五個 HTML 都含 `<style id="leokit-theme">`，且套用後 `archify check --json` 回 `ok: true`；對同一個 HTML 再執行一次套用腳本，檔案內容不變。
- Claude in Chrome 中：`classic` 亮色與暗色呈現 LeoKit 的背景、面板、文字、框線與字型，元件分類色與 archify 相同；切換到 `signal-flow`、`blueprint`、`editorial` 時外觀與 archify 原本相同；文字沒有超出方框。
- `git status`（本變更的分支，排除 `openspec/`）只出現五個新 HTML、`.archify/leokit/` 的兩個檔案、兩個刪除的舊 HTML，以及 `.gitignore` 與 `.gitattributes` 的修改；候選檔、瀏覽器檢查報告與截圖都不出現。
- HTML 都不含 `data-archify-update-notice`（依「不顯示 archify 的更新提示」）。
- 對 HTML 執行 `perl -ne 'print "$ARGV:$.\n" if /(?<![0-9A-Za-z.])[0-9]{12}(?![0-9A-Za-z])(?!\.[0-9])|arn:aws|execute-api|amazonaws\.com|\/Users\/|\/private\/tmp/; close ARGV if eof' <html>...`，沒有輸出；12 位數字以前後不接英數字、前面不接小數點、後面不接「小數點加數字」判斷，因為 archify 輸出的 SVG 座標小數（例如 `272.29999999999995`）與內嵌字型授權註記的雜湊會被單純的 `[0-9]{12}` 誤判，而句尾接句點的 12 位數字（例如 `123456789012.`）仍要抓到；`/private/tmp` 是 scratchpad 的路徑。搜尋 `infra/params/` 中的 bucket 名稱、API ID 與函式名稱，都沒有結果；正式 Python 函式的名稱與 repo 名稱相同，搜尋它之前先移除 repo 的 GitHub 路徑 `leoho0722/naver-blog-image-downloader`（原始碼引用連結與 repo 標籤），其餘位置不得出現。
- 主對話以 Claude in Chrome 開啟五張圖（本機以簡易 HTTP 伺服器提供，或在擴充功能允許時以 `file://` 開啟），亮色與暗色主題都清楚可讀，元件、關係與 workflow 的先後順序和程式碼一致。
- 第 6 張 `naver-api-flow.html` 同樣通過 `finalize` 的四項檢查、加入 LeoKit 樣式層後 `archify check` 回 `ok: true`，但 `git check-ignore` 確認它被忽略，`git status` 中不出現。
- 發布一個 artifact：首頁列出 6 張圖，點選後能開啟各張圖，`classic` 亮暗兩組都是 LeoKit 外觀；首頁與 6 個檔案都不含識別值。
- 不改變任何能力的可觀察行為，也不觸發任何部署：`.archify/` 與 `.gitignore` 不在任何 CI 或 CD 的觸發路徑中（Infra CI、Backend CI 等依路徑觸發，以 PR 的實際 CI 結果為準）。

## Risks / Trade-offs

- [`finalize` 反覆失敗] → 依 archify delivery contract 的修正步驟與次數上限處理；仍失敗時停下並回報失敗的檢查，由主對話決定。
- [圖之後又和程式碼不同步] → 這次的圖附上原始碼依據；之後有架構變更時，以新的 change 重新產生。
- [五個 HTML 約 4 MB，以舊圖每張約 0.8 MB 估計，未實測] → 標記為 `linguist-generated`，不影響 PR 審查；實際大小在 2.x 完成後記錄。實測（4.5）合計約 5.1 MB，大部分是內嵌字型與腳本。
- [之後每次重新產生圖，git 歷史會再增加約 5 MB；`linguist-generated` 只影響 PR 顯示，不會縮小 clone] → 接受：圖只在架構變更時重新產生。若累積成問題，以新的 change 評估改用 Git LFS，或只把圖放在 artifact（2026-12-04 依 PR 審查補充）。
- [循序圖（`sequence`）的 `classic` 變數與架構圖不同，套用腳本缺少預期變數而失敗] → 2.6 時先對照循序圖的變數，必要時讓樣式檔與套用腳本依圖的類型處理，再以最終的樣式檔重新套用全部 6 張（4.1）。
- [archify 的 HTML 在 artifact 中受限而無法互動或顯示] → 發布後以 Claude in Chrome 開啟 artifact 檢查；無法正常顯示時停下回報，由使用者決定改用其他呈現方式。
- [archify 改版後變數名稱改變，樣式層失效] → 套用腳本先檢查預期的變數，缺少時失敗而不寫入；之後升級 archify 時重新對照變數清單。
- [LeoKit 改版後 token 值不同] → 樣式檔註明 LeoKit 版本；LeoKit 改版時以新的 change 更新樣式檔並重新套用。
- [圖內文字改用 LeoKit 字型後超出方框] → 依「外觀套用 LeoKit」的字型規則，圖內維持 archify 字型。
- [加入樣式層後 archify 的瀏覽器檢查（browser-check）沒有重跑] → finalize 的 browser-check 在加入樣式層之前執行；樣式層只改顏色與字型、不改結構，以 `archify check` 與 Claude in Chrome 的檢查補足。
- [archify 或本機瀏覽器檢查需要的工具不完整] → 依 archify 的錯誤訊息處理；無法在本機完成瀏覽器檢查時停下回報，不改用略過檢查的方式。

## Migration Plan

1. 從 `main` 開分支 `features/refresh-architecture-diagrams`。
2. 建立 LeoKit 樣式檔與套用腳本，並以舊圖副本驗證。
3. 平行產生 Web、Backend、Go Backend 與 GitHub Workflows 四張細節圖，逐張套用 LeoKit 樣式層，主對話逐張審閱；再產生總覽。
4. 另產生第 6 張「API 完整呼叫流程」（只在本機與 artifact）。
5. 刪除舊圖、更新 `.gitignore`，確認 `git status` 與識別值檢查。
6. 發布 artifact。
7. 開 PR，CI 與審查通過後依使用者指示合併。

回滾：還原 PR 即可，舊圖在 git 歷史中。

## Open Questions

無。
