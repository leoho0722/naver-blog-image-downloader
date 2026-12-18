## 1. API Gateway 的 POST /api/photos 改接任務服務（平台 patch 1.3.0 → 1.3.1）

- [x] 1.1 依設計「沿用同一組邏輯 ID，整合等新的呼叫權限建好才切換」與 spec「Environments are defined by shared templates」，修改 `infra/platform/api-gateway.yaml`：
  - `PhotosIntegration` 的 `IntegrationUri` 與 `PhotosInvokePermission` 的 `FunctionName` 都改成 `Fn::ImportValue: !Sub "${Environment}-JobServiceFunctionArn"`。
  - `PhotosIntegration` 加上 `DependsOn: PhotosInvokePermission`。
  - 段落註解與檔頭的匯入清單改寫（不再提照片函式負責這條路由）。

  `infra/contract/platform/api_gateway_test.go`：
  - `apiPhotosRoute` 的匯出改成任務服務。
  - 新增斷言：`PhotosIntegration` 的 `DependsOn` 含 `PhotosInvokePermission`。

  驗證：
  - 暫時拿掉 `DependsOn`，確認新斷言失敗（確認後還原）。
  - 在 devcontainer 的 `infra/contract` 執行 `gofmt -l .`、`go vet ./...`、`go test -race -count=1 ./...`，並執行 `cfn-lint infra/platform/api-gateway.yaml`，全部通過。
- [x] 1.2 [after: 1.1] 依設計「兩邊的路由表測試一起改，照片函式的匯出不再算已知」與 spec「Service routes in the API template have handlers in the service route tables」，同時修改兩邊的測試：
  - **`infra/contract/platform/route_tables_test.go`**：已知匯出清單移除 `PythonFunctionArn`，匯入它的路由視為未知匯出而失敗。change 04 在 `TestAPIGatewayRoutesMatchServiceRouteTables` 加的照片函式轉送比對（`photoFunctionRouteKeys`、`case pythonArnExport` 與函式註解裡說明它的兩句）一併刪除。
  - **`apps/backend/tests/test_route_table_template.py`**：
    - `PHOTO_EXPORT` 與測試用模板片段改成任務服務的匯出。
    - 已知匯出清單同步。
    - change 04 加的照片函式轉送比對一併刪除：`find_route_keys_not_forwardable`、`describe_route_keys_not_forwardable`、`test_find_photo_function_route_key_that_the_job_service_does_not_handle`、`test_job_service_handles_every_route_key_the_photo_function_forwards`，以及 `SKIPPED_EXPORT_REASONS` 裡照片函式那一項的說明。
    - 範例表新增的「任務服務 `POST /api/photos`、不讀路徑參數」由測試涵蓋。
  - **`infra/contract/platform/exports_test.go`**：刪除「photo-resources 的 `PythonFunctionArn` 必須被 API Gateway 匯入」的檢查與相關註解。

  驗證：
  - 在 devcontainer 執行 `infra/contract` 的 `go test -race -count=1 ./...` 與 `apps/backend` 的 `python -m unittest tests.test_route_table_template`，都通過。
  - 暫時把模板的 `PhotosIntegration` 改回匯入 `PythonFunctionArn`，確認兩邊的測試都失敗並指出這條路由（確認後還原）。
- [x] 1.3 [after: 1.2] 依設計「版號、回復與文件」：
  - **版號**：`infra/platform/VERSION` 改成 1.3.1。
  - **`infra/README.md`**：
    - 路由與函式的對應表。
    - 路由表檢查的已知匯出，以及 change 04 加的「接到照片函式的路由鍵也要在任務服務的對照表裡」那段說明（`TestAPIGatewayRoutesMatchServiceRouteTables` 的條目與「路由名稱要和後端的路由對照表一致」）。
    - 「回復的下限」加上兩列：「06 部署後，平台不能回到 `platform-v1.3.1` 之前」，以及「平台 1.3.1 之後，`prod-photo-resources` 的映像不能回到 `backend-v2.5.0` 之前（理由與更早的回復方式見設計「版號、回復與文件」）」。
  - **`apps/backend/CLAUDE.md`**：`POST /api/photos` 由任務服務處理，照片函式的轉送在 06 刪除；`tests/test_route_table_template.py` 條目與「新增路由方式」裡的轉送比對說明一併拿掉。

  驗證：內容審閱，文件提到的資源名稱、匯出與版號和 1.1、1.2 完成後的模板與測試一致；「回復的下限」有新增的兩列。

## 2. 演練與上線

- [ ] 2.1 [after: 1.3] 在測試環境演練，做法見設計「演練與上線」。
  - **部署**：
    - 確認測試環境的三支 Python 函式是 `main`（Python 3.0.0）的映像；不是的話，先以 Deploy Test 部署 `main`。
    - 執行 `gh workflow disable deploy-test.yml`。
    - 以 `naver-test-deployer` 用分支上的 `infra/platform/api-gateway.yaml` 與 `infra/params/test-api-gateway.json` 建立 `test-api-gateway` 的變更清單，`WebOrigin` 不傳（做法見 `infra/README.md` 的「本機部署測試環境」），說明後執行。
  - **操作**：用 Claude in Chrome 從本機 Web 開發伺服器（指向測試 API）完成：
    - 一般任務與 AI 任務、相簿、全部下載（ZIP 只存到 scratchpad）。
    - 一篇不存在的文章。
    - 在同一個分頁以 `fetch` 送一次 `{"action": "status", "job_id": <剛才的任務>}` 到 `POST /api/photos`。
  - **紀錄**：比照 `02-switch-go-to-job-service` 任務 1.8 的 14 項清單（不含閒置測試與 GIF），寫在本任務下方。
  - **遮蔽**：紀錄中的帳號 ID、API ID、ARN、預先簽名網址一律遮蔽。

  驗證：
  - 測試環境的變更清單只有 `PhotosIntegration`（Modify）與 `PhotosInvokePermission`（Modify，`Replacement: True`）。
  - 兩種任務都 `completed`、打包完成。
  - 帶 `action` 的請求得到 400 與「這次送出的內容無法處理，請重新整理頁面後再試一次。」。
  - 部署時間之後，照片函式日誌群組沒有 `submission_forward`。
  - 任務服務沒有錯誤，`job_result_ignored`（`op = "complete"`）與 `job_result_failed` 都是 0 筆。
- [ ] 2.2 [after: 2.1] 依設計「合併前確認 Python 3.0.0 已在正式環境」，在 PR 合併前完成兩項確認，結果寫在本任務下方，帳號 ID 遮蔽。
  - **Python 已上線**：以 `gh` 確認 `backend-v3.0.0` 的 tag 與它的 Backend CD run 成功；以 `naver-readonly` 確認正式照片函式的日誌群組在那次部署之後出現過 `submission_forward`。
  - **預覽變更清單**：比照 `infra/README.md` 的發版檢查清單，預覽 `prod-api-gateway` 的變更清單。

  驗證：
  - 兩項確認都成立。
  - 變更清單只有 `PhotosIntegration`（Modify）與 `PhotosInvokePermission`（Modify，`Replacement: True`）。
- [ ] 2.3 [after: 2.2] 開 PR（本文寫 `Refs #69`），依 `/code-review high` 的結果修正後合併，然後確認正式部署。
  - **部署**：Platform CD 建立 `platform-v1.3.1`；執行 `gh workflow enable deploy-test.yml` 後，以 Deploy Test 部署 `main`。
  - **正式確認**：
    - 在正式 Web 送一篇一般任務，`completed`。
    - 以 `curl` 送一次帶 `action` 的請求到正式 `POST /api/photos`，得到 400 與重新整理的訊息。
    - 正式照片函式的日誌群組在部署後不再出現 `submission_forward`。
    - 任務服務的三個訊號沒有異常：`job_result_ignored`（`op = "complete"` 且 `expired` 或 `not_processing` 加 `status = "failed"`）、`job_result_failed`、`Throttles`／`Errors`／`AsyncEventsDropped`。

  驗證：確認紀錄寫在本任務下方。

## 3. 進度記錄

- [ ] 3.1 [after: 2.3] 依 roadmap 進度記在 issue 樹的做法，在 #69 留言寫出 05 已完成：
  - `POST /api/photos` 直接由任務服務處理。
  - 06 要注意的事：照片函式已不接任何路由，可以刪除轉送、`PythonFunctionArn` 匯出與權限；平台的回復下限已記錄。

  驗證：以 `gh issue view 69 --comments` 確認留言內容。
