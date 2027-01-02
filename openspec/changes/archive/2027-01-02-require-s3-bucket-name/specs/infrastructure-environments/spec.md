## ADDED Requirements

### Requirement: 讀寫照片 bucket 的函式沒有設定 bucket 名稱時不啟動

任務服務與打包服務 SHALL 只使用環境變數 `S3_BUCKET_NAME` 指定的 bucket。這個變數沒有設定或是空字串時，這兩支函式 SHALL 在載入時就以錯誤結束，錯誤訊息 SHALL 寫明缺少的是 `S3_BUCKET_NAME`，並且 SHALL NOT 讀寫任何 bucket。這時處理函式沒有執行，所以 SHALL NOT 印出任何事件紀錄，包括 `backend-job-service` 規定 `complete` 與 `fail` 以函式錯誤結束時要印的 `job_result_failed`。後端程式 SHALL NOT 含有任何 bucket 名稱當作預設值。

照片函式不讀寫照片 bucket，它在沒有 `S3_BUCKET_NAME` 時 SHALL 照常載入。

#### Scenario: 沒有設定 bucket 名稱時服務不啟動

- **GIVEN** 環境變數 `S3_BUCKET_NAME` 沒有設定或是空字串
- **WHEN** 載入任務服務或打包服務的入口
- **THEN** 載入在建立 S3 用戶端之前就以錯誤結束，訊息含 `S3_BUCKET_NAME`，不含任何 bucket 名稱，也沒有印出任何事件紀錄

##### Example: 兩支服務與兩種缺少的情況

| 入口 | `S3_BUCKET_NAME` | 結果 |
| --- | --- | --- |
| `job_service_app` | 沒有設定 | 載入失敗，`RuntimeError: S3_BUCKET_NAME 未設定` |
| `job_service_app` | 空字串 | 載入失敗，`RuntimeError: S3_BUCKET_NAME 未設定` |
| `packager_app` | 沒有設定 | 載入失敗，`RuntimeError: S3_BUCKET_NAME 未設定` |
| `packager_app` | 空字串 | 載入失敗，`RuntimeError: S3_BUCKET_NAME 未設定` |

#### Scenario: 使用設定的 bucket

- **GIVEN** 環境變數 `S3_BUCKET_NAME` 是 `example-photo-bucket`
- **WHEN** 載入任務服務或打包服務的入口
- **THEN** 載入成功，函式使用的 bucket 名稱是 `example-photo-bucket`

#### Scenario: 照片函式不需要 bucket 名稱

- **GIVEN** 環境變數 `S3_BUCKET_NAME` 沒有設定或是空字串
- **WHEN** 載入照片函式的入口 `app`
- **THEN** 載入成功
