## 1. 整理（行為不變）

- [x] 1.1 依設計「解析器無法使用的紀錄維持先寫再送」與命名規則整理 Go 程式：
  - 常數使用完整的型別前綴（`CallFailureKind…`、`DispatchFailureKind…`），環境變數名稱的常數不縮寫；紀錄裡的字串值不變。
  - 逾時代碼自己列出，不再借用 SDK 的重試清單；`job_service_client_test.go` 補一個 `RequestTimeout` 算逾時的案例，先確認修改之前也通過。
  - `normalizeJobResult` 從 `worker.go` 移到 `job_service_client.go` 的 `JobResult` 後面，提到它位置的註解一起改；`submissionRequest` 移到測試。
  - `parser_unavailable` 的訊息改成「任務將改為失敗」。
  - 驗證：在 Dev Container 執行 `gofmt -l .`、`go vet ./...`、`go test -race -count=1 ./...`，全部通過；除了改名與那句訊息，測試的預期不必修改。
- [x] 1.2 [after: 1.1] 修正四處測試，不改正式程式：
  - 兩個依賴真實時間的測試改用提交前後的時間與假時鐘；同步呼叫的大小測試改用 `create` 的回應並要求成功；`infra_contract_test.go` 的情境標註移到說明的最後，並改正「兩支 Python 函式」。
  - 驗證：兩個時間測試以 `-race -count=200` 執行，全部通過。

## 2. 提交入口

- [x] 2.1 [after: 1.2] 修改既有需求「AI submission retries share one job」與「API submits AI photo extraction asynchronously」，依設計「重送時的確定拒絕回 503，任務維持處理中」：
  - 測試涵蓋「Keep the job when the dispatch of a repeated submission is rejected」，包括權限恢復之後再送一次會成功；第一次提交照舊回 500。
  - `logDispatchFailure` 的等級不變；重送被確定拒絕時，訊息改成任務維持處理中，第一次提交的訊息不變。新測試斷言訊息有「維持處理中」、沒有「保存為失敗」。
  - `submission_test.go` 的重送測試有一列「definite rejection」，預期從 500 與 `RejectDispatch` 改成 503、只呼叫 `create`；它的情境標註從「Report a background dispatch failure」換成新的情境。舊情境由 `created` 是 `true` 的測試與 `dispatch_test.go` 涵蓋。
  - 「Reject the spellings that the Web rejects」的測試補上 `%zz`（行為已經有）。
  - 驗證：重送的新測試在修改之前失敗、之後通過。
- [x] 2.2 [after: 2.1] 修改既有需求「The Go backend reaches jobs only through the job service」，依設計「不認得的衝突欄位回 409 與通用說明」：
  - 測試涵蓋「Answer a conflict that names an unknown field」與「Submission outcomes」新的兩列；欄位缺少或不是字串時照舊回 503。
  - `job_service_client_test.go` 把「不認得的欄位」列在形狀不對的回應裡，移出來改成「原樣保留字串」的測試；「沒有欄位」與「不是字串」兩列保留。
  - 驗證：新測試在修改之前失敗、之後通過。
- [x] 2.3 [after: 2.2] 修改既有需求「Photo job submissions name the reason for a rejected request with an error code」，依設計「讀不成的事件用新的代碼 2042」與「共用案例剛好等於三張範例表」：
  - Go 與 Python 的列舉都加上 `EVENT_UNREADABLE`；`contracts/job/submission_request_errors.json` 以產生器重新產生。
  - 測試涵蓋「Name the reason for an event that is not an API Gateway request」。`main_test.go` 原本預期這種 400 沒有錯誤代碼，一起改。
  - 驗證：產生器以 `--check` 與這個 change 的規格比對，結果一致；Go 與 Python 比對代碼表的測試通過。
- [x] 2.4 需求「API routes reject malformed request bodies」與「The job service accepts regular job submissions」只改規格的文字，行為不變：
  - 一般任務提交遇到不認得的衝突欄位時照舊回 503；`test_regular_job_submission.py` 沒有這個案例時補一個，修改前後都通過。
  - 驗證：`test_malformed_request_body` 不修改就通過，其中包含「標了 `isBase64Encoded`、文字是合法 JSON 物件的本文照常解析」。

## 3. 紀錄

- [x] 3.1 [after: 2.3] 修改既有需求「AI extraction records diagnostics and model usage」，依設計「紀錄的等級依「要不要有人處理」決定」：
  - 測試涵蓋「Record the next step the job service reported」、「Record a claimed job whose article URL is not normalized」與「Record a result too large to send as a warning」。
  - `job_service_client_test.go` 原本預期 `request_too_large` 的 `job_service_call` 是 `ERROR`，改成 `WARN`。
  - 驗證：新測試在修改之前失敗、之後通過。

## 4. 文件與整體驗證

- [x] 4.1 [after: 3.1] 更新說明：
  - `apps/backend-go/README.md` 的回應表、派送失敗表、紀錄事件與欄位表、錯誤代碼範圍與網址寫法。400 段落的「唯一的例外」改成 2042；重送段落不再套用第一次提交的三種分類；背景 worker 第 4 步與失敗分類表加上 `article_url_invalid`。紀錄事件表的 `dispatch_failure` 那一列寫明：第一次提交被確定拒絕時任務保存為失敗，重送時維持處理中。
  - `apps/backend-go/CLAUDE.md` 的派送失敗規則，接著寫明第一次提交與同時重送之間的窗口與接受的理由；`contracts/job/README.md` 的相容規則與排除清單。
  - `infra/ai-parser.yaml` 檔頭的「還承載 Python 的路由」改成「還承載一般任務的提交、任務查詢與打包等不節流的路由」。
  - 正式程式裡說明派送被拒絕的註解一起改。
  - 驗證：在這些檔案搜尋 `reject_dispatch`、`2041`、`field`、`唯一的例外`、`派送結果不明`、`三種分類`、`failure_category`、`parser_unavailable`、`六種`、`dispatch_failure` 與「保存為失敗」，每一處都符合新的行為（`worker.go` 的 `parse_failed` 訊息也有「保存為失敗」，那一句是對的，不改）。
- [x] 4.2 [after: 4.1] 兩個元件升 patch 版號，先執行 `git fetch origin --tags`，再各自判斷：
  - `origin/main` 的版號已經有 tag：往上跳一個 patch。Go 改 `apps/backend-go/VERSION`；後端在 `apps/backend` 執行 `uv version --bump patch`，`uv.lock` 一起更新。
  - `origin/main` 的版號還沒有 tag：沿用同一個版號，不再往上跳。
  - 驗證：兩邊都最多比 `origin/main` 多跳一次。
- [x] 4.3 [after: 4.2, 2.4] 驗證整個 change：
  - Dev Container 內 Go 的三個檢查、後端全部單元測試、`ruff check` 與 `ruff format --check`，以及 `infra/contract` 的測試通過；Web 的 `url-validator.test.ts` 通過；`spectra validate` 通過。
  - 在主機的 repo 根目錄以 `uvx cfn-lint@<版號>` 檢查 `infra/ai-parser.yaml`，版號取自 `.github/actions/setup-cfn-lint/action.yml`。

以下情境只能在真實環境驗證，這個 change 沒有改變它們的行為：

- spectra-exclude: backend-ai-photo-parser / Accept AI submission in production | 只能在真實環境驗證；證據是 change 02-launch-ai-parser-in-production 任務 5.4，改由任務服務寫入之後是 02-switch-go-to-job-service 任務 1.10、2.4。
- spectra-exclude: backend-ai-photo-parser / Test extraction and packaging stay in the test environment | 只能在真實環境驗證；證據是 change add-go-agent-photo-parser 任務 4.2、5.12。
- spectra-exclude: backend-ai-photo-parser / Production extraction and packaging stay in the production environment | 只能在真實環境驗證；證據是 change 02-launch-ai-parser-in-production 任務 5.4。

## 封存時的提醒（不是這次 apply 的任務）

- 封存會以這次的清單覆蓋被修改需求的 `@trace`：提交之前和 `main` 原本的清單取聯集，去掉已經不存在的路徑。
- 封存會拿掉主 spec 檔尾的換行：最後一次封存之後，替 `openspec/specs/*/spec.md` 缺檔尾換行的各補一個。
