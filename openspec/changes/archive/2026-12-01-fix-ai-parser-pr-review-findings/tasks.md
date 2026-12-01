## 1. 修正

交辦時使用單一任務。主對話提供該項的完整需求、參考檔與可修改的 repo 相對路徑；共同參考為根目錄 `CLAUDE.md`、`apps/backend/CLAUDE.md`、`apps/web/CLAUDE.md` 與本變更的設計與規格。Luna 依清單修改檔案並回報修改摘要、實際自檢與阻礙；主對話執行建置、測試、`actionlint`、commit、push 與 Spectra 狀態更新。Go 程式遵守每個識別字各自註解、不一行宣告多個名稱的規則；所有註解與錯誤訊息使用正體中文白話。版號不提升。

- [x] 1.1 落實「Web CI 拆成唯讀建置與寫入自動修正兩個 job」與「npmrc 記錄驗證來源」。Luna 可修改 `.github/workflows/web-ci.yml` 與 `apps/web/.npmrc`。完成後：workflow 層級權限為 `contents: read` 與 `packages: read`；`build-and-test` 的 checkout 設 `persist-credentials: false`，輸出格式檢查是否失敗，main 上格式不符時失敗；`format-autofix` job 只在 `pull_request` 且格式檢查失敗時執行，job 層級 `contents: write` 與 `packages: read`，以 `pnpm install --frozen-lockfile --ignore-scripts` 安裝後執行 `pnpm format`、commit 並 push；`.npmrc` 有說明驗證來源的註解且不含 token。主對話執行 `actionlint`，並以內容檢視確認安裝套件的 job 沒有寫入權限。
- [x] 1.2 落實「worker 依錯誤類型寫入固定說明」，涵蓋 Failed AI jobs explain the failure in plain language。Luna 可修改 `apps/backend-go/worker.go` 與 `apps/backend-go/worker_claim_test.go`。完成後：`persistResult` 以新的對應函式依錯誤類型（讀不到文章、找不到正文照片、照片全部無法驗證、模型或服務暫時無法完成、其他）寫入固定說明，不含底層錯誤文字；解析期限已到維持逾時收斂；失敗時以結構化紀錄寫入錯誤分類代號、不含錯誤文字。新測試以文字含內部網址的解析錯誤驗證任務說明只有固定句子、紀錄不含該網址，並逐一驗證各錯誤類型的說明。測試涵蓋規格情境「Keep internal error text out of the job result」。主對話執行 `gofmt -l .`、`go vet ./...`、`go test -race ./...` 與註解檢查。
- [x] 1.3 落實「逾期未受理任務重送時收斂為逾時失敗」，涵蓋 Resubmitting an expired unaccepted job reports the timeout。Luna 可修改 `apps/backend-go/submit.go` 與 `apps/backend-go/submit_test.go`。完成後：`replayResponse` 遇到處理中、已逾期、沒有派送確認也沒有認領的任務時，以 ETag 條件寫入 `expiredJob` 的內容並回 500 與 `expiredJobMessage`；條件寫入競爭時重讀並依最新狀態回應；讀取失敗或用完次數時回 503。新測試驗證重送回 500 與逾時說明、儲存的任務為 `failed`、沒有派送，以及競爭後依最新狀態回應。測試涵蓋規格情境「Resubmit an expired job that was never accepted」。主對話執行 Go 驗證指令與註解檢查。
- [x] 1.4 落實「打包索引的驗證與範圍」，涵蓋 Package action accepts job_id and optional indices。Luna 可修改 `apps/backend/src/routes/photos.py` 與 `apps/backend/tests/test_ai_packaging.py`。完成後：`_handle_package` 在 `indices` 存在但不是整數陣列（含布林值）時回 400 與正體中文錯誤且不建立打包；`handle_package_worker` 只保留 `-N <= i < N` 的索引並照常打包其餘照片，相簿位置依保留的索引計算。新測試涵蓋規格情境「Reject indices that are not integers」「Skip indices outside the published range」。主對話執行 Python 單元測試、`ruff check` 與 `ruff format --check`。
- [x] 1.5 落實「打包輪詢以世代編號判斷是否仍有效」，涵蓋 Poll packaging status until completion。Luna 可修改 `apps/web/src/lib/stores/use-download-store.ts` 與 `apps/web/src/__tests__/components/download/DownloadProgress.test.tsx`。完成後：`startPackaging` 與 `reset` 都遞增世代編號；打包請求、計時器等待與每次狀態查詢結束後，世代編號不同就立即返回，不寫入狀態、不改變 `window.location.href`。新測試驗證打包請求與狀態查詢在等待中被重設時，回應不寫入狀態也不導向。測試涵蓋規格情境「Ignore a superseded packaging run」。主對話執行 `pnpm test` 與 `pnpm format:check`。
- [x] 1.6 落實「只有 fetch 本身失敗才是網路錯誤」與「失敗任務改用頂層錯誤字串」，涵蓋 API client with timeout, retry, and dual-layer JSON parsing 與 Fetch photos with three-phase progress。Luna 可修改 `apps/web/src/lib/api/client.ts`、`apps/web/src/lib/api/types.ts`、`apps/web/src/lib/stores/use-blog-input-store.ts` 與 `apps/web/src/__tests__/lib/api/client.test.ts`。完成後：`apiPost` 只把 `fetch()` 本身拋出的錯誤與逾時歸為連線失敗並依既有規則重試，取得回應後的例外原樣拋出且不重送；`JobStatusResponse` 新增選填的 `error` 字串；`fetchPhotos` 的失敗分支在 `result.errors` 為空且 `error` 為非空字串時以它作為 `serverError` 的訊息。新測試涵蓋規格情境「Keep response processing errors out of the network category」「Show the top-level error of a failed job」。主對話執行 `pnpm test`、`pnpm format:check` 與 `pnpm build`。

## 2. 驗收與推送

- [x] 2.1 [after: 1.1, 1.2, 1.3, 1.4, 1.5, 1.6] 主對話落實「情境移回正確的需求」的驗收並跑完整檢查。確認 delta 規格中「Fail fast when the secret cannot be accessed」從 Python can look up a stable AI extraction result 移到 AI extraction records diagnostics and model usage，`spectra coverage` 仍對應到既有測試且沒有缺少測試的情境；執行 Go（`gofmt`、`go vet`、`go test -race`）、Python（單元測試、`ruff`）、Web（`pnpm test`、`pnpm format:check`、旗標關閉與開啟的 `pnpm build`）與 `actionlint`。完成後：所有檢查通過，結果寫回驗收紀錄。
- [x] 2.2 [after: 2.1] 主對話把修正 commit 到 `features/add-go-agent-photo-parser` 並 push 到 PR #39。完成後：PR #39 的 Web CI、Backend CI、Backend Go CI 與 LKAIKit Review 都通過，且 Web CI 在格式正確時沒有執行 `format-autofix` job；結果寫回驗收紀錄。

## 3. 第二輪審查修正

PR #39 第二輪 LKAIKit 審查（commit `dd417d6`）中使用者選定修正 2 則（proposal 第 10、11 項）。已完成的 1.2 以附加方式寫入固定說明、1.4 以 `-N` 為索引下界，這兩處由 3.1、3.2 補正；1.2、1.4 的勾選與檔案追蹤保留原狀。交辦方式與第 1 組相同，版號不提升。

- [x] 3.1 補正 1.2 的「worker 依錯誤類型寫入固定說明」，涵蓋 Failed AI jobs explain the failure in plain language。Luna 可修改 `apps/backend-go/worker.go` 與 `apps/backend-go/worker_claim_test.go`。完成後：解析失敗時 `persistResult` 以只含該分類固定說明的新結果取代解析器回傳的結果，不保留解析器回傳的錯誤或照片網址；解析期限已到的逾時收斂與 `parse_failed` 紀錄維持不變。新測試以出錯時同時回傳含內部網址的錯誤訊息與一個照片網址的替身解析器，驗證任務的 `result.errors` 只有固定說明、沒有照片網址。測試涵蓋規格情境「Discard the partial result of a failed parse」。主對話執行 `gofmt -l .`、`go vet ./...`、`go test -race ./...` 與註解檢查。
- [x] 3.2 補正 1.4 的「打包索引的驗證與範圍」，涵蓋 Package action accepts job_id and optional indices。Luna 可修改 `apps/backend/src/routes/photos.py` 與 `apps/backend/tests/test_ai_packaging.py`。完成後：`handle_package_worker` 只保留 `0 <= i < N` 的整數索引，負索引一律略過，相簿位置為索引加 1；既有測試以 `[0, -100, 2, 7]` 打包時仍只含第 1、3 張；新測試以 3 張照片的任務處理 `[-1, 1]`，ZIP 只含第 2 張且打包完成。測試涵蓋規格情境「Skip indices outside the published range」「Skip negative indices」。主對話執行 Python 單元測試、`ruff check` 與 `ruff format --check`。
- [x] 3.3 [after: 3.1, 3.2] 主對話跑完整檢查。完成後：`spectra coverage` 沒有缺少測試的情境（含「Discard the partial result of a failed parse」與「Skip negative indices」）；Go（`gofmt`、`go vet`、`go test -race`）、Python（單元測試、`ruff`）、Web（`pnpm test`、`pnpm format:check`）與 `actionlint` 全部通過；結果寫回驗收紀錄。
- [x] 3.4 [after: 3.3] 主對話把補正 commit 到 `features/add-go-agent-photo-parser` 並 push 到 PR #39。完成後：推送前確認差異不含帳號 ID、ARN、測試 API 網址或 token；PR #39 的 Web CI、Backend CI、Backend Go CI 與 LKAIKit Review 檢查都通過；LKAIKit 對 `apps/backend-go/worker.go` 與 backend-image-packaging 規格這兩則意見的追蹤結果寫回驗收紀錄。

## 4. 第三輪審查修正

PR #39 第三輪 LKAIKit 審查（commit `0ba0521`）指出 client 對 502、504 重送沒有鍵也不是唯讀的請求，使用者決定一併修正後再封存（proposal 第 12 項）。交辦方式與第 1 組相同，版號不提升。

- [x] 4.1 落實「502、504 只重送帶鍵或唯讀的請求」，涵蓋 API client with timeout, retry, and dual-layer JSON parsing。Luna 可修改 `apps/web/src/lib/api/client.ts` 與 `apps/web/src/__tests__/lib/api/client.test.ts`。完成後：`apiPost` 收到 502 或 504 時，只在請求帶 `Idempotency-Key` 或標為唯讀時依既有次數與退避重送，其他請求立即拋出 `ApiError`（失敗類型 `serverUnavailable`、帶 HTTP 狀態碼與後端說明）且只送出一次；503 維持對所有請求重送。既有測試「502 連續失敗三次後丟出 ApiError」目前以沒有鍵的 `apiPost` 呼叫，改為唯讀或帶鍵的請求並保留情境註記；新測試驗證沒有鍵也不是唯讀的請求遇到 504（以及 502）只送出一次並拋出帶狀態碼的 `ApiError`，且沒有鍵的請求遇到 503 仍重送。測試涵蓋規格情境「Exhaust retries on persistent 502」「Send an unkeyed submission once on 504」。主對話執行 `pnpm test`、`pnpm format:check` 與 `tsc -b`。
- [x] 4.2 [after: 4.1] 主對話跑完整檢查。完成後：`spectra coverage` 沒有缺少測試的情境（含「Send an unkeyed submission once on 504」）；Go（`go test -race`）、Python（單元測試、`ruff`）、Web（`pnpm test`、`pnpm format:check`、旗標關閉與開啟的建置）與 `actionlint` 全部通過；結果寫回驗收紀錄。
- [x] 4.3 [after: 4.2] 主對話把修正 commit 到 `features/add-go-agent-photo-parser` 並 push 到 PR #39。完成後：推送前確認差異不含帳號 ID、ARN、測試 API 網址或 token；PR #39 的 Web CI、Backend CI、Backend Go CI 與 LKAIKit Review 檢查都通過；LKAIKit 對 `apps/web/src/lib/api/client.ts` 這則意見的追蹤結果寫回驗收紀錄。

## 5. 第四輪審查修正

PR #39 第四輪 LKAIKit 審查（commit `be842de`）質疑 4.1 保留「503 對所有請求重送」的前提；查證後使用者決定 503 也比照 502、504，只重送帶鍵或唯讀的請求（proposal 第 12 項、design「502、503、504 只重送帶鍵或唯讀的請求」）。4.1 的勾選與檔案追蹤保留原狀，由 5.1 補正。版號不提升。

- [x] 5.1 補正 4.1，涵蓋 API client with timeout, retry, and dual-layer JSON parsing 與 Fetch photos with three-phase progress。主對話可修改 `apps/web/src/lib/api/client.ts` 與 `apps/web/src/__tests__/lib/api/client.test.ts`。完成後：`apiPost` 收到 502、503、504 時一律只在請求帶 `Idempotency-Key` 或標為唯讀時重送，其他請求只送出一次並拋出帶狀態碼的 `ApiError`。目前以沒有鍵的 `apiPost` 驗證 503 重送的兩個測試（「503 連續失敗兩次後重試」與「帶 error 訊息的 503 仍重試」）改為唯讀請求並保留情境註記；「沒有鍵也不是唯讀只送出一次」的測試加入 503 案例；store 失敗案例表中「HTTP 503 重試後仍失敗」的案例改名為不暗示重試、等待時間改為不需退避，仍斷言顯示 `errorServerUnavailable`。新測試先在 4.1 版本的 `client.ts` 上確認 503 案例失敗。測試涵蓋規格情境「Retry on 503 with exponential backoff」「Send an unkeyed submission once on 504」。主對話執行 `pnpm test`、`pnpm format:check` 與 `tsc -b`。
- [x] 5.2 [after: 5.1] 主對話跑完整檢查。完成後：`spectra coverage` 沒有缺少測試的情境；Go（`go test -race`）、Python（單元測試、`ruff`）、Web（`pnpm test`、`pnpm format:check`、旗標關閉與開啟的建置）與 `actionlint` 全部通過；結果寫回驗收紀錄。
- [x] 5.3 [after: 5.2] 主對話把修正 commit 到 `features/add-go-agent-photo-parser` 並 push 到 PR #39。完成後：推送前確認差異不含帳號 ID、ARN、測試 API 網址或 token；PR #39 的 Web CI、Backend CI、Backend Go CI 與 LKAIKit Review 檢查都通過；LKAIKit 對 503 前提這則意見的追蹤結果寫回驗收紀錄。

- [x] 5.4 [after: 5.3] 主對話處理 `/spectra-verify` 的警告與規格一致性建議，涵蓋 API client unit tests with MSW。完成後：proposal 對 CI 權限的描述與 design、實作一致（可寫入的 job 以 `--ignore-scripts` 安裝）；新增 web-unit-tests 的 MODIFIED delta，情境「API client retry test」限定為唯讀或帶 `Idempotency-Key` 的請求，避免封存後與 web-app-foundation 矛盾；`apps/web/src/__tests__/lib/api/client.test.ts` 在既有的雙層 JSON 與唯讀 503 重試測試上補 web-unit-tests 的情境註記（只加註解）；`spectra coverage` 沒有缺少測試的情境，`spectra analyze` 與 `spectra validate` 通過，`pnpm test` 與 `pnpm format:check` 通過。`ApiError.isRetryable` 未使用與 `format-autofix` checkout 保存憑證兩則建議不處理。

## 主對話驗證紀錄

### 2.1 完整檢查（2026-12-01）

- 情境移動：delta 規格中「Fail fast when the secret cannot be accessed」位於 AI extraction records diagnostics and model usage 底下，`spectra coverage` 對應到既有測試 `apps/backend-go/worker_claim_test.go` 的 `TestWorkerFailsJobWhenSecretAccessDeniedWithoutRereading`。
- 情境對應測試：`spectra coverage` 共 47 個情境全部有標註測試，沒有缺少測試或排除的情境；8 個新增或移動的情境逐一確認測試斷言了規格的結果。
- Go：`gofmt` 沒有需要排版的檔案、`go vet ./...` 通過、`go test -race -count=1 ./...` 通過；新增與修改的識別字都有各自的註解。
- Python：37 項單元測試通過，`ruff check` 與 `ruff format --check` 通過。
- Web：27 個測試檔、239 項測試通過；`pnpm format:check` 通過；`tsc -b` 通過；旗標關閉與開啟的建置都成功。
- `actionlint`：`web-ci.yml` 沒有任何訊息；`backend-cd.yml` 有 2 則 shellcheck 風格與提示訊息（SC2001、SC2016），該檔案這次沒有修改，訊息在修改前就已存在。
- 連帶更新：worker 改用固定說明後，`apps/backend-go/observability_test.go` 的讀不到文章測試改為新的固定說明；`apps/backend-go/README.md` 的失敗說明表、重送已逾期任務的回應（500 與逾時說明）與逾期收斂時機同步更新。

### 2.2 commit 與 PR #39 CI（2026-12-01）

- commit `dd417d6`（`fix(ai-parser): 修正 PR #39 AI 審查指出的問題`）推送到 `features/add-go-agent-photo-parser`；推送前確認差異不含帳號 ID、ARN、測試 API 網址或 token。
- PR #39 檢查：Web CI 的 Build, Test & Format、Backend CI 的 Lint & Format Check 與 Python Unit Tests、Backend Go CI 的 Format, Vet & Test、LKAIKit Review 全部通過；格式正確，Auto-fix Formatting (PR only) 為 skipping。
- Build, Test & Format 的 job 紀錄顯示 GITHUB_TOKEN 權限為 Contents: read、Metadata: read、Packages: read，安裝套件的 job 沒有寫入權限。
- LKAIKit 這一輪確認上一輪 4 則已修正並收掉；主規格情境位置那 1 則要等本變更封存、delta 套用到主規格後才會更新。另提出 4 則新的 🟡 與數則 🟢，交由使用者決定是否處理。

### 3.3 第二輪補正的完整檢查（2026-12-01）

- 情境對應測試：`spectra coverage` 共 49 個情境全部有標註測試、沒有缺少；「Discard the partial result of a failed parse」對應 `apps/backend-go/worker_claim_test.go` 的 `TestWorkerDiscardsPartialResultOfFailedParse`（4 個子案例，含解析期限已到），「Skip negative indices」對應 `apps/backend/tests/test_ai_packaging.py` 的 `test_package_worker_skips_negative_indices_instead_of_counting_from_the_end`，兩者都斷言了規格的結果。
- 連帶更新：`apps/backend/tests/test_ai_image_download.py` 原本以 `indices=[-1]` 驗證「Name an undecodable photo by its album position」，與新的索引範圍衝突，改為以 `indices=[2]` 驗證只選第 3 張時檔名為 `photo_3.jpg`；主規格該情境本身用 `[0, 2]`，不需修改。
- Go：`gofmt` 沒有需要排版的檔案、`go vet ./...` 通過、`go test -race -count=1 ./...` 通過；新增識別字都有各自的註解。
- Python：38 項單元測試通過，`ruff check` 與 `ruff format --check` 通過。
- Web：27 個測試檔、239 項測試通過，`pnpm format:check` 通過（本輪沒有修改 Web 檔案）。
- `actionlint`：`web-ci.yml` 沒有訊息；`backend-cd.yml` 既有的 SC2001、SC2016 各 1 則，本輪未修改該檔。

### 3.4 commit 與 PR #39 CI（2026-12-01）

- commit `0ba0521`（`fix(ai-parser): 補正第二輪 AI 審查指出的兩處問題`）推送到 `features/add-go-agent-photo-parser`；推送前確認差異不含帳號 ID、ARN、測試 API 網址或 token。
- PR #39 檢查：Build, Test & Format、Lint & Format Check、Python Unit Tests、Format, Vet & Test、LKAIKit Review 全部通過；Auto-fix Formatting (PR only) 為 skipping。
- LKAIKit 第三輪追蹤：`apps/backend-go/worker.go` 與 backend-image-packaging 規格這兩則確認已修正並收掉；未收掉的 3 則為主規格情境位置（待本變更封存後更新）、`boto3` 版本下限與測試 API 節流（使用者決定不在本變更處理）。另提出 1 則新的 🟡（`apps/web/src/lib/api/client.ts` 對 502、503、504 重送沒有鍵也不是唯讀的請求），交由使用者決定。

### 4.1～4.2 第三輪修正與完整檢查（2026-12-01）

- 新測試先在修改前的 `client.ts` 上執行：「Python 提交遇到 504」「打包請求遇到 504」「Python 提交遇到 502」3 個案例如預期失敗（舊程式會重送），其餘 53 項通過；換成修改後的 `client.ts` 全部通過。
- 既有測試「502 連續失敗三次」改以唯讀請求驗證；既有「503 連續失敗兩次後重試」以沒有鍵的請求驗證，確認 503 仍對所有請求重送；帶鍵的 AI 提交遇到 504 仍重送的既有測試維持通過。
- 情境對應測試：`spectra coverage` 共 50 個情境全部有標註測試、沒有缺少；「Send an unkeyed submission once on 504」對應 `apps/web/src/__tests__/lib/api/client.test.ts` 的 3 個案例，斷言只送出一次並拋出帶狀態碼、失敗類型 `serverUnavailable` 與後端說明的 `ApiError`。
- Web：27 個測試檔、242 項測試通過；`pnpm format:check`、`tsc -b` 通過；旗標關閉與開啟的建置都成功。
- Go：`gofmt`、`go vet ./...`、`go test -race -count=1 ./...` 通過。Python：38 項單元測試、`ruff check`、`ruff format --check` 通過。`actionlint`：`web-ci.yml` 沒有訊息。

### 4.3 commit 與 PR #39 CI（2026-12-01）

- commit `be842de`（`fix(web): 502、504 只重送帶鍵或唯讀的請求`）推送到 `features/add-go-agent-photo-parser`；推送前確認差異不含帳號 ID、ARN、測試 API 網址或 token。
- PR #39 檢查：Build, Test & Format、Lint & Format Check、Python Unit Tests、Format, Vet & Test、LKAIKit Review 全部通過；Auto-fix Formatting (PR only) 為 skipping。
- LKAIKit 第四輪追蹤：`apps/web/src/lib/api/client.ts` 這則確認已修正並收掉；未收掉的仍是主規格情境位置（待封存）、`boto3` 版本下限與測試 API 節流（使用者決定不在本變更處理）。另提出 1 則新的 🟡：design 中「503 代表請求沒被處理」的前提未經證實，API Gateway HTTP API 在整合逾時時可能回 503；主對話查證 AWS 文件沒有明說 HTTP API 逾時的狀態碼，Serverless Framework 文件則提醒 HTTP API 可能以 503 回報已成功執行的 Lambda，交由使用者決定。

### 5.1～5.2 第四輪修正與完整檢查（2026-12-01）

- 測試先在 4.1 版本的 `client.ts` 上執行：「Python 提交遇到 503」「打包請求遇到 503」送出 3 次而失敗，store 的「HTTP 503 且沒有 error 字串」案例因等待退避逾時失敗，其餘 55 項通過；修改後全部通過。
- 兩個 503 重送測試改以唯讀請求驗證並保留「Retry on 503 with exponential backoff」註記；「沒有鍵也不是唯讀只送出一次」的測試涵蓋 Python 提交與打包請求遇到 502、503、504。
- 情境對應測試：`spectra coverage` 共 50 個情境全部有標註測試、沒有缺少。
- Web：27 個測試檔、244 項測試通過；`pnpm format:check`、`tsc -b` 通過；旗標關閉與開啟的建置都成功。
- Go：`gofmt`、`go vet ./...`、`go test -race -count=1 ./...` 通過。Python：38 項單元測試、`ruff check`、`ruff format --check` 通過。`actionlint`：`web-ci.yml` 沒有訊息。

### 5.3 commit 與 PR #39 CI（2026-12-01）

- commit `abbc1af`（`fix(web): 503 也只重送帶鍵或唯讀的請求`）推送到 `features/add-go-agent-photo-parser`；推送前確認差異不含帳號 ID、ARN、測試 API 網址或 token。
- PR #39 檢查：Build, Test & Format、Lint & Format Check、Python Unit Tests、Format, Vet & Test、LKAIKit Review 全部通過；Auto-fix Formatting (PR only) 為 skipping。
- LKAIKit 第五輪追蹤：design 中 503 前提這則確認已修正並收掉；本輪沒有新的 🟡 或 🔴。未收掉的仍是主規格情境位置（待封存）、`boto3` 版本下限與測試 API 節流（使用者決定不在本變更處理）。另列出 3 則與本變更文件有關的 🟢：web-blog-input 與 web-download-flow 規格本文仍寫 502、503、504「after retries」，以及 proposal 的影響清單漏列 `apps/backend/tests/test_ai_image_download.py`，封存前一併更正。

### 5.4 封存前處理 verify 結果（2026-12-01）

- `/spectra-verify`：Critical 0 項；1 項警告（proposal 對 CI 權限的描述與 design、實作不一致）已改正 proposal 的解法第 1 項與成功條件；建議「web-unit-tests 主規格的 503 重試情境未限定請求類型」以新增的 web-unit-tests MODIFIED delta 處理；`ApiError.isRetryable` 未使用與 `format-autofix` checkout 保存憑證兩則建議不處理。
- 依 LKAIKit 第五輪 🟢，web-blog-input 與 web-download-flow 規格本文的「after retries」改為「after any retries allowed for the request」，proposal 影響清單補列 `apps/backend/tests/test_ai_image_download.py`；對應譯本同步更新。
- `apps/web/src/__tests__/lib/api/client.test.ts` 只新增 2 行 web-unit-tests 情境註記；`spectra coverage` 共 52 個情境全部有標註測試、沒有缺少；`spectra analyze` 沒有發現、`spectra validate` 通過；Web 27 個測試檔、244 項測試與 `pnpm format:check` 通過。
