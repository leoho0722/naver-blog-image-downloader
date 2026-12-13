這個 change 平常放在 worktree `.spectra/worktrees/split-go-submit-and-parser`（分支 `refactor/split-go-submit-and-parser`）。需要執行 `spectra` 指令時，先把 `openspec/changes/split-go-submit-and-parser` 暫時移到主目錄，跑完立刻移回 worktree 再 commit。Go 的檢查在 devcontainer 中，於 `apps/backend-go` 執行（`go` 在 `/usr/local/go/bin`）。

## 1. 搬移前的基準

- [x] 1.1 建立搬移前的基準，供之後的任務比對。
  - **比對腳本**：照 design 的 Implementation Contract「宣告原文一致」，以 Go 標準函式庫 `go/parser` 在 scratchpad 寫一次性的腳本，不放進 repo。
    - 輸入一組 `.go` 檔，逐一列出每個頂層宣告的原文與它自己的註解：函式、方法、型別，以及 `const`、`var` 區塊中的每一項。
    - 結果排序後輸出，不含 import 與分組註解。
  - **宣告基準**：以腳本記錄 main 上 `submit.go`、`parser.go`、`submit_test.go`、`parser_test.go` 的輸出，另外記錄 `worker.go` 的輸出。
  - **測試基準**：記錄 `go test -list '.*' .` 的輸出。
  - **驗證**：
    - `go test -race -count=1 ./...` 通過。
    - 兩份基準檔的路徑與行數記在這個任務底下。
    - 腳本對同一組檔案執行兩次，輸出相同。
  - 執行紀錄（2026-12-13）：
    - 比對腳本：`/private/tmp/claude-501/s/081485518423/scratchpad/declcmp/main.go`（編譯成同目錄的 `declcmp`），對 `submit.go parser.go worker.go submit_test.go parser_test.go` 執行兩次，輸出相同（438 筆宣告）。
    - 宣告基準（同目錄）：`before-all.txt`（7437 行，438 筆）、`before-submit-worker.txt`（1608 行，142 筆）、`before-parser.txt`（1392 行，110 筆）、`before-submit-test.txt`（2336 行，91 筆）、`before-parser-test.txt`（2101 行，95 筆）。
    - 測試基準：`before-list.txt`，`go test -list '.*' .` 排序後共 149 個測試。
    - devcontainer 的 `go test -race -count=1 ./...` 通過。

## 2. 拆分原始碼與測試

- [x] 2.1 [after: 1.1] 照 design 的「只搬移原文，以宣告為單位」與「submit.go 的三個去處」，把 `submit.go` 拆成 `http.go`（入口）、`submission.go`（任務）、`dispatch.go`（任務），並把 `ErrParserUnavailable` 搬到 `worker.go`，然後刪除 `submit.go`。每個宣告原文搬移，只調整 import。
  - **驗證**：
    - `go vet ./...` 與 `go test -race -count=1 ./...` 通過。
    - 比對腳本：新三個檔案、`worker.go` 中來自 `submit.go` 的宣告，和基準中 `submit.go` 的宣告完全相同。
    - `worker.go` 原有的宣告不變。
  - 執行紀錄（2026-12-13）：`declcmp http.go submission.go dispatch.go worker.go` 與基準 `before-submit-worker.txt` 以 `cmp` 比對相同（142 筆）；`git diff worker.go` 只新增 `ErrParserUnavailable` 的 var 區塊（含分組註解），原有宣告不變；devcontainer 的 `go vet ./...`、`go test -race -count=1 ./...` 通過，`gofmt -l .` 沒有輸出。
- [x] 2.2 [after: 2.1] 照 design 的「測試檔跟著拆，共用的放 helpers_test.go」，把 `submit_test.go` 拆成三個測試檔與共用輔助檔，然後刪除 `submit_test.go`：
  - **測試**：拆到 `http_test.go`、`submission_test.go`、`dispatch_test.go`。
  - **替身與輔助函式**：被兩個以上測試檔使用的，例如 `loadAIPhotoJobFixtures`、`memoryJobStore`、`fakeDispatcher`、`fixedClock`，放到 `helpers_test.go`。
  - **驗證**：
    - `go test -race -count=1 ./...` 通過。
    - `go test -list '.*' .` 的輸出和基準完全相同。
    - 比對腳本：來自 `submit_test.go` 的宣告和基準完全相同。
  - 執行紀錄（2026-12-13，與 2.4 一起驗證）：`submit_test.go` 拆成 `http_test.go`（12 個測試）、`submission_test.go`（18 個）、`dispatch_test.go`（7 個），兩個以上測試檔共用的替身與輔助函式放 `helpers_test.go`（含 `loadAIPhotoJobFixtures`、`memoryJobStore`、`fakeDispatcher`、`fixedClock`），`submit_test.go` 已刪除。驗證結果見 2.4。
- [x] 2.3 [after: 1.1] 照 design 的「parser.go 的四個去處」，把讀文章頁、請模型挑選、驗證照片分別拆到 `article.go`、`selection.go`、`verify.go`，`parser.go` 只留設定、整體流程與共用的連線工具。每個宣告原文搬移，只調整 import。
  - **驗證**：
    - `go vet ./...` 與 `go test -race -count=1 ./...` 通過。
    - 比對腳本：四個檔案的宣告合起來和基準中 `parser.go` 的宣告完全相同。
    - `newProductionPhotoParser` 仍在 `parser.go`，`infra_contract_test.go` 中「Go 程式 (parser.go) 都是以字面值讀取」的註解仍然正確。
  - 執行紀錄（2026-12-13）：`declcmp parser.go article.go selection.go verify.go` 與基準 `before-parser.txt` 以 `cmp` 比對相同（110 筆）；`newProductionPhotoParser` 仍在 `parser.go`，`ANTHROPIC_MODEL`、`IMAGE_HOSTS` 仍只在 `parser.go` 以字面值讀取，`infra_contract_test.go` 的註解仍正確；`go test -list '.*' .` 排序後與 `before-list.txt` 相同（149 個）；`go vet`、`go test -race`、`gofmt -l` 同 2.1。
- [x] 2.4 [after: 2.2, 2.3] 把 `parser_test.go` 中受測宣告搬到 `article.go`、`selection.go`、`verify.go` 的測試，拆到 `article_test.go`、`selection_test.go`、`verify_test.go`。
  - **共用的輔助函式**：被兩個以上測試檔使用的放 `helpers_test.go`。
  - **其餘**：留在 `parser_test.go`。
  - **驗證**：
    - `go test -race -count=1 ./...` 通過。
    - `go test -list '.*' .` 的輸出和基準完全相同。
    - 比對腳本：來自 `parser_test.go` 的宣告和基準完全相同。

  - 執行紀錄（2026-12-13）：`parser_test.go` 拆出 `article_test.go`（6 個測試）、`selection_test.go`（14 個）、`verify_test.go`（9 個），`parser_test.go` 留 5 個。`declcmp` 對八個測試檔與 HEAD 的 `submit_test.go`、`parser_test.go` 以 `cmp` 比對相同（186 筆）；全部 16 個相關檔案與基準 `before-all.txt` 比對相同（438 筆）；`go test -list '.*' .` 與 `before-list.txt` 相同（149 個）；devcontainer 的 `gofmt -l .` 沒有輸出，`go vet ./...` 與 `go test -race -count=1 ./...` 通過。

## 3. 文件、版號與完整檢查

- [x] 3.1 [after: 2.4] 更新文件與版號：
  - **README**：照 design 的「README 用和 Python 相同的層次名稱」，在 `apps/backend-go/README.md` 新增「程式的分層」一段。內容包括：
    - 每個非測試 `.go` 檔案所屬的層次（入口、任務、擷取、儲存、共用：紀錄）與一句說明。
    - 和 Python 層次的對應。
    - `worker.go` 仍含任務狀態轉換的說明。
  - **共用案例的說明**：`contracts/job/README.md` 原本寫 `submit_test.go` 的 `loadAIPhotoJobFixtures`，改成它的新位置 `helpers_test.go`。
  - **版號**：照 design 的「Go 版號 bump patch」，把 `apps/backend-go/VERSION` 從 1.0.5 改成 1.0.6。
  - **驗證**：
    - README 表格列出的檔案，和 `ls apps/backend-go/*.go | grep -v _test` 的結果完全一致。
    - `apps/backend-go/VERSION` 的內容是 `1.0.6`。
    - `git grep -n "submit_test\.go" contracts` 沒有結果。
  - 執行紀錄（2026-12-13）：README 在「提交流程」之前新增「程式的分層」，表格的 13 個檔案和 `ls apps/backend-go/*.go | grep -v _test` 以 `diff` 比對一致；`VERSION` 是 `1.0.6`；`git grep -n "submit_test\.go" contracts` 沒有結果（結束碼 1）。
- [x] 3.2 [after: 3.1] 完整檢查，結果記在這個任務底下：
  - **devcontainer 的 `apps/backend-go`**：
    - `gofmt -l .` 沒有輸出。
    - `go vet ./...` 與 `go test -race -count=1 ./...` 通過。
    - `go test -list '.*' .` 和基準完全相同。
  - **比對腳本**：搬移後所有相關檔案的宣告和基準完全相同。唯一的差異是 `ErrParserUnavailable` 從 `submit.go` 移到 `worker.go`。
  - **`infra/contract`**：執行 `go test -race -count=1 ./...`，涵蓋 `backend_go_cd_test.go` 等以路徑引用 Go 檔案的合約測試。
  - **剩餘的檔名引用**：`git grep -n "submit\.go\|submit_test\.go"` 只出現在 `openspec/changes/archive/`、`openspec/specs/`、`.archify/` 與這個 change 自己的檔案。
  - 執行紀錄（2026-12-13，devcontainer）：`apps/backend-go` 的 `gofmt -l .` 沒有輸出，`go vet ./...` 與 `go test -race -count=1 ./...` 通過，`go test -list '.*' .` 與基準相同（149 個）；`declcmp` 對 16 個相關檔案與 `before-all.txt` 比對相同（438 筆，`ErrParserUnavailable` 的位置不影響集合）；`infra/contract` 的 `go test -race -count=1 ./...` 6 個套件全部 ok；`git grep -n "submit\.go\|submit_test\.go"` 排除 `openspec/changes/archive/`、`openspec/specs/`、`.archify/` 與這個 change 之後沒有結果，另以 `grep -rn` 查 `apps/`、`infra/`、`contracts/`、`.github/`（含尚未追蹤的新檔）也沒有結果。
- [x] 3.3 [after: 3.2] 處理 #62 範圍中的「圖」：開一個後續 issue「以 archify 重畫 Python 與 Go 後端的架構圖」，並在 #62 留言說明這次不重畫圖的原因與 issue 編號。
  - **issue 內容**：兩張後端架構圖都早於各自的拆分，Python 在 `02-split-python-backend-by-responsibility` 之後、Go 在這個 change 之後；重畫時改用入口、任務、擷取、儲存的層次名稱。
  - **驗證**：issue 編號與 #62 留言的連結記在這個任務底下。

  - 執行紀錄（2026-12-13）：開了後續 issue #128「docs(archify): 以 archify 重畫 Python 與 Go 後端的架構圖」（https://github.com/leoho0722/naver-blog-image-downloader/issues/128），並在 #62 留言說明原因（https://github.com/leoho0722/naver-blog-image-downloader/issues/62#issuecomment-7670084743）。

## 4. 部署後驗收

- [x] 4.1 [after: 3.3] 合併後確認部署結果：
  - **發版**：Backend Go CD 這次的 run 結論是 `success`，`backend-go-v1.0.6` release 存在，tag 指向合併 commit。
  - **煙霧測試**：照 design 的 Migration Plan，對正式 API 的 `POST /api/photos/agent` 送一次缺少 `Idempotency-Key` 的請求。
    - API 位址取自 `apps/backend/.env` 的 `API_GATEWAY_ID` 與 `AWS_REGION`，不印出。
  - **驗證**：回應是 HTTP 400，JSON 的 `error` 欄位是「這次送出的內容無法處理，請重新整理頁面後再試一次。」（Go 的錯誤回應用 `error` 欄位，見 `http.go` 的 `apiResponse`；依 PR #129 的 LKAIKit 審查更正），結果記在這個任務底下。
  - 執行紀錄（2026-12-13）：PR #129 以 squash 合併為 `1f7af85`（10:09:25Z）。Backend Go CD run 49096755433 結論 `success`（Build 10:12:03Z、Deploy 10:13:10Z、Release 10:15:02Z），`backend-go-v1.0.6` release 於 10:14:56Z 建立，tag 指向 `1f7af85`；同一個 commit 的 Backend CD run 49096696626 照預期略過（`success`）。10:15:37Z 對正式 API 的 `POST /api/photos/agent` 送出不帶 `Idempotency-Key` 的請求，回應 HTTP 400，`error` 是「這次送出的內容無法處理，請重新整理頁面後再試一次。」，沒有 `job_id`，和拆檔前的行為相同。
