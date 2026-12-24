## MODIFIED Requirements

### Requirement: API routes reject malformed request bodies

模組 `request_body` SHALL 決定 API 請求的 JSON 本文能不能使用：`request_body.inspect_request_body` SHALL 回傳解析後的本文，或本文不能使用的原因；`request_body.read_request_body` SHALL 回傳不帶選項呼叫 `inspect_request_body` 得到的本文，本文不能使用時什麼都不回傳。

**哪些路由要檢查**：每一條讀取 JSON 本文的 API 路由，SHALL 在讀取本文的任何欄位之前先套用其中一個：任務服務的 `POST /api/photos` SHALL 套用 `inspect_request_body`，拒絕重複的成員名稱，並以精確的十進位數讀取數字，如 `backend-job-service` 需求「The job service accepts regular job submissions」所述；打包服務的 `POST /api/packages` SHALL 套用 `read_request_body`，如 `backend-image-packaging` 需求「The packaging service answers the package routes」所述。Python 的照片函式沒有提供 API 路由，SHALL NOT 套用這個檢查。

**怎麼回應**：被拒絕的本文，每條路由 SHALL 回 HTTP 400 與自己固定的 `error` 訊息，SHALL NOT 包含請求裡的任何文字，並帶 `response_builder.build_response` 為每個 API 回應加上的標頭。任務服務 SHALL 在訊息結尾加上 `photo-jobs` 需求「Photo job submissions name the reason for a rejected request with an error code」為那個原因指定的錯誤代碼；打包服務的訊息 SHALL NOT 帶代碼。處理被拒絕的請求時，路由 SHALL NOT 呼叫 S3，也 SHALL NOT 以 `InvocationType: "Event"` 或 `InvocationType: "RequestResponse"` 呼叫任何 Lambda 函式。

**什麼會被拒絕**：下列任何一項成立時，檢查 SHALL 拒絕本文：

- 略過開頭的 JSON 空白字元之後，本文的第一個 JSON 值不是合法的 JSON，或解析失敗，包括 JSON 解析器自己拒絕的巢狀深度，以及在小數點之後、`e` 或 `E` 之後，或指數的正負號之後中斷的數字，例如 `1.` 或 `1e`，即使那個數字就是整個本文。
- 那個值之後還有 JSON 空白字元以外的內容；JSON 空白字元只有空格、tab、換行與歸位。
- 本文含有 `NaN`、`Infinity` 或 `-Infinity`。
- 呼叫端沒有要求以精確的十進位數讀取數字，而本文含有會溢位成無限大的數字，例如 `1e400`。
- 呼叫端要求時，任何深度的物件有重複的成員名稱，不論值是否相同。
- 解析後的值不是 JSON 物件。
- 解析後的本文裡有任何字串（任何巢狀深度的物件值、物件的名稱與陣列元素）無法以嚴格的 UTF-8 編碼。只有落單的代理字元 U+D800–U+DFFF 會這樣，例如 JSON 跳脫 `\ud800` 解碼得到的字元。呼叫端要求拒絕重複的成員名稱時，被重複名稱取代的值裡的字串 SHALL 以同樣的方式檢查。

**base64 本文**：兩個函式都 SHALL NOT 查看 `isBase64Encoded`。API Gateway 標成 `isBase64Encoded` 的本文是 base64 文字，兩個函式不先解碼，所以這種不是空的本文不會是 JSON 物件，會照上面的條件被拒絕；標了旗標、但文字本身是合法 JSON 物件的本文照常解析。要拒絕所有標成 `isBase64Encoded` 的本文的路由，例如任務服務的 `POST /api/photos`，SHALL 在呼叫這兩個函式之前先檢查旗標。

**原因的順序**：`inspect_request_body` SHALL 依這個順序回報原因：第一個值不是合法的 JSON；後面還有資料；有字串無法以嚴格的 UTF-8 編碼；值不是物件；成員名稱重複。

**照常接受的內容**：

- 沒有要求拒絕重複的成員名稱時，出現兩次的名稱 SHALL 保留最後一次的值，打包路由就是這樣。
- 以精確的十進位數讀取的數字 SHALL NOT 因為大小讓本文解析失敗或發生錯誤；指數大到十進位型別放不下的數字，例如 `1e9999999999999999999`，SHALL 讀成一個不是字串、不是 JSON 物件也不是 JSON null 的值。
- 事件沒有 `body` 欄位、`body` 欄位是 JSON null，或 `body` 是空字串時，SHALL 當成空的 JSON 物件。`body` 欄位是 JSON null 和本文文字 `null` 不同，後者解析後不是 JSON 物件，所以會被拒絕。
- 組成一個有效字元的一對 JSON 跳脫，例如 `\ud83d\ude00`（😀），SHALL NOT 被拒絕。
- JSON 解析器接受的每一個本文，包括 3000 層巢狀的本文，檢查 SHALL 都能完成，不發生遞迴錯誤。

#### Scenario: Reject a body that is not a standard JSON object

- **GIVEN** 任務服務收到 `POST /api/photos`，帶 `Idempotency-Key` `00000000-0000-4000-8000-000000000042` 與表列的本文；打包服務收到 `POST /api/packages` 與相同的本文
- **WHEN** 兩個處理函式處理各自的事件
- **THEN** 任務服務以表列的代碼回 HTTP 400 與 `{"error": "這次送出的內容無法處理，請重新整理頁面後再試一次。（錯誤代碼：<code>）"}`，打包服務回 HTTP 400 與 `{"error": "請求內容格式錯誤，請檢查輸入後再試一次。"}`
- **AND** 處理請求時兩者都沒有呼叫 S3，也沒有 `Event` 或 `RequestResponse` 的呼叫

##### Example: rejected body texts

| 本文文字 | 任務服務的代碼 | 說明 |
| --- | --- | --- |
| `{` | 2011 | 不是合法的 JSON |
| `[]` | 2013 | 陣列，不是物件 |
| `"abc"` | 2013 | 字串，不是物件 |
| `1` | 2013 | 數字，不是物件 |
| `null` | 2013 | JSON null，不是物件 |
| `{"x": ` 後面接 10000 個 `[`、10000 個 `]`，再接 `}` | 2002 | 比 JSON 解析器接受的還深；任務服務在解析之前就因為 20007 位元組而拒絕 |
| `{"job_id": "abc"}` 的 base64 文字，帶 `isBase64Encoded: true` | 2003 | base64 文字不會解碼 |
| `{"job_id": "abc", "indices": [NaN]}` | 2011 | 非標準的常數 |
| `{"job_id": "abc", "indices": [Infinity]}` | 2011 | 非標準的常數 |
| `{"job_id": "abc", "indices": [-Infinity]}` | 2011 | 非標準的常數 |
| `{"job_id": "abc", "indices": [1e400]}` | 2015 | 會溢位成無限大，打包服務拒絕；任務服務讀成精確的十進位數，因為成員 `job_id` 而拒絕 |
| `{"blog_url": NaN}` | 2011 | `indices` 以外的非標準常數 |
| `1.` | 2011 | 在小數點之後中斷的數字 |

#### Scenario: Reject a lone surrogate anywhere in the body

- **GIVEN** 表列的路由收到的本文文字，含有 API Gateway 原樣送來的六個字元 JSON 跳脫 `\ud800`；任務服務的請求帶有效的 `Idempotency-Key`
- **WHEN** 路由處理這個事件
- **THEN** 回應是那條路由對格式錯誤本文的 HTTP 400，任務服務的訊息以 `（錯誤代碼：2017）` 結尾；沒有寫入任務或打包，也沒有呼叫函式

##### Example: where the lone surrogate sits

| 路由 | 請求本文 | 說明 |
| --- | --- | --- |
| `POST /api/photos` | `{"blog_url": "\ud800"}` | 路由會讀的欄位 |
| `POST /api/packages` | `{"job_id": "\ud800"}` | 路由會讀的欄位 |
| `POST /api/packages` | `{"job_id": "abc", "\ud800": 1}` | 物件的名稱也會檢查 |
| `POST /api/packages` | `{"job_id": "abc", "indices": [0, "\ud800"]}` | 陣列的元素也會檢查 |
| `POST /api/packages` | `{"job_id": "abc", "extra": <包在 3000 層陣列裡的字串 "\ud800">}` | 檢查能完成，不發生遞迴錯誤 |

#### Scenario: Reject repeated member names only where the route asks for it

- **GIVEN** 沒有保存的任務
- **WHEN** 任務服務收到 `POST /api/photos`，帶 `Idempotency-Key` `00000000-0000-4000-8000-000000000042` 與本文 `{"blog_url": "https://blog.naver.com/user/12345", "blog_url": "https://blog.naver.com/user/12345"}`；打包服務收到 `POST /api/packages`，本文是 `{"job_id": "first", "job_id": "second"}`
- **THEN** 任務服務回 HTTP 400 與 `{"error": "這次送出的內容無法處理，請重新整理頁面後再試一次。（錯誤代碼：2014）"}`，沒有呼叫函式
- **AND** 打包服務向任務服務要求 `second` 的 `get_packageable`，回 HTTP 404 與 `{"error": "任務不存在"}`

#### Scenario: Report the reason a body cannot be used

- **WHEN** 以「拒絕重複的成員名稱、以精確的十進位數讀取數字」呼叫 `request_body.inspect_request_body`，事件的本文文字如表列
- **THEN** 回傳表列的原因而沒有解析後的本文，或回傳解析後的本文而沒有原因
- **AND** 對相同的本文文字，`request_body.read_request_body` 對 `{"a": 1, "a": 2}` 回傳 `{"a": 2}`，對 `{"x": {"a": 1, "a": 2}}` 回傳 `{"x": {"a": 2}}`，對 `{"x": "\ud800", "x": 1}` 與 `{"x": ["\ud800"], "x": 1}` 回傳 `{"x": 1}`，因為沒有要求拒絕重複的成員名稱時不檢查被取代的值；對表列的其他本文文字，包括 `{"a": 1e400}` 與 `{"a": 1e9999999999999999999}`，什麼都不回傳

##### Example: reasons by body text

| 本文文字 | 原因 | 說明 |
| --- | --- | --- |
| `{` | 第一個值不是合法的 JSON | |
| `{"a": 1} x` | 第一個值後面還有資料 | |
| `{"a": "\ud800"}` | 有字串無法以嚴格的 UTF-8 編碼 | |
| `[]` | 值不是物件 | |
| `{"a": 1, "a": 2}` | 成員名稱重複 | |
| `{"x": {"a": 1, "a": 2}}` | 成員名稱重複 | 在內層的物件重複 |
| `{"x": "\ud800", "x": 1}` | 有字串無法以嚴格的 UTF-8 編碼 | 編碼的原因排在名稱重複之前，而且會檢查被取代的值 |
| `{"x": ["\ud800"], "x": 1}` | 有字串無法以嚴格的 UTF-8 編碼 | 落單的代理字元在被重複名稱取代的陣列裡 |
| `{"a": 1e400}` | 無；解析後的本文是精確的十進位數 `1e400` | |
| `{"a": 1e9999999999999999999}` | 無；解析後的本文在 `a` 底下是不是字串、不是物件也不是 null 的值 | 指數大到十進位型別放不下 |
| `1.` | 第一個值不是合法的 JSON | 在小數點之後中斷的數字 |
| `1.5.` | 第一個值後面還有資料 | 完整的數字 `1.5` 後面接著 `.` |
| U+000C 後面接 `{"a": 1}` | 第一個值不是合法的 JSON | U+000C 不是 JSON 空白字元 |
| `{"a": 1}` 後面接 U+000C | 第一個值後面還有資料 | U+000C 不是 JSON 空白字元 |

#### Scenario: Accept text with a valid surrogate pair

- **GIVEN** 沒有識別碼是 `中文한글😀` 的任務
- **WHEN** 打包服務收到 `POST /api/packages`，本文是 `{"job_id": "中文한글\ud83d\ude00"}`，其中 `\ud83d\ude00` 是 😀 的一對跳脫
- **THEN** 本文通過檢查，任務服務收到 `中文한글😀` 的 `get_packageable`，回應是 HTTP 404 與 `{"error": "任務不存在"}`

#### Scenario: Treat an empty body as an empty object

- **GIVEN** 打包服務收到 `POST /api/packages` 的 HTTP API 事件，`body` 如表列
- **WHEN** 它處理這個事件
- **THEN** 回應是 HTTP 400 與 `{"error": "缺少 job_id 參數"}`，不是格式錯誤的訊息
- **AND** 沒有寫入 S3，也沒有呼叫函式

##### Example: empty bodies

| 事件的 `body` | 說明 |
| --- | --- |
| 空字串 | 本文文字是空的 |
| 沒有 `body` 欄位 | 事件完全沒有 `body` 這個名稱 |
| JSON null（Python 是 `None`） | 有 `body` 欄位但值是 null；本文文字 `null` 是另一種情況，會被拒絕 |
