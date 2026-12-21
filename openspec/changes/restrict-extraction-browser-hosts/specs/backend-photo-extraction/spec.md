## ADDED Requirements

### Requirement: 擷取用的瀏覽器只連得到 Naver 的主機

擷取 worker 啟動的瀏覽器 SHALL 只連得到核准網域的主機。核准網域是 `naver.com` 與 `pstatic.net`，含它們的所有子網域；主機名稱不分大小寫。其他主機 SHALL NOT 收到這個瀏覽器的任何請求，包括名稱只有一部分和核准網域相同的主機、結尾帶句點的主機名稱，以及任何 IP 位址。

這個限制 SHALL 適用於瀏覽器發出的每一種請求：開啟文章頁面、HTTP 重新導向的每一跳、meta refresh、頁面程式觸發的導覽、iframe、圖片與程式這類子資源、WebSocket，以及 WebRTC。限制 SHALL 從瀏覽器啟動時就生效，SHALL NOT 能以環境變數或任務內容放寬。瀏覽器啟動參數與程式判斷主機是否核准時，SHALL 使用同一份核准網域清單。

iframe 或子資源因為這個限制而載入失敗時，擷取結果的照片網址、順序、張數與錯誤清單 SHALL 和它們載入成功時相同。

#### Scenario: 外部主機收不到瀏覽器的請求

- **GIVEN** 核准主機 `blog.naver.com` 上的頁面以表列的方式前往外部主機 `external.test`，而且沒有這個限制時 `external.test` 連得到
- **WHEN** 擷取函式以真實的瀏覽器開啟這個頁面
- **THEN** `external.test` 收到的請求數是 0

##### Example: 前往外部主機的方式

| 頁面前往外部主機的方式 |
| --- |
| 頁面本身回 HTTP 302，`Location` 是外部主機 |
| 頁面本身回 HTTP 302 到核准主機的另一頁，那一頁再回 302 到外部主機 |
| 頁面以 `<meta http-equiv="refresh">` 前往外部主機 |
| 頁面的程式設定 `location.href` 為外部主機 |
| iframe 的網址是外部主機 |
| iframe 的網址是核准主機，回 HTTP 302 到外部主機 |
| 圖片的網址是外部主機 |
| 頁面的程式以 WebSocket 連到外部主機 |
| 頁面的程式以 WebRTC 向外部主機的 IP 位址送 UDP 封包 |

#### Scenario: 判斷主機是否核准

- **WHEN** 程式判斷表列的主機是否核准
- **THEN** 結果如表列

##### Example: 主機與判斷結果

| 主機 | 是否核准 |
| --- | --- |
| `naver.com` | 是 |
| `blog.naver.com` | 是 |
| `BLOG.NAVER.COM` | 是 |
| `a.b.naver.com` | 是 |
| `pstatic.net` | 是 |
| `postfiles.pstatic.net` | 是 |
| `evilnaver.com` | 否 |
| `naver.com.evil.test` | 否 |
| `navercorp.com` | 否 |
| `blog.naver.com.`（結尾帶句點） | 否 |
| `169.254.169.254` | 否 |
| `127.0.0.1` | 否 |
| `::1` | 否 |
| `localhost` | 否 |
| 空字串 | 否 |

#### Scenario: 外部小工具被擋時照常取得照片

- **GIVEN** 文章頁面有 `iframe#mainFrame`，裡面有兩個帶網址的圖片元素，頁面另有一個網址是 `external.test` 的 iframe
- **WHEN** 擷取函式以真實的瀏覽器開啟這篇文章
- **THEN** `image_urls` 依文章順序有兩個照片網址，`total_images` 是 2、`failure_downloads` 是 0、`errors` 是空的，而且 `external.test` 收到的請求數是 0

### Requirement: 被擋下的導覽留下紀錄，文章頁面離開 Naver 時以固定說明失敗

這個需求說的「導覽」是瀏覽器載入一份文件的請求，不論是在文章頁面的最上層框架、iframe 還是另開的視窗；「被擋下」是指它的主機不在需求「擷取用的瀏覽器只連得到 Naver 的主機」的核准網域。

文章頁面最上層框架的導覽被擋下、這次擷取沒有取得任何照片網址，而且文章沒有被判定為不存在時，擷取結果 SHALL 是 `total_images: 0`、`successful_downloads: 0`、`failure_downloads: 0`、`image_urls: []` 與 `errors: ["文章頁面轉往 Naver 以外的網站，無法擷取照片。"]`，SHALL NOT 帶有瀏覽器的錯誤訊息。已經取得照片網址時，擷取結果 SHALL 不受被擋下的導覽影響。

一次擷取有任何導覽被擋下時，擷取 worker SHALL 在瀏覽器關閉之後以 `helper.log_event` 印出剛好一行紀錄，不受 `DEBUG_MODE` 影響；沒有導覽被擋下時 SHALL NOT 印出這行紀錄，只有子資源被擋下時也一樣。紀錄 SHALL 剛好有這四個欄位：

- `event`：字串 `extraction_navigation_blocked`。
- `job_id`：這次擷取的任務 ID。
- `main_frame`：文章頁面最上層框架的導覽曾被擋下時是 `true`，否則是 `false`。
- `hosts`：被擋下的導覽的主機名稱，去除重複，依第一次出現的順序，最多 5 個；SHALL NOT 含有網址的路徑、查詢字串或帳密。

處理被擋下的導覽時發生的錯誤 SHALL NOT 改變擷取結果。

#### Scenario: 文章頁面離開 Naver 而沒有照片

- **GIVEN** 文章頁面以表列的方式前往外部主機 `external.test`，擷取沒有取得任何照片網址
- **WHEN** 擷取函式開啟這篇文章
- **THEN** 三個張數都是 0、`image_urls` 是空的，`errors` 剛好是 `["文章頁面轉往 Naver 以外的網站，無法擷取照片。"]`，標準輸出剛好有一行 `extraction_navigation_blocked`，其中 `main_frame` 是 `true`、`hosts` 是 `["external.test"]`

##### Example: 離開 Naver 的時機

| 離開的方式 | 沒有這個需求時的錯誤 |
| --- | --- |
| 開啟文章時就回 HTTP 302 到外部主機 | 瀏覽器的 `net::ERR_NAME_NOT_RESOLVED` 訊息 |
| 頁面載入之後、圖片出現之前，由程式前往外部主機 | `等待圖片元素超時` |

#### Scenario: 已取得照片時結果不變

- **GIVEN** 擷取讀到兩個帶網址的圖片元素，這次擷取中最上層框架的一次導覽被擋下
- **WHEN** 擷取結束
- **THEN** `image_urls` 有兩個照片網址、`errors` 是空的，標準輸出剛好有一行 `extraction_navigation_blocked`，其中 `main_frame` 是 `true`

#### Scenario: 每次擷取最多一行紀錄

- **GIVEN** 任務 ID 是 `00000000-0000-4000-8000-000000000011`，擷取讀到兩個帶網址的圖片元素，期間被擋下的請求如表列
- **WHEN** 擷取結束
- **THEN** 標準輸出的 `extraction_navigation_blocked` 紀錄如表列，有紀錄時 `job_id` 是這個任務 ID，而且沒有表列以外的欄位

##### Example: 被擋下的請求與紀錄

| 被擋下的請求 | 紀錄 |
| --- | --- |
| 沒有 | 沒有 |
| 只有圖片 `https://external.test/a.jpg` | 沒有 |
| iframe 前往 `https://widget.test/w?id=1` 共 5 次 | 一行，`main_frame: false`、`hosts: ["widget.test"]` |
| iframe 依序前往 `h1.test` 到 `h7.test` | 一行，`main_frame: false`、`hosts` 是 `h1.test` 到 `h5.test` |
| 一次導覽讀不到所屬的框架，主機是 `external.test` | 一行，`main_frame: false`、`hosts: ["external.test"]` |

### Requirement: 一般任務只從這篇文章的頁面讀取照片

擷取函式從 `iframe#mainFrame` 讀取圖片元素，沒有這個 iframe 時從最上層框架讀取。讀取的當下，這個框架的網址經 `blog_url.normalize_blog_url` 整理之後 SHALL 等於這次開啟的正規網址；不相等時 SHALL NOT 採用框架裡的任何照片。

擷取沒有取得照片時，SHALL 依下面的順序決定結果，取第一個符合的：

1. 有 `photo-jobs` 需求「不存在的文章以文章不存在的失敗結束」列出的證據：擷取結果是那個需求規定的結果。瀏覽器跳出過含有刪除說明的提示視窗，而且要讀取的框架已經離開這篇文章，或框架的內容含有刪除說明時，也算 Naver 在這篇文章顯示了刪除說明。框架仍是這篇文章的內容時 SHALL NOT 算，那段說明來自頁面裡的其他框架。
2. 文章頁面最上層框架的導覽被擋下：依需求「被擋下的導覽留下紀錄，文章頁面離開 Naver 時以固定說明失敗」。
3. 要讀取的框架已經不是這篇文章，例如 Naver 把不公開的文章帶到文章列表：三個張數都是 0、`image_urls` 是空的、`errors` 剛好是 `["無法讀取這篇文章，請確認網址是否正確，或稍後再試。"]`，沒有 `failure_category`。
4. 其他情況：和這個需求加入之前相同，例如 `["等待圖片元素超時"]`。

開始等待圖片元素之前已經有第 1 項的證據時，擷取函式 SHALL NOT 等待圖片元素。頁面跳出的提示視窗 SHALL 一律關閉，不論內容是什麼；處理提示視窗或頁面回應時發生的錯誤 SHALL NOT 改變擷取結果。

#### Scenario: 不採用文章列表的照片

- **GIVEN** 文章頁面有 `iframe#mainFrame`，它載入 `/PostView.naver` 之後如表列，再把框架帶到同一個部落格的 `/PostList.naver`，那一頁有 3 個帶網址的圖片元素
- **WHEN** 擷取函式以真實的瀏覽器開啟這篇文章
- **THEN** `image_urls` 是空的，三個張數都是 0，`errors` 與 `failure_category` 如表列

##### Example: 框架離開這篇文章的原因

| `/PostView.naver` 的回應 | `errors` | `failure_category` |
| --- | --- | --- |
| 404，跳出刪除說明 | `["找不到這篇文章，可能已被刪除，或網址有誤。"]` | `article_not_found` |
| 200，跳出 `비공개 글 입니다.`（意思是「不公開的文章」） | `["無法讀取這篇文章，請確認網址是否正確，或稍後再試。"]` | 沒有 |

#### Scenario: 文章頁面本身就是不存在的證據

- **GIVEN** 文章頁面沒有 `iframe#mainFrame`，回應如表列
- **WHEN** 擷取函式以真實的瀏覽器開啟這篇文章
- **THEN** `failure_category` 是 `article_not_found`，`errors` 是 `["找不到這篇文章，可能已被刪除，或網址有誤。"]`，而且沒有等待圖片元素

##### Example: 文章頁面的回應

| 狀態碼 | 內容 |
| --- | --- |
| 404 | Naver 的錯誤頁 |
| 200 | 跳出刪除說明，再前往 `https://section.blog.naver.com` |

#### Scenario: 嵌入的另一篇文章已刪除時照常讀取

- **GIVEN** 文章頁面的 `iframe#mainFrame` 停在這篇文章的 `/PostView.naver`，裡面有 2 個帶網址的圖片元素，以及一個指向另一篇文章 `/PostView.naver?blogId=user&logNo=2` 的 iframe；那一篇已刪除，回 200 並跳出刪除說明
- **WHEN** 擷取函式以真實的瀏覽器開啟這篇文章
- **THEN** `image_urls` 依文章順序有這 2 個照片網址，`errors` 是空的，結果沒有 `failure_category`

#### Scenario: 正常文章照常讀取

- **GIVEN** 文章頁面有 `iframe#mainFrame`，它停在 `/PostView.naver?blogId=user&logNo=1&redirect=Dlog`，裡面有 2 個帶網址的圖片元素；這次開啟的正規網址是 `https://blog.naver.com/user/1`
- **WHEN** 擷取函式開啟這篇文章
- **THEN** `image_urls` 依文章順序有這 2 個照片網址，`errors` 是空的，結果沒有 `failure_category`

## MODIFIED Requirements

### Requirement: Python opens only Naver blog URLs

Python SHALL 以同一個函式 `blog_url.normalize_blog_url` 決定 `blog_url` 能不能開啟，提交擷取與擷取 worker 共用它。這個函式 SHALL 實作 `photo-jobs` 需求「Photo jobs accept only single Naver blog article URLs」的文章網址檢查與正規網址；可以接受的值 SHALL 回傳正規網址，其他任何值 SHALL 回傳 `None`；任何輸入都 SHALL NOT 拋出例外，包括不是字串的值與含有落單代理字元的字串，這兩種 SHALL 拒絕。

這個需求 SHALL 規範擷取 worker 要瀏覽器第一個開啟的網址：worker SHALL 開啟 `normalize_blog_url` 對它認領的任務的 `blog_url` 回傳的正規網址，SHALL NOT 使用 worker 事件帶的任何 `blog_url`，開啟之前也 SHALL NOT 以其他方式改寫網址。頁面開啟之後的重新導向、重新整理與導覽能連到哪些主機，SHALL 依需求「擷取用的瀏覽器只連得到 Naver 的主機」。

需求「Extraction worker publishes the job result」的擷取 worker 認領了完成期限還沒過的任務，而任務的 `blog_url` 沒有通過檢查時，worker SHALL NOT 啟動瀏覽器或擷取；SHALL 以 `helper.log_event` 印出剛好一行紀錄，不論 `DEBUG_MODE` 的值，內容是 JSON 物件 `{"event": "extraction_rejected", "job_id": <job_id>, "reason": "blog_url_not_allowed"}`；SHALL 送出帶 `result: {"error": "請貼上單篇 Naver 部落格文章的網址。"}` 的 `fail`，並保存收集到的 log，兩者都照那個需求的規定。worker 沒有從 `claim` 拿回任務，或認領之後完成期限已經過了，不論 `blog_url` 是什麼，SHALL 照那個需求的規定處理任務。

#### Scenario: Refuse a stored blog URL that is not a single Naver blog article

- **GIVEN** 已保存的 `processing` 任務，期限晚於這次呼叫的結束時間，`blog_url` 如表列
- **WHEN** 擷取 worker 處理帶有這個 `job_id` 的事件
- **THEN** 沒有啟動瀏覽器或擷取，任務是 `failed`，`result` 是 `{"error": "請貼上單篇 Naver 部落格文章的網址。"}`，`jobs/{job_id}/{job_id}_logs.json` 已保存，標準輸出剛好有一行 `extraction_rejected`，帶這個 `job_id` 與 `reason: "blog_url_not_allowed"`

##### Example: blog URLs the worker refuses

| 保存的 `blog_url` | 原因 |
| --- | --- |
| `https://example.com/` | 不是 Naver 部落格的主機 |
| `https://blog.naver.com/user` | 部落格首頁，由 change `01-share-job-submission-rules` 之前接受的提交保存 |

#### Scenario: Open the desktop article page for any accepted spelling

- **GIVEN** 已保存的 `processing` 任務，期限晚於這次呼叫的結束時間，`blog_url` 如表列
- **WHEN** 擷取 worker 處理帶有這個 `job_id` 的事件
- **THEN** 瀏覽器第一個被要求開啟的是表列的網址

##### Example: URLs the browser opens

| 保存的 `blog_url` | 瀏覽器開啟的網址 |
| --- | --- |
| `https://blog.naver.com/user/1` | `https://blog.naver.com/user/1` |
| `https://m.blog.naver.com/user/1` | `https://blog.naver.com/user/1` |
| `HTTPS://M.BLOG.NAVER.COM/user/1` | `https://blog.naver.com/user/1` |
| `https://m.blog.naver.com/PostView.naver?blogId=user&logNo=1` | `https://blog.naver.com/user/1` |

#### Scenario: Skip a settled job before checking its blog URL

- **GIVEN** 已保存的 `completed` 任務，`blog_url` 是 `https://example.com/`
- **WHEN** 擷取 worker 處理帶有這個 `job_id` 的事件
- **THEN** 沒有啟動擷取，任務文件不變，標準輸出剛好有一行 `extraction_skipped`，帶 `reason: "job_not_processing"`，而且沒有印出 `extraction_rejected`

#### Scenario: Check a blog URL without raising

- **WHEN** `normalize_blog_url` 收到表列的值
- **THEN** 回傳表列的結果，而且不拋出例外

##### Example: check results

| 輸入 | 結果 |
| ----- | ------ |
| `"https://blog.naver.com/user/1"` | `"https://blog.naver.com/user/1"` |
| `" https://m.blog.naver.com/user/1 "` | `"https://blog.naver.com/user/1"` |
| `"https://blog.naver.com:/user/1"`（有冒號、沒有連接埠號碼） | `None` |
| `"https://blog.naver.com:abc/user/1"` | `None` |
| `"https://[blog.naver.com/user/1"` | `None` |
| `"https://blog.naver.com/user/1?q=\ud800"`（落單的代理字元） | `None` |
| `None` | `None` |
| `["https://blog.naver.com/user/1"]` | `None` |
| `b"https://blog.naver.com/user/1"` | `None` |

### Requirement: The job status route reports the stored regular job

`GET /api/jobs/{job_id}` 由任務服務依 `backend-job-service` 需求「The job service answers the job status route」回應，對沒有 `parser: "ai"` 標記的任務 SHALL 回傳保存的狀態。它 SHALL NOT 寫入 S3，唯一的例外是依需求「Regular jobs end at their deadline」把逾期的一般任務標成 `failed`，這時回應 SHALL 是寫入之後的任務。

- `processing` 的任務，`expires_at` 是還沒過的整數：SHALL 回 HTTP 200，帶 `job_id` 與 `status`；保存的結果是 `null` 時不帶 `result`。
- `processing` 的任務，`expires_at` 缺少、不是整數或是布林值：SHALL 回 HTTP 500 與 `{"error": "任務資料格式錯誤，無法查詢狀態。"}`，沒有其他欄位，而且 SHALL NOT 寫入任務，如需求「Regular jobs end at their deadline」所述。
- `completed` 的任務：SHALL 回 HTTP 200，帶 `job_id`、`status` 與保存的 `result`。
- `failed` 的任務，保存的 `result.failure_category` 是 `article_not_found`：SHALL 回 HTTP 404，帶 `job_id`、`status`、保存的 `result` 與 `error`。
- 其他 `failed` 的任務：SHALL 回 HTTP 500，帶 `job_id`、`status` 與保存的 `result`。

條件寫入連續 3 次失敗，而且最後一次之後讀到的任務仍然逾期時，路由 SHALL 回 HTTP 503 與 `{"error": "任務狀態更新發生競爭，請稍後重試。"}`。`pathParameters.job_id` 缺少、不是字串或是空字串的請求 SHALL 回 HTTP 400 與 `{"error": "缺少 job_id 參數"}`；S3 回報任務文件不存在（`NoSuchKey`）的 `job_id` SHALL 回 HTTP 404 與 `{"error": "任務不存在"}`。讀取任務時的其他 S3 錯誤，例如 `AccessDenied`，SHALL NOT 當成任務不存在；SHALL 讓任務服務的這次呼叫以函式錯誤結束。

#### Scenario: Query a stored regular job

- **GIVEN** 保存的一般任務如表列，期限還沒過
- **WHEN** 用戶端送出這個任務的 `GET /api/jobs/{job_id}`
- **THEN** 回應的狀態碼與內容如表列，而且沒有寫入 S3

##### Example: stored states

說明 M 是 `找不到這篇文章，可能已被刪除，或網址有誤。`。

| 保存的狀態 | 保存的結果 | HTTP 狀態碼 | 回應內容 |
| ------------- | ------------- | ----------- | ------------- |
| `processing` | `null` | 200 | `job_id`、`status: "processing"` |
| `completed` | 1 個照片網址 | 200 | `job_id`、`status: "completed"`、`result` |
| `failed` | `{"error": "boom"}` | 500 | `job_id`、`status: "failed"`、`result` |
| `failed` | `{"failure_category": "article_not_found", "errors": [M]}` | 404 | `job_id`、`status: "failed"`、`result`、`error: M` |

#### Scenario: Report an expired regular job as failed

- **GIVEN** 保存的 `processing` 一般任務，期限已過
- **WHEN** 用戶端送出這個任務的 `GET /api/jobs/{job_id}`
- **THEN** 保存的任務變成 `failed`，結果是逾時結果；回應是 HTTP 500，帶 `job_id`、`status: "failed"` 與這個結果

#### Scenario: Report a processing regular job without an integer deadline

- **GIVEN** 保存的 `processing` 任務如表列
- **WHEN** 用戶端送出這個任務的 `GET /api/jobs/{job_id}`
- **THEN** 回應是 HTTP 500 與 `{"error": "任務資料格式錯誤，無法查詢狀態。"}`，而且沒有寫入 S3

##### Example: Processing jobs without an integer deadline

| 保存的任務 |
| --- |
| `processing`、`parser: "regular"`、`created_at: 1000`，沒有 `expires_at` |
| `processing`、`parser: "regular"`，`expires_at` 是字串 `"1300"` |
| `processing`、`parser: "regular"`、`expires_at: true` |
| `processing`，沒有 `parser` 欄位，`created_at: 1000`，沒有 `expires_at` |

#### Scenario: Ask the client to retry when settlement keeps conflicting

- **GIVEN** 保存的 `processing` 一般任務已經逾期，而且 3 次條件寫入之前，都有另一個寫入者改了任務文件、任務仍是逾期的 `processing`
- **WHEN** 用戶端送出這個任務的 `GET /api/jobs/{job_id}`
- **THEN** 回應是 HTTP 503 與 `{"error": "任務狀態更新發生競爭，請稍後重試。"}`

#### Scenario: Reject a status query without a job ID

- **GIVEN** 保存了任意的任務
- **WHEN** 任務服務收到 `GET /api/jobs/{job_id}`，`pathParameters` 是 `{"job_id": ""}`
- **THEN** 回應是 HTTP 400 與 `{"error": "缺少 job_id 參數"}`

#### Scenario: Report an unknown job

- **GIVEN** 沒有保存 `missing-job` 這個任務，S3 對它的文件回 `NoSuchKey`
- **WHEN** 用戶端送出 `GET /api/jobs/missing-job`
- **THEN** 回應是 HTTP 404 與 `{"error": "任務不存在"}`

#### Scenario: Propagate an S3 error other than a missing job

- **GIVEN** 讀取 `locked-job` 的任務文件時，S3 回 `AccessDenied`
- **WHEN** 用戶端送出 `GET /api/jobs/locked-job`
- **THEN** 任務服務的這次呼叫以那個 S3 錯誤作為函式錯誤結束，沒有回傳回應，也沒有寫入 S3
