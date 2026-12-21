## ADDED Requirements

### Requirement: AI 任務讀不到不存在的文章時以文章不存在結束

Go 後端讀不到文章正文，原本要以「讀不到文章」失敗時，SHALL 先看這次讀取有沒有 `photo-jobs` 需求「不存在的文章以文章不存在的失敗結束」列出的證據：

- 桌面版文章頁、內嵌的 `mainFrame` 或手機版文章頁回 HTTP 404，而且重新導向之後的最終網址仍是這篇文章。
- 上述任一種頁面回 HTTP 200，最終網址仍是這篇文章，內容含有那個需求寫的刪除說明。

有任一證據時，任務 SHALL 以那個需求規定的結果失敗，`parse_failed` 紀錄的 `failure_category` SHALL 是 `article_not_found`；都沒有時 SHALL 照舊以 `article_unreadable` 失敗。讀到文章正文時，這些證據 SHALL NOT 影響結果。

讀取頁面的順序與次數 SHALL 照需求「AI extraction returns verified photos in article order」，不因為這個需求而改變。文章不存在時 SHALL NOT 呼叫模型，也 SHALL NOT 請求任何圖片。

#### Scenario: 分辨不存在與讀不到

- **GIVEN** 任務的文章是 `https://blog.naver.com/user/12345`，Naver 的回應如表列
- **WHEN** worker 解析這篇文章
- **THEN** 任務是 `failed`，`parse_failed` 紀錄的 `failure_category` 如表列，沒有呼叫模型，也沒有請求圖片

##### Example: 回應與失敗種類

| 桌面版文章頁 | `mainFrame` | 手機版文章頁 | `failure_category` |
| --- | --- | --- | --- |
| 200，有 `mainFrame` | 404 | 404 | `article_not_found` |
| 404 | 沒有 | 轉到 `/MobileErrorView.naver`，200 | `article_not_found` |
| 200，只有刪除說明 | 沒有 | 轉到 `/MobileErrorView.naver`，200 | `article_not_found` |
| 200，有 `mainFrame` | 200，只有刪除說明 | 轉到 `/MobileErrorView.naver`，200 | `article_not_found` |
| 503 | 沒有 | 200，只有刪除說明 | `article_not_found` |
| 503 | 沒有 | 404 | `article_not_found` |
| 200，有 `mainFrame` | 200，沒有正文 | 200，沒有正文 | `article_unreadable` |
| 503 | 沒有 | 503 | `article_unreadable` |
| 轉到另一篇文章，404 | 沒有 | 200，沒有正文 | `article_unreadable` |

#### Scenario: 讀到正文時不看證據

- **GIVEN** 桌面版文章頁有 `mainFrame`，`mainFrame` 回 404，手機版文章頁回 200，正文有一張驗證得過的照片
- **WHEN** worker 解析這篇文章
- **THEN** 任務是 `completed`，`image_urls` 有這張照片
