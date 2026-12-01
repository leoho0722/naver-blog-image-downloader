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
- [ ] 2.2 [after: 2.1] 主對話把修正 commit 到 `features/add-go-agent-photo-parser` 並 push 到 PR #39。完成後：PR #39 的 Web CI、Backend CI、Backend Go CI 與 LKAIKit Review 都通過，且 Web CI 在格式正確時沒有執行 `format-autofix` job；結果寫回驗收紀錄。

## 主對話驗證紀錄

### 2.1 完整檢查（2026-12-01）

- 情境移動：delta 規格中「Fail fast when the secret cannot be accessed」位於 AI extraction records diagnostics and model usage 底下，`spectra coverage` 對應到既有測試 `apps/backend-go/worker_claim_test.go` 的 `TestWorkerFailsJobWhenSecretAccessDeniedWithoutRereading`。
- 情境對應測試：`spectra coverage` 共 47 個情境全部有標註測試，沒有缺少測試或排除的情境；8 個新增或移動的情境逐一確認測試斷言了規格的結果。
- Go：`gofmt` 沒有需要排版的檔案、`go vet ./...` 通過、`go test -race -count=1 ./...` 通過；新增與修改的識別字都有各自的註解。
- Python：37 項單元測試通過，`ruff check` 與 `ruff format --check` 通過。
- Web：27 個測試檔、239 項測試通過；`pnpm format:check` 通過；`tsc -b` 通過；旗標關閉與開啟的建置都成功。
- `actionlint`：`web-ci.yml` 沒有任何訊息；`backend-cd.yml` 有 2 則 shellcheck 風格與提示訊息（SC2001、SC2016），該檔案這次沒有修改，訊息在修改前就已存在。
- 連帶更新：worker 改用固定說明後，`apps/backend-go/observability_test.go` 的讀不到文章測試改為新的固定說明；`apps/backend-go/README.md` 的失敗說明表、重送已逾期任務的回應（500 與逾時說明）與逾期收斂時機同步更新。
