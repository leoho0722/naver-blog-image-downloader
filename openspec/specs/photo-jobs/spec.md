# photo-jobs Specification

## Purpose

Rules that AI jobs and regular jobs share, whichever backend creates or processes them. They exist so the Web, the Go backend, and the Python backend accept the same submissions and treat a job the same way, with shared cases under `contracts/job/` that each implementation tests against.

## Requirements

### Requirement: Photo jobs accept only single Naver blog article URLs

Every place that decides whether a submitted `blog_url` can become a photo job SHALL use one article URL check: the Web's `isValid`, the Go backend's `NormalizeBlogURL`, and the Python backend's `blog_url.normalize_blog_url`. The check SHALL accept a string only when it points to a single Naver Blog article, SHALL reject every other string, and SHALL NOT raise or throw for any input.

The check SHALL first remove leading and trailing characters that Unicode defines as `White_Space`, as Go's `strings.TrimSpace` does; other characters, such as U+001F, are not removed. The remaining URL is split as written: the host is the text between `https://` and the first `/`, `?`, or `#`; the fragment is the text after the first `#`; the query is the text after the first `?` that comes before the fragment; and the path is the text from the end of the host up to the query or the fragment. An accepted URL SHALL meet all of the following:

- it is at most 2048 bytes in UTF-8;
- it starts with `https://`, where only the ASCII letters `A`–`Z` match their lower-case forms, so a non-ASCII character such as `ſ` (U+017F) never matches `s`;
- it contains no backslash and no control character U+0000–U+001F or U+007F;
- every `%` in it is followed by two hexadecimal digits;
- its host is exactly `blog.naver.com` or `m.blog.naver.com`, where only the ASCII letters `A`–`Z` match their lower-case forms, so user information, a port, an empty port, a `%`, a trailing dot, and any other host spelling are rejected;
- its path contains no `%2F` or `%5C` in any letter case, and is read as written, without resolving `.` or `..` segments;
- its query, when present, contains no `;`;
- its path is percent-decoded without changing `+`, decodes to valid UTF-8, and has at most one trailing `/` removed before it is split into segments at `/`;
- its query is split at `&`, empty parts are ignored, each part is split at its first `=` into a name and a value, and both are decoded as `application/x-www-form-urlencoded` (a `+` becomes a space, then percent escapes are decoded) before they are compared; parameter names are case-sensitive;
- every part of its query decodes to valid UTF-8, so a part such as `x=%FF` rejects the URL even when its form does not read that parameter;
- after this decoding, it has one of these forms, where other query parameters and the fragment are ignored:
  - the path is `/{blogId}/{logNo}`, optionally followed by `/`
  - the path is exactly `/PostView.naver` or `/PostView.nhn`, compared before any trailing `/` is removed, and the query has exactly one `blogId` and exactly one `logNo` parameter in any order
  - the path is `/{blogId}`, optionally followed by `/`, and the query has exactly one `logNo` parameter

`{blogId}` SHALL start with a Unicode letter or number, contain only Unicode letters, Unicode numbers, `_`, and `-`, and have at most 64 Unicode code points. `{logNo}` SHALL consist of 1 to 20 ASCII digits and SHALL NOT be all zeros.

The Go and Python checks SHALL return the normalized URL of an accepted string: `https://blog.naver.com/`, then `{blogId}` encoded as UTF-8 with every byte other than an ASCII letter, an ASCII digit, `-`, and `_` written as `%` and two upper-case hexadecimal digits, then `/`, then `{logNo}` as written, including leading zeros. A backend SHALL store and pass on only the normalized URL.

The shared cases SHALL live in `contracts/job/blog_urls.json` as `{"cases": [...]}`, where each case has a string `input`, a `normalized` that is the normalized URL or `null` when the check rejects the input, and a `note` that says why. The Python, Go, and Web unit tests SHALL each read the file and check every case: the Python and Go checks SHALL return `normalized` for an accepted input and reject an input whose `normalized` is `null`, and the Web's `isValid` SHALL return `true` exactly when `normalized` is not `null`. The file SHALL hold only inputs that JSON can carry as the same string in all three languages; inputs that are not strings, and strings with a lone surrogate, SHALL stay in the tests of the language that can receive them.

#### Scenario: Normalize the supported spellings of an article

- **WHEN** a listed `blog_url` passes through the Go or the Python check
- **THEN** the check returns the listed normalized URL

##### Example: accepted article URLs

| `blog_url` | Normalized URL | Notes |
| --- | --- | --- |
| `https://blog.naver.com/user/12345` | `https://blog.naver.com/user/12345` | article path |
| `https://m.blog.naver.com/user/12345/?from=share#photos` | `https://blog.naver.com/user/12345` | mobile host, trailing slash, query, and fragment |
| `HTTPS://M.BLOG.NAVER.COM/user/12345` | `https://blog.naver.com/user/12345` | mobile host in upper case |
| `https://blog.naver.com/PostView.naver?blogId=user&logNo=12345` | `https://blog.naver.com/user/12345` | PostView query |
| `https://m.blog.naver.com/PostView.nhn?logNo=12345&blogId=user&Redirect=Log` | `https://blog.naver.com/user/12345` | parameters in another order with another parameter |
| `https://blog.naver.com/user?Redirect=Log&logNo=12345` | `https://blog.naver.com/user/12345` | blog ID path with `logNo` |
| `https://blog.naver.com/user/00012345` | `https://blog.naver.com/user/00012345` | leading zeros are kept |
| `https://blog.naver.com/한글/12345` | `https://blog.naver.com/%ED%95%9C%EA%B8%80/12345` | non-ASCII blog ID |
| `  https://blog.naver.com/user/12345` followed by a newline | `https://blog.naver.com/user/12345` | surrounding whitespace |

#### Scenario: Reject a URL that is not a single article or uses an unusual spelling

- **WHEN** a listed `blog_url` passes through the Web, the Go, or the Python check
- **THEN** every check rejects it

##### Example: rejected URLs that an implementation accepted before this rule was shared

| `blog_url` | Why it is rejected | Accepted before by |
| --- | --- | --- |
| `https://blog.naver.com/user` | blog home page, not an article | Python |
| `https://blog.naver.com:/user/12345` | empty port | Python, Go |
| `https://blog.naver.com/user/12345?a=1;b=2` | `;` in the query | Python, Go |
| `https://blog.naver.com/user/12345?x=%zz` | malformed percent escape in the query | Python, Go |
| `https://blog.naver.com/user/12345?x=%FF` | a query part that does not decode to UTF-8 | Python, Go |
| `https://blog.naver.com/user/12345?q=a` followed by a backslash | backslash in the query | Go |
| `https://blog.naver.com/user/12345#a` followed by U+0000 | control character in the fragment | Go |
| `https://blog.naver.com/한글%2F12345` | encoded `/` in the path | Python, Go |
| `https://blog.naver.com/PostView.naver/?blogId=user&logNo=12345` | PostView path with a trailing slash | Python |
| U+001F followed by `https://blog.naver.com/user/12345` | a control character is not whitespace | Python |

#### Scenario: Every implementation agrees on the shared cases

- **GIVEN** `contracts/job/blog_urls.json`
- **WHEN** the Python, Go, and Web unit tests run
- **THEN** each test checks every case in the file, and a case whose result differs from its `normalized` value fails that test

<!-- @trace
source: 01-share-job-submission-rules
updated: 2026-12-17
code:
  - .github/workflows/web-ci.yml
  - apps/backend-go/CLAUDE.md
  - apps/backend-go/README.md
  - apps/backend-go/VERSION
  - apps/backend-go/http.go
  - apps/backend/CLAUDE.md
  - apps/backend/README.md
  - apps/backend/docs/README_en-US.md
  - apps/backend/docs/README_zh-TW.md
  - apps/backend/pyproject.toml
  - apps/backend/src/blog_url.py
  - apps/backend/src/extraction/naver.py
  - apps/backend/src/routes/photos.py
  - apps/backend/uv.lock
  - apps/web/CLAUDE.md
  - contracts/job/README.md
  - contracts/job/blog_urls.json
  - infra/README.md
tests:
  - apps/backend-go/helpers_test.go
  - apps/backend-go/http_test.go
  - apps/backend/tests/api.http
  - apps/backend/tests/flow_wiring.py
  - apps/backend/tests/test_blog_url.py
  - apps/backend/tests/test_extraction_deadline.py
  - apps/backend/tests/test_extraction_flow.py
  - apps/backend/tests/test_malformed_request_body.py
  - apps/web/src/__tests__/lib/services/url-validator.test.ts
-->

---
### Requirement: Each photo job runs its extraction at most once

Each photo job, AI or regular, SHALL be extracted by at most one worker run. Before a worker reads the article of a job, it SHALL claim the job through the job service's `claim` operation with a claim token that it creates for that run alone, and a run that does not get the job back from `claim` SHALL NOT read the article, call a model, or start a browser. The Go worker and the Python extraction worker SHALL each create a new random lowercase UUID version 4 as the claim token for every run, and SHALL record the Lambda request id of the run separately as `request_id`, so that a run started by Lambda delivering the same worker event again gets `already_claimed` and ends without extracting. A job whose claiming run ended without publishing a result, for example because it ran out of memory, SHALL stay `processing` until its deadline, after which the job service settles it to `failed` with the timeout message of its parser.

#### Scenario: Do not extract a job again for a repeated worker event

- **GIVEN** a stored `processing` job of the listed parser that an earlier run claimed with another claim token and that has not reached its deadline
- **WHEN** Lambda delivers the same worker event again to the listed worker
- **THEN** the worker's `claim` returns `already_claimed`, and the worker reads no article, starts no browser, calls no model, and sends no `complete` or `fail` for the job

##### Example: Repeated worker events

| Parser | Worker |
| --- | --- |
| `ai` | the Go worker of `POST /api/photos/agent` |
| `regular` | the Python extraction worker in the photo function |

#### Scenario: Settle a job whose only run stopped early

- **GIVEN** a stored `processing` regular job with `expires_at` 1900000300, claimed at 1900000001 by a run that stopped without publishing a result
- **WHEN** a client reads the job at 1900000300 through `GET /api/jobs/{job_id}`
- **THEN** the job is `failed` with `errors: ["照片擷取逾時，請重新提交文章。"]`

<!-- @trace
source: 03-move-extraction-worker-to-job-service
updated: 2026-12-18
code:
  - apps/backend-go/CLAUDE.md
  - apps/backend-go/README.md
  - apps/backend/CLAUDE.md
  - apps/backend/README.md
  - apps/backend/docs/README_en-US.md
  - apps/backend/docs/README_zh-TW.md
  - apps/backend/pyproject.toml
  - apps/backend/src/data_models.py
  - apps/backend/src/extraction/naver.py
  - apps/backend/src/jobs/api.py
  - apps/backend/src/jobs/client.py
  - apps/backend/src/jobs/errors.py
  - apps/backend/src/jobs/repository.py
  - apps/backend/src/jobs/service.py
  - apps/backend/src/routes/photos.py
  - apps/backend/src/workers.py
  - apps/backend/uv.lock
  - infra/README.md
  - infra/photo-resources.yaml
tests:
  - apps/backend-go/worker_claim_test.go
  - apps/backend/tests/flow_fakes.py
  - apps/backend/tests/flow_wiring.py
  - apps/backend/tests/test_architecture_boundaries.py
  - apps/backend/tests/test_extraction_deadline.py
  - apps/backend/tests/test_extraction_flow.py
  - apps/backend/tests/test_flow_fakes_lambda.py
  - apps/backend/tests/test_invocation_log_scope.py
  - apps/backend/tests/test_job_service_client_calls.py
  - apps/backend/tests/test_job_service_packaging.py
  - apps/backend/tests/test_job_service_writes.py
  - apps/backend/tests/test_packaging_flow.py
  - apps/backend/tests/test_regular_job_expiry.py
  - apps/backend/tests/test_workers.py
  - infra/contract/shared/photo_resources_test.go
-->

---
### Requirement: Both kinds of photo jobs use the same routes and deadline

A photo job SHALL be created, queried, and packaged through the same routes whichever parser extracts it, and the job service SHALL decide every one of these requests. A regular job SHALL be submitted with `POST /api/photos` and an AI job with `POST /api/photos/agent`; each submission SHALL call the job service's `create` with the request's `Idempotency-Key` as `job_id` and the job's `parser`, `"regular"` or `"ai"`, so that every new job stores `expires_at` equal to its `created_at` plus 480 seconds. Every photo job SHALL be read with `GET /api/jobs/{job_id}` and packaged with `POST /api/packages` and `GET /api/packages/{package_id}`. No API route SHALL select an operation from an `action` field of the request body; a `POST /api/photos` body that carries `action` SHALL receive HTTP 400 with `{"error": "這次送出的內容無法處理，請重新整理頁面後再試一次。（錯誤代碼：2015）"}` without reading or writing any job, because `action` is a member other than `blog_url` under the requirement "Photo job submissions name the reason for a rejected request with an error code".

#### Scenario: Follow both kinds of jobs through the same routes

- **GIVEN** an empty photo bucket and the current time 1900000000
- **WHEN** a client submits the listed article with the listed `Idempotency-Key` to the listed route and then sends `GET /api/jobs/{job_id}` for that key
- **THEN** the stored job has the listed `parser` and `expires_at`, and the status response is HTTP 200 with `status: "processing"`

##### Example: submissions of both kinds

| Route | `Idempotency-Key` | Article URL | Stored `parser` | Stored `expires_at` |
| --- | --- | --- | --- | --- |
| `POST /api/photos` | `00000000-0000-4000-8000-000000000044` | `https://blog.naver.com/user/44` | `regular` | 1900000480 |
| `POST /api/photos/agent` | `00000000-0000-4000-8000-000000000045` | `https://blog.naver.com/user/45` | `ai` | 1900000480 |

#### Scenario: Refuse a body that selects an operation

- **GIVEN** a stored `completed` regular job `00000000-0000-4000-8000-000000000044`
- **WHEN** a client posts `{"action": "status", "job_id": "00000000-0000-4000-8000-000000000044"}` to `/api/photos` without an `Idempotency-Key`
- **THEN** the response is HTTP 400 with `{"error": "這次送出的內容無法處理，請重新整理頁面後再試一次。（錯誤代碼：2015）"}`, and the stored job is unchanged


<!-- @trace
source: fix-go-submission-edge-cases
updated: 2026-12-20
code:
  - apps/backend-go/CLAUDE.md
  - apps/backend-go/README.md
  - apps/backend-go/VERSION
  - apps/backend-go/article.go
  - apps/backend-go/http.go
  - apps/backend-go/submission_error_codes.go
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
  - apps/backend/src/packager/api.py
  - apps/backend/src/packager/service.py
  - apps/backend/src/packager_app.py
  - apps/backend/src/request_body.py
  - apps/backend/src/routes/__init__.py
  - apps/backend/src/routes/job_responses.py
  - apps/backend/src/routes/jobs.py
  - apps/backend/src/routes/package_responses.py
  - apps/backend/src/routes/packages.py
  - apps/backend/src/routes/photos.py
  - apps/backend/src/submission_request_errors.py
  - apps/backend/uv.lock
  - contracts/job/README.md
  - contracts/job/submission_request_errors.json
  - infra/README.md
tests:
  - apps/backend-go/article_test.go
  - apps/backend-go/helpers_test.go
  - apps/backend-go/http_test.go
  - apps/backend-go/main_test.go
  - apps/backend-go/submission_error_codes_test.go
  - apps/backend/tests/api.http
  - apps/backend/tests/flow_fakes.py
  - apps/backend/tests/flow_wiring.py
  - apps/backend/tests/test_ai_job_state.py
  - apps/backend/tests/test_ai_packaging.py
  - apps/backend/tests/test_architecture_boundaries.py
  - apps/backend/tests/test_extraction_flow.py
  - apps/backend/tests/test_flow_fakes_lambda.py
  - apps/backend/tests/test_invocation_log_scope.py
  - apps/backend/tests/test_job_service_packaging.py
  - apps/backend/tests/test_malformed_request_body.py
  - apps/backend/tests/test_packaging_flow.py
  - apps/backend/tests/test_photo_job_routes.py
  - apps/backend/tests/test_photo_submission_forward.py
  - apps/backend/tests/test_regular_job_expiry.py
  - apps/backend/tests/test_regular_job_submission.py
  - apps/backend/tests/test_resource_routes.py
  - apps/backend/tests/test_submission_request_errors.py
-->

---
### Requirement: Photo job submissions name the reason for a rejected request with an error code

兩條照片任務的提交路由，任務服務的 `POST /api/photos` 與 Go 後端的 `POST /api/photos/agent`，每一個 HTTP 400 SHALL 剛好帶下表的一個提交請求錯誤代碼，而且 SHALL 對相同的請求回相同的代碼，這個需求列出的差異除外。回應的 `error` SHALL 是代碼的訊息，後面接 `（錯誤代碼：<value>）`，其中 `<value>` 是代碼的十進位數值，例如 `這次送出的內容無法處理，請重新整理頁面後再試一次。（錯誤代碼：2015）`；回應 SHALL NOT 帶 `error` 以外的欄位。隨回應寫下的 `submit_rejected` SHALL 在其他欄位之外，帶 `error_code`（代碼的數值，JSON 整數）與 `error_meaning`（表裡的意思）。兩個後端 SHALL 各自以名稱是 `SubmissionRequestErrorCode` 的列舉定義這些代碼，成員名稱與數值照下表，包括自己不會產生的代碼，並 SHALL 提供查詢函式：表列的數值回傳它的意思，其他數值回傳 `未知的錯誤代碼`，不發生錯誤。已經發布的數值 SHALL NOT 改變。

| Value | Member | Meaning (`error_meaning`) | Message | Produced by |
| --- | --- | --- | --- | --- |
| 2001 | `BODY_MISSING` | `沒有請求本文，或本文是空的` | request format | both |
| 2002 | `BODY_TOO_LARGE` | `請求本文超過 16384 位元組` | request format | both |
| 2003 | `BODY_BASE64_UNUSABLE` | `請求本文以 base64 送來，無法使用` | request format | both, under different conditions |
| 2011 | `BODY_NOT_JSON` | `請求本文不是合法的 JSON` | request format | both |
| 2012 | `BODY_TRAILING_DATA` | `JSON 後面還有多餘的資料` | request format | both |
| 2013 | `BODY_NOT_OBJECT` | `請求本文最外層不是 JSON 物件` | request format | both |
| 2014 | `MEMBER_NAME_REPEATED` | `同一個物件裡有重複的成員名稱` | request format | both |
| 2015 | `MEMBER_NOT_ALLOWED` | `有 blog_url 以外的成員` | request format | both |
| 2016 | `BLOG_URL_NOT_STRING` | `blog_url 不是字串也不是 null` | request format | both |
| 2017 | `TEXT_NOT_ENCODABLE` | `請求本文含有無法以 UTF-8 表示的文字` | request format | both |
| 2021 | `BLOG_URL_MISSING` | `沒有帶文章網址` | article URL | both |
| 2022 | `BLOG_URL_INVALID` | `文章網址不是單篇 Naver 部落格文章` | article URL | both |
| 2031 | `IDEMPOTENCY_KEY_MISSING_OR_REPEATED` | `沒有剛好一個 Idempotency-Key 標頭` | request format | both |
| 2032 | `IDEMPOTENCY_KEY_NOT_UUID` | `Idempotency-Key 不是標準寫法的 UUID` | request format | both |
| 2041 | `EVENT_VERSION_UNSUPPORTED` | `API Gateway 的事件版本不是 2.0` | request format | the Go backend only |
| 2042 | `EVENT_UNREADABLE` | `事件不是 API Gateway 的請求格式` | request format | the Go backend only |

表裡的 request format 訊息是 `這次送出的內容無法處理，請重新整理頁面後再試一次。`，article URL 訊息是 `請貼上單篇 Naver 部落格文章的網址。`。請求有好幾個問題時，代碼 SHALL 是下列順序裡第一個符合的：

1. 事件是 JSON 物件、不是背景 worker 的事件，卻讀不成 API Gateway 的請求格式（2042），例如標頭不是物件；或 API Gateway 的事件版本不是 `2.0`（2041）。兩者都只有 Go 後端檢查。
2. 本文本身：缺少或是空的（2001）、以 UTF-8 計算超過 16384 位元組（2002），或標成 `isBase64Encoded` 而且無法使用（2003）；本文文字含有無法以 UTF-8 編碼的代理字元時，任務服務也在這一步回 2017。任務服務檢查的順序是 2003、2001、2017、2002。
3. 略過開頭的 JSON 空白字元之後，本文的第一個 JSON 值不是合法的 JSON（2011），包括 `NaN`、`Infinity`、`-Infinity`、只有空白字元的本文，以及中斷的值。JSON 空白字元只有空格、tab（U+0009）、換行（U+000A）與歸位（U+000D）；第一個值之前有其他任何字元，例如 U+000B、U+000C、U+00A0 或 U+3000，都讓這個值不合法。數字 SHALL 一直讀到後面的字元不能再延續它為止：整數部分之後的 `.` SHALL 開始小數，`e` 或 `E`（後面可以有 `+` 或 `-`）SHALL 開始指數，兩者都 SHALL 至少有一個數字，所以在小數點之後、`e` 或 `E` 之後，或指數的正負號之後中斷的數字，例如 `1.`、`1.e5`、`1e` 或 `1e+`，即使是整個本文也算中斷的值。數字 SHALL NOT 因為本身的大小讓值不合法：`1e400`、`1e9999999999999999999` 與任何長度的整數，出現在哪裡都是合法的 JSON。
4. 第一個值之後還有 JSON 空白字元以外的內容（2012），例如 `1.5.`，完整的數字 `1.5` 後面接著 `.`。
5. 值裡任何地方的字串，包括成員名稱，也包括被重複的成員名稱取代的值裡的字串，含有 `\u` 跳脫（不分大小寫）寫出的 U+D800–U+DFFF 碼位，而且沒有和相鄰的跳脫組成有效的代理對（2017）。有效的一對，例如 `\ud83d\ude00` 或 `\uD83D\uDE00`，不算問題；跳脫過的反斜線後面接文字 `ud800`，也就是本文寫成 `\\ud800`，不是碼位的跳脫。
6. 值不是 JSON 物件（2013）。
7. 任何深度的物件有兩個相同的成員名稱，以解碼後的名稱比較，不論值是否相同（2014）。
8. 最外層的物件有名稱不是剛好 `blog_url` 的成員，包括只有大小寫不同的名稱，例如 `BLOG_URL`（2015）。
9. `blog_url` 的值不是字串也不是 null（2016）。
10. `blog_url` 沒有出現或是 null（2021），或是需求「Photo jobs accept only single Naver blog article URLs」的文章網址檢查拒絕的字串，包括空字串（2022）。
11. 名稱不分大小寫等於 `Idempotency-Key` 的標頭不是剛好一個（2031），或那個標頭的值去掉前後空白之後不是後端接受的 UUID，包括空的值（2032）。

兩個後端 SHALL 只在這些請求上不同：

- 事件是 JSON 物件、不是背景 worker 的事件，卻讀不成 API Gateway 的請求格式時，Go 後端回 2042，任務服務不做這個檢查。
- API Gateway 事件版本不是 `2.0` 的請求，Go 後端回 2041，任務服務不檢查版本。
- 標成 `isBase64Encoded` 的本文，任務服務一律回 2003；Go 後端會解碼：編碼或解碼後是空的本文回 2001，編碼或解碼後超過上限的回 2002，不是合法 base64 的文字回 2003，其他情況處理解碼後的本文。
- 本文文字含有代理字元本身而不是跳脫，Go 後端不會收到這種請求。
- 只有在 ASCII 以外的 Unicode 大小寫轉換下才等於 `Idempotency-Key` 的標頭名稱，只有 Go 後端會計入。

`contracts/job/submission_request_errors.json` SHALL 在 `codes` 列出每一個代碼，各帶 `value`、`name` 與 `meaning`；`cases` SHALL 剛好是這個需求三張範例表的每一列，各帶不重複、不是空的 `name`，本文文字 `body`、標頭 `headers`，以及預期的代碼 `error_code`；這個檔案 SHALL NOT 包含上述差異裡的請求。Python 與 Go 的單元測試 SHALL 讀取這個檔案；自己的列舉和 `codes` 有任何成員名稱、數值或意思不同時 SHALL 失敗；SHALL 把每一個案例送到自己的路由，回應或 `submit_rejected` 和案例預期的代碼不同時 SHALL 失敗。這個檔案和這個需求不一致時，SHALL 以這個需求為準。

#### Scenario: Name the reason for each rejected submission

- **GIVEN** 沒有保存的任務，文章網址是 `https://blog.naver.com/user/12345`，有效的 key（表裡的 the valid key）是 `00000000-0000-4000-8000-000000000011`；表裡每一段程式碼文字都逐字元是本文文字，所以 `\ud800` 代表那個 JSON 跳脫的六個字元，`\\ud800` 代表跳脫過的反斜線後面接文字 `ud800`
- **WHEN** 使用端帶表列的 `Idempotency-Key` 標頭，把表列的本文送到 `POST /api/photos` 或 `POST /api/photos/agent`
- **THEN** 回應是 HTTP 400，內容是表列代碼的訊息後面接 `（錯誤代碼：<code>）`，`submit_rejected` 帶那個 `error_code` 與它的 `error_meaning`，沒有呼叫任務服務的操作，也沒有派送背景事件

##### Example: requests and their codes

| Body text | `Idempotency-Key` header | Code |
| --- | --- | --- |
| an empty string | the valid key | 2001 |
| `{"blog_url": "https://blog.naver.com/user/12345", "note": "` followed by 16400 `a` characters and `"}` | the valid key | 2002 |
| `{` | the valid key | 2011 |
| three spaces | the valid key | 2011 |
| `{"blog_url": "https://blog.naver.com/user/12345"` without the closing brace | the valid key | 2011 |
| `{"blog_url": NaN}` | the valid key | 2011 |
| `{"blog_url": "a` followed by a tab character (U+0009) and `b"}` | the valid key | 2011 |
| U+000B followed by `{"blog_url": "https://blog.naver.com/user/12345"}` | the valid key | 2011 |
| U+000C followed by `{"blog_url": "https://blog.naver.com/user/12345"}` | the valid key | 2011 |
| U+00A0 followed by `{"blog_url": "https://blog.naver.com/user/12345"}` | the valid key | 2011 |
| `{"blog_url": "https://blog.naver.com/user/12345"} x` | the valid key | 2012 |
| `{"blog_url": "https://blog.naver.com/user/12345"}{}` | the valid key | 2012 |
| `{"blog_url": "https://blog.naver.com/user/12345"}` followed by U+000B | the valid key | 2012 |
| `{"blog_url": "https://blog.naver.com/user/12345"}` followed by U+000C | the valid key | 2012 |
| `{"blog_url": "https://blog.naver.com/user/12345"}` followed by U+3000 | the valid key | 2012 |
| `{"blog_url": "https://blog.naver.com/user/12345?x=\ud800"}` | the valid key | 2017 |
| `{"blog_url": "https://blog.naver.com/user/12345#\ud800"}` | the valid key | 2017 |
| `{"x": "\ud800"}` | the valid key | 2017 |
| `{"\ud800": 1}` | the valid key | 2017 |
| `{"x": "\uD800"}` | the valid key | 2017 |
| `{"x": "\ud800\ud800"}` | the valid key | 2017 |
| `{"x": "\ude00\ud83d"}` | the valid key | 2017 |
| `{"x": "\ud83d\\ude00"}` | the valid key | 2017 |
| `{"x": "\\\ud800"}` | the valid key | 2017 |
| `null` | the valid key | 2013 |
| `[]` | the valid key | 2013 |
| `"text"` | the valid key | 2013 |
| `123` | the valid key | 2013 |
| `{"blog_url": "https://blog.naver.com/user/12345", "blog_url": "https://blog.naver.com/user/67890"}` | the valid key | 2014 |
| `{"blog_url": "https://blog.naver.com/user/12345", "blog_url": "https://blog.naver.com/user/12345"}` | the valid key | 2014 |
| `{"x": {"a": 1, "a": 2}}` | the valid key | 2014 |
| `{"blog_url": {"a": 1, "a": 2}}` | the valid key | 2014 |
| `{"BLOG_URL": "https://blog.naver.com/user/12345"}` | the valid key | 2015 |
| `{"blog_url": "https://blog.naver.com/user/12345", "Blog_Url": "https://blog.naver.com/user/12345"}` | the valid key | 2015 |
| `{"action": "status", "job_id": "00000000-0000-4000-8000-000000000011"}` | none | 2015 |
| `{"x": [{"a": 1}, {"a": 1}]}` | the valid key | 2015 |
| `{"x": "\\ud800"}` | the valid key | 2015 |
| `{"x": "\\\\ud800"}` | the valid key | 2015 |
| `{"x": "\uD83D\uDE00"}` | the valid key | 2015 |
| `{"x": 1e400}` | the valid key | 2015 |
| `{"x": 1e9999999999999999999}` | the valid key | 2015 |
| `{"blog_url": 123}` | the valid key | 2016 |
| `{"blog_url": true}` | the valid key | 2016 |
| `{"blog_url": ["https://blog.naver.com/user/12345"]}` | the valid key | 2016 |
| `{"blog_url": {"a": 1}}` | the valid key | 2016 |
| `{"blog_url": 1e400}` | the valid key | 2016 |
| `{"blog_url": 1e9999999999999999999}` | the valid key | 2016 |
| `{"blog_url": -1e-9999999999999999999}` | the valid key | 2016 |
| `{"blog_url": ` followed by 5000 `9` characters and `}` | the valid key | 2016 |
| `{}` | the valid key | 2021 |
| `{"blog_url": null}` | the valid key | 2021 |
| `{"blog_url": ""}` | the valid key | 2022 |
| `{"blog_url": "https://blog.naver.com/user"}` | the valid key | 2022 |
| `{"blog_url": "https://blog.naver.com/user/12345"}` | none | 2031 |
| `{"blog_url": "https://blog.naver.com/user/12345"}` | both `Idempotency-Key` and `idempotency-key`, each with the valid key | 2031 |
| `{"blog_url": "https://blog.naver.com/user/12345"}` | `not-a-uuid` | 2032 |
| `{"blog_url": "https://blog.naver.com/user/12345"}` | `00000000-0000-0000-8000-000000000011` (version `0`) | 2032 |
| `{"blog_url": "https://blog.naver.com/user/12345"}` | three spaces | 2032 |

#### Scenario: Pick the first problem in the fixed order

- **GIVEN** 沒有保存的任務
- **WHEN** 使用端把表列、有好幾個問題的請求送到任何一條提交路由
- **THEN** 回應帶表列的代碼，也就是照這個需求的順序最先遇到的問題

##### Example: requests with several problems

| Body text | `Idempotency-Key` header | Code | Why |
| --- | --- | --- | --- |
| `null x` | the valid key | 2012 | trailing data comes before a value that is not an object |
| `{"x": "\ud800", "x": 1}` | the valid key | 2017 | a lone surrogate comes before a repeated name, even in the value that the repeated name replaces |
| `{"x": ["\ud800"], "x": 1}` | the valid key | 2017 | a lone surrogate inside a replaced array comes before a repeated name |
| `{"x": {"a": "\ud800", "a": 1}}` | the valid key | 2017 | a lone surrogate in a replaced value of a nested object comes before a repeated name |
| `{"blog_url": "https://blog.naver.com/user/12345?x=\ud800", "blog_url": "https://blog.naver.com/user/12345"}` | the valid key | 2017 | a lone surrogate in a replaced `blog_url` comes before a repeated name |
| `{"\ud800": 1, "\udc00": 2}` | the valid key | 2017 | a lone surrogate comes before names that would otherwise read as equal |
| `{"BLOG_URL": 1, "BLOG_URL": 2}` | the valid key | 2014 | a repeated name comes before a member that is not allowed |
| `{"blog_url": 123, "x": 1}` | the valid key | 2015 | a member that is not allowed comes before the type of `blog_url`, wherever each sits in the body |
| `{"blog_url": "https://blog.naver.com/user"}` | none | 2022 | the article URL comes before the `Idempotency-Key` |
| `{"blog_url": null}` | `not-a-uuid` | 2021 | a missing article URL comes before the `Idempotency-Key` |

#### Scenario: Read a number cut off before its digits as malformed JSON

- **GIVEN** 沒有保存的任務，有效的 key 是 `00000000-0000-4000-8000-000000000011`
- **WHEN** 使用端帶那把 key，把表列的本文文字送到 `POST /api/photos` 或 `POST /api/photos/agent`
- **THEN** 回應是 HTTP 400，內容是 request format 訊息後面接表列代碼的 `（錯誤代碼：<code>）`，沒有呼叫任務服務的操作

##### Example: numbers at the top level

| Body text | Code | Why |
| --- | --- | --- |
| `1.` | 2011 | cut off after the decimal point |
| one space followed by `1.` | 2011 | leading JSON whitespace changes nothing |
| `1.` followed by one space | 2011 | cut off after the decimal point |
| `1.x` | 2011 | the fraction has no digit |
| `1.}` | 2011 | the fraction has no digit |
| `1.e5` | 2011 | the fraction has no digit |
| `0.` | 2011 | cut off after the decimal point |
| `-0.` | 2011 | cut off after the decimal point |
| `0.e` | 2011 | the fraction has no digit |
| `1e` | 2011 | cut off after `e` |
| `1E` | 2011 | cut off after `E` |
| `1e+` | 2011 | cut off after the sign of the exponent |
| `1e-` | 2011 | cut off after the sign of the exponent |
| `1ex` | 2011 | the exponent has no digit |
| `0e` | 2011 | cut off after `e` |
| `-1e` | 2011 | cut off after `e` |
| `1.5e` | 2011 | cut off after `e` |
| `1.5E+` | 2011 | cut off after the sign of the exponent |
| `1.5.` | 2012 | the complete number `1.5` is followed by `.` |
| `1e5.` | 2012 | the complete number `1e5` is followed by `.` |
| `1e5e` | 2012 | the complete number `1e5` is followed by `e` |
| `1.5e5.` | 2012 | the complete number `1.5e5` is followed by `.` |
| `01` | 2012 | the number `0` is followed by `1` |
| `-01` | 2012 | the number `-0` is followed by `1` |
| `1x` | 2012 | the number `1` is followed by `x` |
| `1-` | 2012 | the number `1` is followed by `-` |
| `1 .` | 2012 | the space ends the number `1` |
| `1 e` | 2012 | the space ends the number `1` |
| `nullx` | 2012 | `null` is followed by `x` |
| `truex` | 2012 | `true` is followed by `x` |
| `{"blog_url": "https://blog.naver.com/user/12345"} 1.` | 2012 | the first value is the object, so `1.` is other data |
| `-` | 2011 | a sign without digits |
| `-.5` | 2011 | no digit before the decimal point |
| `.5` | 2011 | no digit before the decimal point |
| `+1` | 2011 | a number cannot start with `+` |
| `-x` | 2011 | a sign without digits |
| `nul` | 2011 | a truncated `null` |
| `NaN` | 2011 | not a JSON value |
| `-Infinity` | 2011 | not a JSON value |
| `{"blog_url": 1.}` | 2011 | a number cut off inside an object |
| `[1e]` | 2011 | a number cut off inside an array |
| `1e400` | 2013 | a complete number, too large for a floating-point value |
| `1e9999999999999999999` | 2013 | a complete number whose exponent is too large for a decimal |
| `-0` | 2013 | a complete number |
| `1.0` | 2013 | a complete number |

#### Scenario: Name the reason for an event that is not an API Gateway request

- **GIVEN** 一個讀不成 API Gateway 請求格式的事件，例如 `headers` 是字串
- **WHEN** Go 後端的 Lambda 入口收到這個事件
- **THEN** 回應是 HTTP 400 與 `{"error": "這次送出的內容無法處理，請重新整理頁面後再試一次。（錯誤代碼：2042）"}`，沒有呼叫任務服務的操作，也沒有派送背景事件
- **AND** 日誌有一筆等級是 warn 的 `submit_rejected`，帶 `error_code: 2042`、它的 `error_meaning` 與 `reason: "unreadable_event"`，不含事件的內容

#### Scenario: Every implementation agrees on the shared submission cases

- **GIVEN** `contracts/job/submission_request_errors.json`
- **WHEN** 執行 Python 與 Go 的單元測試
- **THEN** 每個測試以自己的 `SubmissionRequestErrorCode` 檢查 `codes` 的每一筆，以自己的提交路由檢查 `cases` 的每一筆，有任何一筆不同就讓那個測試失敗

#### Scenario: Look up the meaning of an unknown code

- **WHEN** 任何一個後端的查詢函式收到數值 2000 或 1001
- **THEN** 回傳 `未知的錯誤代碼`，不發生錯誤


<!-- @trace
source: align-go-submission-outcomes
updated: 2026-12-24
code:
  - apps/backend-go/CLAUDE.md
  - apps/backend-go/README.md
  - apps/backend-go/VERSION
  - apps/backend-go/article.go
  - apps/backend-go/http.go
  - apps/backend-go/submission_error_codes.go
  - apps/backend/CLAUDE.md
  - apps/backend/README.md
  - apps/backend/docs/README_en-US.md
  - apps/backend/pyproject.toml
  - apps/backend/src/request_body.py
  - apps/backend/src/routes/jobs.py
  - apps/backend/src/submission_request_errors.py
  - apps/backend/uv.lock
  - contracts/job/README.md
  - contracts/job/submission_request_errors.json
  - apps/backend-go/main.go
  - apps/backend-go/submission.go
  - apps/backend-go/dispatch.go
  - apps/backend-go/worker.go
  - apps/backend-go/observability.go
  - apps/backend-go/job_service_client.go
  - apps/backend-go/secret.go
  - infra/ai-parser.yaml
  - infra/README.md
tests:
  - apps/backend-go/article_test.go
  - apps/backend-go/helpers_test.go
  - apps/backend-go/http_test.go
  - apps/backend-go/main_test.go
  - apps/backend-go/submission_error_codes_test.go
  - apps/backend/tests/test_extraction_flow.py
  - apps/backend/tests/test_malformed_request_body.py
  - apps/backend/tests/test_photo_job_routes.py
  - apps/backend/tests/test_regular_job_submission.py
  - apps/backend/tests/test_submission_request_errors.py
  - apps/backend-go/submission_test.go
  - apps/backend-go/dispatch_test.go
  - apps/backend-go/job_service_client_test.go
  - apps/backend-go/worker_claim_test.go
  - apps/backend-go/infra_contract_test.go
-->

---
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
