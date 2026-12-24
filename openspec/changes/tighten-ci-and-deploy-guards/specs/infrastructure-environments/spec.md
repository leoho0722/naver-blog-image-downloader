## MODIFIED Requirements

### Requirement: Test environment deploys on demand

測試部署 workflow SHALL 只在從 `main` 手動觸發時執行，輸入是要部署的分支或 commit，workflow SHALL 把它解析成 commit SHA。

- **可以部署的 commit**：解析出來的 commit SHALL 能從這個 repository 的某個分支或 tag 到達；只存在於 fork 或 PR 的 commit SHALL 在建置任何映像之前被拒絕。
- **建置與推送**：workflow SHALL 使用 `main` 的模板與參數檔，在沒有部署憑證的 job 裡從那個 commit 建置 Go 與 Python 映像，並以這次 run 獨有的標籤推送到測試 ECR repository。
- **測試 stack 要先存在**：取得 AWS 憑證之後，workflow SHALL 在推送映像與更新任何 stack 之前，逐一確認四個測試 stack 都已經存在。任何一個不存在、只有還沒執行的變更集（狀態是 `REVIEW_IN_PROGRESS`），或讀不到狀態時，SHALL 失敗並指出是哪個 stack，SHALL NOT 推送映像或更新任何 stack。第一次建立這四個測試 stack SHALL 依序在本機進行，因為其中三個建立時要給受保護的參數。
- **更新順序**：SHALL 依序更新測試的 photo storage、photo resources、AI 解析器與 API Gateway stack。
- **測試 API ID**：SHALL NOT 經由 workflow 的環境變數、步驟輸出或 stack 匯出傳遞。run 的摘要 SHALL 說明部署的 commit SHA、映像 digest 與 stack 狀態，SHALL NOT 包含測試 API ID 或 base URL。
- 測試 stage SHALL 設定節流。合併到 `main` SHALL NOT 部署測試環境。

#### Scenario: Deploy a feature branch to the test environment

- **WHEN** 操作者從 `main` 觸發測試部署 workflow，輸入一個功能分支
- **THEN** 測試 stack 使用 `main` 的模板，執行從那個分支的 commit 建置的映像；run 的摘要寫出部署的 commit SHA，不含測試 API ID 或 base URL

##### Example: Order of the test stack updates

- **GIVEN** 四個測試 stack 都存在
- **WHEN** 測試部署 workflow 更新它們
- **THEN** 依序更新 `test-photo-storage`、`test-photo-resources`、`test-ai-parser`、`test-api-gateway`，run 的摘要寫出四個 stack 的狀態

#### Scenario: Reject a commit that exists only on a fork

- **WHEN** 操作者從 `main` 觸發測試部署 workflow，輸入的 commit SHA 不在這個 repository 的任何分支或 tag 上
- **THEN** workflow 在建置映像之前失敗，不更新任何測試 stack

#### Scenario: Block a test deployment started from a feature branch

- **WHEN** 操作者從功能分支觸發測試部署 workflow
- **THEN** GitHub 在部署 job 能要求 OIDC token 之前擋下它

#### Scenario: Leave the test environment unchanged on merge

- **WHEN** 一個 commit 合併到 `main`
- **THEN** 沒有任何 workflow 更新測試 stack

#### Scenario: 測試 stack 不存在時停止

- **GIVEN** 表列的測試 stack 是表列的狀態，其他三個測試 stack 都存在
- **WHEN** 測試部署 workflow 執行部署
- **THEN** 結果如表列；失敗時錯誤訊息指出那個 stack，沒有推送映像，也沒有更新任何測試 stack

##### Example: 測試 stack 的狀態

| stack | 狀態 | 結果 |
| --- | --- | --- |
| `test-photo-storage` | `UPDATE_COMPLETE` | 照常部署 |
| `test-photo-storage` | 不存在 | 失敗 |
| `test-photo-storage` | `REVIEW_IN_PROGRESS` | 失敗 |
| `test-photo-resources` | 不存在 | 失敗 |
| `test-ai-parser` | 不存在 | 失敗 |
| `test-api-gateway` | 不存在 | 失敗 |

## ADDED Requirements

### Requirement: 函式沒有並行名額時由 API Gateway 回 503

任務服務與打包服務的 API 路由，因為函式沒有並行名額而被 Lambda 拒絕時，函式不會執行，用戶端 SHALL 收到 API Gateway 回的 HTTP 503。這個回應的本文不是函式的 `{"error": <訊息>}`，所以用戶端 SHALL 以狀態碼 503 判斷，SHALL NOT 依賴本文的內容。這次請求 SHALL NOT 建立或改變任何任務與打包，所以提交以同一把 `Idempotency-Key` 重送是安全的。

#### Scenario: 函式被節流時收到 API Gateway 的 503

- **GIVEN** 表列路由的函式沒有並行名額
- **WHEN** 允許的網站來源對這條路由送出請求
- **THEN** 回應是 HTTP 503，帶 `access-control-allow-origin`，函式沒有執行，它的日誌群組沒有這次請求的紀錄

##### Example: 各路由的函式

| 路由 | 函式 |
| --- | --- |
| `POST /api/photos` | 任務服務 |
| `GET /api/jobs/{job_id}` | 任務服務 |
| `POST /api/packages` | 打包服務 |
| `GET /api/packages/{package_id}` | 打包服務 |
