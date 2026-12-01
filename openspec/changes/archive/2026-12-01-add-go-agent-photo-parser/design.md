## Context

Web 在 `apps/web/src/lib/api/photos.ts` 透過 `POST /api/photos` 提交解析、查詢狀態及打包。Python 用 `JobStore` 將任務寫入 S3，`handle_package_worker` 依 `result.image_urls` 的索引選擇照片。現行 Playwright 會讀取 `mainFrame`、`data-lazy-src` 或 `src`，並用 `type=w3840` 取得高畫質版本。這些行為提供測試對照。人工核對的文章照片與可下載的高畫質版本是品質基準。

2026-11-30 完成測試環境部署與端到端驗收（tasks 4.2、4.3）後，`/spectra-verify`、`/spectra-review` 與 `/code-review` 共找出 18 項問題。本設計的「審查修正」各節說明修正方式，原本的決策保留其餘內容。2026-12-01 使用者澄清 LeoKit 的範圍：網址輸入框區塊在正式與測試部署都改用 LeoKit，取代先前只在測試部署動態載入的做法。

## Goals / Non-Goals

**Goals**

- 在測試環境並行比較 Python 和 Go 解析，重用 Web 的輪詢、相簿選取與 Python ZIP 交付。
- 採用 Anthropic 官方 Go SDK，先實測託管 Agent 的 Web Fetch 對 Naver Blog 的適用性。
- 在 Web 的網址輸入框區塊（網址輸入框、「貼上」與「擷取圖片」按鈕）導入 LeoKit，正式與測試部署一致；「使用 AI 解析」開關只在測試部署出現。沿用既有的表單操作、主題和語系行為。
- 讓 Web CI、GitHub Pages 建置與 devcontainer 統一使用 Node.js 26，並在 devcontainer 內開發、啟動本機服務與執行實作驗證。
- 用 CloudFormation 從版控重建測試 HTTP API、Go 與 Python Lambda、IAM 角色及共用 S3，讓 Web 測試者經同一個 Gateway 比較兩個解析後端。
- 修正審查找出的 18 項問題，讓 AI 任務在暫時性錯誤、單張圖片失敗與模型輸出格式偏差時仍能正確收斂，並能從紀錄取得每篇的模型用量。

**Non-Goals**

- 正式環境啟用 AI 解析、逐步轉移正式流量、匯入既有正式 API Gateway、全站 LeoKit 遷移。
- 新增一般網站、需要登入的文章、Go ZIP 服務、第二套對外下載 API。
- 建立正式環境資源或變更既有正式模板、政策與發布流程。
- 調整 LeoKit 元件的藍色強調色以配合頁面的橘色主色。
- 把 LeoKit 從正式 Pages 的安裝相依中移除。

## Decisions

### 測試環境按 URL 路徑分流

獨立的測試 HTTP API 將 `POST /api/photos/agent` 導向 Go Lambda，並將 `POST /api/photos` 導向 Python Lambda，處理傳統解析、任務查詢與打包。測試 Web 啟用開關並指向這個部署，提交時依開關選路徑。Go 入口沿用 Python 路由對具名 stage 的處理，僅移除與 `requestContext.stage` 相符的路徑前綴。選擇路徑可直接用 Gateway 的 method/path 路由，也方便以同一篇文章重跑。依 body 的 `action` 切換會多一層後端轉發。 [AWS HTTP API 路由](https://docs.aws.amazon.com/apigateway/latest/developerguide/http-api-develop-routes.html)

### 用 CloudFormation 管理獨立測試 API Gateway

用 `infra/test-api-gateway.yaml` 建立獨立測試 stack，管理 HTTP API、測試 stage、Lambda proxy 整合、兩條 POST 路由、CORS 與 Gateway 呼叫 Lambda 的權限。測試函式 ARN 和允許的測試 Web 來源以參數傳入。獨立 API ID 隔離自動部署。模板輸出基底 URL 和 stage 名稱，供測試 Web 的 `VITE_API_BASE_URL` 與 `VITE_API_STAGE` 使用。 [CloudFormation API Gateway V2 資源](https://docs.aws.amazon.com/AWSCloudFormation/latest/TemplateReference/AWS_ApiGatewayV2.html) · [API Gateway stage 與部署](https://docs.aws.amazon.com/apigateway/latest/developerguide/http-api-stages.html)

使用測試專用 Go 與 Python 函式、各自的 IAM 角色與測試政策，以及兩者共用的測試 S3 bucket。部署前核對 ARN、角色、政策與 bucket 屬於測試環境，要求兩個函式都明確設定測試 `S3_BUCKET_NAME`。測試部署不得重用正式政策或回落到預設 bucket。Python 的解析與打包 worker 自呼叫使用 `context.invoked_function_arn`，保留呼叫原本的函式或限定 alias。測試 Web 在 devcontainer 以測試 API 設定建置後用 Vite preview 提供，preview 的來源傳入 stack 的 CORS 參數。正式 Pages 使用正式組態。驗收時追蹤入口、背景 worker 和 ZIP 所在的實際 AWS 資源。

### 用 CloudFormation 建立獨立測試基礎設施

以 `infra/test-photo-resources.yaml` 管理兩個測試 Lambda、各自的執行角色與共用 S3。基礎 stack 先建立，Gateway stack 再以它輸出的兩個函式 ARN 為輸入。基礎設施使用每個 stack 各自的名稱，並明確設定兩個 Lambda 的 `S3_BUCKET_NAME`。S3 封鎖公開存取，ZIP 以簽名連結提供。將測試 Web 來源傳入 S3 與 Gateway，允許測試預覽讀取選取照片的 ZIP。

預先把兩個容器映像放到測試 ECR，並以各自的 ECR 映像 digest 傳入；影像建置與上傳是部署前步驟。以 Secrets Manager 的測試專用 secret 參照提供 Anthropic 憑證，並讓兩個函式接收同一份圖片主機清單。模板與部署參數只記錄 secret 參照，金鑰的讀取方式見「執行時讀取 Anthropic 金鑰」。模板參數同時指定模型識別碼與測試 Web 來源。部署前確認 AWS 身分、映像與 secret 都屬於測試用途。

Go 角色可條件讀寫測試 bucket 的 `jobs/`，Python 角色另可讀寫 `packages/`。兩者只可自呼叫自己的函式與限定 alias，並可寫入各自的 CloudWatch Logs。S3 的權限與日誌來源限於這個 stack 的資源。建立完成後核對函式、角色、政策與 bucket 實際 ID，再部署 Gateway。

### 官方 Go SDK 先驗證 Web Fetch

先用 `anthropics/anthropic-sdk-go` 呼叫 Claude Managed Agents（Beta）驗證 Web Fetch。若 Web Fetch 的證據不足，再用同一官方 SDK 的 Messages API 與 Go 受限取頁工具驗證相同案例。選定的方式須保存一組以上由 Go 獨立核對的頁面證據、人工預期清單及實際結果，包含正文 iframe、延遲載入、文章順序、重複、無圖與讀取失敗的案例。若都無法驗證，暫緩解析 worker，提交契約和測試 Gateway 模板可先完成。1.3 的實測選定 Messages API 搭配 Go 受限取頁。

若採用 Managed Agents，驗收須在 Go 的本機取頁期限到達時送出 `user.interrupt`，用獨立且有期限的取消請求確認遠端執行回到閒置。將取消未確認與正常取消分別記錄。使用單次工作階段，不啟動需要額外停止的動態工作流程。測試中的解析失敗由 Web 顯示。測試者可關閉開關，以新的提交手動執行 Python 解析。 [官方 Go SDK](https://github.com/anthropics/anthropic-sdk-go/) · [Managed Agents 工具](https://platform.claude.com/docs/en/managed-agents/tools) · [Managed Agents 中斷](https://platform.claude.com/docs/en/managed-agents/events-and-streaming) · [Tool Runner](https://platform.claude.com/docs/en/agents-and-tools/tool-use/tool-runner)

### 共用 S3 任務並沿用 Python 打包

Go 負責建立與更新 AI 解析任務。Python 透過同一個測試 S3 儲存讀取任務，再處理使用者選取的索引。以相容格式交接可避免 Web 追蹤不同工作階段及後端另做 ZIP。沿用 `web-app-with-backend-packaging` 的以下決策。

- 「後端打包服務架構：擴充現有 /api/photos endpoint」重用現有路由、非同步 worker 和 S3 任務。
- 「後端圖片下載：httpx AsyncClient」使用併發下載縮短打包時間。
- 「圖片下載方式：後端 ZIP + S3 pre-signed URL」讓瀏覽器直接經由 S3 下載，處理 CORS 與 Lambda 回應大小限制。
- 「ZIP 檔案 S3 路徑與生命週期」維持共用的 `packages/` 前綴及已設定的生命週期，限制暫存 ZIP 累積。
- 「打包快取：同 job_id + indices 複用已完成的 ZIP」讓重複下載取得新的簽名連結並節省資源。

### 固定 S3 任務契約

先以一份 Go 和 Python 都會讀取的測試 fixture 固定共用格式。AI 任務使用 `parser: "ai"` 標記，以 `expires_at` 記錄 UTC Unix 秒的處理期限。缺少 AI 標記的舊任務照既有格式處理。AI 任務以可空的 `dispatch_confirmed_at` 和 `worker_claimed_at` 記錄派送確認與工作認領的 UTC Unix 秒時間。派送確認、工作認領和終態更新都使用讀取時的 S3 ETag 執行條件寫入。Go 於發布結果前重新驗證期限，Python 的狀態查詢及打包入口在讀到已逾期的 `processing` 任務時寫入 `failed`。寫入競爭後須重讀並保留已持久化的終態，當結果仍處理中才重新評估可用的狀態轉移。打包快取查詢、排程及 worker 下載前都以已持久化的 `completed` 為準。 [S3 條件寫入](https://docs.aws.amazon.com/AmazonS3/latest/userguide/conditional-writes.html)

### 提交去重與派送恢復

**Supersedes**: add-go-agent-photo-parser / 固定 S3 任務契約與提交去重

原決策的任務契約部分移到「固定 S3 任務契約」，內容不變。本節取代原本「派送尚待確認時重送回 `503`」「派送回應不確定時保留任務等待認領或期限」兩項做法。

Web 每次主動送出 AI 解析時產生新的 UUID，並以 `Idempotency-Key` 帶入該次提交的每一次 HTTP 重試。Go 以該 UUID 作為 `job_id`，用 `If-None-Match: *` 建立任務。重送同網址查回同一任務，重複鍵搭配不同正規化網址回傳 `409`。Go 在收到背景派送確認或觀察到 worker 已認領後回 `202`。

派送結果分三類：

- **已確認**：條件寫入 `dispatch_confirmed_at`，回 `202`。
- **結果不明**：網路逾時、沒有回應，以及 Lambda 的限流（`TooManyRequestsException`、HTTP 429）、函式更新中（`ResourceConflictException`、HTTP 409）和服務端錯誤，都歸在這一類。任務維持 `processing`，回可重試的 `503`。
- **確定拒絕**：只有不會因重試而改變的錯誤才算，例如權限不足、函式不存在、請求內容無效（HTTP 400、403、404、413）。任務條件寫入 `failed`，回 HTTP `500`，回應內容帶 `error` 訊息。Web 不會自動重試 `500`，會直接顯示這段訊息。

重送遇到 `processing`、未逾期、沒有 `dispatch_confirmed_at` 也沒有 `worker_claimed_at` 的任務時，Go 重新派送同一個任務，並依上述三類回應。重複派送是安全的，worker 以 ETag 條件認領，每個任務最多開啟一次付費解析。重送遇到已確認或已認領的任務時回原 ID；遇到已失敗的任務時回 `500` 與已持久化的錯誤。已認領的 worker 中斷時由期限收斂，使用者可主動再送出新任務。

### 任務期限與解析器設定檢查（審查修正）

AI 任務的 `expires_at` 從 1 小時縮短為提交後 8 分鐘。這是設計值：6 分鐘解析窗口，加 2 分鐘緩衝給非同步事件排隊。它小於 Web 的 10 分鐘輪詢上限，所以 worker 中斷時，Python 狀態查詢能在使用者等待期間收斂為 `failed`。

Lambda 初始化時若解析器設定無效，例如缺少金鑰、模型名稱不合規則或圖片主機清單錯誤，提交入口回 `503`「解析服務尚未完成設定」，不建立任務也不派送。worker 收到事件但解析器不可用時，以條件寫入把該任務收斂為 `failed`，並記錄設定錯誤類型，不再只回錯誤讓事件被丟棄。

`infra/test-photo-resources.yaml` 的 `TestAnthropicModel` 參數規則與 Go 的模型名稱規則一致：開頭為英數字，其後最多 127 個英數字、`.`、`_`、`-`。不一致的值在部署時就被拒絕。

### 單張照片失敗不影響整篇（審查修正）

文章能讀取時，個別照片的問題只影響那一張：缺少 `src`、非 HTTPS、主機不在核准清單、重新導向到未核准目的地、HTTP 錯誤，或尺寸無法驗證。這張照片不進入 `image_urls`，計入 `failure_downloads`，並在 `result.errors` 加一條說明第幾張被略過的正體中文訊息。對未核准的目的地仍不發出請求。至少一張照片通過驗證時任務以 `completed` 發布；正文有照片但全部無法驗證時以 `failed` 發布。解析期限到期仍讓整個任務失敗。

文章層級的檢查維持原樣：最終網址不屬於同一篇文章時（例如不存在的文章被導到其他頁面），任務直接失敗。桌面版的 `mainFrame` 缺失、重複或指向不同文章時，改讀手機版頁面，手機版仍須通過同一篇文章的檢查。

圖片尺寸驗證新增 WebP 解碼（`golang.org/x/image/webp`）。圖片請求的 `Accept` 只列 Go 能解碼的 JPEG、PNG、GIF、WebP。AVIF 沒有純 Go 解碼器，不列入。

### 模型負責挑選正文照片（2026-12-01 重新設計）

**Supersedes**: add-go-agent-photo-parser / 模型核對步驟的工具呼叫與重試（審查修正）

原本的模型只被要求呼叫一個沒有參數的工具，再照抄 Go 已驗證的照片編號；答案必須和 Go 完全相同，否則任務失敗。模型因此對結果沒有貢獻，只增加費用（5.12 實測每篇約 US$0.027）、延遲與失敗機會，而且第一次模型呼叫在讀文章之前，文章讀不到也照樣付費。舊流程中的 Python 與 Go 都只靠 `img.se-image-resource` 找正文照片，「AI 與 Python 的比較」實際上是兩套相同規則的比較。2026-12-01 經 `/spectra-discuss` 討論，使用者決定每篇都由模型判斷哪些圖片是正文照片。

流程：

1. **Go 讀文章**：讀不到就直接失敗，不呼叫模型。
2. **Go 收集候選**：收集文章正文區（SmartEditor 的 `se-main-container`）裡所有來自核准主機的圖片，不限 `se-image-resource`；找不到正文區時改收整頁核准主機的圖片，涵蓋舊版編輯器。每個候選帶編號與文字特徵：是否位於正文區、所屬模組類型、class、alt 或說明文字、前後文字片段、標示尺寸，以及圖片主機與檔名（不含網址其他部分；檔名常帶有判斷線索，完整網址只會浪費 token）。未核准主機的圖片不會成為候選，也不會交給模型。沒有任何候選時直接以空陣列完成，不呼叫模型。
3. **模型挑選**：每篇呼叫模型一次，以 structured outputs（`output_config.format` 的 JSON schema）要求回傳 `{"photo_ids": [...]}`，即正文照片的候選編號、依文章順序。不使用工具呼叫，也不送圖片。回應中有不認得或重複的編號時，視為回應無法使用。模型回傳空陣列時，以 SmartEditor 圖片規則交叉核對：規則也選不到任何候選就以空陣列完成（雙方都認為沒有正文照片），規則選得到就視為回應無法使用。候選超過 200 個時不呼叫模型，直接改用規則。
4. **Go 驗證選中的候選**：選中的編號依文章順序排列後，只對這些候選驗證網址與尺寸並升級為 `w3840`，沿用「單張照片失敗不影響整篇」的略過規則；沒被選中的候選不發出任何請求。`total_images` 是選中的張數（升級後指向同一個網址的選中照片只算一張），略過的位置以選中照片中的順序表示。沒有來源、不是 HTTPS 或主機未核准的圖片不會成為候選，因此也不計入失敗張數（取代「單張照片失敗不影響整篇」中這三種情況的計數）。發布的網址永遠是 Go 驗證過的。
5. **退路**：模型呼叫失敗（含重試用盡）或回應無法使用時，改用 SmartEditor 圖片規則，也就是選取正文區內 class 為 `se-image-resource` 的候選，並在紀錄標記 `selection_source=heuristic_fallback`。規則找不到任何候選、但候選存在時（例如舊版編輯器文章），任務以失敗發布。
6. **模型呼叫的重試**：沿用 SDK 內建重試，最多重試 2 次（設計值），涵蓋 HTTP 408、409、429、5xx 與 529，總時間受解析期限限制。

取捨：每篇都付一次模型費用。7.5 實測 23 張的文章一次呼叫輸入 6,828、輸出 58 token，以 `claude-sonnet-5-5` 單價（輸入每百萬 token US$2、輸出 US$10）換算約 US$0.0142，高於原本 US$0.005～0.01 的估計，約為舊流程（5.12 實測 US$0.0271）的一半；沒有候選或讀不到的文章不呼叫模型，費用為 0；換來版型改變或舊版編輯器的文章也能找到照片，並讓「AI 判斷與 Python 規則」的比較有實際意義。模型漏挑或多挑的情況正是要量測的品質，紀錄中會留下和規則結果的差異。實作前須先確認 Go SDK v2.15.0 與 `claude-sonnet-5-5` 支援 structured outputs（7.1）。

### 模型用量紀錄（審查修正）

worker 以 `log/slog` 輸出 JSON 結構化紀錄到 CloudWatch Logs，每筆都帶 `job_id`：

- **每次模型呼叫**：第幾次呼叫、實際送出的 HTTP 請求次數（含 SDK 重試）、結果分類（成功、API 錯誤、連線錯誤、回應無法使用）、HTTP 狀態碼與 API 錯誤類型、`input_tokens`、`output_tokens`、快取讀寫 token。重新設計後每篇只呼叫一次。
- **任務結束時**：終態、照片數、失敗照片數、模型呼叫的 token 合計、解析耗時，以及挑選結果的來源（`model` 或 `heuristic_fallback`）、模型選中的張數、SmartEditor 圖片規則選中的張數、雙方各自多選的張數。

紀錄不包含金鑰、文章 HTML、照片網址或模型輸出文字。每篇成本由 token 合計乘上模型單價得出，可用 CloudWatch Logs Insights 依 `job_id` 查詢；挑選差異讓「模型與規則」的品質差異可以量化。

### 執行時讀取 Anthropic 金鑰（審查修正）

Go 函式的環境變數改為 `ANTHROPIC_SECRET_ARN`，不再放金鑰本身。Lambda 初始化時以 AWS SDK 呼叫一次 Secrets Manager `GetSecretValue`，讀取 JSON 欄位 `ANTHROPIC_API_KEY`，存在記憶體中供這個執行環境使用。Go 角色只授予對該 secret ARN 的 `secretsmanager:GetSecretValue`。只有在沒有設定 `ANTHROPIC_SECRET_ARN` 時，才讀取 `ANTHROPIC_API_KEY` 環境變數，供本機替身測試使用；模板不設定這個變數。

輪替金鑰時，用 `put-secret-value` 更新同一個 secret 即可。之後新建立的執行環境會讀到新值，不必換 ARN 或重新部署 stack。讀取失敗時，依「任務期限與解析器設定檢查」處理。

### 網址格式與錯誤訊息（審查修正）

Go 的 `NormalizeBlogURL` 除了 `/{blogId}/{logNo}` 與 `/PostView.naver?blogId=…&logNo=…`，也接受以下兩種格式，並正規化為 `https://blog.naver.com/{blogId}/{logNo}`。主機可以是 `blog.naver.com` 或 `m.blog.naver.com`：

- `/PostView.nhn?blogId=…&logNo=…`
- `/{blogId}?logNo=…`（可附帶 `Redirect=Log` 等其他查詢參數）

缺少 blogId 或 logNo、參數重複、指向部落格首頁或非單篇文章的網址仍回 `400`。

Web 的 `apiPost` 遇到非成功回應時，若回應是 JSON 且有字串欄位 `error`，就用這段文字作為錯誤訊息，不再把原始回應文字當訊息。HTTP `500` 回應若帶任務 `status` 欄位，仍照舊當作任務狀態處理（Python 對失敗任務回 `500`）；沒有 `status` 而有 `error` 時視為錯誤。

### 網址輸入框區塊全面採用 LeoKit（2026-12-01 使用者澄清）

**Supersedes**: add-go-agent-photo-parser / 正式 build 不載入 LeoKit（審查修正）

使用者澄清 5.8 的需求：網址輸入框區塊不論是否開啟 AI 功能都改用 LeoKit，不是只有測試部署才用。

- **元件**：網址輸入框用 LeoKit `TextField`，「貼上」用非 primary 樣式的 LeoKit `Button`，「擷取圖片」用 `type: "submit"`、primary 樣式的 LeoKit `Button`。「使用 AI 解析」開關（LeoKit `Toggle`）只在建置旗標 `VITE_ENABLE_AI_PHOTO_PARSER` 為 `true` 時出現，送出時是否走 AI 路徑也以同一個旗標判斷。
- **載入方式**：`BlogInputForm` 直接 import LeoKit 控制項，和其他程式一起打包；移除 `React.lazy` 動態載入、原生輸入框暫代、模組載入即開始下載與焦點轉移。沒有載入空窗，5.8 與 6.6 為空窗所做的處理也就不再需要。
- **保留的行為**：欄位屬性（`name`、`required`、`autocapitalize` 等）、隱藏 `<label>`、`aria-invalid` 與 `aria-describedby`、字級至少 16px、拖放與貼上、亮暗主題與語系切換。按鈕沿用既有翻譯鍵 `blogInputPaste`、`blogInputFetchButton`、`blogInputFetching`；請求進行中兩個按鈕都停用，「擷取圖片」顯示載入中文字。「貼上」按鈕不加重複可見文字的 `aria-label`。排列與現在相同：輸入框、「貼上」與「擷取圖片」同一列，開關在輸入框下方。
- **樣式範圍**：LeoKit 的 CSS 經 PostCSS 外掛限定在 `.leokit-blog-controls` 之內，並保留 6.6「只改寫最外層規則」的修正；頁首、首頁說明與相簿等表單外的字型和配色維持既有樣式。按鈕採 LeoKit 的藍色強調色，與頁面橘色主色的差異依 Non-Goals 維持現狀。
- **大小**：旗標開啟時，LeoKit 控制項的獨立 chunk 實測為 JS 5,354 bytes（gzip 後 2,268）與 CSS 40,916 bytes（gzip 後 6,189），只含 `TextField` 與 `Toggle`（2026-12-01 以 `pnpm build` 產物量測）。改為直接打包並加入 `Button` 後，正式 bundle 估計增加約 9 KB（gzip 後），以 8.1 前後的正式建置產物大小確認。這個量級不影響本決策。
- **範圍內**：`BlogInputForm`、`LeoKitBlogControls`、`leokit-blog-controls.css`、對應測試，以及 Chrome 驗收。**範圍外**：首頁其他區塊與相簿改用 LeoKit（全站遷移）、LeoKit 配色、拆分 LeoKit 的安裝相依。

### 錯誤訊息套用多語系（2026-12-01 使用者要求）

8.2 驗收時發現網路錯誤會直接顯示瀏覽器原文（例如 `Failed to fetch`）。原因在 Web 端：`apiPost` 遇到網路錯誤時丟出瀏覽器的錯誤，逾時與沒有後端訊息的伺服器錯誤則放入寫死的中文字串（「請求逾時」「伺服器錯誤（500）」）；store 一律把錯誤的 `message` 原樣顯示，已有的 `errorNetworkError`、`errorTimeout` 等多語系訊息因此用不到。使用者要求網路錯誤套用多語系；逾時與伺服器錯誤是同一個原因，一併修正。相簿頁的打包下載視窗（`use-download-store.ts` 與 `DownloadProgress.tsx`）也直接顯示錯誤原文，另有寫死的「打包失敗」「打包逾時」；使用者決定一起套用多語系。

- `ApiError` 另外保存後端回應中的 `error` 字串，並標示失敗類型（網路錯誤、逾時、伺服器暫時無法使用、伺服器錯誤、其他）。錯誤本身的 `message` 只供除錯，不再直接顯示。
- store 有後端 `error` 字串時照舊原樣顯示（後端訊息由後端決定語言，見「網址格式與錯誤訊息」）；沒有時依失敗類型設定錯誤類型、不帶訊息，畫面以目前語系顯示對應的翻譯。
- 失敗類型對應：網路錯誤 → `networkError`；逾時 → `timeout`；HTTP 502、503、504 重試後仍失敗 → `serverUnavailable`；HTTP 500 → `serverError`；其他（例如非 JSON 的 404）→ `unknown`（`errorGeneric`）。
- 打包流程沿用相同的失敗類型對應；狀態為失敗但沒有後端字串時顯示 `packagingFailed`，輪詢次數用完顯示新增的 `packagingTimeout`（四個語系），其他失敗顯示 `packagingFailed`。`ApiError.message` 不再顯示在任何畫面上，只供除錯。
- **範圍內**：`apps/web/src/lib/api/client.ts`、`apps/web/src/lib/stores/use-blog-input-store.ts`、`apps/web/src/lib/stores/use-download-store.ts`、`apps/web/src/components/download/DownloadProgress.tsx`、四個語系檔與對應測試。**範圍外**：後端錯誤字串的翻譯。

### AI ZIP 檔名保留 Unicode（審查修正）

Python 為 AI 任務產生 ZIP 檔名時，原本的安全檢查不變：解碼失敗、空白、`.`、`..`、路徑分隔符或控制字元一律改用 `photo_N.jpg`。替換規則改為保留 Unicode 字母、數字與 `_`、`.`、`-`，其他字元換成 `_`。長度上限 255 以 UTF-8 位元組計算，截短時不切開多位元組字元。同名照片的編號後綴規則不變。

### 打包與狀態查詢的錯誤回應（審查修正）

Python 狀態查詢遇到逾期收斂時的寫入競爭（`RuntimeError`），回 `503` 與「任務狀態更新發生競爭，請稍後重試」，讓 Web 自動重試。遇到任務資料格式錯誤（例如 `expires_at` 無法解析，`ValueError`），回 `500` 與帶 `error` 的訊息。兩者都不讓例外離開 Lambda。打包入口與打包 worker 遇到相同的資料格式錯誤時也比照處理：入口回 `500` 與帶 `error` 的訊息（不含打包狀態），worker 把打包標記為失敗並寫入正體中文錯誤（2026-12-01 依使用者要求補上）。打包已失敗的 AI 任務回 `409`「AI 解析已失敗，無法打包，請重新提交文章」；處理中的任務回 `409`「AI 解析尚未完成，請稍後再試」。打包 worker 寫入的失敗訊息依相同規則區分。

### 開發環境衛生與 CI（審查修正）

- **pnpm 快取位置**：devcontainer 以 `containerEnv` 設定 `npm_config_store_dir`，把 pnpm 套件快取放在容器使用者的家目錄。根目錄 `.gitignore` 加入 `.pnpm-store/`，避免含受限 LeoKit 套件內容的快取被提交。
- **Go CI**：新增 `.github/workflows/backend-go-ci.yml`，在 `apps/backend-go/**` 變更時執行 `gofmt -l`（輸出非空即失敗）、`go vet ./...` 與 `go test -race ./...`。
- **Python CI**：`backend-ci.yml` 新增 job，安裝 `requirements.txt` 後執行 `tests/` 下的單元測試。
- **跨檔一致性測試**：Go 測試從 CloudFormation 模板讀出必須與程式一致的字面值並比對，包括 AI 路由的 RouteKey、Lambda 權限 SourceArn 中的 stage 與 StageName、兩個函式的 `S3_BUCKET_NAME` 參照，以及模型名稱規則。
- **無法在單元測試觀察的情境**：三個需要真實部署才能觀察的規格情境，以 `spectra-exclude` 記錄理由，由 4.2 的部署紀錄與 5.12 的重新驗收作為證據。

版本已在 1.2 提升（Backend 1.6.0、Web 1.7.0），本輪修正屬於同一個尚未發布的變更，不再提升版本。

### 第二輪審查修正（2026-12-01）

5.14、5.15 完成後的 `/spectra-verify`、`/spectra-review` 與 `/code-review` 再找出 15 項問題。使用者決定全部修正；其中模型角色另行重新設計（見「模型負責挑選正文照片」），部落格 ID 大小寫一項經實測 Naver 對大寫 ID 回 404，前提不成立，暫不修改。本節修正以下行為，並補充前面幾項決策：

- **解析期限參考任務期限**：worker 呼叫解析器前，把期限設為任務 `expires_at` 減去保存結果的保留時間；過了這個時間不再開始任何模型呼叫，任務以逾時失敗收斂。補充「任務期限與解析器設定檢查」。
- **金鑰讀取失敗可重試**：初始化讀 secret 若是暫時性失敗（`secret_read_failed`），不再在整個執行環境保留失敗結果；之後的請求在冷卻時間（設計值 30 秒）過後重新讀取，成功才快取。worker 遇到這種暫時性錯誤時記錄分類、任務維持 `processing`，並回傳錯誤讓 Lambda 重送背景事件；設定值本身錯誤（模型名稱不合規則、圖片主機錯誤、secret 內容格式錯誤）仍立即收斂為 `failed`。提交入口在讀取失敗時維持回 `503`。補充「執行時讀取 Anthropic 金鑰」原本「只在初始化讀一次」的做法。
- **錯誤訊息白話化**：Go 回給 Web 的 `error` 改成一般使用者看得懂、能照做的說明，不再要求使用者處理 `Idempotency-Key` 等內部值；技術細節只寫進紀錄。例如網址不是單篇文章時回「請貼上單篇 Naver 部落格文章的網址。」，暫時無法處理時回「服務暫時忙碌，請稍後再試一次。」。補充「網址格式與錯誤訊息」。
- **Web 的 500 與網路錯誤**：HTTP 500 回應只有帶任務 `status` 時才當作任務狀態；其餘一律顯示錯誤、不開始也不繼續輪詢。帶 `Idempotency-Key` 的 AI 提交遇到網路錯誤或請求逾時時，也以同一把鍵自動重試。
- **total_images 定義**：與 Python 一致，計算文章中找到的所有正文照片，包含略過的照片。
- **重試次數可查**：每筆模型呼叫紀錄加上實際送出的 HTTP 請求次數（含 SDK 重試），讓「重試次數可從紀錄查證」成立。補充「模型用量紀錄」。
- **LeoKit 樣式範圍外掛**：限定 LeoKit 樣式範圍的 PostCSS 外掛只改寫最外層規則，不重複處理巢狀規則。這一項原本另含「表單模組一載入就下載 LeoKit、LeoKit 取代原生輸入框時轉移焦點」，已由「網址輸入框區塊全面採用 LeoKit」取代：改為直接打包後沒有載入空窗。
- **備用檔名編號**：無法使用原始檔名的照片改名為 `photo_<相簿位置>.jpg`，位置是該照片在任務 `image_urls` 中從 1 起算的序號，與相簿一致。補充「AI ZIP 檔名保留 Unicode」。
- **測試與 CI**：補正測試的情境註記、補上「狀態查詢回失敗轉成畫面錯誤」的測試；Go CI 在共用任務 fixture 變更時也觸發，Backend CI 在 Go 任務結構變更時也觸發。

### 第三輪審查修正（2026-12-01）

第 6～9 組完成後的 `/spectra-verify`、`/spectra-review` 與 `/code-review` 共整理出 17 項，使用者決定照建議修正 16 項；正式環境 Python 自呼叫改用 `invoked_function_arn` 一項維持 Non-Goals 的既有判斷，不修改。

- **CI 觸發條件**：6.8 在 Backend CI 加入 `apps/backend-go/job_store.go` 會讓只改 Go 的合併也啟動 Backend CD（以 `workflow_run` 監聽 Backend CI），CD 因版號 tag 已存在而失敗，或在版號剛 bump 時重新部署正式 Python Lambda。改為從 Backend CI 移除這條路徑；跨後端任務格式由 Go CI 以共用 fixture 驗證 Go 端，Python 端在 `apps/backend/**`（含 fixture）變更時由 Backend CI 驗證。補充「第二輪審查修正」的「測試與 CI」。
- **輪詢的連線重試**：任務與打包的狀態查詢是唯讀請求，重試不會重複建立任務。`apiPost` 新增「唯讀請求」標示，這類請求與帶 `Idempotency-Key` 的請求一樣在網路錯誤或逾時時依既有退避重試，避免一次短暫斷線就讓 AI 任務在畫面上失敗、使用者重送而再付一次模型費用。
- **400 訊息分流**：只有網址本身不是支援的單篇文章時回「請貼上單篇 Naver 部落格文章的網址。」；請求格式問題（缺少或錯誤的 `Idempotency-Key`、本文過大、未知欄位、無法解碼）改回「這次送出的內容無法處理，請重新整理頁面後再試一次。」。補充「第二輪審查修正」的「錯誤訊息白話化」。
- **secret 讀取的永久錯誤**：`GetSecretValue` 回 `AccessDeniedException`、`ResourceNotFoundException`、`InvalidParameterException`、`InvalidRequestException` 或 `DecryptionFailure` 時歸為永久設定錯誤（新分類 `secret_inaccessible`），不重讀，worker 直接把任務收斂為 `failed`；逾時、限流與服務端錯誤維持 `secret_read_failed` 的冷卻重讀。補充「第二輪審查修正」的「金鑰讀取失敗可重試」。
- **LeoKit 樣式範圍外掛**：判斷 LeoKit 樣式檔改為依最近的 `package.json` 名稱（`@leoho0722/leokit`），不再依路徑是否含 `node_modules`，以涵蓋本機連結安裝；建置時若載入了 LeoKit 樣式檔卻沒有改寫任何規則，讓建置失敗。外掛移到獨立模組以便單元測試。
- **只解析一次文章**：收集候選時一次走訪取得全部候選，以張數判斷是否超過 200；判斷「沒有候選的頁面是否讀得到正文」沿用同一次解析的結果，不再重新解析。行為不變。
- **規格與測試一致性**：`web-app-foundation` 的 API client 需求以修改版本納入（帶鍵與唯讀請求的連線重試、HTTP 500 處理、`ApiError` 的失敗類型）；交給模型的候選欄位與 `total_images` 的例外寫入規格；補正 Web 與 Go 測試的情境註記、首頁錯誤訊息的畫面層測試，以及一行宣告兩個名稱的 Go 測試寫法。
- **範圍內**：上述修正、對應測試、`apps/backend-go/README.md` 中 secret 分類與 400 訊息的說明，以及重新部署測試環境的回歸驗收。**範圍外**：正式環境的 IAM 與 Python 自呼叫方式、後端錯誤字串的翻譯。

## Implementation Contract

| 交接處 | 行為與資料 |
| --- | --- |
| Web → Go | 測試開關預設關閉，選擇在送出時固定。開啟時送 `POST /api/photos/agent`、`blog_url` 及 `Idempotency-Key`。同一次提交重試沿用同一鍵，主動重送產生新鍵。關閉及正式設定走既有 `action: "download"`，用各次回傳的 `job_id` 輪詢與打包。錯誤回應帶 `error` 字串時，畫面顯示該字串。 |
| Go → S3 | 驗證支援的 HTTPS 文章網址（含 `PostView.nhn` 與 `/{blogId}?logNo=`）和 UUID 鍵，初始文件寫入後派送。回應碼：確認派送或 worker 已認領回 `202` 與原任務 ID；格式錯誤回 `400`；同鍵不同網址回 `409`；派送結果不明或暫時性錯誤回 `503`，同鍵重送會重新派送；確定拒絕持久化 `failed` 並回 `500` 與 `error`；解析器未設定回 `503` 且不建立任務。`expires_at` 為提交後 8 分鐘。 |
| S3 → Python | 交接沿用 `jobs/{job_id}/{job_id}_results.json` 和必備欄位。AI 任務額外包含 `parser: "ai"`、`expires_at`、派送與認領資料。放入同一份新舊任務 fixture，兩端測試以同一來源驗證完整格式。 |
| 解析結果 | `completed` 提供 `total_images`、`successful_downloads`、`failure_downloads`、`image_urls`、`errors`、`elapsed_time`。去重並依文章順序發布經來源佐證的高畫質網址。個別照片無法驗證時略過並計入 `failure_downloads`，`errors` 說明略過的位置；至少一張通過才 `completed`。文章成功讀取且證實無正文照片時，以空陣列完成。讀取失敗、正文照片全部無法驗證或到期時回 `failed`，並透過 `result.errors` 提供可顯示的錯誤。 |
| 模型呼叫 | 文章讀得到且有候選時，每篇呼叫一次模型，以 structured outputs 取得 `{"photo_ids": [...]}`；不使用工具呼叫、不送圖片。不認得或重複的編號視為回應無法使用。模型失敗或回應無法使用時改用 SmartEditor 圖片規則，並記錄來源。SDK 重試最多 2 次，受解析期限限制。發布的網址永遠是 Go 驗證過的候選。 |
| 觀測紀錄 | 每次模型呼叫與任務結束各輸出一筆帶 `job_id` 的 JSON 紀錄，包含結果分類、HTTP 狀態、錯誤類型與 token 用量。紀錄不含金鑰、文章內容、照片網址或模型輸出文字。以替身擷取 `slog` 輸出的測試驗證欄位與不含敏感值。 |
| 狀態一致性 | Go worker 或 Python 查詢／打包在逾期時將 `processing` 條件寫入 `failed`。Go 只能在期限內發布完成結果。按競爭後勝出的持久化狀態回應。驗證無人輪詢時晚到、輪詢與 worker 競爭、已完成結果重試和舊文件。Python 狀態查詢遇到競爭回 `503`、資料格式錯誤回 `500`，都帶 `error`。 |
| Python → ZIP | `package` 對尚未持久化為 `completed` 的 AI 任務回 `409`，訊息依「已失敗」或「尚未完成」區分；AI 任務資料格式錯誤時回 `500` 與 `error`，worker 將打包標記為失敗，例外不離開 Lambda。Python 依照同一份已發布 `image_urls` 與選取索引打包，驗證圖片網址、重新導向和檔名。ZIP 檔名保留 Unicode 字母並以 UTF-8 位元組計算上限。以第 1、3 張驗證 ZIP 內容與既有快取行為。 |
| LeoKit → Web | 正式與測試建置都以 LeoKit 呈現網址輸入框、「貼上」與「擷取圖片」按鈕；「使用 AI 解析」開關只在旗標啟用時出現。控制項可用鍵盤操作，遵守現有欄位名稱、表單驗證、按鈕文字與停用狀態、亮暗主題與語系。驗證連續輸入時焦點保留、請求進行中按鈕停用並顯示載入中文字、切換語系時標籤更新、表單外的字型及配色維持既有樣式。 |
| 成功但無圖 | 首頁收到已完成任務和空陣列時導向相簿並顯示既有空狀態。無任務資訊直接開啟相簿時回到輸入頁。解析失敗沿用輸入頁錯誤，三種情形都從歷程入口驗證。 |
| 測試 API Gateway IaC | CloudFormation 應建立與正式不同 API ID 的 HTTP API。兩條路由使用 Lambda proxy payload 格式 `2.0`。Go 接受乾淨路徑與符合事件 stage 的路徑前綴，其他路徑維持拒絕。呼叫權限的來源限定在測試 API、stage、方法與對應路徑。CORS 允許指定的測試 Web 來源使用 `POST`、`Content-Type` 和 `Idempotency-Key`，並回應瀏覽器的預檢請求。在 devcontainer 驗證模板，部署後比對兩條路由的 Lambda 目標、stack 輸出與測試 Web 設定，並實測正式端點拒絕 AI 路徑。參數驗證失敗的說明為正體中文。 |
| 測試 Lambda、IAM 和 S3 IaC | 基礎模板用兩個已上傳的測試 ECR 映像、測試 secret 參照、模型、圖片主機與 Web 來源建立兩個測試 Lambda、各自的角色及共用私有 bucket。兩個函式的 `S3_BUCKET_NAME` 指向同一個 stack 內的 bucket。Go 函式只收到 `ANTHROPIC_SECRET_ARN`，角色只能讀取該 secret；`aws lambda get-function-configuration` 的輸出不含金鑰。模型參數規則與 Go 相同。模板輸出兩個函式 ARN 和 bucket 名稱。用 CloudFormation 驗證模板，再由端到端任務核對測試資源、最小 IAM 權限與 ZIP 下載。 |
| 開發與建置環境 | 從 repo 根目錄執行 `devcontainer up --workspace-folder .` 可啟動工作環境。由容器內執行 `node --version` 確認輸出以 `v26.` 開頭，並以 `pnpm --version`、`python --version`、`go version` 和 `aws --version` 驗證其餘工具鏈。容器內驗證 Web、Go 與 Python 的相關建置和測試。在容器內安裝 Web 套件後，repo 根目錄不出現 `.pnpm-store/`。Web CI 和 GitHub Pages 的 Node setup 步驟須使用主版本 26。兩套流程須取得 GitHub Packages 讀取權限，使用凍結鎖檔安裝 LeoKit，並通過 Web 型別檢查與建置。Go CI 執行 `gofmt`、`go vet` 與 race 測試，Backend CI 執行 Python 單元測試。 [GitHub Packages 權限](https://docs.github.com/en/packages/configuring-a-packages-access-control-and-visibility) |

**審查修正的範圍**

- **範圍內**：上述 18 項問題的修正、網址輸入框區塊在正式與測試部署改用 LeoKit（2026-12-01 使用者澄清）、對應測試、`apps/backend-go/README.md` 與 `infra/README.md` 的現況說明、CloudFormation 參數錯誤說明與 Go 測試錯誤字串改為正體中文、Go 每個識別字的個別註解（含拆開一行宣告多個名稱的寫法）、重新部署測試環境並驗收。
- **範圍外**：LeoKit 配色、正式環境 IAM 與發布流程、拆分 LeoKit 的安裝相依、AVIF 支援、模型核對步驟以外的新 AI 功能。

## Risks / Trade-offs

- Agent 回應可能遺漏照片或混入非正文網址 → 對照可驗證的頁面來源，丟棄未佐證候選和非允許網域，對照人工核對的正文清單。高畫質以頁面證據和已驗證的 CDN 轉換規則為準。
- 網頁內容與模型產出的網址屬於外部資料 → 工具只允許必要的文章與圖片主機，以 HTTPS 處理，驗證 URL 與每次重新導向。Python 下載 AI 任務時遵守相同信任邊界，ZIP 檔名為安全且無衝突的單一檔名。
- 比較兩條路徑時，模型費用與延遲可能影響測試 → 每篇以結構化紀錄保存 token 用量，並對解析設定可停止的執行期限。
- 單張照片略過可能掩蓋系統性錯誤，例如圖片主機整體失效 → 全部照片無法驗證時以 `failed` 發布，略過的張數同時出現在 `failure_downloads` 與紀錄中。
- 模型呼叫重試會增加延遲與費用 → 最多重試 2 次（設計值），總時間受解析期限限制；重試次數可從模型呼叫紀錄的 `http_attempts` 查證。
- 同鍵重送重新派送，可能讓同一任務排入多個背景事件 → worker 的 ETag 條件認領保證只解析一次，多出的事件在認領時被擋下。
- 8 分鐘期限可能讓排隊過久的非同步事件被判定逾期 → 這類任務收斂為 `failed`，使用者可重新提交；期限內完成率以部署後的任務紀錄確認。
- 正式 bundle 加入 LeoKit 的 JavaScript 與 CSS → LeoKit chunk 實測約 8.5 KB（gzip 後，見「網址輸入框區塊全面採用 LeoKit」），8.1 以正式建置產物大小確認；樣式以 PostCSS 外掛限定範圍，8.2 以 Chrome 比對表單外樣式。
- 冷啟動多一次 Secrets Manager 呼叫（估計增加約 100 ms，以部署後 Lambda REPORT 的 `Init Duration` 確認）→ 初始化時讀取一次並在同一執行環境重複使用；暫時失敗時冷卻 30 秒後由下一次請求重讀（見「第二輪審查修正」）。

## Migration Plan

1. 啟動及驗證 repo 的 devcontainer，在其中執行接下來的本機實作與驗證。Web 採用 LeoKit 時同步將 Web CI 與 GitHub Pages 切換到 Node.js 26。
2. 完成 Web Fetch 實測與測試資料核對。導入共用任務契約、Python 下載邊界與 Go worker。
3. 將兩個測試映像上傳至測試 ECR。用測試身分部署獨立基礎 stack，核對 Go、Python Lambda、角色和 bucket。以 devcontainer 驗證並部署獨立測試 stack，以輸出設定測試 Web 的 Vite preview。追蹤一筆任務的 Gateway、背景 worker、S3 文件與 ZIP，驗證兩條路徑、跨來源預檢及正式 Pages 的 API 組態。
4. 審查修正完成後，重建兩個映像並更新基礎 stack。Go 函式的環境變數從金鑰改為 secret ARN，部署政策需允許 Go 角色取得 `secretsmanager:GetSecretValue`。更新後核對函式設定不含金鑰，再重跑 5.12 的驗收。
5. 需要回復時，先在測試 Web 關閉開關的環境設定，保留測試 API 的 Python 路徑。待已提交的 AI 任務進入終態或到期，再透過測試 stack 更新撤下 AI 路由。
