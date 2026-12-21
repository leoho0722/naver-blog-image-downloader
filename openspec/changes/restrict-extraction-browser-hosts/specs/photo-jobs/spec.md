## ADDED Requirements

### Requirement: 不存在的文章以文章不存在的失敗結束

一般任務與 AI 任務遇到不存在的文章時，SHALL 以相同的失敗種類與說明結束。這個需求說的「文章文件」是網址屬於這篇文章的 Naver 頁面：網址是重新導向之後的最終網址，經需求「Photo jobs accept only single Naver blog article URLs」的規則整理之後，和任務的 `blog_url` 相同。桌面版文章頁、它內嵌的 `/PostView.naver` 與手機版文章頁都算。

擷取沒有讀到這篇文章的照片或正文，而且有以下任一證據時，這篇文章 SHALL 視為不存在：

- 文章文件回 HTTP 404。
- Naver 在文章文件以刪除說明取代文章內容，說明含有 `게시물이 삭제되었거나 다른 페이지로 변경되었습니다`（意思是「文章已刪除或變更為其他頁面」）。這種頁面的狀態碼是 200。

不公開的文章、暫時讀不到的文章，以及沒有照片的文章 SHALL NOT 視為不存在。

文章不存在時，擷取任務的 worker SHALL 以 `fail` 結束任務，`result` 的 `failure_category` SHALL 是字串 `article_not_found`，`errors` SHALL 剛好是 `["找不到這篇文章，可能已被刪除，或網址有誤。"]`，`total_images`、`successful_downloads` 與 `failure_downloads` SHALL 是 0，`image_urls` SHALL 是空的。其他任務的 `result` SHALL NOT 帶 `failure_category`。

`GET /api/jobs/{job_id}` 對這種任務的回應，依 `backend-job-service` 需求「The job service answers the job status route」。這種任務都已經被 worker 認領，所以以同一把 `Idempotency-Key` 重送時，依 `create` 既有的規則算已受理：兩條提交路由 SHALL 照舊回 HTTP 202 與 `status` `processing`，不再派送 worker，用戶端接著查詢才得到 HTTP 404。

#### Scenario: 兩種任務對不存在的文章有相同的結果

- **GIVEN** 文章是表列的情況，任務是表列的種類
- **WHEN** worker 處理這個任務，之後用戶端送出 `GET /api/jobs/{job_id}`
- **THEN** 保存的任務是 `failed`，`result.failure_category` 是 `article_not_found`，`result.errors` 是 `["找不到這篇文章，可能已被刪除，或網址有誤。"]`，`result.image_urls` 是空的；查詢的回應是 HTTP 404，`status` 是 `failed`，`error` 是同一句說明

##### Example: 不存在的文章

| 任務種類 | 文章的情況 |
| --- | --- |
| 一般 | 桌面版文章頁回 200，內嵌的 `/PostView.naver` 回 404 |
| 一般 | 桌面版文章頁回 404（部落格不存在） |
| 一般 | 桌面版文章頁回 200，內容只有刪除說明 |
| AI | 桌面版文章頁回 200，內嵌的 `/PostView.naver` 回 404 |
| AI | 桌面版文章頁回 404（部落格不存在） |
| AI | 桌面版文章頁回 200，內容只有刪除說明 |

#### Scenario: 其他失敗不當成文章不存在

- **GIVEN** 文章是表列的情況，任務是表列的種類
- **WHEN** worker 處理這個任務，之後用戶端送出 `GET /api/jobs/{job_id}`
- **THEN** 保存的任務是 `failed`，`result` 沒有 `failure_category`，查詢的回應是 HTTP 500

##### Example: 不算不存在的情況

| 任務種類 | 文章的情況 |
| --- | --- |
| 一般 | 不公開：`/PostView.naver` 回 200，然後把瀏覽器帶到文章列表 |
| 一般 | 等不到圖片元素，瀏覽器仍停在這篇文章 |
| AI | 不公開：桌面版與手機版都回 200，沒有正文 |
| AI | 文章頁回 503 |

#### Scenario: 重送不存在的文章的任務

- **GIVEN** worker 認領之後以文章不存在結束的任務：`status` 是 `failed`，`worker_claimed_at` 不是 `null`，`result.failure_category` 是 `article_not_found`
- **WHEN** 用戶端以同一把 `Idempotency-Key` 與同一篇文章再送一次表列的路由，之後送出 `GET /api/jobs/{job_id}`
- **THEN** 提交的回應是 HTTP 202，`job_id` 是同一個任務，`status` 是 `processing`；沒有派送 worker，保存的任務不變；查詢的回應是 HTTP 404 與 `找不到這篇文章，可能已被刪除，或網址有誤。`

##### Example: 重送的路由

| 路由 | 任務的 `parser` |
| --- | --- |
| `POST /api/photos` | `regular` |
| `POST /api/photos/agent` | `ai` |
