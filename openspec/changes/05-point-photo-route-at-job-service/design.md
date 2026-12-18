## Context

路由切換 C（#69）的第五步。前幾步的狀態：

- 02：任務服務接受 `POST /api/photos` 的 API Gateway 事件，`routes/jobs.py` 的路由表有 `POST /api/photos` 這個鍵。
- 04：照片函式把 `POST /api/photos` 原樣轉給任務服務，帶 `action` 的請求由任務服務回 400。

**現況**（`infra/platform/api-gateway.yaml`，平台 1.3.0）：`POST /api/photos` 的三個資源仍指向照片函式。

- `PhotosIntegration`：匯入 `<環境>-PythonFunctionArn`。
- `PhotosInvokePermission`：`FunctionName` 是同一個匯入，`SourceArn` 是 `.../*/*/api/photos`。
- `PhotosRoute`：`DependsOn: PhotosInvokePermission`。

**路由表檢查**（`infrastructure-environments`「Service routes in the API template have handlers in the service route tables」）把 `PythonFunctionArn` 當成已知、但不比對路由表的匯出。另外，`infra/contract/platform/exports_test.go` 要求 `PythonFunctionArn` 一定被 API Gateway 匯入。

## Goals / Non-Goals

**Goals:**

- API Gateway 直接把 `POST /api/photos` 交給任務服務，切換過程中不出現沒有呼叫權限的空窗。
- 路由表檢查涵蓋 `POST /api/photos`，之後任何路由再匯入照片函式都會被擋下。
- 只在 Python 3.0.0 已正式上線之後才部署。

**Non-Goals:**

- **刪除照片函式的轉送與路由程式、移除 `PythonFunctionArn` 匯出、收回照片函式的權限與環境變數**：`06-retire-photo-function-routes`。
- **改任務服務的提交規則**：02 已定。

## Decisions

### 沿用同一組邏輯 ID，整合等新的呼叫權限建好才切換

三個資源保留原本的邏輯 ID，只換匯入：

- **`PhotosIntegration`**：`IntegrationUri` 改成 `Fn::ImportValue: !Sub "${Environment}-JobServiceFunctionArn"`，其他屬性不變（AWS_PROXY、POST、payload 2.0、逾時 30000 毫秒）。CloudFormation 以更新處理，不會取代。
- **`PhotosInvokePermission`**：`FunctionName` 改成同一個匯入，`SourceArn` 不變。`AWS::Lambda::Permission` 改 `FunctionName` 會取代。CloudFormation 先建立新的權限，舊的在 stack 更新完成後的清理階段才刪除，所以兩支函式在切換期間都有權限。
- **`PhotosIntegration` 加上 `DependsOn: PhotosInvokePermission`**：讓新的權限一定先於整合的更新建立。少了它，兩者沒有相依，CloudFormation 可能同時處理，整合先切過去時，請求會因任務服務還沒有權限而失敗幾秒。

**預期的正式環境變更清單**：

- `PhotosIntegration`：Modify。
- `PhotosInvokePermission`：Modify，`Replacement: True`。
- 其他資源不變。

**替代方案**：新增一組邏輯 ID 的整合與權限，再改路由的 `Target`。效果相同，但多了一組名稱，06 之後也沒有理由保留舊名稱。不採用。

### 兩邊的路由表測試一起改，照片函式的匯出不再算已知

這是 #158 的交接：兩邊的路由表測試要一起改。

**`infrastructure-environments`「Service routes in the API template have handlers in the service route tables」的改法**：

- 已知的匯出只剩 `JobServiceFunctionArn`、`PackagerFunctionArn`、`GoFunctionArn` 三個。
- `PythonFunctionArn` 與其他不認得的匯出一樣，被任何路由匯入就失敗。
- 範例表加上任務服務的 `POST /api/photos`（不讀路徑參數）。

**要同時改的測試**：

| 檔案 | 改動 |
| --- | --- |
| `infra/contract/platform/route_tables_test.go` | 已知匯出清單移除 `PythonFunctionArn` |
| `apps/backend/tests/test_route_table_template.py` | 合法的測試用模板片段（`VALID_TEMPLATE`）改成任務服務的匯出；`PHOTO_EXPORT` 保留 `PythonFunctionArn`，改當成「路由不能匯入的名稱」，用在拒絕的測試與失敗訊息；已知匯出清單同步 |
| `infra/contract/platform/api_gateway_test.go` | `apiPhotosRoute` 改成任務服務的匯出；新增 `PhotosIntegration` 的 `DependsOn` 必須含 `PhotosInvokePermission` |
| `infra/contract/platform/exports_test.go` | 刪除「photo-resources 的 `PythonFunctionArn` 必須被 API Gateway 匯入」；匯入名稱仍要有提供方的檢查不變 |

**改動內容的分類**：

- `apps/backend/tests` 只改測試，不屬於 Python 的部署內容，不必 bump 後端版號。
- 模板與 `infra/contract` 的改動屬於平台。

### 合併前確認 Python 3.0.0 已在正式環境

如果平台比 Python 3.0.0 先上線，任務服務會直接收到舊頁面帶 `action` 的請求，拿掉 action 就變成由這個平台 patch 帶上線，與 #69 的版號規劃不符。

**確認方式**：合併前以 `naver-readonly` 確認以下兩項。

- `backend-v3.0.0` 的 Backend CD run 已成功，tag 已存在。
- 正式環境照片函式的日誌群組在部署之後出現過 `submission_forward` 紀錄，代表 04 的程式已在正式環境執行。

### 版號、回復與文件

**版號**：平台 patch（1.3.0 → 1.3.1），#69 已規劃。

**回復**：revert 這個 PR，把 `PhotosIntegration` 的 `DependsOn: PhotosInvokePermission` 與它的合約測試加回來，再 bump patch，API Gateway 回到照片函式。

- 要加回 `DependsOn`：回復時 `PhotosInvokePermission` 的 `FunctionName` 改回照片函式，一樣會被取代；revert 會把這個依賴一起拿掉，整合就可能比照片函式的新權限先切回去，回復的那幾秒提交會失敗（PR #182 的審查指出）。
- 不只改兩個 `Fn::ImportValue`：兩邊的路由比對測試不認得 `PythonFunctionArn`，要整個 revert，讓測試一起回到 1.3.0 的版本。

- 06 部署之前，照片函式仍會轉送，回復安全。
- 06 部署之後，照片函式已不處理 `POST /api/photos`，回復會讓提交全部回 404。
- 所以 `infra/README.md` 的「回復的下限」加上一列：06 部署後，平台不能回到 `platform-v1.3.1` 之前。

**Python 映像的回復下限**：平台 1.3.1 上線後，`prod-photo-resources` 的映像不能回到 `backend-v2.5.0` 之前。

- `backend-v2.4.1` 的任務服務有 `POST /api/photos`，但它派送的事件只帶 `job_id`，同一個映像的擷取 worker 還是 03 之前的舊程式，會讀事件裡的 `blog_url`。
- `backend-v2.4.1` 之前任務服務沒有這條路由，提交全部回 404。
- 要回得更早，先把 `prod-api-gateway` 回到 1.3.0，提交才會回到照片函式。
- 這一列也寫進 `infra/README.md` 的「回復的下限」。

**文件**：

- `infra/README.md`：路由與函式的對應表、路由表檢查的已知匯出。
- `apps/backend/CLAUDE.md`：`POST /api/photos` 由任務服務處理。

### 演練與上線

**測試環境演練**：測試環境先維持 `main` 的映像（04 上線時已以 Deploy Test 部署），執行 `gh workflow disable deploy-test.yml`，再以 `naver-test-deployer` 用分支上的 `infra/platform/api-gateway.yaml` 與 `infra/params/test-api-gateway.json` 建立 `test-api-gateway` 的變更清單、說明後執行（`WebOrigin` 不傳，沿用 stack 的值）。Deploy Test 的模板一律取自 `main`，用它部署分支不會套用這次的 API Gateway 模板，演練期間也要停用，否則會把測試環境蓋回 `main` 的模板。之後用 Claude in Chrome 從本機 Web 開發伺服器操作：

- 一般任務與 AI 任務、相簿、全部下載（ZIP 只存到 scratchpad）。
- 一篇不存在的文章。
- 以 `fetch` 送一次帶 `action` 的請求。

**演練要確認的事**：

- 部署之後照片函式日誌群組不再出現 `submission_forward`。
- 任務服務日誌群組有 `submit_rejected` 或派送紀錄。
- 提交的耗時比 04 的演練少了轉送那一段。

**記錄**：比照 `02-switch-go-to-job-service` 任務 1.8 的 14 項清單，不含閒置測試與 GIF。

**合併前**：預覽 `prod-api-gateway` 的變更清單，見決策「沿用同一組邏輯 ID，整合等新的呼叫權限建好才切換」的預期結果。

**合併後**：Platform CD 部署正式環境，在正式 Web 送一篇一般任務、以 `curl` 送一次帶 `action` 的請求，並確認照片函式的日誌群組不再出現 `submission_forward`。

## Implementation Contract

**可觀察的行為**

- `POST /api/photos` 的請求直接由任務服務處理，回應與 04 相同。
- 照片函式只剩背景 worker 事件。

**介面與資料形狀**

- 模板：`PhotosIntegration`、`PhotosInvokePermission` 匯入 `<環境>-JobServiceFunctionArn`，`PhotosIntegration` 有 `DependsOn: PhotosInvokePermission`。
- 合約測試的已知匯出只剩三個。

**失敗模式**

- 任務服務被節流時，回應改由 API Gateway 自己產生，不是任務服務的 JSON 訊息（04 轉送時是照片函式回 503 與「服務暫時忙碌，請稍後再試一次。」）。2026-12-16 在測試環境把任務服務與打包服務的保留並行數暫時設成 0 實測（記在 `apps/backend/CLAUDE.md` 的打包流程段落）：直接接 Lambda 的三條路由都回 HTTP 503 `{"message":"Service Unavailable"}`，並帶 `access-control-allow-origin`，瀏覽器讀得到狀態碼。`POST /api/photos` 改接任務服務後是同一種整合，推論也回 503；Web 的提交遇到 503 會以同一把 `Idempotency-Key` 自動重送（`apps/web/src/lib/api/client.ts`），重送後仍失敗才顯示「伺服器暫時無法使用，請稍後再試」，不是 04 的「服務暫時忙碌」。

**驗收**

- 在 devcontainer 執行：
  - `infra/contract`：`gofmt -l .`、`go vet ./...`、`go test -race -count=1 ./...`。
  - `cfn-lint infra/platform/api-gateway.yaml`。
  - `apps/backend`：`python -m unittest tests.test_route_table_template`。
- 以上全部通過。
- 演練、變更清單預覽與正式確認的紀錄寫在 tasks.md 對應任務下方。

**範圍**

- **在範圍內**：平台模板、平台版號、上表四個測試檔、兩份文件。
- **不在範圍內**：Python 的部署內容、photo-resources 模板、Go、Web。

## Risks / Trade-offs

- [任務服務被節流時，使用者看到的是 API Gateway 的錯誤而不是任務服務的忙碌訊息] → 和其他直接接 Lambda 的路由相同。演練與正式確認時看任務服務的 `Throttles`；若常見，再另開 change 調整預留並行數，不在這一步處理。
- [平台比 Python 3.0.0 先上線，拿掉 action 的時間點會變成平台 patch] → 合併前的確認，見決策「合併前確認 Python 3.0.0 已在正式環境」。
- [06 部署後回復平台會讓提交失敗] → 回復下限寫進 `infra/README.md`。

## Migration Plan

1. 實作與驗證：任務 1.1–1.3。
2. 測試環境演練：任務 2.1。
3. 合併前確認：Python 3.0.0 已上線，並預覽變更清單（任務 2.2）。
4. 開 PR、審查、合併：任務 2.3。Platform CD 部署 `platform-v1.3.1`，之後做正式確認。
5. **回復**：revert 並 bump patch；06 部署後不可回復。
