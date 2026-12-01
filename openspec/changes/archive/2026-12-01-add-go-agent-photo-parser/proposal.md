## Why

現有照片網址擷取依賴 Playwright 和 Naver Blog 的頁面結構。先在測試環境並行驗證 AI 解析，可以用同一批文章比較找圖品質、耗時與成本，並沿用已上線的下載與打包流程。

2026-11-30 的部署驗收與三份程式審查找出 18 項問題。其中有幾項會讓 AI 任務在正常使用中失敗或卡住：任務期限過長、派送結果不明的任務無法恢復、單張圖片失敗就整篇失敗、模型回應格式稍有偏差就丟棄已驗證結果。另外，每篇模型成本拿不到，金鑰以明文出現在函式設定。這些要在封存前修正，比較結果才可信。

## What Changes

- 新增獨立的 Go 解析後端，使用 Anthropic 官方 Go SDK。測試環境由 API Gateway 將 AI 解析的提交請求導向 Go，背景處理後將照片清單寫入 Python 可讀的 S3 任務格式。
- 網址輸入框區塊（網址輸入框、「貼上」與「擷取圖片」按鈕）在正式與測試部署都改用 LeoKit Web 的 `TextField` 與 `Button`。測試 Web 另在網址輸入框下方提供預設關閉的「使用 AI 解析」開關（LeoKit `Toggle`）。關閉時由 Python 解析，開啟時新任務由 Go 解析。
- 第一版用 AWS CloudFormation 管理獨立測試 HTTP API，包括測試 stage、兩條解析路徑所需的 Lambda 整合、CORS 和呼叫權限。
- 使用同一個任務 ID 查詢和打包。Python 從已完成的清單下載使用者選取的照片，並以 S3 簽名連結交付 ZIP。
- 用獨立的 CloudFormation 基礎設施模板建立測試 Lambda、背景執行角色及共用 S3。以同一筆任務追蹤解析到 ZIP 的實際資源，確認正式 Web 使用正式 API。
- 讓同一次提交的 HTTP 重試與背景重送共用任務，透過 S3 條件寫入處理相同請求與逾期競爭。相簿需分別呈現成功但無圖與解析失敗。
- 以人工核對的公開文章驗收選定的取頁方式。以全新 devcontainer 安裝 LeoKit，驗證其表單互動與 CSS 僅套用至網址輸入框區塊及開關。
- 將 Web CI 與 GitHub Pages 建置從 Node.js 22 升到 26。新增 repo 根目錄的 devcontainer，讓 Web、Go 和 Python 的開發及本機驗證在同一容器環境執行。
- 依 2026-11-30 審查結果修正：
  - **任務與派送**：任務期限縮短為解析窗口加緩衝；解析器未設定時拒絕提交；派送結果不明的任務可由同鍵重送重新派送；暫時性派送錯誤不再被當成永久拒絕；確定失敗改用 Web 不會自動重試的狀態碼並保留原訊息。
  - **解析**：單張照片無法驗證時改為略過並計入失敗，不再讓整篇失敗；`mainFrame` 不符時改讀手機版；支援 WebP 圖片。
  - **紀錄**：Go 依任務記錄模型呼叫結果、錯誤類型與 token 用量，不記錄金鑰或文章內容。
  - **金鑰**：Go 在執行時從 Secrets Manager 讀取 Anthropic 金鑰，函式設定只保留 secret ARN。
  - **介面**：Go 接受常見的 Naver 分享網址格式；Web 顯示錯誤回應中的訊息，不顯示原始 JSON。
  - **打包**：Python 狀態查詢與打包遇到寫入競爭或 AI 任務資料格式錯誤時回結構化錯誤；打包已失敗的 AI 任務時說明真正原因；AI 任務 ZIP 檔名保留韓文等 Unicode 字母。
  - **第二輪（2026-12-01）**：解析期限參考任務期限；金鑰讀取暫時失敗可重試且不讓任務直接失敗；錯誤訊息改白話；Web 對沒有任務狀態的 500 顯示錯誤、網路錯誤時以同一把鍵重試；`total_images` 與 Python 定義一致；紀錄含實際請求次數；LeoKit 樣式範圍外掛不重複處理巢狀規則；備用檔名依相簿位置編號；補正測試註記與 CI 觸發條件。模型角色重新設計為：Go 收集文章中所有核准主機的圖片候選，每篇呼叫模型一次挑出正文照片並排序，Go 只驗證並發布被選中的照片；模型失敗時改用 SmartEditor 圖片規則。
  - **LeoKit 範圍（2026-12-01 使用者澄清）**：網址輸入框區塊不論是否開啟 AI 功能都改用 LeoKit，取代先前「正式 build 不載入 LeoKit」與 LeoKit 載入空窗的處理；「使用 AI 解析」開關仍只在測試部署出現。
  - **錯誤訊息多語系（2026-12-01 使用者要求）**：網路錯誤、逾時與沒有後端訊息的伺服器錯誤改以目前語系的訊息顯示，不再顯示瀏覽器原文或寫死的中文字串；首頁輸入與相簿的打包下載都適用。
  - **第三輪（2026-12-01）**：修正 Backend CI 觸發條件造成的 CD 失敗；狀態查詢遇到短暫斷線會重試；400 訊息區分網址錯誤與請求格式錯誤；secret 權限或不存在時直接失敗不重試；LeoKit 樣式範圍外掛支援本機連結安裝並在失效時讓建置失敗；文章只解析一次；補齊 API client 規格、候選欄位與測試註記。
  - **維護**：忽略 pnpm 套件快取、補上 Go 與 Python 的 CI 檢查及跨檔一致性測試，更新文件與正體中文錯誤訊息；Go 程式不在一行宣告多個名稱，每個名稱各自註解。

## Non-Goals

- LeoKit 開關與聚焦框使用藍色、頁面主色為橘色的差異，本次維持現狀。
- 正式環境 Python 自呼叫改用限定 ARN 的 IAM 調整不在本次範圍。正式 API 目前以未限定函式 ARN 整合，此風險不會觸發。
- 正式 Pages 的網址輸入框區塊會載入 LeoKit，部署時沿用既有的 GitHub Packages 讀取權，不拆分套件相依。首頁其他區塊與相簿不改用 LeoKit。

## Capabilities

### New Capabilities

- `backend-ai-photo-parser` 說明測試環境的獨立解析路徑、非同步狀態、照片網址與跨後端任務交接。

### Modified Capabilities

- `web-blog-input` 的網址輸入框區塊在所有部署採用 LeoKit，並新增測試環境的解析切換行為與 LeoKit 開關，沿用目前的網址輸入與進度契約。
- `backend-image-packaging` 讓 Python 的打包介面接受 Go 已寫入完成狀態的任務，依照呈現在相簿的索引交付 ZIP。
- `web-photo-gallery` 顯示已完成的空相簿，並區分解析失敗與直接開啟相簿時缺少任務資料的情形。
- `web-download-flow` 的打包下載視窗以目前語系顯示網路錯誤、逾時、伺服器錯誤與打包失敗的訊息。
- `web-app-foundation` 的 API client 對帶 `Idempotency-Key` 或唯讀的請求重試網路錯誤與逾時，HTTP 500 只有帶任務狀態時才回傳，丟出的錯誤記錄失敗類型與後端訊息。

## Impact

- Go 解析後端建議放在 apps/backend-go/，涉及 Anthropic 官方 Go SDK、AWS Secrets Manager SDK、測試 API Gateway、Go Lambda 及共用的測試 S3 任務儲存。
- apps/backend/src/routes/photos.py 與 apps/backend/src/job_store/ 涉及 Go 任務的狀態查詢、打包交接與下載驗證。
- apps/web/src/components/blog-input/、apps/web/src/lib/api/、apps/web/src/lib/stores/use-blog-input-store.ts、apps/web/src/lib/i18n/messages/ 和 apps/web/package.json 涉及開關、網址輸入、派送和套件整合。apps/web/src/pages/ 涉及空相簿與解析錯誤的呈現。
- .github/workflows/web-ci.yml 與 .github/workflows/deploy-pages.yml 使用 Node.js 26，並設定 LeoKit 的 GitHub Packages 安裝權限。.github/workflows/backend-ci.yml 加跑 Python 單元測試，新增的 .github/workflows/backend-go-ci.yml 執行 Go 測試、`go vet` 與 `gofmt` 檢查。
- .devcontainer/ 提供容器設定與開發工具版本，並把 pnpm 套件快取放在工作區外。根目錄 .gitignore 排除 `.pnpm-store/`。README.md 說明如何開啟容器與執行檢查。
- infra/test-api-gateway.yaml 定義獨立測試 API Gateway、前端預檢與 Lambda 呼叫權限，並輸出測試 Web 的 API 位址與 stage。
- infra/test-photo-resources.yaml 以已建置的測試映像建立 Go 與 Python Lambda、IAM 角色及共用 S3，輸出測試函式 ARN 供 Gateway stack 使用。Go 函式改以環境變數接收 secret ARN，角色只能讀取該 secret。
