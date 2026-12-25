# backend-ai-photo-parser Specification

## Purpose

Provide AI-assisted extraction of high-quality photos from public Naver Blog posts in the test and production environments, each on its own resources. Publish extraction jobs in the existing S3 format so Python can serve job status and deliver ZIP downloads.

## Requirements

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


<!-- @trace
source: align-go-submission-outcomes
updated: 2026-12-24
code:
  - .devcontainer/devcontainer.json
  - .github/workflows/backend-cd.yml
  - .github/workflows/backend-ci.yml
  - .github/workflows/backend-go-cd.yml
  - .github/workflows/backend-go-ci.yml
  - .github/workflows/deploy-pages.yml
  - .github/workflows/web-ci.yml
  - CLAUDE.md
  - README.md
  - apps/backend-go/CLAUDE.md
  - apps/backend-go/Dockerfile
  - apps/backend-go/README.md
  - apps/backend-go/VERSION
  - apps/backend-go/article.go
  - apps/backend-go/candidates.go
  - apps/backend-go/go.mod
  - apps/backend-go/go.sum
  - apps/backend-go/http.go
  - apps/backend-go/job_service_client.go
  - apps/backend-go/main.go
  - apps/backend-go/observability.go
  - apps/backend-go/parser.go
  - apps/backend-go/secret.go
  - apps/backend-go/submission.go
  - apps/backend-go/submission_error_codes.go
  - apps/backend-go/testdata/naver_smarteditor_mobile.html
  - apps/backend-go/worker.go
  - apps/backend/CLAUDE.md
  - apps/backend/README.md
  - apps/backend/docs/README_en-US.md
  - apps/backend/pyproject.toml
  - apps/backend/src/blog_url.py
  - apps/backend/src/extraction/naver.py
  - apps/backend/src/request_body.py
  - apps/backend/src/routes/jobs.py
  - apps/backend/src/submission_request_errors.py
  - apps/backend/uv.lock
  - apps/web/.env.example
  - apps/web/.npmrc
  - apps/web/CLAUDE.md
  - apps/web/leokit-scope-plugin.ts
  - apps/web/package.json
  - apps/web/src/components/blog-input/BlogInputForm.tsx
  - apps/web/src/components/blog-input/LeoKitBlogControls.tsx
  - apps/web/src/components/blog-input/leokit-blog-controls.css
  - apps/web/src/components/download/DownloadProgress.tsx
  - apps/web/src/lib/api/client.ts
  - apps/web/src/lib/api/photos.ts
  - apps/web/src/lib/config/api.ts
  - apps/web/src/lib/i18n/messages/en.json
  - apps/web/src/lib/i18n/messages/ja.json
  - apps/web/src/lib/i18n/messages/ko.json
  - apps/web/src/lib/i18n/messages/zh-TW.json
  - apps/web/src/lib/stores/use-blog-input-store.ts
  - apps/web/src/lib/stores/use-download-store.ts
  - apps/web/src/pages/GalleryPage.tsx
  - apps/web/src/vite-env.d.ts
  - apps/web/vite.config.ts
  - contracts/job/README.md
  - contracts/job/blog_urls.json
  - contracts/job/operations.json
  - contracts/job/submission_request_errors.json
  - infra/README.md
  - infra/account-bootstrap.yaml
  - infra/ai-parser.yaml
  - infra/contract/aiparser/doc.go
  - infra/contract/aiparser/paths.go
  - infra/contract/platform/paths.go
  - infra/params/naver-account-bootstrap.json
  - infra/params/prod-ai-parser.json
  - infra/params/prod-api-gateway.json
  - infra/params/prod-photo-resources.json
  - infra/params/test-api-gateway.json
  - infra/params/test-photo-resources.json
  - infra/photo-resources.yaml
  - apps/backend-go/dispatch.go
tests:
  - apps/backend-go/article_test.go
  - apps/backend-go/candidates_test.go
  - apps/backend-go/dispatch_test.go
  - apps/backend-go/helpers_test.go
  - apps/backend-go/http_test.go
  - apps/backend-go/infra_contract_test.go
  - apps/backend-go/job_service_client_test.go
  - apps/backend-go/job_state_test.go
  - apps/backend-go/main_test.go
  - apps/backend-go/observability_test.go
  - apps/backend-go/parser_test.go
  - apps/backend-go/secret_test.go
  - apps/backend-go/submission_error_codes_test.go
  - apps/backend-go/submission_test.go
  - apps/backend-go/worker_claim_test.go
  - apps/backend/tests/api.http
  - apps/backend/tests/flow_wiring.py
  - apps/backend/tests/test_ai_image_download.py
  - apps/backend/tests/test_ai_job_state.py
  - apps/backend/tests/test_ai_packaging.py
  - apps/backend/tests/test_blog_url.py
  - apps/backend/tests/test_extraction_deadline.py
  - apps/backend/tests/test_extraction_flow.py
  - apps/backend/tests/test_malformed_request_body.py
  - apps/backend/tests/test_photo_job_routes.py
  - apps/backend/tests/test_regular_job_submission.py
  - apps/backend/tests/test_submission_request_errors.py
  - apps/web/src/__tests__/build/leokit-scope-plugin.test.ts
  - apps/web/src/__tests__/components/blog-input/BlogInputForm.test.tsx
  - apps/web/src/__tests__/components/download/DownloadProgress.test.tsx
  - apps/web/src/__tests__/lib/api/client.test.ts
  - apps/web/src/__tests__/lib/services/url-validator.test.ts
  - apps/web/src/__tests__/pages/GalleryPage.test.tsx
  - apps/web/src/__tests__/pages/HomePage.test.tsx
  - infra/contract/account/account_bootstrap_test.go
  - infra/contract/account/policy_test.go
  - infra/contract/aiparser/ai_parser_test.go
  - infra/contract/aiparser/helpers_test.go
  - infra/contract/platform/exports_test.go
  - infra/contract/shared/photo_resources_test.go
  - infra/contract/workflows/backend_cd_test.go
  - infra/contract/workflows/backend_go_cd_test.go
  - infra/contract/workflows/backend_go_ci_test.go
  - infra/contract/workflows/deploy_test_test.go
  - infra/contract/workflows/helpers_test.go
-->

---
### Requirement: Test extraction infrastructure can be provisioned independently

CloudFormation SHALL provision a shared private S3 bucket from the photo storage template, the Python test Lambda function and its execution role from the shared photo resources template, and the Go test Lambda function and its distinct execution role from the AI parser template, all with `Environment` set to `test`. The test API Gateway SHALL be its own stack and SHALL route `/api/photos/agent` to the Go function exported by the test AI parser stack. The stacks SHALL take both test container images as inputs, configure the test job service and packaging service functions to use the test bucket by importing its name from the test photo storage stack, the Python function to reach jobs only through the test job service, and the Go function to reach jobs through the test job service by importing `test-JobServiceFunctionArn`, and output the ARNs of the Go function, the test job service function, and the test packaging service function, and the bucket name; the Python function's ARN SHALL NOT be exported. An operator SHALL be able to update the test stacks either locally or through the manually triggered test deployment workflow. The Python role SHALL allow `lambda:InvokeFunction` only on the test job service function and SHALL allow no S3 action; the Go role SHALL allow no S3 action and SHALL allow `lambda:InvokeFunction` only on its own function and the test job service function. The test web origin SHALL be able to retrieve a ZIP using its signed S3 URL. The Go function SHALL receive the Anthropic credential only as the ARN of a Secrets Manager secret in `ANTHROPIC_SECRET_ARN`, SHALL read the `ANTHROPIC_API_KEY` field of that secret during initialization and, after a transient read failure, SHALL retry the read on a later invocation no more than once per cooldown period. A read rejected because the secret does not exist, access is denied, or the request is invalid SHALL be a permanent configuration error that is not retried, and its role SHALL allow `secretsmanager:GetSecretValue` only on that secret. The function configuration SHALL NOT contain the API key. The model written in the AI parser template SHALL be an identifier that the Go parser accepts.

#### Scenario: Provision test workers and storage from source control

- **GIVEN** test images and test configuration are available
- **WHEN** an operator deploys the photo storage template, the shared photo resources template, the AI parser template, and the API Gateway template with the two test functions, all with `Environment` set to `test`
- **THEN** the AI route invokes the Go test function and the regular route invokes the test job service, each function runs under its own test role, the job service and the packaging service use the bucket of the test photo storage stack, and the Python function and the Go function read and write jobs only through the test job service

#### Scenario: Keep the API key out of the function configuration

- **GIVEN** the test infrastructure is deployed with a test secret ARN
- **WHEN** an operator reads the Go function configuration
- **THEN** its environment contains the secret ARN and no API key value

#### Scenario: Rotate the API key without redeploying

<!-- 只能在真實環境驗證，沒有自動化測試。證據：change add-go-agent-photo-parser 任務 5.12。delta spec 帶到這個情境時，要保留這則註解，並在 tasks.md 寫 spectra-exclude。 -->

- **GIVEN** the Go function reads its key from the test secret
- **WHEN** an operator stores a new key value in the same secret and a new execution environment starts
- **THEN** the new execution environment uses the new key without a stack update

#### Scenario: Limit what the test Python role can invoke

- **GIVEN** the shared photo resources template deployed with `Environment` set to `test`
- **WHEN** an operator reads the policies of the Python test role
- **THEN** `lambda:InvokeFunction` is allowed only on the test job service function, by its unqualified ARN and by its qualified ARNs, and no S3 action is allowed


<!-- @trace
source: 06-retire-photo-function-routes
updated: 2026-12-19
code:
  - .github/workflows/deploy-test.yml
  - .github/workflows/platform-cd.yml
  - .github/workflows/platform-ci.yml
  - CLAUDE.md
  - apps/backend-go/CLAUDE.md
  - apps/backend-go/README.md
  - apps/backend-go/VERSION
  - apps/backend-go/go.mod
  - apps/backend-go/go.sum
  - apps/backend-go/http.go
  - apps/backend-go/job_service_client.go
  - apps/backend-go/job_store.go
  - apps/backend-go/main.go
  - apps/backend-go/parser.go
  - apps/backend-go/submission.go
  - apps/backend-go/worker.go
  - apps/backend/CLAUDE.md
  - apps/backend/README.md
  - apps/backend/docs/README_en-US.md
  - apps/backend/docs/README_zh-TW.md
  - apps/backend/pyproject.toml
  - apps/backend/src/app.py
  - apps/backend/src/data_models.py
  - apps/backend/src/extraction/naver.py
  - apps/backend/src/job_service_app.py
  - apps/backend/src/jobs/__init__.py
  - apps/backend/src/jobs/api.py
  - apps/backend/src/jobs/client.py
  - apps/backend/src/jobs/errors.py
  - apps/backend/src/jobs/repository.py
  - apps/backend/src/jobs/service.py
  - apps/backend/src/packager/api.py
  - apps/backend/src/packager/service.py
  - apps/backend/src/packager_app.py
  - apps/backend/src/router.py
  - apps/backend/src/routes/__init__.py
  - apps/backend/src/routes/job_responses.py
  - apps/backend/src/routes/jobs.py
  - apps/backend/src/routes/package_responses.py
  - apps/backend/src/routes/packages.py
  - apps/backend/src/routes/photos.py
  - apps/backend/src/workers.py
  - apps/backend/uv.lock
  - contracts/job/README.md
  - contracts/job/operations.json
  - infra/README.md
  - infra/ai-parser.yaml
  - infra/contract/aiparser/doc.go
  - infra/contract/aiparser/paths.go
  - infra/contract/deletion.go
  - infra/contract/doc.go
  - infra/contract/platform/doc.go
  - infra/contract/platform/paths.go
  - infra/contract/shared/doc.go
  - infra/contract/shared/paths.go
  - infra/params/prod-ai-parser.json
  - infra/params/prod-photo-resources.json
  - infra/params/prod-photo-storage.json
  - infra/params/test-photo-storage.json
  - infra/photo-resources.yaml
  - infra/platform/VERSION
  - infra/platform/photo-storage.yaml
tests:
  - apps/backend-go/dispatch_test.go
  - apps/backend-go/helpers_test.go
  - apps/backend-go/http_test.go
  - apps/backend-go/infra_contract_test.go
  - apps/backend-go/job_service_client_test.go
  - apps/backend-go/job_state_test.go
  - apps/backend-go/observability_test.go
  - apps/backend-go/parser_test.go
  - apps/backend-go/secret_test.go
  - apps/backend-go/submission_test.go
  - apps/backend-go/worker_claim_test.go
  - apps/backend/tests/flow_fakes.py
  - apps/backend/tests/flow_wiring.py
  - apps/backend/tests/test_architecture_boundaries.py
  - apps/backend/tests/test_debug_output_scope.py
  - apps/backend/tests/test_extraction_deadline.py
  - apps/backend/tests/test_extraction_flow.py
  - apps/backend/tests/test_flow_fakes_lambda.py
  - apps/backend/tests/test_http_helpers.py
  - apps/backend/tests/test_invocation_log_scope.py
  - apps/backend/tests/test_job_service_client_calls.py
  - apps/backend/tests/test_job_service_packaging.py
  - apps/backend/tests/test_job_service_writes.py
  - apps/backend/tests/test_packager_service.py
  - apps/backend/tests/test_packaging_flow.py
  - apps/backend/tests/test_photo_function_entry.py
  - apps/backend/tests/test_photo_job_routes.py
  - apps/backend/tests/test_photo_submission_forward.py
  - apps/backend/tests/test_resource_routes.py
  - apps/backend/tests/test_routes.py
  - apps/backend/tests/test_workers.py
  - infra/contract/account/account_bootstrap_test.go
  - infra/contract/aiparser/ai_parser_test.go
  - infra/contract/aiparser/helpers_test.go
  - infra/contract/deletion_test.go
  - infra/contract/platform/api_gateway_test.go
  - infra/contract/platform/exports_test.go
  - infra/contract/platform/helpers_test.go
  - infra/contract/platform/photo_storage_test.go
  - infra/contract/platform/public_entry_test.go
  - infra/contract/shared/helpers_test.go
  - infra/contract/shared/photo_resources_test.go
  - infra/contract/workflows/backend_cd_test.go
  - infra/contract/workflows/backend_go_cd_test.go
  - infra/contract/workflows/backend_go_ci_test.go
  - infra/contract/workflows/deploy_test_test.go
  - infra/contract/workflows/image_inputs_behavior_test.go
  - infra/contract/workflows/infra_ci_test.go
  - infra/contract/workflows/platform_cd_behavior_test.go
  - infra/contract/workflows/platform_cd_test.go
  - infra/contract/workflows/platform_ci_test.go
-->

---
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


<!-- @trace
source: align-go-submission-outcomes
updated: 2026-12-24
code:
  - .devcontainer/devcontainer.json
  - .github/workflows/backend-ci.yml
  - .github/workflows/backend-go-ci.yml
  - .github/workflows/deploy-pages.yml
  - .github/workflows/web-ci.yml
  - README.md
  - apps/backend-go/Dockerfile
  - apps/backend-go/README.md
  - apps/backend-go/candidates.go
  - apps/backend-go/go.mod
  - apps/backend-go/go.sum
  - apps/backend-go/main.go
  - apps/backend-go/observability.go
  - apps/backend-go/parser.go
  - apps/backend-go/secret.go
  - apps/backend-go/testdata/naver_smarteditor_mobile.html
  - apps/backend-go/worker.go
  - apps/backend/pyproject.toml
  - apps/web/.env.example
  - apps/web/.npmrc
  - apps/web/leokit-scope-plugin.ts
  - apps/web/package.json
  - apps/web/src/components/blog-input/BlogInputForm.tsx
  - apps/web/src/components/blog-input/LeoKitBlogControls.tsx
  - apps/web/src/components/blog-input/leokit-blog-controls.css
  - apps/web/src/components/download/DownloadProgress.tsx
  - apps/web/src/lib/api/client.ts
  - apps/web/src/lib/api/photos.ts
  - apps/web/src/lib/config/api.ts
  - apps/web/src/lib/i18n/messages/en.json
  - apps/web/src/lib/i18n/messages/ja.json
  - apps/web/src/lib/i18n/messages/ko.json
  - apps/web/src/lib/i18n/messages/zh-TW.json
  - apps/web/src/lib/stores/use-blog-input-store.ts
  - apps/web/src/lib/stores/use-download-store.ts
  - apps/web/src/pages/GalleryPage.tsx
  - apps/web/src/vite-env.d.ts
  - apps/web/vite.config.ts
  - infra/README.md
  - apps/backend-go/http.go
  - apps/backend-go/submission.go
  - apps/backend-go/dispatch.go
  - apps/backend-go/job_service_client.go
  - apps/backend-go/submission_error_codes.go
  - apps/backend-go/CLAUDE.md
  - apps/backend-go/VERSION
  - apps/backend/src/submission_request_errors.py
  - apps/backend/uv.lock
  - contracts/job/submission_request_errors.json
  - contracts/job/README.md
  - infra/ai-parser.yaml
tests:
  - apps/backend-go/candidates_test.go
  - apps/backend-go/infra_contract_test.go
  - apps/backend-go/job_state_test.go
  - apps/backend-go/observability_test.go
  - apps/backend-go/parser_test.go
  - apps/backend-go/secret_test.go
  - apps/backend-go/worker_claim_test.go
  - apps/backend/tests/test_ai_image_download.py
  - apps/backend/tests/test_ai_job_state.py
  - apps/backend/tests/test_ai_packaging.py
  - apps/web/src/__tests__/build/leokit-scope-plugin.test.ts
  - apps/web/src/__tests__/components/blog-input/BlogInputForm.test.tsx
  - apps/web/src/__tests__/components/download/DownloadProgress.test.tsx
  - apps/web/src/__tests__/lib/api/client.test.ts
  - apps/web/src/__tests__/pages/GalleryPage.test.tsx
  - apps/web/src/__tests__/pages/HomePage.test.tsx
  - apps/backend-go/helpers_test.go
  - apps/backend-go/main_test.go
  - apps/backend-go/http_test.go
  - apps/backend-go/submission_test.go
  - apps/backend-go/dispatch_test.go
  - apps/backend-go/job_service_client_test.go
  - apps/backend/tests/test_regular_job_submission.py
-->

---
### Requirement: AI extraction returns verified photos in article order

The Go backend SHALL publish distinct body-photo URLs in article order. Each URL SHALL be a validated HTTPS URL for an allowed image host and SHALL identify the highest available quality supported by article evidence and a verified CDN transformation when applicable. Image verification SHALL decode JPEG, PNG, GIF, and WebP dimensions, and image requests SHALL advertise only those formats. A completed result SHALL contain `total_images`, `successful_downloads`, `failure_downloads`, `image_urls`, `errors`, and `elapsed_time` in the existing result format. `total_images` SHALL count every selected body photo, including photos that were skipped; selected photos that resolve to the same verified URL SHALL count once. Images without a source, without HTTPS, or outside the allowed hosts SHALL NOT become candidates and SHALL NOT be requested. When the article is readable, a selected photo that redirects outside the allowed hosts, fails to download, or cannot be measured SHALL be omitted from `image_urls`, counted in `failure_downloads`, and described in `result.errors` by its position among the selected photos, without a request to any disallowed destination. The backend SHALL publish `completed` when at least one body photo is verified and SHALL publish `failed` when body photos exist but none can be verified. The backend SHALL publish an empty completed result only when the article was read successfully and the absence of body photos can be established. When the desktop page has no matching `mainFrame` for the requested article, the backend SHALL read the mobile page of the same article. If the final article URL belongs to a different post or the article cannot be read, the backend SHALL publish `failed` with a user-facing message in `result.errors`. Go SHALL decide which post a final article URL belongs to, after redirects, with the article forms that the submission accepts: `/{blogId}/{logNo}`, `/PostView.naver?blogId=…&logNo=…`, `/PostView.nhn?blogId=…&logNo=…`, and `/{blogId}?logNo=…` with other query parameters ignored. A final URL in any of these forms whose blog ID and article number equal those of the requested article SHALL be the requested post, and every other final URL SHALL belong to a different post. When the final URL of the desktop page belongs to a different post, the backend SHALL publish `failed` without reading the mobile page. The backend SHALL read a desktop `mainFrame` only when its source is `/PostView.naver` on an approved article host and names the requested post; for a `mainFrame` with any other source, the backend SHALL NOT request that source and SHALL read the mobile page instead. After reading the article, Go SHALL collect image candidates from the allowed hosts inside the article body container, or from the whole page when no SmartEditor body container exists, and SHALL describe each candidate to the model only with text features: candidate number, whether it is inside the body container, module type, class, alternative or caption text, nearby text, declared size, and the image host and file name without the rest of the URL. Images from other hosts SHALL NOT be sent to the model, and image bytes SHALL NOT be sent. When the article cannot be read, the backend SHALL NOT call the model. When the readable article has no candidate, the backend SHALL publish an empty completed result without a model call. Otherwise the backend SHALL call the model once per job with structured output constrained by a JSON schema, asking for the numbers of the body-photo candidates in article order, and SHALL treat a response that contains an unknown or repeated candidate number as unusable. When the model selects no candidate, the backend SHALL publish an empty completed result only if the SmartEditor image rule also selects no candidate, and SHALL otherwise treat the response as unusable. When more than 200 candidates are collected, the backend SHALL skip the model call and use the SmartEditor image rule. Go SHALL verify only the selected candidates, in article order. When the model call fails or its response is unusable, the backend SHALL use the SmartEditor image rule, which selects candidates of class `se-image-resource` inside the body container; when that rule selects no candidate while candidates exist, the backend SHALL publish `failed`. The model call SHALL retry transient API errors, including HTTP 408, 409, 429, 5xx, and 529, at most 2 times within the extraction deadline. The published URLs SHALL always be the list verified by Go. The worker SHALL bound the extraction by the job's `expires_at` minus the publication reserve and SHALL NOT start a model call after that point.

#### Scenario: Keep supported body photos and remove repeated references

- **GIVEN** a public post has a lazy-loaded photo A and then photo B, contains a repeated reference to A, and includes an unrelated profile image
- **WHEN** the source provides evidence for the high-quality versions of A and B
- **THEN** `image_urls` contains the verified URLs of A and B in that order

#### Scenario: Distinguish an empty article from a failed read

- **WHEN** the Go backend processes a valid article that has no body photos or an article whose body cannot be read
- **THEN** it publishes `completed` with an empty array for the first article and `failed` with `result.errors` for the unreadable article

#### Scenario: Skip a photo that cannot be verified

- **GIVEN** a readable article has body photos A, B, and C in that order
- **WHEN** the image host returns HTTP 404 for B and verifies A and C
- **THEN** the backend publishes `completed` with the URLs of A and C, `total_images` equal to 3, `failure_downloads` equal to 1, and an error that identifies photo 2

##### Example: Partial verification result

- **GIVEN** body photos at positions 1, 2, and 3 where position 2 returns HTTP 404
- **WHEN** the worker publishes the result
- **THEN** `image_urls` has 2 entries, `total_images` is 3, `successful_downloads` is 2, `failure_downloads` is 1, and `errors` has 1 entry naming position 2

#### Scenario: Fail when no body photo can be verified

- **GIVEN** a readable article has body photos and every photo fails verification
- **WHEN** the worker publishes the result
- **THEN** it publishes `failed` with a user-facing error and no image list

#### Scenario: Stop extraction at the job deadline

- **GIVEN** a worker claims a job whose `expires_at` is earlier than the end of the extraction window
- **WHEN** the job deadline minus the publication reserve passes during extraction
- **THEN** no further model call starts and the job is persisted as `failed` with the timeout message

#### Scenario: Read the mobile page when the desktop frame does not match

- **GIVEN** the desktop page's `mainFrame` points to a different post and the mobile page of the requested article is readable
- **WHEN** the worker extracts photos
- **THEN** it publishes the verified photos from the mobile page of the requested article

#### Scenario: Follow a desktop redirect to another form of the same article

- **GIVEN** the requested article is `https://blog.naver.com/user/12345`, and every page in the table is a readable article with one body photo
- **WHEN** the desktop page redirects to the listed final URL
- **THEN** the backend answers as listed

##### Example: desktop final URLs after a redirect

| Final desktop URL | Result |
| --- | --- |
| `https://blog.naver.com/PostView.nhn?blogId=user&logNo=12345` | publishes the verified photo from that page |
| `https://blog.naver.com/user?Redirect=Log&logNo=12345` | publishes the verified photo from that page |
| `https://blog.naver.com/PostView.naver?blogId=user&logNo=12345` | publishes the verified photo from that page |
| `https://blog.naver.com/PostView.nhn?blogId=user&logNo=67890` | publishes `failed` without reading the mobile page or calling the model |
| `https://blog.naver.com/other?logNo=12345` | publishes `failed` without reading the mobile page or calling the model |

#### Scenario: Follow a mobile redirect to another form of the same article

- **GIVEN** the desktop page of `https://blog.naver.com/user/12345` has a `mainFrame` that points to a different post
- **WHEN** the mobile page redirects to `https://m.blog.naver.com/PostView.nhn?blogId=user&logNo=12345`, which is a readable article
- **THEN** the backend publishes the verified photos from that page

#### Scenario: Read only a PostView.naver frame

- **GIVEN** the desktop page of `https://blog.naver.com/user/12345` has a `mainFrame` whose source is `/PostView.nhn?blogId=user&logNo=12345`, and the mobile page of the article is readable
- **WHEN** the worker extracts photos
- **THEN** the backend does not request the `mainFrame` source and publishes the verified photos from the mobile page

#### Scenario: Verify a WebP photo

- **GIVEN** a body photo is served as WebP
- **WHEN** the worker measures its dimensions
- **THEN** the photo is verified and included in `image_urls`

#### Scenario: Select body photos from the candidates

- **GIVEN** a readable article has candidates 1, 2, and 3, where candidate 2 is the author profile image
- **WHEN** the model returns candidate numbers 1 and 3
- **THEN** the backend verifies only candidates 1 and 3 and publishes their URLs in that order, with no request for candidate 2

##### Example: Model selection result

- **GIVEN** candidates 1 and 3 are body photos and candidate 2 is a profile image
- **WHEN** the model responds with `{"photo_ids": [1, 3]}`
- **THEN** `image_urls` has 2 entries, the URL of candidate 1 first and the URL of candidate 3 second

#### Scenario: Read an article without the SmartEditor body

- **GIVEN** a readable article page has no SmartEditor body container and contains two body photos from allowed hosts
- **WHEN** the model selects both candidates
- **THEN** the backend publishes both verified photos in article order

#### Scenario: Use the editor rule when the model fails

- **GIVEN** a readable SmartEditor article whose body photos have class `se-image-resource`
- **WHEN** the model call fails after its retries
- **THEN** the backend publishes the verified photos selected by the SmartEditor image rule and records the selection source as `heuristic_fallback`

#### Scenario: Reject an unknown candidate number

- **GIVEN** a readable article with candidates 1 and 2
- **WHEN** the model returns candidate numbers 1 and 9
- **THEN** the backend treats the response as unusable and uses the SmartEditor image rule

#### Scenario: Cross-check an empty model selection

- **GIVEN** a readable article with candidates
- **WHEN** the model returns no candidate number
- **THEN** the backend publishes `completed` with an empty array when no candidate has class `se-image-resource` inside the body container, and otherwise publishes the verified photos selected by the SmartEditor image rule

#### Scenario: Skip the model for an unreadable article

- **WHEN** the requested article cannot be read
- **THEN** the backend publishes `failed` and makes no model call

#### Scenario: Retry an overloaded model response

- **GIVEN** Go has collected the article's image candidates
- **WHEN** the first model request returns HTTP 529 and the retry succeeds before the deadline
- **THEN** the backend publishes `completed` with the verified URLs of the selected candidates


<!-- @trace
source: fix-go-submission-edge-cases
updated: 2026-12-20
code:
  - .devcontainer/devcontainer.json
  - .github/workflows/backend-ci.yml
  - .github/workflows/backend-go-ci.yml
  - .github/workflows/deploy-pages.yml
  - .github/workflows/web-ci.yml
  - README.md
  - apps/backend-go/CLAUDE.md
  - apps/backend-go/Dockerfile
  - apps/backend-go/README.md
  - apps/backend-go/VERSION
  - apps/backend-go/article.go
  - apps/backend-go/candidates.go
  - apps/backend-go/go.mod
  - apps/backend-go/go.sum
  - apps/backend-go/http.go
  - apps/backend-go/job_store.go
  - apps/backend-go/main.go
  - apps/backend-go/observability.go
  - apps/backend-go/parser.go
  - apps/backend-go/secret.go
  - apps/backend-go/submission_error_codes.go
  - apps/backend-go/submit.go
  - apps/backend-go/testdata/naver_smarteditor_mobile.html
  - apps/backend-go/worker.go
  - apps/backend/CLAUDE.md
  - apps/backend/README.md
  - apps/backend/docs/README_en-US.md
  - apps/backend/docs/README_zh-TW.md
  - apps/backend/pyproject.toml
  - apps/backend/src/job_store/base.py
  - apps/backend/src/job_store/job.py
  - apps/backend/src/request_body.py
  - apps/backend/src/routes/jobs.py
  - apps/backend/src/routes/photos.py
  - apps/backend/src/submission_request_errors.py
  - apps/backend/uv.lock
  - apps/web/.env.example
  - apps/web/.npmrc
  - apps/web/leokit-scope-plugin.ts
  - apps/web/package.json
  - apps/web/src/components/blog-input/BlogInputForm.tsx
  - apps/web/src/components/blog-input/LeoKitBlogControls.tsx
  - apps/web/src/components/blog-input/leokit-blog-controls.css
  - apps/web/src/components/download/DownloadProgress.tsx
  - apps/web/src/lib/api/client.ts
  - apps/web/src/lib/api/photos.ts
  - apps/web/src/lib/config/api.ts
  - apps/web/src/lib/i18n/messages/en.json
  - apps/web/src/lib/i18n/messages/ja.json
  - apps/web/src/lib/i18n/messages/ko.json
  - apps/web/src/lib/i18n/messages/zh-TW.json
  - apps/web/src/lib/stores/use-blog-input-store.ts
  - apps/web/src/lib/stores/use-download-store.ts
  - apps/web/src/pages/GalleryPage.tsx
  - apps/web/src/vite-env.d.ts
  - apps/web/vite.config.ts
  - contracts/job/README.md
  - contracts/job/submission_request_errors.json
  - infra/README.md
  - infra/test-api-gateway.yaml
  - infra/test-photo-resources.yaml
tests:
  - apps/backend-go/article_test.go
  - apps/backend-go/candidates_test.go
  - apps/backend-go/helpers_test.go
  - apps/backend-go/http_test.go
  - apps/backend-go/infra_contract_test.go
  - apps/backend-go/job_state_test.go
  - apps/backend-go/main_test.go
  - apps/backend-go/observability_test.go
  - apps/backend-go/parser_test.go
  - apps/backend-go/secret_test.go
  - apps/backend-go/submission_error_codes_test.go
  - apps/backend-go/submit_test.go
  - apps/backend-go/worker_claim_test.go
  - apps/backend/tests/fixtures/ai-photo-jobs.json
  - apps/backend/tests/test_ai_image_download.py
  - apps/backend/tests/test_ai_job_state.py
  - apps/backend/tests/test_ai_packaging.py
  - apps/backend/tests/test_extraction_flow.py
  - apps/backend/tests/test_malformed_request_body.py
  - apps/backend/tests/test_photo_job_routes.py
  - apps/backend/tests/test_regular_job_submission.py
  - apps/backend/tests/test_submission_request_errors.py
  - apps/web/src/__tests__/build/leokit-scope-plugin.test.ts
  - apps/web/src/__tests__/components/blog-input/BlogInputForm.test.tsx
  - apps/web/src/__tests__/components/download/DownloadProgress.test.tsx
  - apps/web/src/__tests__/lib/api/client.test.ts
  - apps/web/src/__tests__/pages/GalleryPage.test.tsx
  - apps/web/src/__tests__/pages/HomePage.test.tsx
-->

---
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


<!-- @trace
source: align-go-submission-outcomes
updated: 2026-12-24
code:
  - .github/workflows/web-ci.yml
  - CLAUDE.md
  - apps/backend-go/CLAUDE.md
  - apps/backend-go/README.md
  - apps/backend-go/VERSION
  - apps/backend-go/go.mod
  - apps/backend-go/go.sum
  - apps/backend-go/http.go
  - apps/backend-go/job_service_client.go
  - apps/backend-go/main.go
  - apps/backend-go/parser.go
  - apps/backend-go/submission.go
  - apps/backend-go/worker.go
  - apps/backend/CLAUDE.md
  - apps/web/.npmrc
  - apps/web/src/lib/api/client.ts
  - apps/web/src/lib/api/types.ts
  - apps/web/src/lib/stores/use-blog-input-store.ts
  - apps/web/src/lib/stores/use-download-store.ts
  - contracts/job/README.md
  - contracts/job/operations.json
  - infra/README.md
  - infra/ai-parser.yaml
  - infra/contract/aiparser/doc.go
  - infra/contract/aiparser/paths.go
  - infra/contract/platform/paths.go
  - apps/backend-go/dispatch.go
  - apps/backend-go/observability.go
  - apps/backend-go/secret.go
  - apps/backend-go/submission_error_codes.go
  - apps/backend/src/submission_request_errors.py
  - apps/backend/pyproject.toml
  - apps/backend/uv.lock
  - contracts/job/submission_request_errors.json
tests:
  - apps/backend-go/dispatch_test.go
  - apps/backend-go/helpers_test.go
  - apps/backend-go/http_test.go
  - apps/backend-go/infra_contract_test.go
  - apps/backend-go/job_service_client_test.go
  - apps/backend-go/job_state_test.go
  - apps/backend-go/observability_test.go
  - apps/backend-go/parser_test.go
  - apps/backend-go/secret_test.go
  - apps/backend-go/submission_test.go
  - apps/backend-go/worker_claim_test.go
  - apps/backend/tests/test_ai_image_download.py
  - apps/backend/tests/test_ai_packaging.py
  - apps/web/src/__tests__/components/download/DownloadProgress.test.tsx
  - apps/web/src/__tests__/lib/api/client.test.ts
  - infra/contract/aiparser/ai_parser_test.go
  - infra/contract/aiparser/helpers_test.go
  - infra/contract/platform/exports_test.go
  - infra/contract/shared/photo_resources_test.go
  - apps/backend-go/main_test.go
  - apps/backend/tests/test_regular_job_submission.py
-->

---
### Requirement: Python can look up a stable AI extraction result

The Go backend SHALL create, claim, and finish AI jobs only through the job service, which stores them as S3 task documents that the job status route and the package routes read. AI jobs SHALL record `parser: "ai"` and `expires_at` as UTC Unix seconds. Jobs without the AI marker SHALL remain readable through the job status route when they are `completed` or `failed`, or `processing` with an integer `expires_at`; a `processing` job without the AI marker whose `expires_at` is missing, is not an integer, or is a boolean SHALL be answered as malformed job data, as the `backend-job-service` requirement "The job service answers the job status route" describes. The job status route `GET /api/jobs/{job_id}`, which the job service answers, SHALL return the stored processing, completed, or failed state. On observing an expired processing AI job, the job service, whether it serves a Go submission, claim, or worker result, a job status request, or a package request, SHALL persist failure through a conditional transition from processing. The Go worker SHALL stop extraction before the deadline, and the job service SHALL compare the deadline with the time at which it stores a worker result. A worker retry or late result SHALL NOT replace a persisted terminal state. On a conflicting write, the job service SHALL read the stored state before deciding its next transition or response. When repeated write conflicts prevent the job status route from settling an expired job, it SHALL return HTTP 503 with an `error` message. When an AI job document has malformed AI fields, the job status route SHALL return HTTP 500 with an `error` message. The job service SHALL NOT let either condition escape as an unhandled Lambda error.

#### Scenario: Poll an AI job through the job status route

- **GIVEN** the AI endpoint returned a job ID
- **WHEN** a client polls `GET /api/jobs/{job_id}` with that job ID before and after successful extraction
- **THEN** the job service reports `processing` while the job is active and `completed` with the resulting photo list when it finishes

#### Scenario: Reject a late completion after timeout

- **GIVEN** an AI job remains processing past its deadline
- **WHEN** a client checks its status and a delayed worker subsequently tries to publish an image list
- **THEN** the job service persists and reports a failed job with an error and the delayed result does not become a completed photo list

#### Scenario: Reject a late worker result without a status poll

- **GIVEN** an AI job is still processing and nobody has polled its status after the deadline
- **WHEN** the worker attempts to publish the photo list at or after `expires_at`
- **THEN** the job service persists failure and never stores the late photo list

#### Scenario: Resolve a race between polling and worker publication

- **GIVEN** a status request and a Go worker result reach the job service for the same processing AI job
- **WHEN** both lead to conditional writes across the deadline
- **THEN** one terminal state is persisted and the losing write is decided again from the stored state without allowing a completion after the deadline

#### Scenario: Retain a published index mapping on worker retry

- **GIVEN** a completed job lists photo A before photo B
- **WHEN** a worker retry produces the same two photos in the reverse order
- **THEN** subsequent status requests and packaging still read A at index 0 and B at index 1

#### Scenario: Report a retryable error when the status cannot settle

- **GIVEN** an expired processing AI job whose conditional failure write keeps conflicting
- **WHEN** a client polls its status
- **THEN** the job service returns HTTP 503 with an `error` message

#### Scenario: Report malformed AI job data

- **GIVEN** an AI job document whose `expires_at` cannot be parsed
- **WHEN** a client polls its status
- **THEN** the job service returns HTTP 500 with an `error` message and no job status


<!-- @trace
source: stream-package-zip-and-ci-followups
updated: 2026-12-20
code:
  - .github/workflows/backend-ci.yml
  - .github/workflows/backend-go-ci.yml
  - .github/workflows/deploy-component.yml
  - .github/workflows/deploy-test.yml
  - .github/workflows/web-ci.yml
  - CLAUDE.md
  - apps/backend-go/CLAUDE.md
  - apps/backend-go/README.md
  - apps/backend-go/VERSION
  - apps/backend-go/go.mod
  - apps/backend-go/go.sum
  - apps/backend-go/http.go
  - apps/backend-go/job_service_client.go
  - apps/backend-go/main.go
  - apps/backend-go/parser.go
  - apps/backend-go/submission.go
  - apps/backend-go/worker.go
  - apps/backend/CLAUDE.md
  - apps/backend/README.md
  - apps/backend/docs/README_en-US.md
  - apps/backend/docs/README_zh-TW.md
  - apps/backend/pyproject.toml
  - apps/backend/src/app.py
  - apps/backend/src/data_models.py
  - apps/backend/src/extraction/naver.py
  - apps/backend/src/job_service_app.py
  - apps/backend/src/jobs/__init__.py
  - apps/backend/src/jobs/client.py
  - apps/backend/src/jobs/repository.py
  - apps/backend/src/jobs/service.py
  - apps/backend/src/packager/archive.py
  - apps/backend/src/packager/error_codes.py
  - apps/backend/src/packager/fetcher.py
  - apps/backend/src/packager/repository.py
  - apps/backend/src/packager/service.py
  - apps/backend/src/packager/worker.py
  - apps/backend/src/packager_app.py
  - apps/backend/src/request_body.py
  - apps/backend/src/routes/__init__.py
  - apps/backend/src/routes/jobs.py
  - apps/backend/src/routes/packages.py
  - apps/backend/src/storage/s3.py
  - apps/backend/uv.lock
  - apps/web/.npmrc
  - apps/web/src/lib/api/client.ts
  - apps/web/src/lib/api/types.ts
  - apps/web/src/lib/stores/use-blog-input-store.ts
  - apps/web/src/lib/stores/use-download-store.ts
  - contracts/job/README.md
  - contracts/job/operations.json
  - infra/README.md
  - infra/ai-parser.yaml
  - infra/contract/aiparser/doc.go
  - infra/contract/aiparser/paths.go
  - infra/contract/platform/doc.go
  - infra/contract/platform/paths.go
  - infra/photo-resources.yaml
tests:
  - apps/backend-go/dispatch_test.go
  - apps/backend-go/helpers_test.go
  - apps/backend-go/http_test.go
  - apps/backend-go/infra_contract_test.go
  - apps/backend-go/job_service_client_test.go
  - apps/backend-go/job_state_test.go
  - apps/backend-go/observability_test.go
  - apps/backend-go/parser_test.go
  - apps/backend-go/secret_test.go
  - apps/backend-go/submission_test.go
  - apps/backend-go/worker_claim_test.go
  - apps/backend/tests/api.http
  - apps/backend/tests/flow_fakes.py
  - apps/backend/tests/flow_wiring.py
  - apps/backend/tests/test_ai_image_download.py
  - apps/backend/tests/test_ai_job_state.py
  - apps/backend/tests/test_ai_packaging.py
  - apps/backend/tests/test_architecture_boundaries.py
  - apps/backend/tests/test_extraction_flow.py
  - apps/backend/tests/test_flow_fakes_lambda.py
  - apps/backend/tests/test_invocation_log_scope.py
  - apps/backend/tests/test_job_service.py
  - apps/backend/tests/test_job_service_packaging.py
  - apps/backend/tests/test_job_service_writes.py
  - apps/backend/tests/test_malformed_request_body.py
  - apps/backend/tests/test_packaging_error_codes.py
  - apps/backend/tests/test_packaging_flow.py
  - apps/backend/tests/test_photo_function_entry.py
  - apps/backend/tests/test_regular_job_expiry.py
  - apps/backend/tests/test_resource_routes.py
  - apps/web/src/__tests__/components/download/DownloadProgress.test.tsx
  - apps/web/src/__tests__/lib/api/client.test.ts
  - infra/contract/aiparser/ai_parser_test.go
  - infra/contract/aiparser/helpers_test.go
  - infra/contract/platform/api_gateway_test.go
  - infra/contract/platform/exports_test.go
  - infra/contract/platform/go_handler_path_test.go
  - infra/contract/shared/photo_resources_test.go
  - infra/contract/workflows/backend_cd_test.go
  - infra/contract/workflows/backend_ci_test.go
  - infra/contract/workflows/backend_go_ci_test.go
  - infra/contract/workflows/checkout_uv_rules_test.go
  - infra/contract/workflows/ci_trigger_names_test.go
  - infra/contract/workflows/deploy_component_test.go
  - infra/contract/workflows/helpers_test.go
  - infra/contract/workflows/image_inputs_behavior_test.go
  - infra/contract/workflows/infra_ci_test.go
  - infra/contract/workflows/platform_cd_test.go
  - infra/contract/workflows/platform_ci_test.go
  - infra/contract/workflows/release_lines_test.go
  - infra/contract/workflows/skip_steps_behavior_test.go
  - infra/contract/workflows/version_cross_check_behavior_test.go
-->

---
### Requirement: Failed AI jobs explain the failure in plain language

When extraction fails, the Go worker SHALL store a job result whose `result.errors` contains only a fixed Traditional Chinese explanation chosen by the failure category, and SHALL NOT store the text of the underlying error. The failed job result SHALL NOT keep any error or image URL that the parser returned together with the failure. The failure category SHALL be recorded in the structured log without the error text. A failure caused by the extraction deadline SHALL keep the timeout explanation.

#### Scenario: Keep internal error text out of the job result

- **GIVEN** a claimed job whose parser fails with an error whose text contains an internal address
- **WHEN** the worker publishes the job as `failed`
- **THEN** `result.errors` contains only the fixed explanation for that failure category and no part of the error text

#### Scenario: Discard the partial result of a failed parse

- **GIVEN** a claimed job whose parser fails and also returns an error message containing an internal address and one image URL
- **WHEN** the worker publishes the job as `failed`
- **THEN** `result.errors` contains only the fixed explanation for that failure category and the job result has no image URLs


<!-- @trace
source: fix-ai-parser-pr-review-findings
updated: 2026-12-01
code:
  - .github/workflows/web-ci.yml
  - apps/backend-go/README.md
  - apps/backend-go/submit.go
  - apps/backend-go/worker.go
  - apps/backend/src/routes/photos.py
  - apps/web/.npmrc
  - apps/web/src/lib/api/client.ts
  - apps/web/src/lib/api/types.ts
  - apps/web/src/lib/stores/use-blog-input-store.ts
  - apps/web/src/lib/stores/use-download-store.ts
tests:
  - apps/backend-go/observability_test.go
  - apps/backend-go/submit_test.go
  - apps/backend-go/worker_claim_test.go
  - apps/backend/tests/test_ai_image_download.py
  - apps/backend/tests/test_ai_packaging.py
  - apps/web/src/__tests__/components/download/DownloadProgress.test.tsx
  - apps/web/src/__tests__/lib/api/client.test.ts
-->

---
### Requirement: Resubmitting an expired unaccepted job reports the timeout

When a submission reuses the `Idempotency-Key` of a `processing` AI job that has passed `expires_at` and has neither a dispatch confirmation nor a worker claim, the job service SHALL persist the job as `failed` with the timeout explanation through a conditional write when the Go endpoint calls `create`, and the Go endpoint SHALL return HTTP 500 with that explanation. When the conditional write conflicts, the job service SHALL decide again from the job state it reads again, and the Go endpoint SHALL respond according to that decision.

#### Scenario: Resubmit an expired job that was never accepted

- **GIVEN** a `processing` AI job past `expires_at` without `dispatch_confirmed_at` or `worker_claimed_at`
- **WHEN** a client resubmits the same article with the same `Idempotency-Key`
- **THEN** the endpoint returns HTTP 500 with the timeout explanation and the stored job is `failed`


<!-- @trace
source: 02-switch-go-to-job-service
updated: 2026-12-17
code:
  - .github/workflows/web-ci.yml
  - CLAUDE.md
  - apps/backend-go/CLAUDE.md
  - apps/backend-go/README.md
  - apps/backend-go/VERSION
  - apps/backend-go/go.mod
  - apps/backend-go/go.sum
  - apps/backend-go/http.go
  - apps/backend-go/job_service_client.go
  - apps/backend-go/job_store.go
  - apps/backend-go/main.go
  - apps/backend-go/parser.go
  - apps/backend-go/submission.go
  - apps/backend-go/submit.go
  - apps/backend-go/worker.go
  - apps/backend/CLAUDE.md
  - apps/backend/src/routes/photos.py
  - apps/web/.npmrc
  - apps/web/src/lib/api/client.ts
  - apps/web/src/lib/api/types.ts
  - apps/web/src/lib/stores/use-blog-input-store.ts
  - apps/web/src/lib/stores/use-download-store.ts
  - contracts/job/README.md
  - contracts/job/operations.json
  - infra/README.md
  - infra/ai-parser.yaml
  - infra/contract/aiparser/doc.go
  - infra/contract/aiparser/paths.go
  - infra/contract/platform/paths.go
tests:
  - apps/backend-go/dispatch_test.go
  - apps/backend-go/helpers_test.go
  - apps/backend-go/http_test.go
  - apps/backend-go/infra_contract_test.go
  - apps/backend-go/job_service_client_test.go
  - apps/backend-go/job_state_test.go
  - apps/backend-go/observability_test.go
  - apps/backend-go/parser_test.go
  - apps/backend-go/secret_test.go
  - apps/backend-go/submission_test.go
  - apps/backend-go/submit_test.go
  - apps/backend-go/worker_claim_test.go
  - apps/backend/tests/test_ai_image_download.py
  - apps/backend/tests/test_ai_packaging.py
  - apps/web/src/__tests__/components/download/DownloadProgress.test.tsx
  - apps/web/src/__tests__/lib/api/client.test.ts
  - infra/contract/aiparser/ai_parser_test.go
  - infra/contract/aiparser/helpers_test.go
  - infra/contract/platform/exports_test.go
  - infra/contract/shared/photo_resources_test.go
-->

---
### Requirement: Production AI extraction runs on dedicated production resources

CloudFormation SHALL provision the production Go Lambda function, its execution role, and its log group from the AI parser template with the production parameter file, in a stack separate from the production photo storage, photo resources, and API Gateway stacks, with resource names derived from that stack's name. The production AI parser stack SHALL import `prod-JobServiceFunctionArn` from the production photo resources stack, so that the Go function reads and writes jobs only through the production job service, and SHALL NOT reference the photo bucket. The production API Gateway stack SHALL add the `POST /api/photos/agent` route, its integration with the Go function exported by the production AI parser stack, and the invoke permission. Neither API Gateway stack SHALL define an `OPTIONS` route. The Go function SHALL receive the Anthropic credential only as the ARN of a production Secrets Manager secret in `ANTHROPIC_SECRET_ARN`, its role SHALL allow `secretsmanager:GetSecretValue` only on that secret, and the function configuration SHALL NOT contain the API key. The production stage SHALL throttle `POST /api/photos/agent` to 2 requests per second with a burst of 5 and SHALL keep the existing throttling of every other route. Setting the reserved concurrency of the production Go function to 0 SHALL stop AI extraction without affecting the Python routes.

#### Scenario: Package an AI job in production

<!-- 只能在真實環境驗證，沒有自動化測試。證據：change 02-launch-ai-parser-in-production 任務 5.4。delta spec 帶到這個情境時，要保留這則註解，並在 tasks.md 寫 spectra-exclude。 -->

- **GIVEN** the production AI parser stack is deployed and a production AI job has completed
- **WHEN** a user requests a ZIP of that job's photos
- **THEN** the production Python function packages the photos from the production bucket and returns a signed URL for the ZIP

#### Scenario: Reach jobs through the production job service

- **GIVEN** the production photo resources stack exports `prod-JobServiceFunctionArn`
- **WHEN** the production AI parser stack is deployed with `infra/params/prod-ai-parser.json`
- **THEN** the Go function's `JOB_SERVICE_FUNCTION_NAME` is the ARN of `prod-photo-resources-python-jobs`, its role allows `lambda:InvokeFunction` on that ARN and no S3 action, the function has no `S3_BUCKET_NAME`, and `infra/params/prod-ai-parser.json` contains no function ARN or bucket name

#### Scenario: Throttle only the AI route

- **WHEN** a client sends more than 5 requests to `POST /api/photos/agent` of the production API within one second while another client submits to `POST /api/photos`
- **THEN** the requests to the AI route beyond the limit receive HTTP 429, and the request to `POST /api/photos` is not rejected by that limit

#### Scenario: Keep the API key out of the production function configuration

- **GIVEN** the production AI parser stack is deployed with a production secret ARN
- **WHEN** an operator reads the production Go function configuration
- **THEN** its environment contains the secret ARN and no API key value

#### Scenario: Stop AI extraction in an emergency

<!-- 只能在真實環境驗證，沒有自動化測試。證據：change 02-launch-ai-parser-in-production 任務 5.4 的止血演練，步驟見 infra/README.md「AI 費用的緊急關閉」。delta spec 帶到這個情境時，要保留這則註解，並在 tasks.md 寫 spectra-exclude。 -->

- **GIVEN** the production AI route is deployed
- **WHEN** an operator sets the reserved concurrency of the production Go function to 0 and a client submits an article to the AI endpoint
- **THEN** the submission fails without a model request, and a submission to `POST /api/photos` still succeeds


<!-- @trace
source: 02-switch-go-to-job-service
updated: 2026-12-17
code:
  - .github/workflows/deploy-test.yml
  - .github/workflows/platform-cd.yml
  - .github/workflows/platform-ci.yml
  - CLAUDE.md
  - apps/backend-go/CLAUDE.md
  - apps/backend-go/README.md
  - apps/backend-go/VERSION
  - apps/backend-go/go.mod
  - apps/backend-go/go.sum
  - apps/backend-go/http.go
  - apps/backend-go/job_service_client.go
  - apps/backend-go/job_store.go
  - apps/backend-go/main.go
  - apps/backend-go/parser.go
  - apps/backend-go/submission.go
  - apps/backend-go/worker.go
  - apps/backend/CLAUDE.md
  - apps/backend/pyproject.toml
  - apps/backend/uv.lock
  - contracts/job/README.md
  - contracts/job/operations.json
  - infra/README.md
  - infra/ai-parser.yaml
  - infra/contract/aiparser/doc.go
  - infra/contract/aiparser/paths.go
  - infra/contract/deletion.go
  - infra/contract/doc.go
  - infra/contract/platform/doc.go
  - infra/contract/platform/paths.go
  - infra/contract/shared/doc.go
  - infra/contract/shared/paths.go
  - infra/params/prod-ai-parser.json
  - infra/params/prod-photo-resources.json
  - infra/params/prod-photo-storage.json
  - infra/params/test-photo-storage.json
  - infra/photo-resources.yaml
  - infra/platform/VERSION
  - infra/platform/photo-storage.yaml
tests:
  - apps/backend-go/dispatch_test.go
  - apps/backend-go/helpers_test.go
  - apps/backend-go/http_test.go
  - apps/backend-go/infra_contract_test.go
  - apps/backend-go/job_service_client_test.go
  - apps/backend-go/job_state_test.go
  - apps/backend-go/observability_test.go
  - apps/backend-go/parser_test.go
  - apps/backend-go/secret_test.go
  - apps/backend-go/submission_test.go
  - apps/backend-go/worker_claim_test.go
  - infra/contract/account/account_bootstrap_test.go
  - infra/contract/aiparser/ai_parser_test.go
  - infra/contract/aiparser/helpers_test.go
  - infra/contract/deletion_test.go
  - infra/contract/platform/api_gateway_test.go
  - infra/contract/platform/exports_test.go
  - infra/contract/platform/helpers_test.go
  - infra/contract/platform/photo_storage_test.go
  - infra/contract/platform/public_entry_test.go
  - infra/contract/shared/helpers_test.go
  - infra/contract/shared/photo_resources_test.go
  - infra/contract/workflows/backend_cd_test.go
  - infra/contract/workflows/backend_go_cd_test.go
  - infra/contract/workflows/backend_go_ci_test.go
  - infra/contract/workflows/deploy_test_test.go
  - infra/contract/workflows/image_inputs_behavior_test.go
  - infra/contract/workflows/infra_ci_test.go
  - infra/contract/workflows/platform_cd_behavior_test.go
  - infra/contract/workflows/platform_cd_test.go
  - infra/contract/workflows/platform_ci_test.go
-->

---
### Requirement: The AI route answers cross-origin requests in production

正式 API SHALL 以 API Gateway 的 CORS 設定回應跨來源的預檢請求，只允許正式網站的來源 `https://naver-blog.leoho.app`、方法 `GET`、`OPTIONS` 與 `POST`，以及請求標頭 `content-type` 與 `idempotency-key`，而且不呼叫 Go 函式或 Python 函式。CORS 設定涵蓋整個正式 API，所以 Python 路由 `POST /api/photos`、任務查詢路由 `GET /api/jobs/{job_id}`，以及打包路由 `POST /api/packages` 與 `GET /api/packages/{package_id}`，允許的來源、方法與請求標頭 SHALL 和 AI 路由 `POST /api/photos/agent` 相同。正式 API SHALL NOT 允許任何來源 `*`；來自 `https://naver-blog.leoho.app` 以外來源的預檢請求 SHALL NOT 得到 `access-control-allow-origin` 標頭。其他來源送出、瀏覽器不預檢的請求，也 SHALL NOT 得到 `access-control-allow-origin` 標頭，即使 Python 函式會回傳自己的 CORS 標頭。

#### Scenario: Answer the AI preflight in production

- **WHEN** 正式網站來源 `https://naver-blog.leoho.app` 的瀏覽器對 `POST /api/photos/agent` 送出預檢 `OPTIONS` 請求，要求送出 `Content-Type` 與 `Idempotency-Key`
- **THEN** 正式 API 回傳 HTTP 204，標頭允許這個來源、`POST` 方法與兩個請求標頭，而且不呼叫 Go 函式

##### Example: Preflight response headers

- **GIVEN** 一個 `OPTIONS /api/photos/agent` 請求，帶 `Origin: https://naver-blog.leoho.app`、`Access-Control-Request-Method: POST` 與 `Access-Control-Request-Headers: content-type,idempotency-key`
- **WHEN** 正式 API 回應
- **THEN** 狀態碼是 204，`access-control-allow-origin` 是 `https://naver-blog.leoho.app`，`access-control-allow-methods` 剛好列出 `GET`、`OPTIONS` 與 `POST`，`access-control-allow-headers` 是 `content-type,idempotency-key`

#### Scenario: Apply the GitHub Pages origin to the Python routes

- **WHEN** `https://naver-blog.leoho.app` 的瀏覽器對正式 API 的 `POST /api/photos` 送出預檢請求，要求送出 `Content-Type`
- **THEN** 回應是 HTTP 204，允許來源 `https://naver-blog.leoho.app` 與方法 `GET`、`OPTIONS`、`POST`，而且不呼叫 Python 函式

#### Scenario: Refuse other origins in production

- **WHEN** `https://naver-blog.leoho.app` 以外來源的瀏覽器對正式 API 的 `POST /api/photos` 或 `POST /api/photos/agent` 送出預檢請求
- **THEN** 回應沒有 `access-control-allow-origin` 標頭，所以瀏覽器不會送出 `POST` 請求

##### Example: Origins the production API refuses

- **GIVEN** 一個預檢請求，帶 `Access-Control-Request-Method: POST` 與 `Access-Control-Request-Headers: content-type`
- **WHEN** 請求帶著下表的其中一個來源
- **THEN** 正式 API 的回應沒有 `access-control-allow-origin` 標頭

| 來源 | 路由 | 說明 |
| ------ | ----- | ----- |
| `http://localhost:5173` | `POST /api/photos` | 本機 `pnpm dev` 的預設連接埠 |
| `http://localhost:4173` | `POST /api/photos/agent` | 本機預覽；本機開發改連測試 API |
| `https://other.example` | `POST /api/photos/agent` | 第三方網站 |
| `https://leoho0722.github.io` | `POST /api/photos/agent` | 網站以前的來源，已由自訂網域取代 |

#### Scenario: Refuse other origins without a preflight

<!-- 只能在真實環境驗證，沒有自動化測試。證據：change serve-web-on-custom-domain 任務 4.3。delta spec 帶到這個情境時，要保留這則註解，並在 tasks.md 寫 spectra-exclude。 -->

- **WHEN** `https://naver-blog.leoho.app` 以外來源的網頁送出瀏覽器不預檢的 `POST /api/photos` 請求，例如 `Content-Type: text/plain`
- **THEN** 正式 API 的回應沒有 `access-control-allow-origin` 標頭，即使 Python 函式回傳 `Access-Control-Allow-Origin: *`，所以網頁讀不到回應

##### Example: Simple POST from a third-party website

<!-- 只能在真實環境驗證，沒有自動化測試。證據：change serve-web-on-custom-domain 任務 4.3。delta spec 帶到這個範例時，要保留這則註解，並在 tasks.md 寫 spectra-exclude。 -->

- **GIVEN** 一個 `POST /api/photos` 請求，帶 `Origin: https://other.example`、`Content-Type: text/plain` 與內容 `{}`
- **WHEN** 正式 API 回應
- **THEN** 回應沒有 `access-control-allow-origin` 標頭

#### Scenario: Allow GitHub Pages to read the resource routes

- **WHEN** 下表來源的網頁對正式 API 送出 `GET /api/jobs/{job_id}` 或 `GET /api/packages/{package_id}`，不帶自訂請求標頭，所以瀏覽器不預檢
- **THEN** 回應的 `access-control-allow-origin` 是下表列出的值

##### Example: Origins of a simple GET

<!-- 只能在真實環境驗證，沒有自動化測試。證據：change serve-web-on-custom-domain 任務 4.3。delta spec 帶到這個範例時，要保留這則註解，並在 tasks.md 寫 spectra-exclude。 -->

| 來源 | `access-control-allow-origin` |
| --- | --- |
| `https://naver-blog.leoho.app` | `https://naver-blog.leoho.app` |
| `https://leoho0722.github.io` | 沒有這個標頭 |
| `https://other.example` | 沒有這個標頭 |
| `http://localhost:5173` | 沒有這個標頭 |


<!-- @trace
source: serve-web-on-custom-domain
updated: 2026-12-25
code:
  - .github/workflows/deploy-pages.yml
  - README.md
  - apps/backend/CLAUDE.md
  - apps/backend/README.md
  - apps/backend/docs/README_en-US.md
  - apps/backend/pyproject.toml
  - apps/backend/src/app.py
  - apps/backend/src/data_models.py
  - apps/backend/src/job_service_app.py
  - apps/backend/src/packager_app.py
  - apps/backend/src/request_body.py
  - apps/backend/src/response_builder.py
  - apps/backend/src/router.py
  - apps/backend/src/routes/__init__.py
  - apps/backend/src/routes/jobs.py
  - apps/backend/src/routes/packages.py
  - apps/backend/uv.lock
  - apps/web/CLAUDE.md
  - apps/web/package.json
  - infra/README.md
  - infra/platform/VERSION
  - infra/platform/api-gateway.yaml
tests:
  - apps/backend/tests/api.http
  - apps/backend/tests/flow_fakes.py
  - apps/backend/tests/test_architecture_boundaries.py
  - apps/backend/tests/test_http_helpers.py
  - apps/backend/tests/test_invocation_log_scope.py
  - apps/backend/tests/test_resource_routes.py
  - infra/contract/platform/api_gateway_test.go
  - infra/contract/workflows/deploy_pages_test.go
-->

---
### Requirement: Go releases deploy production through their own workflow

Go 後端的語意化版號 SHALL 寫在 `apps/backend-go/VERSION`。

**部署新版本**：推送到 `main` 的 commit 通過 Backend Go CI，而且那個版號沒有 `backend-go-v<version>` tag 時，Backend Go CD SHALL 在沒有部署憑證的 job 裡建置 Go 映像，以包含版號與 commit 的標籤推送到正式 Go ECR repository，再經由正式執行角色更新正式 AI 解析器 stack，帶入它的參數檔與新的 Go 映像；stack 更新成功之後，才 SHALL 在部署的 commit 上建立 `backend-go-v<version>` tag 與 Release。Backend Go CD 的 run SHALL 以整個 run 為單位依序執行。

**版號已經發布過**：tag 已存在時，workflow SHALL 略過部署，並以 notice 說明 `apps/backend-go` 底下的 Go 原始碼、AI 解析器模板與它的正式參數檔在上次 Go 發布之後有沒有變更。release tag 所在的 commit 是這次驗證的 commit 的祖先，而且兩者的部署內容不同時，SHALL 輸出 warning，判定規則見 `delivery-pipelines` 的需求「Release workflows deploy only the latest content of a version」。

**內容不是最新**：那個版號沒有 tag，但驗證的 commit 的部署內容和最新 `main` 不同，而且兩者宣告相同的版號時，workflow SHALL 依同一條需求失敗，不推送映像，也不更新 stack。

**兩個後端各自發布**：Python 的發布 SHALL NOT 重新部署 Go 函式；Go 的發布 SHALL NOT 更新正式的 photo resources stack 或 API Gateway stack。

#### Scenario: Release a new Go version

- **WHEN** 把 `apps/backend-go/VERSION` 改成沒有 tag 的版號的 commit 推送到 `main`，並通過 Backend Go CI
- **THEN** 正式 Go 函式執行從那個 commit 建置的映像，`backend-go-v<version>` tag 與 Release 指到那個 commit

#### Scenario: Skip an unchanged Go version

- **GIVEN** Go 的版號已有 `backend-go-v` tag
- **WHEN** 改了 AI 解析器模板但沒有 bump `apps/backend-go/VERSION` 的 commit 推送到 `main`，並通過 Backend Go CI
- **THEN** Backend Go CD 以 notice 說明 AI 解析器模板在上次 Go 發布之後有變更，並以 warning 列出 `infra/ai-parser.yaml` 是 release tag 之後有變更的部署內容；不推送映像，也不更新 stack

#### Scenario: Report unreleased Go source changes

- **GIVEN** Go 的版號已有 `backend-go-v` tag
- **WHEN** 改了 `apps/backend-go` 底下的 Go 原始碼但沒有 bump `apps/backend-go/VERSION` 的 commit 推送到 `main`，並通過 Backend Go CI
- **THEN** Backend Go CD 以 notice 說明 Go 原始碼在上次 Go 發布之後有變更，不推送映像，也不更新 stack

#### Scenario: Keep Python and Go releases independent

- **WHEN** 只 bump Python 後端版號的 commit 推送到 `main`
- **THEN** Backend CD 更新正式的 photo resources stack，正式的 AI 解析器 stack 與 API Gateway stack 都不更新

#### Scenario: Do not release Go after a failed stack update

- **WHEN** 正式 AI 解析器 stack 更新失敗，CloudFormation 復原
- **THEN** Backend Go CD 失敗，不建立 `backend-go-v` tag 或 Release


<!-- @trace
source: tighten-ci-and-deploy-guards
updated: 2026-12-24
code:
  - .github/workflows/backend-cd.yml
  - .github/workflows/backend-ci.yml
  - .github/workflows/backend-go-cd.yml
  - .github/workflows/backend-go-ci.yml
  - .github/workflows/deploy-component.yml
  - .github/workflows/deploy-test.yml
  - .github/workflows/infra-ci.yml
  - .github/workflows/platform-cd.yml
  - .github/workflows/platform-ci.yml
  - CLAUDE.md
  - README.md
  - apps/backend-go/README.md
  - apps/backend/CLAUDE.md
  - apps/backend/README.md
  - apps/backend/docs/README_en-US.md
  - infra/README.md
  - infra/ai-parser.yaml
  - infra/contract/account_ids.go
  - infra/contract/aiparser/doc.go
  - infra/contract/collect.go
  - infra/contract/deletion.go
  - infra/contract/doc.go
  - infra/contract/environment_view.go
  - infra/contract/platform/doc.go
  - infra/contract/platform/paths.go
  - infra/contract/public_entry.go
  - infra/contract/retired_whats_new.go
  - infra/contract/shared/doc.go
  - infra/contract/shared/paths.go
  - infra/contract/values.go
  - infra/platform/VERSION
  - infra/platform/api-gateway.yaml
  - .github/workflows/web-ci.yml
  - .github/workflows/web-cd.yml
  - apps/web/CLAUDE.md
tests:
  - apps/backend-go/infra_contract_test.go
  - infra/contract/account/identifiers_test.go
  - infra/contract/aiparser/ai_parser_test.go
  - infra/contract/aiparser/helpers_test.go
  - infra/contract/deletion_test.go
  - infra/contract/platform/api_gateway_test.go
  - infra/contract/platform/exports_test.go
  - infra/contract/platform/helpers_test.go
  - infra/contract/platform/public_entry_test.go
  - infra/contract/public_entry_test.go
  - infra/contract/shared/helpers_test.go
  - infra/contract/shared/photo_resources_test.go
  - infra/contract/shared/public_entry_test.go
  - infra/contract/workflows/backend_cd_test.go
  - infra/contract/workflows/backend_ci_test.go
  - infra/contract/workflows/backend_go_cd_test.go
  - infra/contract/workflows/backend_go_ci_test.go
  - infra/contract/workflows/content_check_behavior_test.go
  - infra/contract/workflows/deploy_test_test.go
  - infra/contract/workflows/helpers_test.go
  - infra/contract/workflows/image_build_rules_test.go
  - infra/contract/workflows/image_inputs_behavior_test.go
  - infra/contract/workflows/infra_ci_test.go
  - infra/contract/workflows/output_limit_test.go
  - infra/contract/workflows/permission_rules_test.go
  - infra/contract/workflows/platform_cd_test.go
  - infra/contract/workflows/platform_ci_test.go
  - infra/contract/workflows/process_group_other_test.go
  - infra/contract/workflows/process_group_unix_test.go
  - infra/contract/workflows/skip_steps_behavior_test.go
  - infra/contract/workflows/autofix_rules_test.go
  - infra/contract/workflows/web_ci_test.go
  - infra/contract/workflows/web_cd_test.go
  - infra/contract/workflows/push_verification_rules_test.go
  - infra/contract/workflows/required_checks_rules_test.go
  - infra/contract/workflows/version_cross_check_behavior_test.go
  - infra/contract/workflows/deploy_component_test.go
  - infra/contract/workflows/main_snapshot_behavior_test.go
  - infra/contract/workflows/platform_cd_behavior_test.go
  - infra/contract/workflows/autofix_scope_behavior_test.go
  - infra/contract/workflows/web_version_cross_check_behavior_test.go
  - infra/contract/workflows/stack_exists_behavior_test.go
  - infra/contract/workflows/web_release_gate_behavior_test.go
-->

---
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


<!-- @trace
source: align-go-submission-outcomes
updated: 2026-12-24
code:
  - CLAUDE.md
  - apps/backend-go/CLAUDE.md
  - apps/backend-go/README.md
  - apps/backend-go/VERSION
  - apps/backend-go/go.mod
  - apps/backend-go/go.sum
  - apps/backend-go/http.go
  - apps/backend-go/job_service_client.go
  - apps/backend-go/main.go
  - apps/backend-go/parser.go
  - apps/backend-go/submission.go
  - apps/backend-go/worker.go
  - apps/backend/CLAUDE.md
  - apps/backend/README.md
  - apps/backend/docs/README_en-US.md
  - apps/backend/pyproject.toml
  - apps/backend/src/data_models.py
  - apps/backend/src/job_service_app.py
  - apps/backend/src/jobs/__init__.py
  - apps/backend/src/jobs/api.py
  - apps/backend/src/jobs/service.py
  - apps/backend/src/jobs/submission.py
  - apps/backend/src/routes/jobs.py
  - apps/backend/src/workers.py
  - apps/backend/uv.lock
  - contracts/job/README.md
  - contracts/job/operations.json
  - infra/README.md
  - infra/ai-parser.yaml
  - infra/contract/aiparser/doc.go
  - infra/contract/aiparser/paths.go
  - infra/contract/platform/paths.go
  - infra/photo-resources.yaml
  - apps/backend-go/dispatch.go
  - apps/backend-go/observability.go
  - apps/backend-go/secret.go
  - apps/backend-go/submission_error_codes.go
  - apps/backend/src/submission_request_errors.py
  - contracts/job/submission_request_errors.json
tests:
  - apps/backend-go/dispatch_test.go
  - apps/backend-go/helpers_test.go
  - apps/backend-go/http_test.go
  - apps/backend-go/infra_contract_test.go
  - apps/backend-go/job_service_client_test.go
  - apps/backend-go/job_state_test.go
  - apps/backend-go/observability_test.go
  - apps/backend-go/parser_test.go
  - apps/backend-go/secret_test.go
  - apps/backend-go/submission_test.go
  - apps/backend-go/worker_claim_test.go
  - apps/backend/tests/flow_fakes.py
  - apps/backend/tests/flow_wiring.py
  - apps/backend/tests/test_architecture_boundaries.py
  - apps/backend/tests/test_flow_fakes_lambda.py
  - apps/backend/tests/test_job_operation_contracts.py
  - apps/backend/tests/test_job_service_writes.py
  - apps/backend/tests/test_regular_job_submission.py
  - apps/backend/tests/test_resource_routes.py
  - apps/backend/tests/test_workers.py
  - infra/contract/aiparser/ai_parser_test.go
  - infra/contract/aiparser/helpers_test.go
  - infra/contract/platform/exports_test.go
  - infra/contract/shared/photo_resources_test.go
  - apps/backend-go/main_test.go
-->

---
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

<!-- @trace
source: restrict-extraction-browser-hosts
updated: 2026-12-22
code:
  - apps/backend-go/README.md
  - apps/backend-go/VERSION
  - apps/backend-go/article.go
  - apps/backend-go/job_service_client.go
  - apps/backend-go/parser.go
  - apps/backend-go/worker.go
  - apps/backend/CLAUDE.md
  - apps/backend/README.md
  - apps/backend/docs/README_en-US.md
  - apps/backend/docs/README_zh-TW.md
  - apps/backend/pyproject.toml
  - apps/backend/src/data_models.py
  - apps/backend/src/extraction/article_page.py
  - apps/backend/src/extraction/browser_hosts.py
  - apps/backend/src/extraction/naver.py
  - apps/backend/src/jobs/submission.py
  - apps/backend/src/routes/jobs.py
  - apps/backend/uv.lock
  - contracts/job/operations.json
  - infra/README.md
tests:
  - apps/backend-go/article_not_found_test.go
  - apps/backend-go/article_test.go
  - apps/backend-go/job_service_client_test.go
  - apps/backend-go/observability_test.go
  - apps/backend-go/submission_test.go
  - apps/backend-go/worker_claim_test.go
  - apps/backend/tests/browser_fakes.py
  - apps/backend/tests/flow_fakes.py
  - apps/backend/tests/test_article_page.py
  - apps/backend/tests/test_browser_cleanup.py
  - apps/backend/tests/test_browser_hosts.py
  - apps/backend/tests/test_extraction_deadline.py
  - apps/backend/tests/test_extraction_flow.py
  - apps/backend/tests/test_extraction_in_chromium.py
  - apps/backend/tests/test_extraction_result.py
  - apps/backend/tests/test_regular_job_submission.py
  - apps/backend/tests/test_resource_routes.py
  - apps/backend/tests/test_unavailable_article_flow.py
-->

---
### Requirement: AI 解析函式限制同時執行的數量

測試與正式的 Go AI 解析函式 SHALL 各自最多同時執行 10 個，提交與背景解析合計。這個上限 SHALL 由 AI 解析模板設定，兩個環境的值相同，SHALL NOT 隨帳戶的 Lambda 並行上限改變。

名額用完時，新的提交 SHALL 收到 HTTP 503，SHALL NOT 建立任務或呼叫模型；其他 API 路由 SHALL NOT 受影響。

緊急關閉把正式函式的上限設為 0 之後，恢復 SHALL 把上限設回部署中模板的值，SHALL NOT 移除設定。

#### Scenario: 兩個環境都設定上限

- **WHEN** 以各環境的參數檔展開 AI 解析模板
- **THEN** Go 函式的保留並行數符合下表，而且沒有設定預先佈建並行數

##### Example: 各環境的值

| 參數檔 | 保留並行數 |
| --- | --- |
| `infra/params/test-ai-parser.json` | 10 |
| `infra/params/prod-ai-parser.json` | 10 |

#### Scenario: 部署後函式的上限

<!-- 只能在真實環境驗證，沒有自動化測試。證據：change limit-ai-parser-concurrency 任務 2.1（正式）與 2.2（測試）。delta spec 帶到這個情境時，要保留這則註解，並在 tasks.md 寫 spectra-exclude。 -->

- **GIVEN** 帳戶的 Lambda 並行上限是 1000
- **WHEN** 維運者在部署後讀取 Go 函式的保留並行數
- **THEN** 得到 10

#### Scenario: 名額用完時提交收到 503

<!-- 沒有自動化測試，名額用完是由 AWS 拒絕呼叫。證據：change 02-launch-ai-parser-in-production 任務 5.4 把上限設為 0 的演練，AI 提交回 503，Python 路由正常。delta spec 帶到這個情境時，要保留這則註解，並在 tasks.md 寫 spectra-exclude。 -->

- **GIVEN** 正式 Go 函式已經同時執行 10 個
- **WHEN** 使用者再送出一次 AI 解析，另一位使用者送出一般擷取
- **THEN** AI 解析收到 HTTP 503，沒有建立任務；一般擷取正常受理

#### Scenario: 緊急關閉後恢復上限

<!-- 只能在真實環境驗證，沒有自動化測試。步驟見 infra/README.md「AI 費用的緊急關閉」；change limit-ai-parser-concurrency 任務 1.2 只檢查文件的步驟，沒有重新演練。delta spec 帶到這個情境時，要保留這則註解，並在 tasks.md 寫 spectra-exclude。 -->

- **GIVEN** 維運者已把正式 Go 函式的保留並行數設為 0
- **WHEN** 維運者依文件的恢復步驟操作
- **THEN** 讀到的保留並行數是 10，AI 解析恢復受理

<!-- @trace
source: limit-ai-parser-concurrency
updated: 2026-12-25
code:
  - apps/backend-go/README.md
  - apps/backend-go/VERSION
  - apps/backend/CLAUDE.md
  - apps/backend/README.md
  - infra/README.md
  - infra/ai-parser.yaml
tests:
  - infra/contract/aiparser/ai_parser_test.go
-->
