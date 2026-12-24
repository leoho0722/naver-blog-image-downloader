## MODIFIED Requirements

### Requirement: API submits AI photo extraction asynchronously

測試與正式的 API Gateway SHALL 各自把 `POST /api/photos/agent` 導到同一個環境的 Go 後端。

**請求的內容**：請求 SHALL 帶一個 `blog_url`，以 HTTPS 指向 `blog.naver.com` 或 `m.blog.naver.com` 上的單篇公開 Naver 部落格文章，並在 `Idempotency-Key` 標頭帶一個 UUID。請求本文 SHALL 是 JSON 物件，只有一個名稱剛好是小寫 `blog_url` 的成員，而且任何深度的物件都沒有重複的成員名稱；`blog_url` 是 JSON null 時 SHALL 當成沒有帶文章網址。下列本文 SHALL 得到 HTTP 400 與請使用者重新整理頁面的白話說明，SHALL NOT 得到文章網址的說明，也 SHALL NOT 建立任務或派送：

- 最外層的值不是 JSON 物件，包括本文文字 `null`。
- 重複 `blog_url`，不論值是否相同。
- 有名稱和 `blog_url` 只差大小寫的成員，例如 `BLOG_URL`，或有任何其他成員。
- 任何地方含有落單代理字元的 `\u` 跳脫，包括 `blog_url` 的查詢或片段。

**讀取本文**：Go SHALL 先把本文的第一個 JSON 值完整讀完，再讀它的成員：讀取時的任何錯誤，包括值還沒完整輸入就結束，SHALL 算成格式錯誤的 JSON；物件 SHALL 只在對應的 `}` 結束。Go SHALL 以文字讀取本文裡的每一個數字，所以數字的大小，例如 `1e400`、`1e9999999999999999999` 或任何長度的整數，SHALL NOT 讓本文變成格式錯誤。這條路由的每一個 HTTP 400 SHALL 帶 `photo-jobs` 需求「Photo job submissions name the reason for a rejected request with an error code」指定的錯誤代碼，寫在 `error` 訊息裡，也以 `error_code` 與 `error_meaning` 寫進 `submit_rejected`，原本的 `reason` 與 `detail` 保留。

**路徑與方法**：只有原始路徑剛好是 `/api/photos/agent`，或請求有 stage 名稱而原始路徑剛好是 `/<stage>/api/photos/agent` 時，Go 才 SHALL 把請求當成 AI 提交。Go SHALL 先拿原始路徑和 `/api/photos/agent` 比對，再去掉 stage 前綴，所以名稱是 `api` 的 stage SHALL NOT 讓 `/api/photos/agent` 變成別的路徑。其他原始路徑 SHALL 得到 HTTP 404。對 AI 路由送出 POST 以外的方法 SHALL 得到 HTTP 405 與標頭 `Allow: POST`，並 SHALL NOT 呼叫任務服務或派送。

**文章網址**：只有 `NormalizeBlogURL` 依 `photo-jobs` 需求「Photo jobs accept only single Naver blog article URLs」的文章網址檢查接受時，Go 才 SHALL 接受 `blog_url`。那個檢查接受 `/{blogId}/{logNo}`、`/PostView.naver?blogId=…&logNo=…`、`/PostView.nhn?blogId=…&logNo=…` 與 `/{blogId}?logNo=…` 這幾種文章形式，忽略其他查詢參數。Go SHALL 以檢查回傳的正規網址 `https://blog.naver.com/{blogId}/{logNo}` 作為任務的 `blog_url`。

**建立與派送**：Go 後端 SHALL 經由任務服務的 `create` 建立最初的任務，保存的 `expires_at` 是提交之後 8 分鐘；確認背景派送或 worker 已收到之後，SHALL 回 HTTP 202，帶 `job_id` 與 `status: "processing"`。Lambda 初始化時沒有設定好照片解析器的話，端點 SHALL 回 HTTP 503，不建立任務也不派送。派送結果 SHALL 分成三類：

- 已確認。
- 不明：逾時、沒有回應、Lambda 節流（HTTP 429）、函式更新衝突（HTTP 409）與服務端錯誤。SHALL 讓任務維持 `processing`，回 HTTP 503。
- 確定拒絕：重試也不會改變的錯誤，例如拒絕存取、函式不存在或請求無效（HTTP 400、403、404、413）。這次請求建立的任務遇到確定拒絕時，Go 後端 SHALL 呼叫任務服務的 `reject_dispatch`，把任務保存為 `failed`，端點 SHALL 回 HTTP 500 與 `error` 訊息；重送遇到確定拒絕時，SHALL 照需求「AI submission retries share one job」處理。

**環境與說明**：每個環境的 API、Lambda 函式與它們的非同步 worker、IAM 角色與政策，以及存放任務與 ZIP 的 S3 儲存桶，SHALL 是那個環境自己的資源：測試請求 SHALL NOT 用到正式資源，正式請求 SHALL NOT 用到測試資源。正式的 Web 建置 SHALL 使用正式的 API 設定。回給 Web 的錯誤訊息 SHALL 使用非技術背景的使用者能照著做的白話，並 SHALL NOT 要求使用者處理 `Idempotency-Key` 這類內部識別碼。

#### Scenario: Accept an eligible test request

- **WHEN** 使用端向測試的 AI 端點提交有效的公開 Naver 部落格文章，而且背景派送成功
- **THEN** 端點回 HTTP 202，帶任務 ID 與 `status: "processing"`，解析在背景進行，保存的任務在提交之後 8 分鐘到期

#### Scenario: Accept the named test stage route

- **GIVEN** HTTP API 2.0 版的事件帶有 stage 名稱，原始路徑以同一個 stage 開頭
- **WHEN** 去掉那個前綴之後，請求的目標是 `POST /api/photos/agent`
- **THEN** Go 把請求當成 AI 提交處理

#### Scenario: Accept the AI route under a stage named api

- **GIVEN** HTTP API 2.0 版的事件的 stage 名稱是 `api`，任務服務建立任務並確認派送
- **WHEN** 使用端以有效的 `Idempotency-Key` 與表列的原始路徑提交有效的文章
- **THEN** 端點如表列回應，只有被接受的請求才呼叫任務服務的 `create` 並派送背景事件

##### Example: raw paths under the stage `api`

| 原始路徑 | 回應 | 說明 |
| --- | --- | --- |
| `/api/photos/agent` | HTTP 202 | 沒有 stage 前綴的路由 |
| `/api/api/photos/agent` | HTTP 202 | 有 stage 前綴的路由 |
| `/photos/agent` | HTTP 404 | 不是這條路由，也不是有 stage 前綴的路由 |

#### Scenario: Accept common Naver share URL forms

- **WHEN** 使用端以任何一種支援的形式提交文章網址
- **THEN** Go 把正規化的文章網址送給任務服務的 `create`，保存的任務是那個網址

##### Example: Normalize supported article URLs

| 送出的 `blog_url` | 保存的文章網址 |
| --- | --- |
| `https://blog.naver.com/user/12345` | `https://blog.naver.com/user/12345` |
| `https://m.blog.naver.com/PostView.naver?blogId=user&logNo=12345` | `https://blog.naver.com/user/12345` |
| `https://blog.naver.com/PostView.nhn?blogId=user&logNo=12345` | `https://blog.naver.com/user/12345` |
| `https://blog.naver.com/user?Redirect=Log&logNo=12345` | `https://blog.naver.com/user/12345` |

#### Scenario: Reject an invalid article URL

- **WHEN** 使用端沒有帶網址、送出不是 HTTPS 的網址、不支援的主機、沒有文章編號的部落格首頁網址，或 `Idempotency-Key` 缺少或無效
- **THEN** 端點回 HTTP 400，沒有建立任務，也沒有派送背景事件

#### Scenario: Reject the spellings that the Web rejects

- **GIVEN** 有效的 `Idempotency-Key`
- **WHEN** 使用端向 AI 端點送出表列的 `blog_url`
- **THEN** 端點回 HTTP 400 與 `{"error": "請貼上單篇 Naver 部落格文章的網址。（錯誤代碼：2022）"}`，沒有呼叫任務服務的操作，也沒有派送背景事件

##### Example: spellings that Go accepted before the rule was shared

| `blog_url` | 為什麼拒絕 |
| --- | --- |
| `https://blog.naver.com:/user/12345` | 連接埠是空的 |
| `https://blog.naver.com/user/12345?a=1;b=2` | 查詢裡有 `;` |
| `https://blog.naver.com/user/12345?x=%zz` | 查詢裡有格式不對的百分號跳脫 |
| `https://blog.naver.com/user/12345?x=%FF` | 查詢的一部分解碼之後不是 UTF-8 |
| `https://blog.naver.com/user/12345?q=a` 後面接反斜線 | 查詢裡有反斜線 |
| `https://blog.naver.com/user/12345#a` 後面接 U+0000 | 片段裡有控制字元 |
| `https://blog.naver.com/한글%2F12345` | 路徑裡有編碼過的 `/` |

#### Scenario: Explain a malformed request without blaming the URL

- **WHEN** 使用端送出支援的文章網址，但本文多了未知的欄位，或沒有 `Idempotency-Key`
- **THEN** 端點回 HTTP 400，`error` 請使用者重新整理頁面再試一次，沒有請使用者改貼別的網址

#### Scenario: Reject a body that repeats or misspells blog_url

- **GIVEN** 有效的 `Idempotency-Key`
- **WHEN** 使用端向 AI 端點送出表列的本文
- **THEN** 端點以表列的代碼回 HTTP 400 與 `{"error": "這次送出的內容無法處理，請重新整理頁面後再試一次。（錯誤代碼：<code>）"}`，`submit_rejected` 帶 `reason: "invalid_request"` 與那個 `error_code`，沒有呼叫任務服務的操作，也沒有派送背景事件

##### Example: bodies that Go accepted before the member check

| 本文 | 代碼 | 為什麼拒絕 |
| --- | --- | --- |
| `{"blog_url": "https://blog.naver.com/user/12345", "blog_url": "https://blog.naver.com/user/67890"}` | 2014 | `blog_url` 出現兩次，值不同 |
| `{"blog_url": "https://blog.naver.com/user/12345", "blog_url": "https://blog.naver.com/user/12345"}` | 2014 | `blog_url` 出現兩次，值相同 |
| `{"BLOG_URL": "https://blog.naver.com/user/12345"}` | 2015 | 唯一的成員和 `blog_url` 大小寫不同 |
| `{"blog_url": "https://blog.naver.com/user/12345", "Blog_Url": "https://blog.naver.com/user/12345"}` | 2015 | 第二個成員和 `blog_url` 大小寫不同 |
| `null` | 2013 | 最外層的值是 JSON null，不是物件 |

#### Scenario: Reject a body that ends before its JSON value is complete

- **GIVEN** 有效的 `Idempotency-Key`
- **WHEN** 使用端向 AI 端點送出表列的本文
- **THEN** 端點回 HTTP 400 與 `{"error": "這次送出的內容無法處理，請重新整理頁面後再試一次。（錯誤代碼：2011）"}`，沒有呼叫任務服務的操作，也沒有派送背景事件

##### Example: incomplete bodies

| 本文 | 說明 |
| --- | --- |
| `{"blog_url": "https://blog.naver.com/user/12345"` | 少了結尾的大括號 |
| `{` | 只有開頭的大括號 |
| 三個空白 | 只有空白字元 |
| `1.` | 數字在小數點之後中斷 |
| `1e+` | 數字在指數的正負號之後中斷 |

#### Scenario: Classify a number of any size by where it sits

- **GIVEN** 有效的 `Idempotency-Key`
- **WHEN** 使用端向 AI 端點送出表列的本文
- **THEN** 端點以表列的代碼回 HTTP 400 與 `{"error": "這次送出的內容無法處理，請重新整理頁面後再試一次。（錯誤代碼：<code>）"}`，沒有呼叫任務服務的操作，也沒有派送背景事件

##### Example: numbers too large for a floating-point value

| 本文 | 代碼 | 為什麼拒絕 |
| --- | --- | --- |
| `1e400` | 2013 | 最外層的值是數字，不是物件 |
| `{"blog_url": 1e400}` | 2016 | `blog_url` 是數字 |
| `{"x": 1e400}` | 2015 | 本文有 `blog_url` 以外的成員 |
| `{"blog_url": 1e9999999999999999999}` | 2016 | `blog_url` 是數字，指數大到十進位型別放不下 |
| `{"x": 1e9999999999999999999}` | 2015 | 本文有 `blog_url` 以外的成員 |
| `{"blog_url": ` 後面接 5000 個 `9` 與 `}` | 2016 | `blog_url` 是比浮點數放得下還長的整數 |

#### Scenario: Reject a lone surrogate escape in the article URL

- **GIVEN** 有效的 `Idempotency-Key`；`\ud800` 代表本文裡那個 JSON 跳脫的六個字元
- **WHEN** 使用端向 AI 端點送出 `{"blog_url": "https://blog.naver.com/user/12345?x=\ud800"}` 或 `{"blog_url": "https://blog.naver.com/user/12345#\ud800"}`
- **THEN** 端點回 HTTP 400 與 `{"error": "這次送出的內容無法處理，請重新整理頁面後再試一次。（錯誤代碼：2017）"}`，沒有呼叫任務服務的操作，也沒有派送背景事件

#### Scenario: Treat a null blog_url as a missing article URL

- **GIVEN** 有效的 `Idempotency-Key`
- **WHEN** 使用端向 AI 端點送出本文 `{"blog_url": null}`
- **THEN** 端點回 HTTP 400 與 `{"error": "請貼上單篇 Naver 部落格文章的網址。（錯誤代碼：2021）"}`，沒有呼叫任務服務的操作，也沒有派送背景事件

#### Scenario: Name the allowed method when the method is wrong

- **GIVEN** 有效的 `Idempotency-Key` 與支援的文章網址 `https://blog.naver.com/user/12345`
- **WHEN** 使用端以方法 `GET` 送請求到 `/api/photos/agent`
- **THEN** 端點回 HTTP 405 與 `{"error": "這個操作目前不支援，請重新整理頁面後再試一次。"}`，帶標頭 `Allow: POST`，沒有呼叫任務服務的操作，也沒有派送背景事件

#### Scenario: Reject submissions while the parser is not configured

- **GIVEN** Lambda 初始化時沒有設定好照片解析器
- **WHEN** 使用端提交有效的文章
- **THEN** 端點回 HTTP 503，沒有建立任務文件，也沒有派送背景事件

#### Scenario: Report a background dispatch failure

- **GIVEN** 這次請求讓任務服務建立了最初的任務（`created` 是 `true`）
- **WHEN** 背景派送因為呼叫端沒有呼叫 worker 的權限而被確定拒絕
- **THEN** 端點回 HTTP 500 與 `error` 訊息，任務服務把任務記為 `failed`

#### Scenario: Keep a throttled dispatch retryable

- **GIVEN** 任務服務已為端點建立最初的任務
- **WHEN** 背景派送因為 Lambda 節流或函式更新衝突而失敗
- **THEN** 端點回 HTTP 503，任務維持 `processing`

#### Scenario: Accept AI submission in production

<!-- 只能在真實環境驗證，沒有自動化測試。證據：change 02-launch-ai-parser-in-production 任務 5.4；改由任務服務寫入之後是 02-switch-go-to-job-service 任務 1.10、2.4。delta spec 帶到這個情境時，要保留這則註解，並在 tasks.md 寫 spectra-exclude。 -->

- **WHEN** 使用端帶 `Idempotency-Key` 向正式的 AI 端點提交有效的公開 Naver 部落格文章，而且背景派送成功
- **THEN** 端點回 HTTP 202，帶任務 ID 與 `status: "processing"`，正式的任務服務把任務存在正式的儲存桶

#### Scenario: Test extraction and packaging stay in the test environment

<!-- 只能在真實環境驗證，沒有自動化測試。證據：change add-go-agent-photo-parser 任務 4.2、5.12。delta spec 帶到這個情境時，要保留這則註解，並在 tasks.md 寫 spectra-exclude。 -->

- **GIVEN** 測試的 Web 建置使用獨立的測試 API
- **WHEN** 測試人員執行兩種擷取模式，並下載選取的一部分照片
- **THEN** 每個請求與 worker 使用對應的測試 Lambda 與它的測試 IAM 角色，任務與 ZIP 存在共用的測試儲存桶

#### Scenario: Production extraction and packaging stay in the production environment

<!-- 只能在真實環境驗證，沒有自動化測試。證據：change 02-launch-ai-parser-in-production 任務 5.4。delta spec 帶到這個情境時，要保留這則註解，並在 tasks.md 寫 spectra-exclude。 -->

- **GIVEN** 正式的 Web 建置使用正式的 API
- **WHEN** 使用者執行兩種擷取模式，並下載選取的一部分照片
- **THEN** 每個請求與 worker 使用對應的正式 Lambda 與它的正式 IAM 角色，任務與 ZIP 存在正式的儲存桶

### Requirement: AI submission retries share one job

Go 端點 SHALL 把 `Idempotency-Key` 送來的 UUID，和一個任務與正規化後的文章網址對應起來。之後以同一把 key 送來的請求 SHALL 這樣處理：

- key 與網址都相同、任務已受理：回傳同一個已受理的任務 ID，SHALL NOT 派送另一個任務。
- 任務是 `processing`、還沒有到期限，而且沒有派送確認也沒有 worker 認領：SHALL 再派送同一個任務，並依分類後的派送結果回應。**再次派送被確定拒絕時**，SHALL 回可重試的 HTTP 503，任務維持 `processing`，SHALL NOT 呼叫 `reject_dispatch`，因為先前的派送可能已經送達；SHALL 寫剛好一筆 `failure_kind` 是 `rejected` 的 `dispatch_failure`，SHALL NOT 寫 `submit_rejected`。
- 任務是 `failed`：回 HTTP 500 與保存的錯誤。
- 正規化後的網址不同：回 HTTP 409。

同一個任務的背景事件重複送達時，SHALL 最多開始一次會計費的解析。之後刻意以新的 key 提交 SHALL 建立新的任務。

#### Scenario: Retry after the acceptance response is lost

- **GIVEN** 有效的提交已經派送，但受理的回應遺失
- **WHEN** 使用端以同一把 key 與同一個正規化網址重送，而且背景事件送達兩次
- **THEN** 重送回傳原本的任務 ID，會計費的解析最多執行一次

#### Scenario: Recover a job whose dispatch outcome was unknown

- **GIVEN** 第一次派送逾時，任務是 `processing`，沒有派送確認也沒有 worker 認領，而且沒有背景事件送達
- **WHEN** 使用端以同一把 key 與同一個正規化網址重送，而且第二次派送已確認
- **THEN** 重送回 HTTP 202 與原本的任務 ID，worker 執行一次解析

#### Scenario: Keep the job when the dispatch of a repeated submission is rejected

- **GIVEN** 先前的提交建立了任務，任務是 `processing`，沒有派送確認也沒有 worker 認領
- **WHEN** 使用端以同一把 key 與同一個正規化網址重送，而派送因為沒有呼叫權限被確定拒絕
- **THEN** 端點回 HTTP 503，沒有呼叫 `reject_dispatch`，任務仍是 `processing`；紀錄有一筆 `failure_kind` 是 `rejected` 的 `dispatch_failure`，沒有 `submit_rejected`
- **AND** 權限恢復之後以同一把 key 再送一次，端點回 HTTP 202 與原本的任務 ID

#### Scenario: Reject conflicting use of the same request key

- **GIVEN** 一把 key 已經對應到一個正規化的文章網址
- **WHEN** 使用端以這把 key 送出不同的正規化文章網址
- **THEN** 端點回 HTTP 409，沒有開始新的任務

### Requirement: AI extraction records diagnostics and model usage

Go worker SHALL 為每一次模型呼叫寫一筆結構化紀錄，並 SHALL 為每一個由 worker 送出最終結果的任務，以及每一個認領時任務服務回報已逾期的任務，寫一筆摘要紀錄；每一筆都帶 `job_id`。

**模型呼叫的紀錄** SHALL 包含第幾次呼叫、HTTP 嘗試次數（含 SDK 的重試）、結果分類（成功、API 錯誤、傳輸錯誤或無法驗證的回應）、有的話帶 HTTP 狀態與 API 錯誤類型，以及輸入、輸出、建立快取與讀取快取的 token 數。

**摘要紀錄** SHALL 包含 worker 送出的最終狀態（認領時已逾期則是 `failed`）、照片數、失敗的照片數、所有模型呼叫的 token 合計、經過秒數、選圖來源（`model` 或 `heuristic_fallback`）、模型選到的候選數、SmartEditor 圖片規則選到的數量，以及各自選到而對方沒有選到的數量。

**解析器無法使用**：設定永久無效時，worker SHALL 認領任務、把它以 `failed` 送給任務服務，並記下設定錯誤的分類。只因為暫時讀不到 secret 而無法使用時，worker SHALL 記下那個分類，SHALL NOT 呼叫任務服務，並 SHALL 回傳錯誤，讓 Lambda 重送背景事件，任務維持 `processing`。

**文章網址不對**：認領回來的 `blog_url` 不是文章網址檢查所回傳的正規網址時，worker SHALL NOT 開始解析，SHALL 寫一筆等級是 error、分類是 `article_url_invalid`、不含網址的 `parse_failed`，再送出 `fail`。

**任務服務呼叫的紀錄**：Go 後端每次呼叫任務服務結束時，SHALL 寫剛好一筆 `event` 是 `job_service_call` 的紀錄，含操作 `op`、`job_id`、`outcome` 與 `duration_ms`；`create`、`confirm_dispatch` 與 `reject_dispatch` 成功時 SHALL 另外帶 `next`，值是任務服務回報的下一步。等級 SHALL 是：成功或已排進佇列是 info，任務服務回規則錯誤是 warn，呼叫失敗是 error；`outcome` 是 `request_too_large` 時是 warn，因為客戶端照規則沒有送出這次呼叫，worker 會改送較小的 `fail`。

所有紀錄 SHALL NOT 包含 API key、文章 HTML、照片網址或模型輸出的文字。

#### Scenario: Record token usage for a completed job

- **GIVEN** 一個任務的模型呼叫成功
- **WHEN** worker 送出 `completed`
- **THEN** 日誌有一筆模型呼叫紀錄與一筆摘要紀錄，都帶那個 `job_id`，選圖來源是 `model`，並帶那次呼叫的 token 數

#### Scenario: Record the cause of a rejected model call

- **GIVEN** Anthropic API 以 HTTP 401 拒絕模型呼叫
- **WHEN** worker 改用 SmartEditor 圖片規則送出任務
- **THEN** 模型呼叫紀錄的結果是 API 錯誤、HTTP 狀態是 401，不含 API key；摘要紀錄的選圖來源是 `heuristic_fallback`

#### Scenario: Record the selection source and differences

- **GIVEN** 模型選了 23 個候選，其中一個是 SmartEditor 圖片規則沒有選的
- **WHEN** worker 送出 `completed`
- **THEN** 摘要紀錄的選圖來源是 `model`，模型選 23 個、規則選 22 個，只有模型選到的 1 個，只有規則選到的 0 個

#### Scenario: Fail a delivered job when the parser is unavailable

- **GIVEN** `processing` 的任務，以及解析器設定永久無效的 worker
- **WHEN** worker 收到這個任務的背景事件
- **THEN** 它認領任務、送 `fail` 給任務服務，任務服務把任務保存為 `failed`，worker 記下設定錯誤的分類

#### Scenario: Redeliver a job after a transient secret read failure

- **GIVEN** `processing` 的任務，以及暫時讀不到 secret 的 worker
- **WHEN** worker 收到這個任務的背景事件
- **THEN** 任務維持 `processing`，worker 回傳錯誤讓 Lambda 重送事件，紀錄包含暫時性的分類

#### Scenario: Record retried model requests

- **GIVEN** 一次模型呼叫的第一個 HTTP 請求回 HTTP 529，SDK 重試後成功
- **WHEN** worker 送出任務
- **THEN** 那次模型呼叫的紀錄寫 2 次 HTTP 嘗試

#### Scenario: Fail fast when the secret cannot be accessed

- **GIVEN** `processing` 的任務，以及讀取 secret 時被拒絕存取的 worker
- **WHEN** worker 在冷卻時間之後收到這個任務的背景事件
- **THEN** 任務服務依 worker 的 `fail` 把任務保存為 `failed`，worker 記下永久性的設定分類，而且不再讀取 secret

#### Scenario: Record the next step the job service reported

- **GIVEN** 任務服務對提交相關的操作回 `ok: true` 與表列的 `next`
- **WHEN** Go 後端呼叫表列的操作
- **THEN** 那次呼叫的 `job_service_call` 帶表列的 `next`

##### Example: Reported next steps

| 操作 | `next` |
| --- | --- |
| `create` | `dispatch` |
| `create` | `failed` |
| `confirm_dispatch` | `accepted` |
| `reject_dispatch` | `failed` |
| `claim` | 沒有這個欄位 |

#### Scenario: Record a claimed job whose article URL is not normalized

- **GIVEN** 保存的 `blog_url` 不是正規網址的 `processing` 任務
- **WHEN** worker 認領這個任務
- **THEN** worker 沒有讀取文章，送出 `fail`，並寫剛好一筆等級是 error、分類是 `article_url_invalid` 的 `parse_failed`，紀錄不含那個網址

#### Scenario: Record a result too large to send as a warning

- **GIVEN** 解析結果讓 `complete` 的請求超過 256 KiB
- **WHEN** worker 送出結果
- **THEN** 那次沒有送出的呼叫有一筆等級是 warn、`outcome` 是 `request_too_large` 的 `job_service_call`，接著改送的 `fail` 有一筆等級是 info 的紀錄

### Requirement: The Go backend reaches jobs only through the job service

Go 後端 SHALL 呼叫同一個環境、由 `JOB_SERVICE_FUNCTION_NAME` 指定的任務服務，`create`、`confirm_dispatch`、`reject_dispatch` 與 `claim` 以同步方式，`complete` 與 `fail` 以非同步方式，並 SHALL NOT 讀寫任何 S3 物件。AI 解析器的模板 SHALL 把 `JOB_SERVICE_FUNCTION_NAME` 設成匯入的 `<environment>-JobServiceFunctionArn`，SHALL 允許 Go 的角色對那個 ARN 執行 `lambda:InvokeFunction`，並 SHALL NOT 給 Go 的角色任何 S3 動作，也 SHALL NOT 給 Go 函式 `S3_BUCKET_NAME`。

**提交端點** SHALL 依任務服務的結果回應：

- `next: "dispatch"`：派送背景事件。派送已確認後 SHALL 呼叫 `confirm_dispatch`；這次請求建立的任務（`created: true`）被確定拒絕後 SHALL 呼叫 `reject_dispatch`；兩者都 SHALL 以同樣的方式依回傳的 `next` 回應。重送（`created: false`）被確定拒絕時，SHALL 照需求「AI submission retries share one job」回應，不呼叫 `reject_dispatch`。
- `next: "accepted"`：回 HTTP 202 與任務 ID。
- `next: "failed"`：回 HTTP 500 與任務保存的錯誤。
- `conflict`，`field: "parser"`：回 HTTP 409 與 `這次送出與先前的請求衝突，請重新送出一次。`。
- `conflict`，`field: "blog_url"`：回 HTTP 409 與 `這次送出與先前另一篇文章的請求衝突，請重新送出一次。`。
- `conflict`，`field` 是其他字串：回 HTTP 409 與 `這次送出與先前的請求衝突，請重新送出一次。`，SHALL NOT 回可重試的 HTTP 503，因為以同一把 key 重送不會成功。`conflict` 沒有字串的 `field` 時，算成回應不是文件規定的形狀。
- 其他任何代號、被節流或失敗的呼叫、逾時，以及不是文件規定形狀的回應：回可重試的 HTTP 503。

提交 SHALL 在 25 秒內完成，每一次同步呼叫最多等 15 秒。

**worker** SHALL 在認領之前檢查解析器，SHALL 以新的隨機小寫 UUID 認領代號與 Lambda request ID 認領任務。認領的呼叫因為節流以外的任何原因失敗（逾時、連線錯誤、函式錯誤，或回應不是文件規定的形狀）時，SHALL 以同一個代號再認領一次。結果是 `already_claimed`、`not_processing`、`not_found` 或 `expired` 時 SHALL 結束而不回傳錯誤；其他失敗的認領 SHALL 回傳錯誤，讓 Lambda 重送事件。解析超過期限時 SHALL 送 `fail` 與 `timed_out: true`，解析失敗時 SHALL 送 `fail` 與失敗說明，其他情況 SHALL 送 `complete`。超過 256 KiB 的 `complete` 請求 SHALL 改成 `fail` 與 `解析出來的照片資料太多，無法保存，請改用照片較少的文章。`。

**共用範例**：Go 測試 SHALL 檢查 `contracts/job/operations.json` 裡這六個操作的每一個範例，但 Go 測試以名稱列為「Go 客戶端不會送出」的範例除外，例如一般任務的範例。客戶端 SHALL 能從範例的輸入組出它的 `request`，其他每一個範例的 `response` SHALL 對應到 Go 測試為那個名稱列出的結果。清單裡有檔案沒有的範例名稱時，Go 測試 SHALL 失敗。

#### Scenario: Answer a submission from the job service result

- **GIVEN** 任務服務對提交的 key 的 `create` 結果如表列
- **WHEN** 使用端以那把 `Idempotency-Key` 向 `POST /api/photos/agent` 提交文章
- **THEN** Go 端點進行表列的呼叫，並回傳表列的回應

##### Example: Submission outcomes

| `create` 的結果 | 派送結果 | 之後的呼叫與結果 | 回應 |
| --- | --- | --- | --- |
| `next: "dispatch"`、`created: true` | 已確認 | `confirm_dispatch` 回 `next: "accepted"` | HTTP 202 與任務 ID |
| `next: "dispatch"`、`created: true` | 確定拒絕 | `reject_dispatch` 回 `next: "failed"`，錯誤是 `服務暫時無法開始處理這篇文章，請稍後再重新提交。` | HTTP 500 與那個錯誤 |
| `next: "dispatch"`、`created: false` | 確定拒絕 | 無 | HTTP 503 |
| `next: "dispatch"` | 不明 | 無 | HTTP 503 |
| `next: "accepted"` | 無 | 無 | HTTP 202 與任務 ID |
| `next: "failed"`，錯誤是 `AI 解析逾時，請重新提交文章。` | 無 | 無 | HTTP 500 與那個錯誤 |
| `conflict`，`field: "blog_url"` | 無 | 無 | HTTP 409 與 `這次送出與先前另一篇文章的請求衝突，請重新送出一次。` |
| `conflict`，`field: "expires_at"` | 無 | 無 | HTTP 409 與 `這次送出與先前的請求衝突，請重新送出一次。` |
| `unavailable` | 無 | 無 | HTTP 503 |
| 呼叫被節流 | 無 | 無 | HTTP 503 |

#### Scenario: Answer a conflict that names an unknown field

- **GIVEN** 任務服務對 `create` 回 `conflict`，`field` 是 Go 不認得的字串 `expires_at`
- **WHEN** 使用端向 `POST /api/photos/agent` 提交文章
- **THEN** 端點回 HTTP 409 與 `這次送出與先前的請求衝突，請重新送出一次。`，沒有派送背景事件，並寫一筆等級是 warn、`reason` 是 `key_conflict_unknown_field` 的 `submit_rejected`

#### Scenario: Run a worker through the job service

- **GIVEN** 一個 AI 任務的背景事件，以及表列的任務服務結果
- **WHEN** Go worker 處理這個事件
- **THEN** 它進行表列的呼叫並如表列結束，而且沒有讀寫任何 S3 物件

##### Example: Worker outcomes

| 解析器 | `claim` 的結果 | 解析 | 認領之後的呼叫 | worker 怎麼結束 |
| --- | --- | --- | --- | --- |
| 可以使用 | `ok: true` | 成功，有 2 張照片 | 帶那些照片的 `complete` | 沒有錯誤 |
| 可以使用 | `ok: true` | 超過期限 | `fail` 與 `timed_out: true` | 沒有錯誤 |
| 可以使用 | `already_claimed` | 沒有開始 | 無 | 沒有錯誤 |
| 可以使用 | `expired` | 沒有開始 | 無，另有一筆狀態是 `failed` 的摘要紀錄 | 沒有錯誤 |
| 可以使用 | 呼叫被節流 | 沒有開始 | 無 | 回傳錯誤，讓 Lambda 重送事件 |
| 可以使用 | 逾時，以同一個代號再送一次後是 `ok: true` | 成功，有 2 張照片 | 帶那些照片的 `complete` | 沒有錯誤 |
| 可以使用 | 以同一個代號送的兩次都是函式錯誤 | 沒有開始 | 無 | 回傳錯誤，讓 Lambda 重送事件 |
| 永久無效 | `ok: true` | 沒有開始 | `fail` 與 `服務暫時無法解析這篇文章，請稍後再重新提交。` | 沒有錯誤 |
| 暫時讀不到 secret | 沒有呼叫 | 沒有開始 | 無 | 回傳錯誤，讓 Lambda 重送事件 |

#### Scenario: Keep the Go template away from the photo bucket

- **WHEN** 以測試與正式的參數檔分別評估 AI 解析器的模板
- **THEN** Go 函式的環境變數 `JOB_SERVICE_FUNCTION_NAME` 等於匯入的 `<environment>-JobServiceFunctionArn`，沒有 `S3_BUCKET_NAME`；Go 的角色只允許對自己的函式與那個匯入值執行 `lambda:InvokeFunction`；模板沒有任何 S3 動作、儲存桶名稱或 S3 ARN

#### Scenario: Check the Go client against the shared examples

- **GIVEN** `contracts/job/operations.json` 多了一個 Go 測試沒有列出的 `claim` 範例
- **WHEN** 執行 Go 測試
- **THEN** 共用範例的測試失敗，並寫出那個範例的名稱

#### Scenario: Skip the examples that the Go client does not send

- **GIVEN** `contracts/job/operations.json` 有一般任務的範例 `create_regular_new` 與 `claim_regular`，Go 測試把兩個名稱都列為 Go 客戶端不會送出
- **WHEN** 執行 Go 測試
- **THEN** 共用範例的測試通過，兩個範例都不需要列出預期結果
- **AND** 清單裡另有檔案沒有的範例名稱時，共用範例的測試失敗並寫出那個名稱
