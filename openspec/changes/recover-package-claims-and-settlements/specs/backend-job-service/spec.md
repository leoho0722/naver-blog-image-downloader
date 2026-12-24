## ADDED Requirements

### Requirement: 任務文件在讀取之後消失時重新判斷

任務服務以讀到的 ETag 作為條件寫入任務文件時，S3 回 `NoSuchKey`（讀取之後任務文件被刪除，例如生命週期規則清掉）SHALL 和條件衝突一樣處理：重新讀取再判斷一次，次數的上限和條件衝突共用。重新讀取時任務文件已不存在，SHALL 得到和任務從來不存在時相同的結果，SHALL NOT 讓這次呼叫以錯誤結束。S3 的其他錯誤，包括儲存桶不存在的 `NoSuchBucket`，SHALL 照舊往外拋。

#### Scenario: 寫入時任務文件已被刪除

- **GIVEN** 任務服務讀到一個任務之後，任務文件在寫入之前被刪除，所以 S3 以 `NoSuchKey` 拒絕寫入
- **WHEN** 任務服務處理表列的請求
- **THEN** 結果如表列，這次呼叫沒有以錯誤結束

##### Example: 各請求的結果

| 請求 | 讀到的任務 | 結果 |
| --- | --- | --- |
| 內部操作 `claim` | 還沒有到期限、沒有被認領的 `processing` 任務 | 錯誤代號是 `not_found` |
| `GET /api/jobs/{job_id}` | 已過期限的 `processing` 任務 | HTTP 404，和任務不存在時相同 |
| 內部操作 `create`，任務 ID、`blog_url` 與 `parser` 都相同 | 已過期限的 `processing` AI 任務，`dispatch_confirmed_at` 與 `worker_claimed_at` 都是 `null` | 重新建立任務：`created` 是 `true`，`next` 是 `dispatch`，保存的任務是 `processing` |

#### Scenario: 儲存桶不存在時照舊以錯誤結束

- **GIVEN** 任務服務讀到一個還沒有到期限、沒有被認領的任務
- **WHEN** 寫入認領時 S3 回 `NoSuchBucket`
- **THEN** 這次呼叫以那個錯誤結束
