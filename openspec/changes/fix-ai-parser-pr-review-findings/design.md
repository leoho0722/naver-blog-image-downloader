## Context

PR #39 的 LKAIKit 審查（5 項建議修正、24 項可選優化）經主對話逐項核對，使用者決定修正 5 項建議修正與 4 項可選優化（見 proposal 的 Problem 1～9）。修正跨越 CI、Go、Python、Web 與規格，彼此獨立。核對時更正了審查的兩處說法：打包輪詢原本在計時器等待後就有檢查，漏洞只在網路請求的等待之後；情境放錯位置的問題，主規格與封存的 delta 錯在同一處，兩者並無不一致。

修正推送後（commit `dd417d6`），第二輪 LKAIKit 審查另提出 4 則建議修正。主對話核對：worker 失敗時沿用解析器結果一則，目前解析器出錯時一律回傳空結果，實際不會發生，但任務內容取決於解析器的寫法；負索引一則，worker 已把負索引換算成正的相簿位置，不會產生 `photo_-2.jpg`，但重複照片與快取 key 不一致屬實。使用者決定修正這兩則（proposal 第 10、11 項），`boto3` 版本下限與測試 API 節流不在本變更處理。

第二輪補正推送後（commit `0ba0521`），第三輪 LKAIKit 審查指出 client 對 502、504 重送沒有鍵也不是唯讀的請求。主對話核對屬實：Python 提交沒有去重，打包快取只認得已完成的打包；此行為在 main 上就已存在。使用者決定一併修正後再封存（proposal 第 12 項）。第四輪審查（commit `be842de`）質疑保留 503 重送的前提，查證後使用者決定 503 也比照處理（見下方決策）。

## Goals / Non-Goals

**Goals:**

- 安裝套件的步驟拿不到可寫入 repo 的 token。
- 使用者看到的錯誤說明不含底層錯誤文字，逾期任務重送時給出可照做的說明。
- 重設後不再被舊的打包結果覆寫畫面或導向舊 ZIP。
- 錯誤分類準確：只有 `fetch()` 本身失敗才是網路錯誤；後端以頂層 `error` 回報的失敗原因能顯示。
- 結果不確定時（網路錯誤、逾時、502、503、504）只自動重送能去重或唯讀的請求。
- 打包對不合法或超出範圍的索引有明確行為，索引只代表已發布清單中的位置。
- 解析失敗的任務結果只有固定說明，不取決於解析器回傳了什麼。

**Non-Goals:**

- 版號提升、其餘可選優化、修改封存的變更內容。
- `boto3` 版本下限、測試 HTTP API 節流與 Go Lambda 並行上限（後者留給 `manage-all-environments-with-cloudformation`）。
- 打包 `indices` 的重複索引與快取 key 正規化。

## Decisions

### Web CI 拆成唯讀建置與寫入自動修正兩個 job

`web-ci.yml` 的 workflow 層級權限改為 `contents: read` 與 `packages: read`。`build-and-test` job 的 checkout 設 `persist-credentials: false`，執行安裝、型別檢查、測試、建置與格式檢查，並把格式檢查是否失敗輸出給下一個 job；main 上格式不符時照舊讓 job 失敗。新的 `format-autofix` job 只在 `pull_request` 事件且格式檢查失敗時執行，job 層級權限 `contents: write` 與 `packages: read`；安裝套件時加上 `--ignore-scripts`，不執行任何相依套件的安裝腳本，再執行 `pnpm format`、commit 並 push。替代方案：只降權限不拆 job，會讓自動修正無法推送，不採用。

### npmrc 記錄驗證來源

`apps/web/.npmrc` 加註解：CI 由 `actions/setup-node` 的 `registry-url` 搭配 `NODE_AUTH_TOKEN` 提供驗證，本機依根目錄 README「安裝 GitHub Packages 的 LeoKit」設定；不在檔案中寫入 token。

### worker 依錯誤類型寫入固定說明

`persistResult` 不再以錯誤字串組合說明。新增依錯誤類型（`errors.Is`）對應固定正體中文說明的函式：讀不到文章、找不到正文照片、照片全部無法驗證、模型或服務暫時無法完成、其他未分類錯誤各一句；解析期限已到維持現行的逾時收斂。底層錯誤只以分類（錯誤代號，不含錯誤文字）寫進結構化紀錄。

解析失敗時，任務結果改為只含該分類固定說明的新結果，捨棄解析器回傳的錯誤與照片網址（第二輪審查，proposal 第 10 項）；任務 1.2 原本以附加方式寫入說明，由任務 3.1 補正。替代方案：在解析器端保證出錯時回傳空結果，但約束放在 worker 之外，日後新增的解析器仍可能違反，不採用。

### 逾期未受理任務重送時收斂為逾時失敗

`replayResponse` 遇到「處理中、已逾期、沒有派送確認也沒有 worker 認領」的任務時，以 ETag 條件寫入與 worker 相同的逾期失敗內容（`expiredJob`），成功後回 500 與 `expiredJobMessage`；條件寫入競爭時重讀，依最新狀態重新走一次 `replayResponse`（最多與既有條件寫入相同的次數），讀取失敗或用完次數時才回 503。

### 打包輪詢以世代編號判斷是否仍有效

download store 新增「打包世代編號」：`startPackaging` 開始時遞增並記住自己的編號，`reset` 也遞增。打包請求、每次計時器等待與每次狀態查詢的等待結束後，只要目前編號不同於自己的編號就立即返回，不寫入任何狀態、不改變 `window.location.href`。

### 打包索引的驗證與範圍

`_handle_package` 在 `indices` 存在但不是整數陣列（含布林值）時回 400 與正體中文錯誤，不建立打包。`handle_package_worker` 只保留 `0 <= i < N` 的索引（N 為 `image_urls` 數量），負索引與大於等於 N 的索引一律略過，其餘照片照常打包；全部被略過時視同沒有可打包的照片，沿用既有的失敗處理。

任務 1.4 原本保留 `-N <= i < N` 並把負索引換算成相簿位置；第二輪審查指出負索引讓同一張照片可用兩種寫法選取（`[0, -3]` 重複打包、快取 key 不同），與「索引指向已發布清單的位置」的契約不一致，因此由任務 3.2 改為以 `0` 為下界（proposal 第 11 項）。Web 只送出 `0` 起算的索引，不受影響。替代方案：把負索引正規化成正索引並去除重複，會讓 API 正式承認負索引語意，且需要同時調整快取 key，不採用。

### 只有 fetch 本身失敗才是網路錯誤

`apiPost` 以 try 區塊只包住 `fetch()` 呼叫來辨識網路錯誤與逾時；取得回應後的處理（讀取 body、解析 JSON、Lambda proxy 解包）拋出的例外原樣往外拋，不包成 `network` 類型、不觸發連線重試。

### 502、503、504 只重送帶鍵或唯讀的請求

`apiPost` 收到 502、503 或 504 時，只在 `retryWhenOutcomeUncertain`（請求帶 `Idempotency-Key` 或標為唯讀）為真時依既有的次數與退避重送；否則立即拋出 `ApiError`（失敗類型 `serverUnavailable`、帶 HTTP 狀態碼與後端說明），不重送。理由：502 可能是 Lambda 執行完才回傳格式錯誤的回應，504 是 API Gateway 等候整合逾時，兩者都可能已經建立任務或打包，與網路錯誤、逾時同屬結果不確定。

任務 4.1 原本保留 503 對所有請求重送，前提是「503 代表請求沒有被處理」。第四輪審查質疑此前提，主對話查證：AWS 官方的 HTTP API 疑難排解、Lambda 整合與配額文件都沒有寫整合逾時回哪個狀態碼；Serverless Framework 的 HTTP API 文件提醒，Lambda 逾時沒有設在 29 秒內時，可能看到已成功執行的 Lambda 以 503 回報。本專案的測試與正式 API 都是 HTTP API，前提無法證實，因此由任務 5.1 改為 503 也只重送帶鍵或唯讀的請求。帶鍵的 AI 提交（Go 回 503 代表派送結果不明）與唯讀的狀態查詢（Python 逾期收斂持續競爭時回 503）仍會重送，不受影響。

替代方案：讓打包與 Python 提交也帶 `Idempotency-Key` 並由後端去重，需要修改 Python 後端與 API 契約，範圍過大，不採用；實測 HTTP API 逾時的狀態碼需要在 AWS 建立臨時資源，使用者選擇直接採取保守做法。

### 失敗任務改用頂層錯誤字串

`fetchPhotos` 的失敗分支：`result.errors` 有內容時沿用；為空且回應有非空字串 `error` 時，以它作為 `serverError` 的訊息；兩者都沒有時維持 `unknown`。

### 情境移回正確的需求

以 MODIFIED delta 把「Fail fast when the secret cannot be accessed」從「Python can look up a stable AI extraction result」移到「AI extraction records diagnostics and model usage」。測試的情境註記只含能力與情境名稱，不受影響。

## Implementation Contract

**行為**：見 Decisions 各節。

**介面**：
- `web-ci.yml`：`build-and-test` 新增輸出（例如 `format_failed`）；新增 `format-autofix` job。
- Go：`persistResult` 寫入的說明改由新的對應函式產生；`replayResponse` 新增逾期未受理分支。
- Go：`persistResult` 在解析失敗時以只含固定說明的新結果取代解析器回傳的結果。
- Python：`_handle_package` 對非整數陣列的 `indices` 回 400；`handle_package_worker` 的索引下界為 `0`。
- Web：download store 新增世代編號（內部狀態，不改公開 API）；`apiPost` 的網路錯誤判斷範圍縮小，502、503、504 的重送條件改為與網路錯誤相同；`fetchPhotos` 失敗分支讀取頂層 `error`。

**失敗模式**：
- `format-autofix` 在 fork PR 沒有推送權限時失敗，與現況相同。
- 逾期收斂的條件寫入持續競爭或讀取失敗時回 503，讓用戶端重試。

**驗收**：
- `actionlint` 通過，`web-ci.yml` 沒有 workflow 層級的 `contents: write`，PR #39 的 Web CI 通過。
- Go：新測試以含內部字樣的解析錯誤驗證任務說明為固定句子；新測試驗證逾期未受理任務重送得到 500 與逾時說明、任務為 `failed`；`go test -race ./...` 通過。
- Go：新測試以出錯同時帶出錯誤與照片網址的替身解析器，驗證任務只保存固定說明、沒有照片。
- Python：新測試驗證非整數 `indices` 回 400、超出範圍索引（含 `-1`）被略過；單元測試與 `ruff` 通過。
- Web：新測試驗證重設後回來的打包請求與狀態查詢不寫入、不導向；回應處理中的 `TypeError` 不被歸為網路錯誤也不重送；沒有鍵也不是唯讀的請求遇到 502、503、504 只送出一次，帶鍵或唯讀的請求遇到 502、503 仍重送到用完次數；失敗任務只有頂層 `error` 時顯示該字串；`pnpm test`、`pnpm format:check`、`pnpm build` 通過。
- `spectra coverage` 沒有缺少測試的情境。

**範圍**：
- **範圍內**：proposal 列出的 12 項。
- **範圍外**：版號、其餘可選優化、封存內容、`boto3` 版本下限、測試 API 節流與並行上限、重複索引與快取 key 正規化、讓 Python 提交與打包請求帶 `Idempotency-Key` 並由後端去重。

## Risks / Trade-offs

- [`--ignore-scripts` 讓 `pnpm format` 所需的套件缺少安裝後步驟] → Prettier 與其外掛不依賴安裝腳本；PR #39 推送後由 Web CI 實際驗證。
- [負索引改為略過後，`[0, -1]` 與 `[0]` 打包內容相同但快取 key 不同] → 只會少命中一次快取、多打包一次，不影響正確性；Web 不送負索引。
- [沒有鍵的 Python 提交與打包請求遇到短暫的 502、503、504 不再自動重送，使用者會看到「服務暫時無法使用」並需自行再試] → 換來不重複建立任務與打包；帶鍵的 AI 提交與唯讀的狀態查詢仍自動重送。
- [逾期收斂由提交入口與 worker 兩處執行] → 兩處寫入相同的 `expiredJob` 內容並以條件寫入保護，競爭時以重讀後的狀態為準。
