## Why

擷取用的瀏覽器開啟文章之後，會停在哪裡目前沒有檢查，造成兩個問題：

1. **可能前往任何外部主機**（#142）。瀏覽器會跟著 HTTP 重新導向、meta refresh、頁面的 JS 導覽與 iframe 前往任何主機，並執行那裡的程式。這個瀏覽器為了能在 Lambda 執行，關掉了 Chromium 的 sandbox，載入外部頁面的風險比一般瀏覽器高。Go 的 AI 解析器已經只連核准的主機，Python 這一邊還沒有。目前沒有發現 Naver 上可利用的開放式重新導向，這一項是預防性的加固。
2. **會把別篇文章的照片當成這一篇的**。文章不存在或不公開時，Naver 會把瀏覽器帶到這個部落格的文章列表，一般任務就回傳列表裡的照片，任務還標成已完成。2026-12-21 實測，一篇已刪除的文章回了 406 張不相干的照片。沒有拿到照片時，使用者看到的則是「等待圖片元素超時」，看不出是文章不存在。

## What Changes

**瀏覽器只連得到 Naver**

- 擷取用的瀏覽器只連得到 `naver.com` 與 `pstatic.net`（含所有子網域）。其他主機與任何 IP 位址都收不到請求，不論是用哪一種方式前往：重新導向的每一跳、meta refresh、JS 導覽、iframe、圖片與 script 這類子資源、WebSocket、WebRTC。
- 限制做在 Chromium 的網路層（啟動參數 `--host-resolver-rules`，以及不讓 WebRTC 直接送 UDP 的 `--force-webrtc-ip-handling-policy`）。#142 原本建議的 `page.route` 擋不住 HTTP 重新導向，2026-12-21 已實測確認，比較結果寫在 design.md。
- 文章頁面本身被帶離 Naver、因此沒有取得照片時，任務以固定的白話說明失敗：「文章頁面轉往 Naver 以外的網站，無法擷取照片。」。
- 有導覽被擋下時，每次擷取最多印一行 `extraction_navigation_blocked` 紀錄，只記主機名稱，不記路徑與查詢字串。

**文章不存在時回 404**

- 文章不存在時，一般任務與 AI 任務都以「找不到這篇文章，可能已被刪除，或網址有誤。」失敗，`GET /api/jobs/{job_id}` 回 **HTTP 404**，內容帶 `job_id`、`status: "failed"`、`error` 與 `result`。這和「任務不存在」的 404（只有 `error`）以有沒有 `status` 分辨。
- 不存在的依據有兩種：文章文件回 HTTP 404，或頁面顯示 Naver 的刪除說明。只看 404 不夠：抽樣到的 50 篇不存在的文章，有 24 篇的狀態碼是 200。
- 其他失敗維持 HTTP 500。`POST /api/photos` 與 `POST /api/photos/agent` 的狀態碼不變：提交時還不知道文章存不存在，所以照舊先回 202，Web 在查詢進度時拿到 404。

**不再回傳別篇文章的照片**

- 一般任務只從這篇文章的頁面讀照片。瀏覽器被帶到別的 Naver 頁面（例如不公開的文章會被帶到文章列表）時，任務以「無法讀取這篇文章，請確認網址是否正確，或稍後再試。」失敗，HTTP 狀態碼是 500。這一句和 AI 任務現有的說明相同。

**版號**：後端 minor（`3.1.4` → `3.2.0`），Go 後端 minor（`1.0.13` → `1.1.0`），因為 API 的回應碼與使用者看到的說明改變。

## Capabilities

### New Capabilities

（無）

### Modified Capabilities

- `photo-jobs`：新增需求「不存在的文章以文章不存在的失敗結束」，寫明兩種任務共用的判斷依據、失敗種類與說明。
- `backend-photo-extraction`：
  - 新增需求「擷取用的瀏覽器只連得到 Naver 的主機」、「被擋下的導覽留下紀錄，文章頁面離開 Naver 時以固定說明失敗」與「一般任務只從這篇文章的頁面讀取照片」。
  - 修改既有需求「Python opens only Naver blog URLs」：起始網址之後的重新導向與導覽改由新需求規範。
  - 修改既有需求「The job status route reports the stored regular job」：文章不存在的失敗任務回 404。
- `backend-job-service`：修改既有需求「The job service answers the job status route」：文章不存在的失敗任務回 404。
- `backend-ai-photo-parser`：新增需求「AI 任務讀不到不存在的文章時以文章不存在結束」。

被修改的既有需求依專案規則改寫成正體中文，上面沒有提到的行為不變。

## Impact

- Affected specs: photo-jobs, backend-photo-extraction, backend-job-service, backend-ai-photo-parser
- Affected code:
  - New: apps/backend/src/extraction/browser_hosts.py, apps/backend/src/extraction/article_page.py, apps/backend/tests/test_browser_hosts.py, apps/backend/tests/test_article_page.py, apps/backend/tests/test_unavailable_article_flow.py, apps/backend/tests/test_extraction_in_chromium.py, apps/backend-go/article_not_found_test.go
  - Modified: apps/backend/src/extraction/naver.py, apps/backend/src/data_models.py, apps/backend/src/jobs/submission.py, apps/backend/src/routes/jobs.py, apps/backend/tests/browser_fakes.py, apps/backend/tests/flow_fakes.py, apps/backend/tests/test_browser_cleanup.py, apps/backend/tests/test_extraction_result.py, apps/backend/tests/test_extraction_deadline.py, apps/backend/tests/test_extraction_flow.py, apps/backend/tests/test_resource_routes.py, apps/backend/tests/api.http, apps/backend/pyproject.toml, apps/backend/uv.lock, apps/backend/README.md, apps/backend/docs/README_zh-TW.md, apps/backend/docs/README_en-US.md, apps/backend/CLAUDE.md, apps/backend-go/article.go, apps/backend-go/parser.go, apps/backend-go/worker.go, apps/backend-go/job_service_client.go, apps/backend-go/article_test.go, apps/backend-go/worker_claim_test.go, apps/backend-go/job_service_client_test.go, apps/backend-go/observability_test.go, apps/backend-go/submission_test.go, apps/backend-go/README.md, apps/backend-go/VERSION, contracts/job/operations.json, infra/README.md
  - Removed: none
- 部署：Backend CD（`backend-v3.2.0`）與 Backend Go CD（`backend-go-v1.1.0`），先後都可以。CloudFormation 模板、平台與 CI 都不變。
- Web 不用改：查詢進度收到 404 時，用戶端已經會停止輪詢並原樣顯示 `error`（既有測試涵蓋）。
- 關聯 issue：#142。
