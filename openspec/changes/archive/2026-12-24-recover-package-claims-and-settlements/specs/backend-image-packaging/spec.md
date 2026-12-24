## MODIFIED Requirements

### Requirement: Packages settle to failed after their deadline

打包服務回答 `GET /api/packages/{package_id}` 時，讀到 `status` 是 `processing`、`expires_at` 是整數（布林不算整數）而且不晚於目前整數秒的打包，SHALL 把它收斂成失敗：

- 存成 `failed`，`result` 是 `{"error": "打包時發生錯誤，請稍後再試。（錯誤代碼：1004）"}`，`updated_at` 是目前時間，`settlement_token` 是這次收斂的代號；其他欄位 SHALL 維持不變。
- 這次寫入 SHALL 以讀到的 ETag 作為條件，並依需求「Package status route returns current state」對失敗打包的規定，以收斂後的打包回答。
- 寫入成功之後，不論 `DEBUG_MODE` 是什麼，SHALL 以 `helper.log_event` 印出剛好一行 JSON 物件：`event` 是 `package_failed`，帶 `package_id`、`job_id`，`error_type` 是 `PackageDeadlineExceeded`，`error_code` 是整數 `1004`，`error_meaning` 是 `打包沒有在期限內完成`。

**收斂代號**：每次狀態查詢 SHALL 產生一個新的小寫 UUID 第 4 版作為自己的收斂代號，同一次查詢的每次嘗試都用同一個；打包 worker 收斂時 SHALL 使用這次執行的認領代號。讀到的打包是 `failed`，而且 `settlement_token` 等於自己的代號時，表示自己的收斂已經寫入、只是沒有收到回應，SHALL 視為寫入成功：不再寫入，照樣印出上面那一行，並以這份打包回答。API 的回應 SHALL NOT 包含 `settlement_token`。

**條件寫入被拒絕**：S3 因為打包在讀取之後變更或已不存在而拒絕條件寫入時，SHALL 重新讀取再判斷一次，合計最多 3 次。重讀時打包已不存在，SHALL 照打包不存在回答。3 次都被拒絕時，SHALL 以最後一次讀到的打包回答，SHALL NOT 讓這次呼叫以錯誤結束。

`expires_at` 不存在、不是整數或是布林的打包 SHALL NOT 被收斂；`status` 不是 `processing` 的打包，不論 `expires_at` 是什麼，SHALL 依保存的內容回答。

#### Scenario: Settle a processing package that reached its deadline

- **GIVEN** 任務 `j1` 的打包 `p1` 保存成表列的狀態，目前時間是 1900000180
- **WHEN** 用戶端送出 `GET /api/packages/p1`
- **THEN** 回應與保存的打包如表列，標準輸出有表列行數的 `package_failed`

##### Example: package states at the deadline

| 保存的 `status` | 保存的 `expires_at` | 回應 | 之後保存的打包 | `package_failed` 行數 |
| --- | --- | --- | --- | --- |
| `processing` | `1900000180` | HTTP 500、`status: "failed"`、`error: "打包時發生錯誤，請稍後再試。（錯誤代碼：1004）"` | `failed`，帶那個 `error`，`updated_at` 是 1900000180 | 1 |
| `processing` | `1900000100` | HTTP 500、`status: "failed"`、`error: "打包時發生錯誤，請稍後再試。（錯誤代碼：1004）"` | `failed`，帶那個 `error`，`updated_at` 是 1900000180 | 1 |
| `processing` | `1900000181` | HTTP 200、`status: "processing"` | 不變 | 0 |
| `processing` | 不存在 | HTTP 200、`status: "processing"` | 不變 | 0 |
| `processing` | `"1900000100"` | HTTP 200、`status: "processing"` | 不變 | 0 |
| `processing` | `true` | HTTP 200、`status: "processing"` | 不變 | 0 |
| `completed` | `1900000100` | HTTP 200、`status: "completed"`，帶 `download_url`、`file_count`、`file_size` | 不變 | 0 |
| `failed`，`error` 是 `所有圖片下載失敗` | `1900000100` | HTTP 500、`status: "failed"`、`error: "所有圖片下載失敗"` | 不變 | 0 |

#### Scenario: Print the deadline failure only once

- **GIVEN** 任務 `j1` 的打包 `p1` 是 `processing`，`expires_at` 是 1900000180，目前時間是 1900000200
- **WHEN** 用戶端送出兩次 `GET /api/packages/p1`
- **THEN** 兩次回應都是 HTTP 500，`error` 是 `打包時發生錯誤，請稍後再試。（錯誤代碼：1004）`
- **AND** 標準輸出剛好有一行 `package_failed`，`package_id` 是 `p1`、`job_id` 是 `j1`、`error_type` 是 `PackageDeadlineExceeded`、`error_code` 是 `1004`、`error_meaning` 是 `打包沒有在期限內完成`

#### Scenario: Answer with the worker's outcome when it was stored first

- **GIVEN** 打包 `p1` 是 `processing`，`expires_at` 是 1900000180，目前時間是 1900000180；狀態查詢讀取之後，打包 worker 先存成 3 張圖片的 `completed`，所以 S3 拒絕收斂的寫入
- **WHEN** 用戶端送出 `GET /api/packages/p1`
- **THEN** 回應是 HTTP 200，`status: "completed"`、`file_count: 3`；保存的打包維持 `completed`，標準輸出沒有 `package_failed`

#### Scenario: Answer with the last package read when every settling write is rejected

- **GIVEN** 任務 `j1` 的打包 `p1` 是 `processing`，`expires_at` 是 1900000180，目前時間是 1900000180；狀態查詢的 3 次讀取之後，打包都有變更但維持 `processing`，所以 S3 拒絕全部 3 次收斂的寫入
- **WHEN** 用戶端送出 `GET /api/packages/p1`
- **THEN** 回應是 HTTP 200、`status: "processing"`，這次呼叫沒有以錯誤結束，標準輸出沒有 `package_failed`

#### Scenario: 收斂的回應遺失時仍印一行

- **GIVEN** 任務 `j1` 的打包 `p1` 是 `processing`，`expires_at` 是 1900000180，目前時間是 1900000180；第一次收斂的寫入已經寫進 S3，但沒有收到回應，重送的同一個寫入因為打包已變更而被拒絕
- **WHEN** 用戶端送出 `GET /api/packages/p1`
- **THEN** 回應是 HTTP 500，`error` 是 `打包時發生錯誤，請稍後再試。（錯誤代碼：1004）`，內容沒有 `settlement_token`，標準輸出剛好有一行 `package_failed`

#### Scenario: 別人先收斂時不重複印

- **GIVEN** 任務 `j1` 的打包 `p1` 是 `processing`，`expires_at` 是 1900000180，目前時間是 1900000180；這次查詢讀取之後，另一次狀態查詢在同一秒先把它收斂成失敗，帶不同的 `settlement_token`
- **WHEN** 這次查詢的收斂寫入被 S3 拒絕，再重新讀取
- **THEN** 這次查詢回 HTTP 500 與同一個 `error`，沒有印出 `package_failed`

#### Scenario: 收斂時打包已被刪除

- **GIVEN** 打包 `p1` 是 `processing`，`expires_at` 是 1900000180，目前時間是 1900000180；狀態查詢讀取之後，生命週期規則刪除了這份打包文件，所以 S3 以 `NoSuchKey` 拒絕收斂的寫入
- **WHEN** 用戶端送出 `GET /api/packages/p1`
- **THEN** 回應和打包從來不存在時相同，是 HTTP 404；標準輸出沒有 `package_failed`，也沒有重新建立打包文件

### Requirement: Each package runs its worker at most once

打包 worker 呼叫任務服務之前，SHALL 以只屬於這次執行的認領代號認領打包，代號是新產生的小寫 UUID 第 4 版；並 SHALL 把這次執行的 Lambda request id（`context.aws_request_id`）另外記成 `worker_request_id`，context 沒有 request id 或它不是字串時記成 `null`。認領 SHALL 依保存的打包，照下面的順序判斷：

1. 沒有保存的打包：結果是 `package_not_found`。
2. `status` 是 `failed`，而且 `settlement_token` 等於這次執行的認領代號：表示這次執行已經把它收斂，SHALL 依需求「Packages settle to failed after their deadline」視為寫入成功並印出同一行 `package_failed`，結果是 `deadline_passed`。
3. `status` 不是 `processing`：結果是 `not_processing`。
4. `expires_at` 是整數（布林不算整數）而且不晚於目前時間：worker SHALL 完全依需求「Packages settle to failed after their deadline」收斂這個打包，保存相同的失敗並印出相同的 `package_failed`，`settlement_token` 是這次執行的認領代號，結果是 `deadline_passed`。
5. `worker_claimed_at` 的值不是 `null`：`worker_claim_token` 等於這次執行的認領代號時，表示這次執行已經存好認領，結果是 `claimed`，worker SHALL NOT 再寫一次；否則結果是 `already_claimed`。
6. 其他情況，worker SHALL 以讀到的 ETag 作為條件寫入 `worker_claimed_at`、`updated_at`（都是目前時間）、`worker_claim_token` 與 `worker_request_id`，其他欄位維持不變，結果是 `claimed`。

**條件寫入被拒絕**：S3 因為打包在讀取之後變更或已不存在而拒絕條件寫入時，worker SHALL 重新讀取再判斷一次，合計最多 3 次；3 次都被拒絕時，結果是 `claim_conflict`。

**沒有認領到**：結果不是 `claimed` 時，不論 `DEBUG_MODE` 是什麼，worker SHALL 以 `helper.log_event` 印出剛好一行 JSON 物件，欄位剛好是 `event`（`package_worker_skipped`）、`package_id`、`job_id` 與 `reason`（這次的結果）；並 SHALL 正常結束，不拋出例外、不呼叫任務服務、不下載圖片、不寫入或上傳 ZIP、不保存打包 log，除了第 4 點的收斂以外也不寫入打包狀態。所以 Lambda 對同一個 worker 事件再執行一次時，不論是前一次被中止後的重試，還是重複送達，只要前一次已經認領，SHALL 以 `already_claimed` 結束；沒有任何一次執行存下結果時，打包 SHALL 由期限收斂。

**認領時出錯**：讀取打包狀態、寫入認領或收斂打包時發生條件寫入被拒絕以外的錯誤，worker SHALL 以同一個認領代號與 request id 再認領一次。第二次又發生這種錯誤時，SHALL 讓錯誤結束這次呼叫，由 Lambda 重試這個 worker 事件；這時 SHALL NOT 呼叫任務服務、印出 `package_failed`、保存打包 log，也 SHALL NOT 把這個錯誤當成打包失敗。

#### Scenario: Claim a new package

- **GIVEN** 已完成的任務 `j1` 有 2 個核准的圖片網址，它的打包 `p1` 是 `processing`，在 1900000000 建立，`expires_at` 是 1900000180，目前時間是 1900000001
- **WHEN** Lambda 以 request id `req-1` 執行 `p1` 的打包 worker
- **THEN** 呼叫任務服務之前，保存的打包有 `worker_claimed_at` 1900000001、小寫 UUID 第 4 版的 `worker_claim_token`，以及 `worker_request_id` `req-1`
- **AND** 打包最後是 `completed`、`file_count: 2`，仍保有那三個欄位

#### Scenario: Skip a run that cannot claim the package

- **GIVEN** 已完成的任務 `j1` 有 2 個核准的圖片網址，它的打包 `p1` 如表列，目前時間是 1900000065
- **WHEN** Lambda 執行 `p1` 的打包 worker
- **THEN** 標準輸出剛好有一行 `package_worker_skipped`，`package_id` 是 `p1`、`job_id` 是 `j1`，`reason` 如表列
- **AND** 沒有呼叫任務服務，沒有下載圖片，`packages/p1/images.zip` 與 `packages/p1/p1_logs.json` 都不存在，保存的打包如表列

##### Example: runs that do not claim

| 保存的打包 | `reason` | 之後保存的打包 |
| --- | --- | --- |
| 沒有 | `package_not_found` | 沒有 |
| `completed`，2 張圖片 | `not_processing` | 不變 |
| `failed`，`error` 是 `所有圖片下載失敗` | `not_processing` | 不變 |
| `processing`，`expires_at` 1900000060，沒有被認領 | `deadline_passed` | `failed`，`error` 是 `打包時發生錯誤，請稍後再試。（錯誤代碼：1004）`，另有一行 `error_code` 是 1004 的 `package_failed` |
| `processing`，`expires_at` 1900000180，`worker_claimed_at` 1900000001，認領代號是別人的 | `already_claimed` | 不變 |

#### Scenario: Leave a retried run to the deadline

- **GIVEN** 打包 `p1` 是 `processing`，`expires_at` 是 1900000180，有一次執行在 1900000001 認領之後停掉，沒有存下結果
- **WHEN** Lambda 在 1900000065 再執行 `p1` 的打包 worker，之後用戶端在 1900000180 送出 `GET /api/packages/p1`
- **THEN** 第二次執行印出一行 `reason` 是 `already_claimed` 的 `package_worker_skipped`，沒有下載圖片
- **AND** 狀態回應是 HTTP 500，`error` 是 `打包時發生錯誤，請稍後再試。（錯誤代碼：1004）`

#### Scenario: Continue a run whose own claim was already stored

- **GIVEN** 已完成的任務 `j1` 有 2 個核准的圖片網址，它的打包 `p1` 是 `processing`，`expires_at` 是 1900000180，目前時間是 1900000001；這次執行的認領已經寫進 S3，但沒有收到回應，重送的寫入因為打包已變更而被拒絕
- **WHEN** Lambda 執行 `p1` 的打包 worker
- **THEN** 標準輸出沒有 `package_worker_skipped`，任務服務被呼叫一次
- **AND** 打包最後是 `completed`、`file_count: 2`，`worker_claim_token` 是這次執行的認領代號

#### Scenario: Skip a run whose claim keeps being rejected

- **GIVEN** 已完成的任務 `j1` 的打包 `p1` 是 `processing`，`expires_at` 是 1900000180，沒有被認領，目前時間是 1900000001；worker 的 3 次讀取之後，打包都有變更但維持 `processing` 而且沒有被認領，所以 S3 拒絕全部 3 次認領的寫入
- **WHEN** Lambda 執行 `p1` 的打包 worker
- **THEN** 標準輸出剛好有一行 `package_worker_skipped`，`package_id` 是 `p1`、`job_id` 是 `j1`、`reason` 是 `claim_conflict`
- **AND** 沒有呼叫任務服務，沒有下載圖片，`packages/p1/images.zip` 與 `packages/p1/p1_logs.json` 都不存在

#### Scenario: Let Lambda retry when the claim cannot reach S3

- **GIVEN** 已完成的任務 `j1` 的打包 `p1` 是 `processing`，`expires_at` 是 1900000180，沒有被認領，目前時間是 1900000001，S3 對每一次認領的寫入都回錯誤 `SlowDown`
- **WHEN** Lambda 執行 `p1` 的打包 worker
- **THEN** worker 認領兩次，兩次用同一個認領代號，之後這次呼叫以那個錯誤結束；保存的打包不變，沒有認領
- **AND** 沒有呼叫任務服務，`packages/p1/p1_logs.json` 不存在，標準輸出沒有 `package_failed` 與 `package_worker_skipped`

#### Scenario: 第一次認領出錯，再認領一次就成功

- **GIVEN** 已完成的任務 `j1` 有 2 個核准的圖片網址，它的打包 `p1` 是 `processing`，`expires_at` 是 1900000180，沒有被認領，目前時間是 1900000001，第一次認領的情況如表列，之後 S3 恢復正常
- **WHEN** Lambda 執行 `p1` 的打包 worker
- **THEN** 打包最後是 `completed`、`file_count: 2`，標準輸出沒有 `package_worker_skipped`，這次呼叫沒有以錯誤結束

##### Example: 第一次認領的情況

| 第一次認領 | 保存的打包 |
| --- | --- |
| 讀取打包狀態時 S3 回 `SlowDown` | 沒有認領 |
| 寫入認領時 S3 回 `SlowDown` | 沒有認領 |
| 認領已經寫入，但連線中斷，沒有收到回應 | 已有這次執行的認領代號 |

#### Scenario: 認領時收斂的回應遺失仍印一行

- **GIVEN** 已完成的任務 `j1` 的打包 `p1` 是 `processing`，`expires_at` 是 1900000060，沒有被認領，目前時間是 1900000065；worker 收斂它的寫入已經存進 S3，但沒有收到回應，之後的情況如表列
- **WHEN** Lambda 執行 `p1` 的打包 worker
- **THEN** 標準輸出剛好有一行 `error_code` 是 1004 的 `package_failed`，以及一行 `reason` 是 `deadline_passed` 的 `package_worker_skipped`
- **AND** 這次呼叫沒有以錯誤結束，沒有呼叫任務服務

##### Example: 沒有收到回應之後

| 情況 |
| --- |
| SDK 重送同一個寫入，因為打包已變更而被拒絕 |
| 連線中斷，worker 以同一個認領代號再認領一次 |

#### Scenario: request id 不是字串時照常打包

- **GIVEN** 已完成的任務 `j1` 有 2 個核准的圖片網址，它的打包 `p1` 是 `processing`，還沒有到期限，沒有被認領
- **WHEN** Lambda 執行 `p1` 的打包 worker，context 的 `aws_request_id` 如表列
- **THEN** 打包最後是 `completed`，`worker_request_id` 如表列

##### Example: request id 的值

| `context.aws_request_id` | `worker_request_id` |
| --- | --- |
| `"req-1"` | `"req-1"` |
| 沒有這個屬性 | `null` |
| `12345` | `null` |
| `b"req-1"` | `null` |
| `True` | `null` |

#### Scenario: 認領時打包已被刪除

- **GIVEN** 打包 `p1` 是 `processing`，還沒有到期限，沒有被認領；worker 讀取之後，打包文件被刪除，所以 S3 以 `NoSuchKey` 拒絕認領的寫入
- **WHEN** Lambda 執行 `p1` 的打包 worker
- **THEN** 標準輸出剛好有一行 `reason` 是 `package_not_found` 的 `package_worker_skipped`，這次呼叫沒有以錯誤結束，也沒有重新建立打包文件

#### Scenario: Run the worker for a package without an integer deadline

- **GIVEN** 已完成的任務 `j1` 有 2 個核准的圖片網址，它的打包 `p1` 是 `processing`，在打包有期限之前的 1700000000 建立，所以沒有 `expires_at`，目前時間是 1900000000
- **WHEN** Lambda 執行 `p1` 的打包 worker
- **THEN** 這次執行認領了打包，打包最後是 `completed`、`file_count: 2`，仍然沒有 `expires_at`
- **AND** 標準輸出沒有 `package_failed` 與 `package_result_ignored`

### Requirement: The package worker stores its outcome only while it holds the package

打包 worker 認領之後要保存的每一種結果，也就是 `completed`、需求「Package worker downloads images and creates ZIP」與「Package worker reports why a job cannot be packaged」規定的每一種失敗，以及任務服務忙碌或讀不到時的失敗，SHALL 以寫入前剛讀到的 ETag 作為條件保存，並依保存的打包照下面的順序判斷：

1. 沒有保存的打包：結果是 `package_not_found`。
2. `status` 是 `failed`，而且 `settlement_token` 等於這次執行的認領代號：表示這次執行已經把它收斂，SHALL 依需求「Packages settle to failed after their deadline」視為寫入成功並印出同一行 `package_failed`，結果是 `deadline_passed`。
3. `status` 不是 `processing`：`worker_claim_token` 等於這次執行的認領代號，而且保存的 `status` 與 `result` 等於這次要保存的結果時，表示這次執行已經存好，結果是 `stored`，worker SHALL NOT 再寫一次；否則結果是 `not_processing`。
4. `worker_claim_token` 和這次執行的認領代號不同：結果是 `claim_mismatch`。
5. `expires_at` 是整數（布林不算整數）而且不晚於目前時間：worker SHALL 完全依需求「Packages settle to failed after their deadline」收斂這個打包，保存相同的失敗並印出相同的 `package_failed`，`settlement_token` 是這次執行的認領代號，結果是 `deadline_passed`。
6. 其他情況，worker SHALL 保存這次結果的 `status` 與 `result`，把 `updated_at` 設成目前時間，其他欄位維持不變，結果是 `stored`。

S3 因為打包在讀取之後變更或已不存在而拒絕條件寫入時，worker SHALL 重新讀取再判斷一次，合計最多 3 次；3 次都被拒絕時，結果是 `write_conflict`。

**保存時出錯**：讀取打包狀態、保存結果或收斂打包時發生條件寫入被拒絕以外的錯誤，worker SHALL 以同一個認領代號、`status` 與 `result` 再保存一次。第二次又發生這種錯誤時，SHALL 依需求「Package worker downloads images and creates ZIP」對其他錯誤的規定處理；保存那個失敗也同樣最多兩次，都出錯時 SHALL 讓錯誤結束這次呼叫。

結果不是 `stored` 時，worker SHALL 讓保存的打包維持判斷之後的樣子，並以 `helper.log_event` 印出剛好一行 JSON 物件，不論 `DEBUG_MODE` 是什麼，欄位剛好是 `event`（`package_result_ignored`）、`package_id`、`job_id`、`status`（這次原本要保存的狀態）與 `reason`（這次的結果）。worker SHALL 仍保存打包 log；寫入之前因為預期以外的失敗印出的 `package_failed` SHALL 照樣保留。

#### Scenario: Keep the stored package when the outcome arrives late

- **GIVEN** 任務 `j1` 的打包 `p1` 已由這次執行以自己的認領代號認領；這次執行要保存 1 張圖片的 `completed` 時，打包如表列，目前時間如表列
- **WHEN** 這次執行保存結果
- **THEN** 保存的打包如表列，標準輸出有表列的紀錄

##### Example: outcome writes

| 保存結果時的打包 | 目前時間 | 之後保存的打包 | 印出的紀錄 |
| --- | --- | --- | --- |
| `processing`，由這次執行認領，`expires_at` 1900000180 | 1900000150 | `completed`，`file_count: 1` | 沒有 |
| `failed`，帶 `1004` 的錯誤，由狀態查詢收斂 | 1900000190 | 不變 | 一行 `package_result_ignored`，`status` 是 `completed`、`reason` 是 `not_processing` |
| `processing`，`worker_claim_token` 是另一次執行的 | 1900000150 | 不變 | 一行 `package_result_ignored`，`status` 是 `completed`、`reason` 是 `claim_mismatch` |
| `processing`，由這次執行認領，`expires_at` 1900000180 | 1900000180 | `failed`，帶 `1004` 的錯誤 | 一行 `error_code` 是 1004 的 `package_failed`，再一行 `package_result_ignored`，`status` 是 `completed`、`reason` 是 `deadline_passed` |
| 已被刪除 | 1900000150 | 沒有 | 一行 `package_result_ignored`，`status` 是 `completed`、`reason` 是 `package_not_found` |

#### Scenario: Keep the package log of a run whose outcome was ignored

- **GIVEN** 打包 `p1` 已由這次執行認領；這次執行上傳 ZIP 的期間，狀態查詢把它收斂成 `1004` 的失敗
- **WHEN** 這次執行保存 `completed`，結果是 `not_processing`
- **THEN** `packages/p1/p1_logs.json` 有這次執行的 log，保存的打包維持 `failed` 與 `1004` 的錯誤

#### Scenario: Treat an outcome the run already stored as stored

- **GIVEN** 任務 `j1` 的打包 `p1` 已由這次執行認領，`expires_at` 是 1900000180，目前時間是 1900000150；這次執行寫入 1 張圖片的 `completed` 已經寫進 S3，但沒有收到回應，重送的寫入因為打包已變更而被拒絕
- **WHEN** 這次執行保存結果
- **THEN** 保存的打包是 `completed`、`file_count: 1`，標準輸出沒有 `package_result_ignored`

#### Scenario: Ignore an outcome whose write keeps being rejected

- **GIVEN** 任務 `j1` 的打包 `p1` 已由這次執行認領，`expires_at` 是 1900000180，目前時間是 1900000150；這次執行的 3 次讀取之後，打包都有變更但維持 `processing`、認領代號不變，所以 S3 拒絕全部 3 次寫入
- **WHEN** 這次執行保存 1 張圖片的 `completed`
- **THEN** 標準輸出剛好有一行 `package_result_ignored`，`status` 是 `completed`、`reason` 是 `write_conflict`；保存的打包維持 `processing`，`packages/p1/p1_logs.json` 有這次執行的 log

#### Scenario: worker 收斂的回應遺失時仍印一行

- **GIVEN** 任務 `j1` 的打包 `p1` 已由這次執行認領，`expires_at` 是 1900000180，目前時間是 1900000180；第一次收斂的寫入已經寫進 S3，但沒有收到回應，重送的寫入因為打包已變更而被拒絕
- **WHEN** 這次執行保存 1 張圖片的 `completed`
- **THEN** 標準輸出有一行 `error_code` 是 1004 的 `package_failed`，再一行 `reason` 是 `deadline_passed` 的 `package_result_ignored`；保存的打包是 `failed`

#### Scenario: 第一次保存出錯，再保存一次就成功

- **GIVEN** 任務 `j1` 的打包 `p1` 已由這次執行認領，`expires_at` 是 1900000180；這次執行已上傳 1 張圖片的 ZIP，第一次保存 `completed` 的情況與目前時間如表列，之後 S3 恢復正常
- **WHEN** 這次執行保存結果
- **THEN** 保存的打包與印出的紀錄如表列，這次呼叫沒有以錯誤結束

##### Example: 第一次保存的情況

| 第一次保存 | 目前時間 | 之後保存的打包 | 印出的紀錄 |
| --- | --- | --- | --- |
| 讀取打包狀態時 S3 回 `SlowDown` | 1900000150 | `completed`，`file_count: 1` | 沒有 |
| 寫入結果時 S3 回 `SlowDown` | 1900000150 | `completed`，`file_count: 1` | 沒有 |
| 結果已經寫入，但連線中斷，沒有收到回應 | 1900000150 | `completed`，`file_count: 1` | 沒有 |
| 收斂已經寫入，但連線中斷，沒有收到回應 | 1900000180 | `failed`，帶 `1004` 的錯誤 | 一行 `error_code` 是 1004 的 `package_failed`，再一行 `package_result_ignored`，`status` 是 `completed`、`reason` 是 `deadline_passed` |

#### Scenario: 每次保存都出錯時以錯誤結束

- **GIVEN** 任務 `j1` 的打包 `p1` 已由這次執行認領，還沒有到期限；這次執行已上傳 1 張圖片的 ZIP，S3 對每一次保存的寫入都回 `SlowDown`
- **WHEN** 這次執行保存結果
- **THEN** worker 保存 `completed` 兩次，再保存 `failed` 兩次，之後這次呼叫以那個錯誤結束；保存的打包維持 `processing`
- **AND** 標準輸出剛好有一行 `package_failed`，`error_code` 是 1000，沒有 `package_result_ignored`；`packages/p1/p1_logs.json` 有這次執行的 log

#### Scenario: 保存結果時打包已被刪除

- **GIVEN** 任務 `j1` 的打包 `p1` 已由這次執行認領，還沒有到期限；這次執行讀取之後，打包文件被刪除，所以 S3 以 `NoSuchKey` 拒絕寫入
- **WHEN** 這次執行保存 1 張圖片的 `completed`
- **THEN** 標準輸出剛好有一行 `reason` 是 `package_not_found` 的 `package_result_ignored`，沒有 `package_failed`，也沒有重新建立打包文件

### Requirement: Async worker dispatch supports package type

建立新打包的提交 SHALL 由打包服務處理：打包服務 SHALL 以這次被呼叫的函式 ARN 呼叫自己，`InvocationType` 是 `"Event"`，payload 是 `{"_async_worker": true, "_worker_type": "package", "package_id": <package_id>, "job_id": <job_id>, "indices": <indices 或 null>}`。打包服務入口與照片函式入口 SHALL 各自把帶有 `_async_worker` 鍵的事件都當成 worker 事件，不論它的值是什麼。打包服務入口收到 `_worker_type: "package"` 的 worker 事件時，SHALL 以事件的 `package_id`、`job_id` 與 `indices` 執行打包 worker；SHALL 忽略其他每一種 worker 事件，包括沒有 `_worker_type` 的。照片函式入口 SHALL 忽略 `_worker_type` 存在而且不是 `photos` 的每一種 worker 事件，包括 `package`。忽略 worker 事件的入口 SHALL 直接返回，不寫入 S3、不呼叫函式、不拋出錯誤，不論同一個行程還載入了哪些 worker 模組。

入口每次忽略一個 worker 事件，不論 `DEBUG_MODE` 是什麼，SHALL 在標準輸出印出剛好一行紀錄。這一行 SHALL 是沒有前綴的單一 JSON 物件，而且只含 UTF-8 能編碼的字元。UTF-8 無法編碼的字元，例如落單的代理字元，SHALL 寫成 JSON 的 `\uXXXX` 跳脫，讓解析這一行得到的欄位值和原值相同。唯一的例外是值裡有高位代理字元緊接著低位代理字元的兩個字元：JSON 把這一對跳脫讀成一個字元，所以解析後是合成的那一個字元。這一行 SHALL 有下列欄位：

- `event`：字串 `worker_event_ignored`。
- `reason`：事件的 `_worker_type` 存在但不是字串時是 `invalid_type`；worker 類型是字串、但這個入口不執行它時是 `not_accepted`；入口會執行這個 worker 類型、但沒有任何載入的 worker 模組登記它時是 `not_registered`。
- `worker_type`：事件的 `_worker_type` 是字串時是它的值，事件沒有 `_worker_type` 時是 `photos`，`_worker_type` 不是字串時是 `null`。
- `accepted_types`：這個入口會執行的 worker 類型，由小到大排序的字串陣列。
- `job_id` 與 `package_id`：只有事件帶的值是字串時才照抄，否則沒有這個欄位。

執行 worker 的入口 SHALL NOT 對那個事件印出 `worker_event_ignored`。印出這一行 SHALL NOT 改變入口的回傳值，也 SHALL NOT 拋出錯誤。

#### Scenario: Package worker triggered by async invoke

- **GIVEN** 已完成的任務有一個 `processing` 的打包
- **WHEN** 打包服務收到 `{ "_async_worker": true, "_worker_type": "package", "package_id": "...", "job_id": "...", "indices": [...] }`
- **THEN** 打包 worker 以事件的資料執行，打包離開 `processing`，入口沒有印出 `worker_event_ignored`

#### Scenario: Dispatch the package worker from a new package request

- **GIVEN** 已完成的任務，指定的 indices 沒有可重用的打包
- **WHEN** 用戶端送出 `POST /api/packages`，本文是 `{"job_id": <job_id>, "indices": [0]}`
- **THEN** 打包服務以 `InvocationType: "Event"` 呼叫自己的函式 ARN 一次，payload 是帶新的 `package_id`、`job_id` 與 `[0]` 的 `package` worker 事件

#### Scenario: Ignore a worker event that the entry does not run

- **GIVEN** 任何已保存的任務與打包
- **WHEN** 表列的入口收到表列的 worker 事件
- **THEN** 入口回傳 `None`，沒有寫入 S3、呼叫函式或拋出錯誤，並印出剛好一行 `worker_event_ignored`，其他欄位等於表列的欄位

##### Example: Ignored worker events

| 入口 | 事件 | `event` 以外的欄位 |
| --- | --- | --- |
| 打包服務 | `{"_async_worker": true, "_worker_type": "thumbnail", "job_id": "abc"}` | `{"reason": "not_accepted", "worker_type": "thumbnail", "accepted_types": ["package"], "job_id": "abc"}` |
| 打包服務 | `{"_async_worker": true, "_worker_type": "photos", "job_id": "abc", "blog_url": "https://blog.naver.com/a/1"}` | `{"reason": "not_accepted", "worker_type": "photos", "accepted_types": ["package"], "job_id": "abc"}` |
| 打包服務 | `{"_async_worker": true, "job_id": "abc", "blog_url": "https://blog.naver.com/a/1"}` | `{"reason": "not_accepted", "worker_type": "photos", "accepted_types": ["package"], "job_id": "abc"}` |
| 照片函式 | `{"_async_worker": true, "_worker_type": "thumbnail", "job_id": "abc"}` | `{"reason": "not_accepted", "worker_type": "thumbnail", "accepted_types": ["photos"], "job_id": "abc"}` |
| 照片函式 | `{"_async_worker": true, "_worker_type": "package", "package_id": "p1", "job_id": "abc", "indices": null}` | `{"reason": "not_accepted", "worker_type": "package", "accepted_types": ["photos"], "job_id": "abc", "package_id": "p1"}` |
| 照片函式 | `{"_async_worker": true, "_worker_type": ["photos"], "job_id": "abc"}` | `{"reason": "invalid_type", "worker_type": null, "accepted_types": ["photos"], "job_id": "abc"}` |

#### Scenario: Log a worker type that no loaded module registers

- **GIVEN** 一個會執行 `package`、`photos` 與 `unknown` 的入口，沒有任何載入的 worker 模組登記 `unknown`
- **WHEN** 入口收到 `{"_async_worker": true, "_worker_type": "unknown", "job_id": 7}`
- **THEN** 入口沒有執行 worker，回傳 `None`，沒有錯誤，並印出剛好一行 `{"event": "worker_event_ignored", "reason": "not_registered", "worker_type": "unknown", "accepted_types": ["package", "photos", "unknown"]}`；因為事件的 `job_id` 不是字串，所以沒有 `job_id` 欄位

#### Scenario: Log an ignored event whose identifier UTF-8 cannot encode

- **GIVEN** 一個只執行 `photos` 的入口，標準輸出以嚴格的 UTF-8 編碼
- **WHEN** 入口收到 `{"_async_worker": true, "_worker_type": "thumbnail", "job_id": "\ud800"}`，`job_id` 是落單的代理字元
- **THEN** 入口沒有執行 worker，回傳 `None`，沒有錯誤，並印出剛好一行合法的 UTF-8；`job_id` 的值寫成 JSON 跳脫 `\ud800`，解析後得到 `{"event": "worker_event_ignored", "reason": "not_accepted", "worker_type": "thumbnail", "accepted_types": ["photos"], "job_id": "\ud800"}`

### Requirement: The packaging service keeps collected log entries only for the current invocation

打包服務函式（`packager_app.lambda_handler`）SHALL 在每次呼叫一開始、處理事件之前，清空收集的 log，也就是 `helper.get_logs()` 回傳的那份模組層級清單，不論事件是什麼：`POST /api/packages`、`GET /api/packages/{package_id}` 或任何其他路由的 HTTP API 事件、帶 `_async_worker` 的事件，或需求「The packaging service serves only package routes and package workers」規定要忽略的事件。呼叫返回或拋出例外時，收集的 log SHALL 只有這次呼叫記下的紀錄。`helper.debug_print`、`helper.log_entry` 與 `helper.log_event` SHALL 維持原本收集與印出紀錄的方式。打包 worker 開始時 SHALL 仍清空收集的 log，所以存到 `packages/{package_id}/{package_id}_logs.json` 的打包 log SHALL 只有 worker 開始之後記下的紀錄，沒有前一次呼叫的紀錄。

#### Scenario: Do not carry entries across invocations

- **GIVEN** 已完成的任務 A 與任務 B，各至少有一張圖片；任務 B 以 `{"job_id": <任務 B>, "indices": [0]}` 建立的打包已完成，ZIP 仍在
- **WHEN** 打包服務在同一個行程先處理表列的前面呼叫，再處理 `POST /api/packages`，本文是 `{"job_id": <任務 B>, "indices": [0]}`，重用任務 B 的打包
- **THEN** `helper.get_logs()` 沒有任何一筆提到任務 A 的 `job_id`，或打包 P 的 `package_id`（有建立時）
- **AND** `helper.get_logs()` 沒有任何一筆的 `event` 是 `worker_event_ignored` 或 `event_ignored`
- **AND** 筆數等於打包服務只處理最後那個請求時記下的筆數，而且大於 0

##### Example: earlier invocations

| 前面的呼叫 | 它記下的紀錄 |
| --- | --- |
| `{"op": "get_package", "package_id": "p-of-job-A"}` | 一筆 `event_ignored` |
| `{"_async_worker": true, "_worker_type": "photos", "job_id": <任務 A>}` | 一筆帶 `job_id` 的 `worker_event_ignored` |
| `POST /api/packages`，本文是 `{"job_id": <任務 A>, "indices": [0]}`，建立打包 P | 派送打包 worker 之前一筆提到 P 的訊息 |

#### Scenario: Drop entries recorded before the invocation

- **GIVEN** 呼叫之前，收集的 log 已經有同一個行程記下、訊息是 `earlier-entry` 的一筆紀錄
- **WHEN** 打包服務處理表列的事件
- **THEN** 返回之後，`helper.get_logs()` 沒有訊息是 `earlier-entry` 的紀錄

##### Example: events

| 事件 | 說明 |
| --- | --- |
| `GET /api/packages/unknown-package` 的 HTTP API 事件 | 打包不存在 |
| `GET /api/jobs` 的 HTTP API 事件 | 不是打包服務的路由 |
| `{"_async_worker": true, "_worker_type": "photos", "job_id": "other-job"}` | 打包服務不執行的 worker |
| `{"op": "get_package", "package_id": "unknown-package"}` | 不屬於打包服務的事件 |
| 字串 `"get_package"` | 不是 JSON 物件 |

#### Scenario: Store only the worker's own entries in the package log

- **GIVEN** 已完成的任務 A，至少有一張圖片
- **WHEN** 打包服務處理 `POST /api/packages`，本文是 `{"job_id": <任務 A>, "indices": [0]}`，建立打包 P；接著處理要忽略的事件 `{"_async_worker": true, "_worker_type": "photos", "job_id": "other-job"}`；再執行 P 的打包 worker
- **THEN** `packages/{P}/{P}_logs.json` 是 `{"package_id": <P>, "logs": [...]}`，至少有一筆紀錄
- **AND** 那份 log 沒有任何一筆提到 `other-job`，也沒有任何一筆的 `event` 是 `worker_event_ignored`

## ADDED Requirements

### Requirement: 打包的錯誤代碼依先發生的錯誤決定

寫入 ZIP 的途中已經發生錯誤，離開時關閉 ZIP 檔又失敗時，打包服務 SHALL 以先發生的那個錯誤決定錯誤代碼、`package_failed` 的 `error_type` 與回給使用者的說明；關閉的錯誤只記進打包 log，而且只記例外的類別名稱。寫入都成功而關閉失敗時，ZIP 不完整，SHALL 以關閉的錯誤當成打包失敗，SHALL NOT 存成 `completed`。

#### Scenario: 寫入與關閉都失敗

- **GIVEN** 一個已認領的打包，寫入 ZIP 與關閉 ZIP 的情況如表列
- **WHEN** 打包 worker 執行到結束
- **THEN** 打包是 `failed`，錯誤代碼與 `package_failed` 的 `error_type` 如表列

##### Example: 錯誤的先後

| 寫入 ZIP | 關閉 ZIP | 錯誤代碼 | `error_type` |
| --- | --- | --- | --- |
| 第二張圖片拋出 `PermissionError` | 成功 | `1000` | `PermissionError` |
| 第二張圖片拋出 `PermissionError` | 再拋出 `OSError`（errno 28，空間不足） | `1000` | `PermissionError` |
| 成功 | 拋出 `OSError`（errno 28，空間不足） | `1001` | `OSError` |

### Requirement: 打包開始前清掉之前留下的暫存目錄

打包 worker 在 Lambda 裡認領成功之後，SHALL 在建立這次的暫存目錄之前，刪除系統暫存目錄裡名稱以 `pkg_` 開頭、之前的執行留下的目錄。函式逾時或執行環境當掉時，暫存目錄來不及刪，而 Lambda 重用同一個執行環境時不會清空 `/tmp`，留下的 ZIP 會佔掉下一次打包的空間。

- 其他名稱的檔案與目錄 SHALL NOT 被刪除。
- 不在 Lambda 裡執行時 SHALL NOT 刪除任何東西。
- 列不出目錄或刪不掉其中一個時，SHALL 記進打包 log，只記例外的類別名稱，接著處理其他目錄並照常打包。

#### Scenario: 清掉被中止的打包留下的檔案

- **GIVEN** 系統暫存目錄有 `pkg_old/images.zip` 與 `other/file`，環境如表列
- **WHEN** 打包 worker 執行一個有 2 個核准圖片網址的打包
- **THEN** 打包是 `completed`，`pkg_old` 與 `other` 是否存在如表列

##### Example: 執行環境

| 環境 | `pkg_old` | `other` |
| --- | --- | --- |
| Lambda | 已刪除 | 存在 |
| Lambda，但刪除 `pkg_old` 時拋出 `PermissionError` | 存在 | 存在 |
| 不是 Lambda | 存在 | 存在 |
