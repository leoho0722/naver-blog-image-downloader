# Backend Go AI 解析服務

這個目錄是 AI 照片解析服務，測試與正式兩個環境都有部署（見[部署與發版](#部署與發版)），以一個 Go Lambda 同時扮演兩個角色：

- **提交入口**：處理 HTTP API v2 的 `POST /api/photos/agent`，驗證請求、建立解析任務，再把任務派送給背景 worker。
- **背景 worker**：收到派送事件後認領任務、讀取 Naver 文章並收集候選照片，請 Claude 挑出哪些是正文照片，由 Go 驗證選中的照片，最後把結果寫回 S3。

任務文件存放在 S3 的 `jobs/{job_id}/{job_id}_results.json`，格式與 Python 後端共用，`job_id` 直接使用經驗證的 `Idempotency-Key`（UUID）。Web 前端建立任務後，會透過 Python 後端的狀態查詢讀取同一份文件。

## 程式的分層

所有程式都在同一個 `main` 套件裡，依職責分成幾個檔案。層次名稱和 Python 後端（`apps/backend`）相同：

| 層次 | 檔案 | 說明 |
| --- | --- | --- |
| 入口 | `main.go` | Lambda 入口：依事件種類交給提交入口或背景 worker，並讀取環境變數組出正式的處理器 |
| 入口 | `http.go` | 提交入口的 HTTP 部分：解析與檢查請求、正規化文章網址、組出回應與白話的錯誤說明 |
| 任務 | `submission.go` | 建立任務的規則：同鍵重送、冪等、派送前後的任務寫入，派送失敗時保存為失敗 |
| 任務 | `dispatch.go` | 把任務派送給背景 worker（非同步呼叫 Lambda），並把派送結果分成已確認、確定拒絕、結果不明三類（見[派送結果的三種分類](#派送結果的三種分類)） |
| 擷取 | `worker.go` | 背景 worker：認領任務、在期限內呼叫解析器、把結果寫回任務 |
| 擷取 | `parser.go` | 解析器的設定與整體流程，以及讀文章與驗證照片共用的對外連線工具 |
| 擷取 | `article.go` | 讀取 Naver 文章頁（桌面版找不到時改讀手機版），確認是同一篇文章並取出候選照片 |
| 擷取 | `selection.go` | 請 Claude 從候選照片挑出正文照片，模型無法使用時改用編輯器規則 |
| 擷取 | `verify.go` | 逐張驗證選中的照片的格式與尺寸，可以時改用 w3840 的高畫質版本；單張失敗只略過那一張 |
| 擷取 | `candidates.go` | 從文章 HTML 收集候選照片，整理成交給模型判斷的文字特徵 |
| 擷取 | `secret.go` | 從 Secrets Manager 讀取 Anthropic 金鑰，並分類讀取失敗的原因 |
| 儲存 | `job_store.go` | S3 上的任務文件：讀取，以及帶條件的建立與更新 |
| 共用：紀錄 | `observability.go` | 結構化紀錄與模型用量 |

和 Python 後端的對應：路由層對應「入口」，`jobs/` 對應「任務」，`extraction/` 對應「擷取」，`storage/` 對應「儲存」，`helper.py` 的紀錄函式對應「共用：紀錄」。

`worker.go` 也包含背景 worker 寫回結果時的任務狀態轉換（任務已逾期、解析器無法使用時改存為失敗），目前沒有搬到「任務」層。

## 提交流程

請求：`POST /api/photos/agent`，標頭帶 `Idempotency-Key`（UUID），本文為 `{"blog_url": "<文章網址>"}`，本文上限 16 KiB，且只能有 `blog_url` 一個欄位。

文章網址只接受 `blog.naver.com` 或 `m.blog.naver.com` 的 HTTPS 單篇文章：`/{blogId}/{logNo}`、`PostView.naver`、`PostView.nhn`，或 `/{blogId}?logNo=...`。程式會正規化成 `https://blog.naver.com/{blogId}/{logNo}` 再存入 S3，追蹤參數與片段不參與同鍵比對。

處理順序：

1. 檢查事件格式、路徑與 HTTP 方法；解析器尚未就緒時直接回 503，不建立任務也不派送。解析器尚未就緒指的是初始化時設定有誤，或讀取 Anthropic 金鑰暫時失敗、還沒恢復（見[金鑰讀取](#金鑰讀取)）。
2. 驗證請求本文、文章網址與 `Idempotency-Key`，不合格回 400。
3. 以 S3 條件寫入（`If-None-Match: *`）建立任務。S3 會原子地判斷任務是否已存在，所以同一把 `Idempotency-Key` 同時送達多次，也只有一個請求能建立成功。
4. 建立成功才派送背景事件（Lambda 非同步 Invoke，使用目前執行環境的 invoked ARN，保留呼叫時的 alias）。
5. 派送確認後，以 ETag 條件更新寫入 `dispatch_confirmed_at`，再回 202。

### 回應碼與錯誤訊息

回給呼叫端的 `error` 都是一般使用者看得懂、能照著做的白話說明，不出現 `Idempotency-Key` 等內部用語。沒有受理的技術原因寫在 `submit_rejected` 紀錄的 `reason` 欄位（見[結構化紀錄與用量](#結構化紀錄與用量)）。

| 狀態碼 | 意義 | 回應中的 `error` |
| --- | --- | --- |
| 202 | 任務已受理，回傳 `job_id` 與 `status: processing`。新建立或同一把 key 重送都可能得到 202。 | 無 |
| 400 | 文章網址本身不是支援的單篇文章（網址規則見上方），不建立任務。 | 「請貼上單篇 Naver 部落格文章的網址。」 |
| 400 | 請求格式有問題，不建立任務：`Idempotency-Key` 缺少或格式錯誤、本文過大、本文有未知欄位或無法解碼，或事件格式不是 HTTP API v2 的 2.0 版、事件內容無法轉成 API Gateway 請求。 | 「這次送出的內容無法處理，請重新整理頁面後再試一次。」 |
| 404 | API 路徑不對。 | 「找不到要求的服務，請重新整理頁面後再試一次。」 |
| 405 | 不是 POST。 | 「這個操作目前不支援，請重新整理頁面後再試一次。」 |
| 409 | 這把 `Idempotency-Key` 已綁定其他任務，或綁定的不是 AI 任務。 | 「這次送出與先前的請求衝突，請重新送出一次。」 |
| 409 | 這把 `Idempotency-Key` 已用於另一篇文章。 | 「這次送出與先前另一篇文章的請求衝突，請重新送出一次。」 |
| 503 | 暫時無法處理。可能是解析器尚未就緒、暫時無法讀寫 S3、派送結果不明，或重送時要把已逾期的任務改為失敗卻反覆遇到同時寫入。 | 「服務暫時忙碌，請稍後再試一次。」 |
| 500 | 任務已確定失敗（例如派送被確定拒絕，或重送時發現任務已逾期且從未被受理），回傳已保存的錯誤說明；任務沒有任何可顯示的說明時，回「文章解析失敗，請稍後再重新提交。」。 | 例如「服務暫時無法開始處理這篇文章，請稍後再重新提交。」 |

Web 會自動重試 502、503、504，重試沿用同一次提交的 `Idempotency-Key`，所以不會建立重複任務；Web 不會自動重試 500，並會直接顯示回應中的 `error`。

### 派送結果的三種分類

| 分類 | 情況 | 處理 |
| --- | --- | --- |
| 已確認 | Lambda 回 HTTP 202 | 寫入 `dispatch_confirmed_at`，回 202 |
| 結果不明 | 逾時、沒有回應、限流、函式更新中、服務端錯誤，以及任何無法分類的錯誤 | 任務維持處理中，回 503 |
| 確定拒絕 | 權限不足、函式不存在、請求無效或過大（HTTP 400、403、404、413） | 任務以條件寫入改為 `failed`，回 500 |

判斷只看 SDK 回傳的錯誤代碼與 HTTP 狀態碼，不看錯誤訊息文字；無法判斷時一律當成「結果不明」，避免把可能已送達的任務永久標為失敗。每次派送只呼叫一次 Lambda，刻意停用 SDK 的自動重試；要不要再派送，交給客戶端以同一把 `Idempotency-Key` 重送時決定。派送失敗的原因分類寫在 `dispatch_failure` 紀錄。

### 同鍵重送與重新派送

同一把 `Idempotency-Key` 再次送達時，不會建立第二個任務，而是讀回既有任務：

- 綁定其他文章或不是 AI 任務：回 409。
- 已確認派送，或 worker 已認領：回 202 與原任務 ID，不再派送。
- 已失敗：回 500 與已保存的錯誤說明，不再派送。
- 處理中、未逾期、尚未確認也沒被認領：**重新派送同一個任務**，再依上面的三種分類回應。重複派送是安全的，因為 worker 以 ETag 條件寫入認領，每個任務最多只會啟動一次付費解析。
- 處理中、已逾期、尚未確認也沒被認領：以 ETag 條件寫入改為 `failed`，回 500 與「AI 解析逾時，請重新提交文章。」，不派送；條件寫入競爭時重讀任務，依最新狀態回應，反覆競爭或讀不到任務時回 503。
- 其餘情況（例如沒有受理紀錄卻已不是處理中）：回 503，不派送。

## 任務期限與解析期限

任務期限是**提交後 8 分鐘**：6 分鐘給解析視窗，2 分鐘給非同步事件排隊，總長須小於 Web 的 10 分鐘輪詢上限。期限以 UTC Unix 秒保存在 `expires_at`。

逾期的任務會收斂成 `failed`，說明為「AI 解析逾時，請重新提交文章。」。收斂可能發生在：

- worker 收到事件時任務已逾期：不啟動解析，直接改為 `failed`。
- worker 解析途中或保存結果時發現逾期：不發布照片，改保存 `failed`。
- Python 後端狀態查詢發現逾期：同樣以條件寫入收斂。
- 用同一把 `Idempotency-Key` 重送時，發現任務已逾期且從未被受理：同樣以條件寫入收斂，並直接回 500。

所有寫入都使用 ETag 條件，競爭時會重讀任務，保留別人先寫入的終態，不會互相覆蓋。

**解析期限**：worker 認領任務後，會把解析必須結束的時間定為下面三者中最早的一個，其中「保留時間」是留給保存結果的 20 秒：

- 任務期限 `expires_at` 減保留時間。
- Lambda 執行期限減保留時間。
- 解析器自己的視窗：從開始解析算起 6 分鐘減保留時間，也就是 5 分 40 秒。

提交後很快被認領時，第三項最早；事件排隊較久時，前兩項會讓解析時間更短。認領時已經沒有時間就不啟動解析；解析期限到了之後，不會再開始任何模型呼叫，也不會退回 SmartEditor 圖片規則，任務以失敗收斂。

## 背景 worker

worker 收到事件後（事件只帶 `_worker_type` 與 `job_id`，文章網址一律回 S3 讀取）：

1. 任務已是終態就直接結束；已逾期就改為 `failed`（見上一節）；已被認領也直接結束，所以重複的事件是安全的。
2. 解析器不可用時，依原因分兩種處理，兩種都只在紀錄留下設定錯誤的分類，不含金鑰：
   - **暫時性**（讀取 Anthropic 金鑰失敗，分類 `secret_read_failed`）：先在冷卻時間過後嘗試重讀；仍然讀不到時，任務維持處理中、不認領，worker 回傳錯誤讓 Lambda 重送背景事件，等金鑰讀取恢復後再處理。
   - **永久性**（金鑰、模型名稱或圖片主機設定有誤，secret 讀取被拒絕（分類 `secret_inaccessible`），secret 內容格式錯誤）：不重讀，直接把任務改為 `failed`，說明為「服務暫時無法解析這篇文章，請稍後再重新提交。」，讓使用者盡快看到原因。
3. 以 ETag 條件寫入 `worker_claimed_at` 認領任務，**只有認領成功的事件才會呼叫解析器**。
4. 在解析期限內呼叫解析器（見上一節）。
5. 解析結束後先寫模型呼叫紀錄，再以條件寫入保存結果並寫入任務合計紀錄。任務文件超過 1 MiB 時，會改保存一份小型的 `failed` 文件，說明為「解析出來的照片資料太多，無法保存，請改用照片較少的文章。」，確保之後讀得回來，並寫入 `result_too_large` 紀錄。

解析失敗時，任務的 `errors` 只保存依失敗分類選定的一句固定白話說明，不帶入底層錯誤文字、網址、金鑰或遠端回應內容；分類代號另外寫進 `parse_failed` 紀錄的 `failure_category` 欄位，方便查原因：

| 分類代號 | 情況 | 使用者看到的說明 |
|---|---|---|
| `article_unreadable` | 讀不到文章，或讀到的不是同一篇文章 | 無法讀取這篇文章，請確認網址是否正確，或稍後再試。 |
| `no_body_photo` | 判斷不出哪些候選是正文照片 | 這篇文章找不到可下載的照片，請確認網址是否正確。 |
| `photos_unverifiable` | 選中的照片全部無法驗證 | 文章中的照片暫時無法下載，請稍後再試。 |
| `model_unavailable` | AI 解析服務暫時無法完成 | AI 解析服務暫時無法完成，請稍後再試。 |
| `extraction_deadline` | 解析期限已到 | AI 解析逾時，請重新提交文章。 |
| `other` | 其他尚未歸類的失敗（紀錄等級為 ERROR，值得留意） | AI 解析失敗，請稍後重新提交文章。 |

## 解析流程

由 Go 讀文章、收集候選照片並驗證，Claude 只負責判斷哪些候選是正文照片，不能自行提供網址。每篇文章最多呼叫模型一次。

1. **讀文章**：只連 `blog.naver.com` 與 `m.blog.naver.com`，最多跟隨 4 次重新導向，頁面上限 4 MiB，單次請求逾時 15 秒。先讀桌面版（含 `mainFrame`）；桌面版讀不到、`mainFrame` 有問題或找不到正文時，改讀手機版。最終網址必須仍是同一篇文章，桌面版最終網址屬於其他文章（例如不存在的文章被導到別頁）時直接失敗，不改讀手機版。文章讀不到就失敗，**不呼叫模型**，所以不會產生模型費用。
2. **收集候選**：收集來自核准圖片主機（`IMAGE_HOSTS`）的 HTTPS 圖片，依出現順序從 1 編號，同一個網址重複引用只留第一個。頁面有 SmartEditor 的正文區（`se-main-container`）時只收正文區內的圖片，不限 `se-image-resource`；沒有正文區時（例如舊版編輯器）改收整頁的圖片。圖片來源先取 `data-lazy-src`，沒有再取 `src`；沒有來源、不是 HTTPS 或主機未核准的圖片不會成為候選，也不會被請求。
3. **沒有候選就直接完成**：文章讀到了、正文區也確實有可讀內容，卻沒有任何候選時，以空陣列完成任務，不呼叫模型。
4. **模型挑選**：把候選清單交給模型，請它挑出正文照片。請求使用 structured outputs，要求回答 `{"photo_ids": [...]}`（候選編號，依文章順序），不使用工具，也不送圖片。每個候選只帶文字特徵：編號、是否在正文區、所屬模組類型、class、頁面標示的寬高、圖片主機與檔名、alt、照片說明、前後最近的文字（過長會截短）。清單裡的文字只是待判斷的資料，提示明講不可當成指示。
5. **只驗證選中的候選**：選中的編號依文章順序排列後，才對這些候選驗證網址與尺寸；沒被選中的候選不發出任何請求。
6. **發布**：至少一張通過驗證就以 `completed` 發布，發布的網址一律是 Go 驗證過的網址。

### 模型回應無法使用與退路

下列情況都改用 **SmartEditor 圖片規則**（選取正文區內 class 含 `se-image-resource` 的候選），並在任務合計紀錄標記挑選來源為 `heuristic_fallback`：

- 模型呼叫失敗，包含 SDK 重試用盡，例如 API 回了錯誤（401、429、529 等）或連線失敗。
- 模型回應無法使用：回應不是正常結束、不是只有 `photo_ids` 的 JSON、有不認得的候選編號，或有重複的編號。
- 模型回了空陣列，但規則選得到照片：空答案與規則不一致，視為無法使用。
- 候選超過 200 張：**不呼叫模型**，直接用規則。

模型回了空陣列且規則也選不到任何候選時，雙方都認為沒有正文照片，以空陣列完成，挑選來源仍是 `model`。

改用規則卻也選不到任何候選時（例如舊版編輯器的文章：沒有正文區，規則一張也選不到），任務以 `failed` 發布，說明為「這篇文章找不到可下載的照片，請確認網址是否正確。」（分類 `no_body_photo`）。

模型呼叫遇到暫時性錯誤（HTTP 408、409、429、5xx，含 529 overloaded，以及連線錯誤）時，SDK 最多**重試 2 次**；單次請求上限 30 秒，重試也受解析期限限制。解析期限到了（含模型呼叫途中到期）時**不退回規則**，任務以失敗收斂。

### 照片驗證

1. **逐張驗證**：讀取圖片檔頭確認格式與尺寸（最多讀 1 MiB，不下載整張圖片），支援 JPEG、PNG、GIF 與 **WebP**，寬、高各不超過 30000 像素，總像素不超過 4 億；同時最多驗證 4 張。驗證通過後再嘗試改用 `w3840` 的高畫質版本，只有確認是同一張圖且像素較大時才採用。
2. **單張失敗略過**：選中的照片中，單張的問題（HTTP 錯誤、尺寸無法驗證、被導向未核准的目的地、單張請求逾時）只略過那一張，並在結果 `errors` 記一則「第 N 張照片無法驗證，已略過。」；N 是該照片在**選中照片**中的順序（從 1 起算）。對未核准的目的地不會發出請求。
3. **全部失敗才失敗**：選中的照片全部無法驗證時，任務以 `failed` 發布，說明為「文章中的照片暫時無法下載，請稍後再試。」（分類 `photos_unverifiable`）。
4. **張數**：`total_images` 是選中的照片張數（已驗證加略過），所以等於 `successful_downloads` 加 `failure_downloads`；選中的照片升級後若指向同一張圖，只算一張。

## 結構化紀錄與用量

worker 與提交入口以 JSON 格式把紀錄寫到標準輸出（CloudWatch Logs），每筆一行，用 `event` 欄位區分種類，任務相關的紀錄都帶 `job_id`。紀錄只有數字與分類，不含模型輸出文字、文章內容、照片網址、候選編號或金鑰。

| `event` | 時機 | 主要欄位 |
| --- | --- | --- |
| `model_call` | 每次模型呼叫一筆（每篇文章最多一次）。成功為 info，其他結果為 warn | `job_id`、`call_number`、`http_attempts`（實際送出的 HTTP 請求次數，含 SDK 重試）、`outcome`（`success`、`api_error`、`transport_error`、`unverifiable`）、`http_status`、`api_error_type`（兩者有值才輸出）、`input_tokens`、`output_tokens`、`cache_creation_input_tokens`、`cache_read_input_tokens` |
| `job_summary` | 任務進入終態時一筆 | `job_id`、`terminal_status`、`photo_count`、`failed_photo_count`、`total_input_tokens`、`total_output_tokens`、`total_cache_creation_input_tokens`、`total_cache_read_input_tokens`、`elapsed_seconds`，以及挑選結果的欄位（見下表） |
| `parser_unavailable` | 解析器無法使用時。**暫時性**（`config_error` 為 `secret_read_failed`）：warn，任務維持處理中，回傳錯誤讓 Lambda 重送背景事件。**永久性**（其他分類，包含 `secret_inaccessible`）：error，任務改為失敗，並另有一筆 `job_summary` | `job_id`、`config_error`（設定錯誤的分類） |
| `submit_rejected` | 提交入口沒有受理請求（回 400、404、405、409 或 503）時。依情況為 info 或 warn | `job_id`（已知才有）、`http_status`、`reason`（沒有受理的原因分類）、`detail`（`reason` 為 `invalid_request` 時，說明哪一項驗證沒通過），以及底層錯誤的分類 `error_type`、`error_code`、`error_http_status`（有才輸出） |
| `dispatch_failure` | 背景任務派送失敗時 | `job_id`、`failure_kind`（`rejected` 為 error，任務將保存為失敗；`outcome_unknown` 為 warn，任務維持處理中）、`error_type`、`error_code`、`error_http_status`（有才輸出） |
| `result_too_large` | 解析結果太大、無法保存，改保存失敗任務時（warn） | `job_id`、`image_url_count`、`max_stored_job_bytes` |

`job_summary` 的挑選結果欄位，用來比較模型與 SmartEditor 圖片規則的挑選結果：

| 欄位 | 說明 |
| --- | --- |
| `selection_source` | 發布的照片由誰挑選：`model`（模型，含模型與規則都認為沒有正文照片）或 `heuristic_fallback`（改用 SmartEditor 圖片規則）。沒有挑選照片的任務（逾期、解析器不可用、文章讀不到、沒有候選照片，或解析期限在挑選完成前到期）沒有這個欄位。 |
| `model_selected_count` | 模型選中的張數。模型沒有給出可用回答（呼叫失敗、回應無法使用、候選過多而沒有呼叫）時為 0。 |
| `rule_selected_count` | SmartEditor 圖片規則選中的張數；沒有走到挑選時為 0。 |
| `model_only_count` | 模型選了、規則沒選的張數。 |
| `rule_only_count` | 規則選了、模型沒選的張數。改用規則時模型清單視為空，所以會等於 `rule_selected_count`，要比較兩者的差異時請先篩選 `selection_source = "model"`。 |

後四個欄位一律輸出，沒有時為 0。例如模型選了 23 張，其中 1 張不符合規則，規則選了 22 張：

```json
{"time":"2026-12-01T10:00:00.123456+08:00","level":"INFO","msg":"AI 解析任務已進入終態","event":"job_summary","job_id":"<job_id>","terminal_status":"completed","photo_count":23,"failed_photo_count":0,"total_input_tokens":4000,"total_output_tokens":90,"total_cache_creation_input_tokens":0,"total_cache_read_input_tokens":0,"elapsed_seconds":3.2,"selection_source":"model","model_selected_count":23,"rule_selected_count":22,"model_only_count":1,"rule_only_count":0}
```

（數值為示意。）

`job_id` 就是提交時的 `Idempotency-Key`。要查某個任務的 token 用量與挑選結果，可在 CloudWatch Logs Insights 依 `job_id` 查詢：

```text
fields @timestamp, event, call_number, http_attempts, outcome, input_tokens, output_tokens, total_input_tokens, total_output_tokens, selection_source, model_selected_count, rule_selected_count, model_only_count, rule_only_count
| filter job_id = "<job_id>"
| sort @timestamp asc
```

`model_call` 是每次呼叫的用量，`job_summary` 的 `total_*` 是該任務所有呼叫的合計。逾期、解析器不可用、文章讀不到或候選過多而沒有呼叫模型的任務，合計為 0。每篇文章的模型費用，可由 `total_*` 乘上模型單價得出。

## 相依套件

模型呼叫使用 Anthropic 官方 Go SDK：`github.com/anthropics/anthropic-sdk-go/v2`（版本見 `go.mod`）。其他主要相依套件有 AWS SDK for Go v2（S3、Lambda、Secrets Manager）、`golang.org/x/net/html`（解析文章 HTML）與 `golang.org/x/image/webp`（WebP 圖片）。

## 環境變數

| 名稱 | 說明 |
| --- | --- |
| `S3_BUCKET_NAME` | 必要。任務文件所在的 S3 儲存桶。缺少時初始化失敗，之後每個提交請求都回 503，不會嘗試使用預設儲存桶。 |
| `ANTHROPIC_SECRET_ARN` | 部署時必要。存放 Anthropic 金鑰的 Secrets Manager secret 完整 ARN；secret 內容須是 JSON 物件，且 `ANTHROPIC_API_KEY` 欄位是非空白文字。讀取方式見[金鑰讀取](#金鑰讀取)。讀不到時**不會**退回使用環境變數裡的金鑰。金鑰本身不放進函式設定。 |
| `ANTHROPIC_MODEL` | 必要。Anthropic 模型名稱，只接受英數字、`.`、`_`、`-`，且以英數字開頭，長度最多 128。 |
| `IMAGE_HOSTS` | 必要。核准的圖片主機，以逗號分隔，目前只接受 `postfiles.pstatic.net`、`mblogthumb-phinf.pstatic.net` 與 `blogfiles.pstatic.net` 三個主機；不可空白、重複，或含連接埠與萬用字元。Python 的打包 worker（在打包服務函式）也讀同名的環境變數。 |
| `ANTHROPIC_API_KEY` | **僅供本機替身測試使用**，直接放金鑰。只有沒設 `ANTHROPIC_SECRET_ARN` 時才會讀取；部署的函式設定不會有它。 |

AWS 憑證使用 Lambda 執行角色提供的預設憑證鏈，程式不含靜態憑證。

### 金鑰讀取

Lambda 初始化時會向 Secrets Manager 讀取一次金鑰（每次讀取最多等 5 秒），讀到的金鑰只存在記憶體中。讀取結果分兩種：

- **暫時性失敗**（分類 `secret_read_failed`）：讀取呼叫失敗，而且 AWS 沒有回傳下面列出的拒絕錯誤代碼，包含逾時、限流（`ThrottlingException`）、服務端錯誤（`InternalServiceError`）、連線中斷與無法辨識的錯誤，稍後重讀可能就成功。不會把失敗結果留在整個執行環境裡。冷卻 30 秒後，下一次請求（提交入口的就緒檢查或背景事件）會重新讀取，讀取成功才建立解析器並保存；冷卻期間的請求不會再碰 Secrets Manager。重讀成功前，提交入口回 503，背景事件則讓任務維持處理中並回傳錯誤等待重送（見[背景 worker](#背景-worker)）。
- **永久性設定錯誤**：重讀也不會改變結果，所以不會重讀；背景事件會把任務改為失敗。包含：
  - **secret 讀取被拒絕**（分類 `secret_inaccessible`）：程式依 AWS 回傳的錯誤代碼判斷，權限不足（`AccessDeniedException`）、找不到 secret（`ResourceNotFoundException`）、參數或請求有誤（`InvalidParameterException`、`InvalidRequestException`）、解密失敗（`DecryptionFailure`）都屬於這一類，白話說就是 Lambda 角色無法讀取或找不到這個 secret，要修正 ARN 或角色權限後，讓新的執行環境重新讀取才會恢復。
  - secret 內容格式不符（`secret_invalid`）、模型名稱不合規則、圖片主機清單錯誤、沒有金鑰等其他設定錯誤。

金鑰讀取成功後就不再重讀，所以輪替金鑰時，用 `put-secret-value` 更新同一個 secret，之後新建立的執行環境才會讀到新值。

## 工具鏈與本機驗證

Dockerfile 使用 Go 1.27.4 建置 Linux Lambda 執行檔，並依 Docker BuildKit 目標架構（`TARGETARCH`）產生 amd64 或 arm64 映像；部署時（Deploy Test 與 Backend Go CD）一律以 `--platform linux/amd64` 建置，與函式的 `x86_64` 架構一致，並關閉 provenance 與 SBOM（Lambda 只接受單一映像的 manifest，不接受 manifest list）。版號放在 `apps/backend-go/VERSION`，不影響執行檔。

在 `apps/backend-go/` 執行：

```bash
gofmt -l .               # 必須沒有任何輸出
go vet ./...
go test -race -count=1 ./...
```

測試使用替身與本機伺服器，不需要真實的 Anthropic 金鑰或 AWS 帳號，涵蓋提交與回應碼、S3 任務狀態、背景派送、條件認領、逾期收斂、解析流程、模型與規則的挑選差異、結構化紀錄與金鑰讀取。測試會讀取 repo 根目錄 `contracts/job/` 的共用任務案例 `../../contracts/job/cases.json`（Python 後端也讀取它），以及 `../../infra/` 的 CloudFormation 模板（`infra_contract_test.go` 只核對 Go 常數與模板字面值一致）。這些檢查也由 `.github/workflows/backend-go-ci.yml` 在 CI 執行。

### 測試範圍與 `infra/contract` 的分工

模板的檢查依性質分兩處，避免同一件事檢查兩次，也避免 Go Lambda 的測試套件去解析整份模板的結構：

| 檢查 | 位置 | 由哪個 CI 執行 |
| --- | --- | --- |
| Go 常數與模板字面值的一致性：API 模板的 AI 路由與呼叫權限路徑等於 `agentPhotoPath`、模型名稱符合 Go 的規則、Go 函式的環境變數只有 `ANTHROPIC_SECRET_ARN` 而沒有 `ANTHROPIC_API_KEY`、兩份模板（`infra/photo-resources.yaml`、`infra/ai-parser.yaml`）的圖片主機清單等於 Go 的核准清單 | `apps/backend-go/infra_contract_test.go` | Backend Go CI |
| AI 解析器模板 `infra/ai-parser.yaml` 的結構不變量：Go 角色只對單一 secret 授權、刪除政策分類、export 名稱、權限邊界、環境變數與固定值 | `infra/contract/aiparser` | Backend Go CI |
| photo-resources 模板（`infra/photo-resources.yaml`）的結構不變量：不含 Go 資源、刪除政策分類、自呼叫權限、export 名稱、正式環境沒有公開入口 | `infra/contract/shared` | Backend CI 的模板檢查 job |
| 平台的 API Gateway 模板（`infra/platform/api-gateway.yaml`）的結構不變量：AI 路由、整合與呼叫權限在測試與正式兩個環境一律建立（沒有開關）、刪除政策分類、匯入的名稱都有對應的 export、正式環境沒有公開入口 | `infra/contract/platform` | Platform CI 的 `contract-tests` job |
| 帳戶基礎模板 `infra/account-bootstrap.yaml` 的信任與權限範圍，以及模板與參數檔不含帳號 ID | `infra/contract/account` | Infra CI |
| workflow 的結構：觸發條件、來源條件、權限分配、concurrency、映像標籤格式、每次部署都傳入參數檔，以及 Backend Go CD 的版號檔、略過、與 Python、平台兩條發版線互不重疊 | `infra/contract/workflows` | Infra CI |

在 repo 根目錄可以這樣在本機執行 `infra/contract`：

```bash
cd infra/contract
go test -race -count=1 ./...
```

## 部署與發版

兩個環境共用同一份 AI 解析器模板（`infra/ai-parser.yaml`），以參數 `Environment` 區分；API 的 `POST /api/photos/agent` 路由、整合與呼叫權限在兩個環境都有（沒有開關，由 `infra/platform/api-gateway.yaml` 一律建立）。

### 測試環境的部署

測試環境由手動觸發的 **Deploy Test** workflow（`.github/workflows/deploy-test.yml`）部署：輸入要部署的分支或 commit，workflow 以該 commit 建置 Go 與 Python 映像，再以 `main` 上的模板與參數檔依序更新 `test-photo-resources`、`test-ai-parser` 與 `test-api-gateway`；Anthropic secret 與測試 Web 來源是受保護的值，不經過這個 workflow，由 stack 沿用前值。合併到 `main` 不會部署測試環境。

測試環境的首次建立、受保護值的給定方式、金鑰輪替與其他操作，請見 [`infra/README.md`](../../infra/README.md)。測試的 AI 費用由整個 stage 的節流限制。

### 正式環境的部署：Backend Go CD

Go 有自己的版號與正式部署流程，和 Python 後端各自獨立：

- **版號**：`apps/backend-go/VERSION`，純文字，只有一行 X.Y.Z（第一個發布的版本是 `1.0.1`）。Go 程式、AI 解析器模板（`infra/ai-parser.yaml`）或它的正式參數檔（`infra/params/prod-ai-parser.json`）有變動，都要 bump 這個版號才會部署；新功能或行為變更 bump minor，bug 修正 bump patch（規則見根目錄的 `CLAUDE.md`）。
- **流程**：合併到 `main` 後，Backend Go CI 成功會觸發 **Backend Go CD**（`.github/workflows/backend-go-cd.yml`）：在沒有 AWS 權限的 job 以 `apps/backend-go/Dockerfile` 建置 `linux/amd64` 映像，推送到正式 Go ECR repository（標籤 `<版號>-<commit 前 12 碼>`），以 GitHub OIDC 取得正式部署角色，經正式 CloudFormation 執行角色更新 `prod-ai-parser`（傳入 `infra/params/prod-ai-parser.json` 與以 digest 指定的 `GoImageUri`），更新成功後才在部署的 commit 上建立 `backend-go-v<版號>` tag 與 Release。更新失敗時 CloudFormation 回滾，Backend Go CD 失敗，不建立 tag 與 Release。
- **版號已發布時略過，不是失敗**：只改 Go 程式、模板或正式參數檔、沒有 bump 版號的合併，Backend Go CD 不建置、不更新任何 stack，只輸出 notice，逐一註明自上一個 Go tag 以來 `apps/backend-go`、`infra/ai-parser.yaml` 與 `infra/params/prod-ai-parser.json` 各自有沒有變更（每個路徑一行）；有變更代表還沒部署，要 bump 版號才會套用。Backend Go CD 先檢查 tag：tag 已存在就略過，不比對 `main` 宣告的版號；tag 不存在才要求版號等於 `main` 宣告的版號，不相等時失敗（避免較舊的 commit 在較新的版本之後才部署）。
- **與 Python、平台互相獨立**：Backend Go CD 只更新 `prod-ai-parser`，不更新 `prod-photo-resources`（由 Backend CD 負責）與 `prod-api-gateway`（由 Platform CD 負責）；Python 發版（Backend CD）與平台發版（Platform CD）也不會重新部署 Go。三條發版線（Python、Go、平台）共用同一個可重複使用的部署 workflow（`.github/workflows/deploy-component.yml`），保護措施相同（只部署 `main` 上由 push 觸發的 commit、版號必須等於 `main` 宣告的版號、部署 job 不執行該 commit 的腳本等）。同一次合併同時改到發版線之間互相依賴的檔案時，先發提供 export 或讀取資料的一方（規則見 [`infra/README.md`](../../infra/README.md) 的「三條發版線的部署順序」）。
- **正式 secret**：Anthropic 金鑰放在使用者在 Secrets Manager 建立的正式 secret，名稱在 `prod/` 之下，內容是 JSON，頂層欄位是 `ANTHROPIC_API_KEY`（與測試 secret 相同）。secret 的 ARN 含帳號 ID，不寫進 repo 或 GitHub：只在本機第一次建立 `prod-ai-parser` 時給定，之後 Backend Go CD 的更新不傳它，沿用 stack 上的現值。
- **首次建立 `prod-ai-parser`** 與其他正式操作（緊急回復、金鑰輪替）見 [`infra/README.md`](../../infra/README.md)。

### AI 費用的緊急關閉

正式 AI 路由有節流（每秒 2 個請求、突發 5 個，只限這一條路由），但沒有總量上限；建議同時在 Anthropic Console 設定用量上限（Anthropic 帳戶的設定，不在 repo）。需要立刻停止 AI 解析時：

1. **立即止血（stack 外的手動變更，立刻生效、不需要發版）**：由使用者決定，或在使用者同意後，以暫時啟用的 `naver-prod-deployer` 執行。AI 提交會被節流而失敗，不會呼叫模型；Python 路由不受影響。依下面四項處理，完整指令與詳細原因見 [`infra/README.md`](../../infra/README.md) 的「AI 費用的緊急關閉」。

   - **已驗證的做法**：把正式 Go 函式的保留並行數設為 0，Lambda 一律節流這個函式的呼叫：

     ```bash
     aws lambda put-function-concurrency \
       --function-name prod-ai-parser-go-photo-parser \
       --reserved-concurrent-executions 0
     ```

     演練結果（2026-12-03 的上線驗收，已成功）：帳戶的 Lambda 並行上限雖然只有 10，仍允許把保留並行數設為 0；設為 0 之後 AI 請求回 HTTP 503（被 Lambda 節流，不會呼叫模型），Python 路由維持正常。

   - **備案（尚未實測）**：只在上面的做法失敗時才使用。改以 `aws apigatewayv2 update-stage` 把正式 stage 中 AI 路由的節流暫時設為每秒 0 個請求、突發 0；預期 AI 提交一律回 HTTP 429，但 API Gateway 是否接受 0 尚未確認。

   - **恢復與確認**：
     - 保留並行數（已驗證的做法）：以 `delete-function-concurrency` 移除設定，再以 `get-function-concurrency` 確認沒有殘留（回應裡不應該再有 `ReservedConcurrentExecutions`；演練時恢復後沒有輸出）：

       ```bash
       aws lambda delete-function-concurrency --function-name prod-ai-parser-go-photo-parser
       aws lambda get-function-concurrency --function-name prod-ai-parser-go-photo-parser
       ```

     - 模板沒有設定保留並行數，漂移偵測看不到這個屬性，所以恢復一定要自己確認。
     - 備案：恢復一律以 `update-stage` 把節流設回模板的值（每秒 2 個請求、突發 5 個，詳細指標與 stage 預設相同），以 `aws apigatewayv2 get-stage` 確認與模板相同，再對 `prod-api-gateway` 做漂移偵測確認沒有差異。
     - **CD 不會自動恢復**：CloudFormation 只更新模板中屬性有變的資源，模板沒有變更時重新部署只會得到空的變更集，有發版也不會恢復（只有 `ApiStage` 本身的設定在模板中改變時才會重新套用 stage 的設定），所以不要期待 CD 自動恢復，也不必因此凍結其他發版。

   - **所需權限**：`lambda:PutFunctionConcurrency`、`lambda:DeleteFunctionConcurrency`、`apigateway:PATCH` 都來自上線 AI 解析時新增的 `NaverProdDeployerPolicy` 版本；兩個 Lambda 權限已在演練中確認足夠，備案的 `apigateway:PATCH` 尚未實測。

2. **長期關閉**：AI 路由沒有開關，要修改 `infra/platform/api-gateway.yaml` 移除 AI 路由、整合與呼叫權限，經 PR 並 bump 平台版號（`infra/platform/VERSION`）由 Platform CD 部署；不要移除打包服務函式（`PackagerFunction`）的 `IMAGE_HOSTS`（在 `infra/photo-resources.yaml`），所有打包（含一般任務）都要用它，移除會讓每一次打包都失敗；同時發布 Web 版本，移除網站的「使用 AI 解析」開關。在那之前，立即止血的設定維持不動。
