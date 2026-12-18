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

  突變測試紀錄（2026-12-18 UTC，封存前由 `/spectra-verify` 指出沒有紀錄而重跑，在 devcontainer 對 `main` 的 `7c29274` 暫時修改後以 `git checkout` 還原）：拿掉 `PhotosIntegration` 的 `DependsOn` 之後，`go test -count=1 -run TestAPIGatewayPhotosIntegrationWaitsForInvokePermission ./platform` 失敗，四個模板案例（測試環境、正式環境，以及兩者帶網頁來源的變體）都指出「`PhotosIntegration` 的 `DependsOn` 是 `[]`，缺少呼叫權限 `PhotosInvokePermission`」。
- [x] 1.2 [after: 1.1] 依設計「兩邊的路由表測試一起改，照片函式的匯出不再算已知」與 spec「Service routes in the API template have handlers in the service route tables」，同時修改兩邊的測試：
  - **`infra/contract/platform/route_tables_test.go`**：已知匯出清單移除 `PythonFunctionArn`，匯入它的路由視為未知匯出而失敗。change 04 在 `TestAPIGatewayRoutesMatchServiceRouteTables` 加的照片函式轉送比對（`photoFunctionRouteKeys`、`case pythonArnExport` 與函式註解裡說明它的兩句）一併刪除。
  - **`apps/backend/tests/test_route_table_template.py`**：
    - `PHOTO_EXPORT` 與測試用模板片段改成任務服務的匯出。
    - 已知匯出清單同步。
    - change 04 加的照片函式轉送比對一併刪除：`find_route_keys_not_forwardable`、`describe_route_keys_not_forwardable`、`test_find_photo_function_route_key_that_the_job_service_does_not_handle`、`test_job_service_handles_every_route_key_the_photo_function_forwards`，以及 `SKIPPED_EXPORT_REASONS` 裡照片函式那一項的說明。
    - 範例表新增的「任務服務 `POST /api/photos`、不讀路徑參數」由測試涵蓋。

    實作說明（PR #182 的審查指出，任務原文保留）：改成任務服務匯出的只有合法的測試用模板片段 `VALID_TEMPLATE`；`PHOTO_EXPORT` 保留 `PythonFunctionArn`，改當成「路由不能匯入的名稱」，用在 `PHOTO_FUNCTION_EXPORT_TEMPLATE`、`test_reject_route_that_imports_the_photo_function_export` 與失敗訊息。
  - **`infra/contract/platform/exports_test.go`**：刪除「photo-resources 的 `PythonFunctionArn` 必須被 API Gateway 匯入」的檢查與相關註解。

  驗證：
  - 在 devcontainer 執行 `infra/contract` 的 `go test -race -count=1 ./...` 與 `apps/backend` 的 `python -m unittest tests.test_route_table_template`，都通過。
  - 暫時把模板的 `PhotosIntegration` 改回匯入 `PythonFunctionArn`，確認兩邊的測試都失敗並指出這條路由（確認後還原）。

  突變測試紀錄（2026-12-18 UTC，同 1.1 的方式重跑並還原）：把 `PhotosIntegration` 的 `IntegrationUri` 改回匯入 `${Environment}-PythonFunctionArn` 之後，Go 的 `TestAPIGatewayRoutesMatchServiceRouteTables` 在 test、prod 兩個環境都失敗，指出「路由 `PhotosRoute` 匯入的名稱是 `PythonFunctionArn`，不是已知的三個函式 ARN 匯出之一」；Python 的 `test_route_table_template.py`（36 個測試）有 4 個以 `TemplateParseError` 失敗，指出「路由 `PhotosRoute` 的整合 `PhotosIntegration` 匯入了這個測試不認得的函式匯出 `PythonFunctionArn`」。另外，任務原文的 `python -m unittest tests.test_route_table_template` 在 devcontainer 會因找不到 `flow_fakes` 而失敗，實際以 `python -m unittest discover -s tests -p test_route_table_template.py` 執行。
- [x] 1.3 [after: 1.2] 依設計「版號、回復與文件」：
  - **版號**：`infra/platform/VERSION` 改成 1.3.1。
  - **`infra/README.md`**：
    - 路由與函式的對應表。
    - 路由表檢查的已知匯出，以及 change 04 加的「接到照片函式的路由鍵也要在任務服務的對照表裡」那段說明（`TestAPIGatewayRoutesMatchServiceRouteTables` 的條目與「路由名稱要和後端的路由對照表一致」）。
    - 「回復的下限」加上兩列：「06 部署後，平台不能回到 `platform-v1.3.1` 之前」，以及「平台 1.3.1 之後，`prod-photo-resources` 的映像不能回到 `backend-v2.5.0` 之前（理由與更早的回復方式見設計「版號、回復與文件」）」。
  - **`apps/backend/CLAUDE.md`**：`POST /api/photos` 由任務服務處理，照片函式的轉送在 06 刪除；`tests/test_route_table_template.py` 條目與「新增路由方式」裡的轉送比對說明一併拿掉。

  驗證：內容審閱，文件提到的資源名稱、匯出與版號和 1.1、1.2 完成後的模板與測試一致；「回復的下限」有新增的兩列。

## 2. 演練與上線

- [x] 2.1 [after: 1.3] 在測試環境演練，做法見設計「演練與上線」。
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

  **演練紀錄（2026-12-18 UTC，分支 commit `8f7c4a7`）**：

  - **前提的實際情況**：任務原文寫「`main`（Python 3.0.0）」，是 3.0.1 之前寫的。實際上 `main` 是後端 3.0.1，測試環境三支 Python 函式由 Deploy Test run 50330574092（`main` 的 `547b407`）部署，三支用同一個映像 digest，更新時間 2026-12-18 15:52–15:53；`547b407` 之後 `main` 沒有後端或 photo-resources 模板的變更，所以不必重新部署。
  - **部署**：
    - 建立變更清單之前（17:18 之前）執行 `gh workflow disable deploy-test.yml`（狀態 `disabled_manually`）。
    - 以 `naver-test-deployer` 執行 `aws cloudformation deploy --no-execute-changeset`，參數只傳 `infra/params/test-api-gateway.json`，`WebOrigin` 沿用 stack 的值（`NoEcho`，變更清單裡是 `****`）。
    - 變更清單剛好兩項：`PhotosIntegration` Modify（只有 `IntegrationUri`，`RequiresRecreation: Never`，不取代）；`PhotosInvokePermission` Modify、`Replacement: True`（`FunctionName`，`RequiresRecreation: Always`）。沒有其他資源。
    - 17:19:01 執行，17:19:13 `UPDATE_COMPLETE`。事件順序和設計相同：新的呼叫權限先建立（17:19:05–07）→ 整合切換（17:19:07–09）→ 清理階段才刪除舊的權限（17:19:11–12）。
  - **Web 操作**（Claude in Chrome，本機 `http://localhost:4173/app` 指向測試 API；`/api/packages` 的回應在頁面內把下載網址換成 `#zip-ready`，ZIP 只在頁面內讀取，擁有者的下載資料夾沒有新增 ZIP；每一步都有截圖，GIF 依任務省略）：
    1. 一般任務 `2c055631`（冷），網址 `https://m.blog.naver.com/edament/224238392216`：`POST /api/photos` 202，4,123 ms（04 演練經照片函式轉送是 6,446 ms）；202 之後約 12.4 s `completed`、23 張（輪詢 4 次，89–115 ms）。打包全部：`POST /api/packages` 1,717 ms，約 10.1 s 後完成（輪詢 3 次，84–864 ms），ZIP 23 個檔案、82,847,249 bytes（和 04 相同）。
    2. AI 任務 `565ff1ff`，網址 `https://m.blog.naver.com/danharutravel/224192039897`：`POST /api/photos/agent` 202，1,025 ms；202 之後約 6.2 s `completed`、8 張（輪詢 2 次，88–101 ms）。打包全部：`POST /api/packages` 539 ms，約 3.1 s 後完成（輪詢 1 次，83 ms），ZIP 8 個檔案、2,920,114 bytes（和 04 相同）。
    3. 不存在的文章 `a936c016`（一般任務，熱），網址 `https://blog.naver.com/edament/999999999999`：`POST /api/photos` 202，350 ms（04 是 399 ms）；約 6.2 s `completed`、34 張（Naver 對不存在的文章編號顯示部落格的其他文章，和 02、03、04 演練相同，既有行為）。
    4. 帶 `action` 的請求：同一個分頁以 `fetch` 送 `{"action": "status", "job_id": "a936c016-…"}` 到 `<api>/api/photos`（17:23:02），回 400 `{"error": "這次送出的內容無法處理，請重新整理頁面後再試一次。"}`，114 ms；瀏覽器先送 CORS 預檢 `OPTIONS /api/photos` 得到 204。
  - **Web 的網路請求**（主機記成 `<api>`）：`POST /api/photos` 202 兩次、`POST /api/photos/agent` 202、`GET /api/jobs/<id>` 200 八次、`POST /api/packages` 202 兩次、`GET /api/packages/<id>` 200 四次、`OPTIONS /api/photos` 204、帶 `action` 的 `POST /api/photos` 400；沒有 4xx／5xx 以外的意外狀態碼。`read_network_requests` 不顯示請求標頭，`Idempotency-Key` 以結果確認：兩筆一般任務都得到 202，任務服務要求合格的 `Idempotency-Key` 才會受理（不合格回 400）。
  - **Web 的 console**：只有 4 則 Chrome 擴充功能訊息通道的例外（`A listener indicated an asynchronous response…`），不是網頁本身的錯誤；沒有網頁的錯誤或警告。
  - **照片函式**（`/aws/lambda/test-photo-resources-python-photo-parser`，部署完成 17:19:13 之後）：`submission_forward` 0 筆；只有兩次呼叫，都是擷取 worker，沒有任何 HTTP 請求。REPORT：23 張的 worker Init Duration 2,839.66 ms、Duration 8,188.37 ms、678 MB；34 張的 Duration 5,200.11 ms、688 MB。`job_service_call`：`claim` ok 330 ms／159 ms、`complete` queued 78 ms／77 ms、`save_extraction_log` ok 207 ms／273 ms。沒有 `extraction_skipped`、`extraction_rejected`、`extraction_log_not_saved`、`worker_event_ignored`、`result_too_large`，沒有錯誤。
  - **任務服務**（`/aws/lambda/test-photo-resources-python-jobs`）：REPORT 25 行（`Invocations` 25）。冷啟動處理 `POST /api/photos`：Init Duration 3,130.11 ms、Duration 309.01 ms，合計約 3.4 s，低於 02 設計的 5 s 門檻；熱的提交（含派送）244.51 ms；帶 `action` 的請求 1.47 ms；其他熱呼叫 21.29–149.63 ms；另一個執行環境冷啟動一次（Init 560.94 ms）；Max Memory Used 81–85 MB。紀錄只有一行 `submit_rejected`（`reason` 是 `invalid_request`，`http_status` 400，帶 `action` 的那一次）；`job_result_ignored`（`op = "complete"`）0 筆、`job_result_failed` 0 筆、沒有錯誤；`Errors`、`Throttles`、`AsyncEventsDropped` 都是 0。
  - **打包服務**（`/aws/lambda/test-photo-resources-python-packager`）：Init Duration 914.96 ms（`POST /api/packages`，Duration 421.96 ms）、536.54 ms（輪詢落到新的執行環境）；23 張打包的 worker Duration 7,104.99 ms、360 MB；8 張的 471.18 ms；`get_packageable` ok 4 次（74–192 ms，平均 124 ms）。沒有 `image_host_blocked`、`package_log_not_saved`，沒有錯誤。
  - **Go**（`/aws/lambda/test-ai-parser-go-photo-parser`）：提交 Init 288.94 ms、Duration 347.9 ms、39 MB；worker Duration 3,555.91 ms、41 MB。`job_service_call`：`create` 188 ms、`confirm_dispatch` 113 ms、`claim` 102 ms 都是 ok，`complete` queued 30 ms。沒有 ERROR、panic、Task timed out、AccessDenied。
  - **Deploy Test**：維持停用，合併後在 2.3 恢復並部署 `main`。

  驗證結果：變更清單只有 `PhotosIntegration`（Modify）與 `PhotosInvokePermission`（Modify，`Replacement: True`）；一般任務與 AI 任務都 `completed`、打包完成；帶 `action` 的請求得到 400 與「這次送出的內容無法處理，請重新整理頁面後再試一次。」；部署完成之後照片函式的日誌群組沒有 `submission_forward`；任務服務沒有錯誤，`job_result_ignored`（`op = "complete"`）與 `job_result_failed` 都是 0 筆。全部通過。

- [x] 2.2 [after: 2.1] 依設計「合併前確認 Python 3.0.0 已在正式環境」，在 PR 合併前完成兩項確認，結果寫在本任務下方，帳號 ID 遮蔽。
  - **Python 已上線**：以 `gh` 確認 `backend-v3.0.0` 的 tag 與它的 Backend CD run 成功；以 `naver-readonly` 確認正式照片函式的日誌群組在那次部署之後出現過 `submission_forward`。
  - **預覽變更清單**：比照 `infra/README.md` 的發版檢查清單，預覽 `prod-api-gateway` 的變更清單。

  驗證：
  - 兩項確認都成立。
  - 變更清單只有 `PhotosIntegration`（Modify）與 `PhotosInvokePermission`（Modify，`Replacement: True`）。

  **確認紀錄（2026-12-18 UTC）**：

  - **前提的實際情況**：任務原文寫「`backend-v3.0.0`」，是 3.0.1 之前寫的。正式環境目前是 `backend-v3.0.1`（3.0.0 之後的 patch，不影響這個前提），兩個版本都確認：
    - `backend-v3.0.0`：tag 在 `5e47424`，Release 2026-12-18 14:37:28Z，Backend CD run 50315812909 `success`。
    - `backend-v3.0.1`：tag 在 `547b407`，Release 2026-12-18 15:47:15Z，Backend CD run 50328956822 `success`。
  - **正式照片函式的 `submission_forward`**（`naver-readonly`，`/aws/lambda/naver-blog-image-downloader`，14:37:28Z 之後）：3 行，`outcome` 都是 `ok`；`http_status` 202 兩行（14:38:07、15:48:20，後者在 3.0.1 部署之後）、400 一行（14:37:53）。照片函式已在轉送，帶 `action` 的請求由任務服務回 400。
  - **平台線沒有其他未發布的變更**：`git log platform-v1.3.0..origin/main -- infra/platform/photo-storage.yaml infra/params/prod-photo-storage.json` 沒有任何 commit，bump 平台版號不會一起發布 bucket 的變更（`infra/README.md` 的 #81 限制）。
  - **預覽 `prod-api-gateway` 的變更清單**：
    - 17:26:12 以 `naver-root` 暫時啟用 `naver-prod-deployer` 的金鑰（唯一一把，原本是 `Inactive`）。
    - 用分支上的 `infra/platform/api-gateway.yaml`、`infra/params/prod-api-gateway.json` 與正式執行角色 `naver-cfn-exec-prod`，以 `aws cloudformation deploy --no-execute-changeset` 建立變更清單（`WebOrigin` 沿用 stack 的值，顯示為 `****`）。
    - 內容剛好兩項：`PhotosIntegration` Modify（`IntegrationUri`，`RequiresRecreation: Never`，不取代）；`PhotosInvokePermission` Modify、`Replacement: True`（`FunctionName`，`RequiresRecreation: Always`）。沒有路由、stage 或其他整合。
    - 檢視後刪除（stack 上剩 0 份變更清單），17:26:59 停用金鑰（`Inactive`），以 `naver-prod-deployer` 呼叫 `sts get-caller-identity` 得到 `InvalidClientTokenId`，確認已停用。

  驗證結果：兩項確認都成立；變更清單只有 `PhotosIntegration`（Modify）與 `PhotosInvokePermission`（Modify，`Replacement: True`）。

- [x] 2.3 [after: 2.2] 開 PR（本文寫 `Refs #69`），依 `/code-review high` 的結果修正後合併，然後確認正式部署。
  - **部署**：Platform CD 建立 `platform-v1.3.1`；執行 `gh workflow enable deploy-test.yml` 後，以 Deploy Test 部署 `main`。
  - **正式確認**：
    - 在正式 Web 送一篇一般任務，`completed`。
    - 以 `curl` 送一次帶 `action` 的請求到正式 `POST /api/photos`，得到 400 與重新整理的訊息。
    - 正式照片函式的日誌群組在部署後不再出現 `submission_forward`。
    - 任務服務的三個訊號沒有異常：`job_result_ignored`（`op = "complete"` 且 `expired` 或 `not_processing` 加 `status = "failed"`）、`job_result_failed`、`Throttles`／`Errors`／`AsyncEventsDropped`。

  驗證：確認紀錄寫在本任務下方。

  **合併與正式確認紀錄（2026-12-18 UTC）**：

  - **PR #182**：
    - `/code-review high 182` 與 LKAIKit 第一輪都指出同一個問題（🟡）：回復時整個 revert 會拿掉 `PhotosIntegration` 的 `DependsOn`，回復的那幾秒提交會失敗。
    - `fc70a28` 改成「revert 之後加回 `DependsOn` 與它的合約測試，再 bump 平台 patch」，並寫明不能只改兩個 `Fn::ImportValue`（兩邊的路由比對測試不認得 `PythonFunctionArn`）。這個做法先在暫時分支上演練過：revert 加回兩處之後，`infra/contract` 的 Go 測試、`cfn-lint` 與 `tests/test_route_table_template.py` 都通過。
    - 平台的緊急回復（直接部署 `platform-v1.3.0` 的模板）也補上同一步。
    - 同一個 commit 修正 design 對 `PHOTO_EXPORT` 的描述（🟢，文件寫錯事實），任務 1.2 下方補上實作說明。
    - LKAIKit 其餘的 🟢（第一輪 2 條、第二輪 5 條）不擋合併：記到 #81（issuecomment-7848343696），其中 tasks.md 少空行那條隨封存修正。
    - CI 全部通過，17:37:47 以 squash 合併為 `7c29274`。
  - **Platform CD**（run 50351622673）：
    - `Deploy to production` 成功（17:39:05–17:40:00），`prod-api-gateway` 從 17:39:26 更新到 17:39:37 `UPDATE_COMPLETE`。
    - 事件順序和測試環境相同：新的呼叫權限 17:39:29–31 → 整合 17:39:31–33 → 清理階段刪除舊的權限 17:39:35–36。
    - 第一次執行時，`Release Notes & GitHub Release` 在 `Generate release notes` 失敗（17:40:15–17:40:21，6 秒），失敗的 log 一直取不到（`BlobNotFound`）。`main` 沒有新的 commit，依 `release-component.yml` 的說明以 `gh run rerun --failed` 只重跑失敗的 job，第 2 次成功：tag `platform-v1.3.1` 建在 `7c29274`，Release 於 17:43:19 發布。重跑沒有重新部署（`prod-api-gateway` 的 `LastUpdatedTime` 仍是 17:39:26）。
  - **Deploy Test**：`gh workflow enable deploy-test.yml` 之後，以 run 50351609228 部署 `main`（`7c29274`），成功；`test-photo-resources` 於 17:42:36 更新，`test-api-gateway` 已是演練時部署的模板（和 `main` 相同），沒有變動。
  - **正式確認**（部署完成 17:39:37 之後；以 `naver-readonly` 查日誌與指標）：
    1. **一般任務**：以 Claude in Chrome 在正式 Web（`https://leoho0722.github.io/naver-blog-image-downloader/app`，v1.9.0）送 `https://m.blog.naver.com/edament/224238392216`。任務 `07a0af53`，`POST /api/photos` 534 ms，輪詢 3 次（87–117 ms）後 `completed`，23 張。沒有按「下載全部」，擁有者的電腦沒有下載任何檔案。console 只有 3 則 Chrome 擴充功能訊息通道的例外，不是網頁的錯誤。
    2. **帶 `action` 的請求**：17:42:09 以 `curl` 送 `{"action": "status", "job_id": "00000000-0000-4000-8000-000000000000"}` 到正式 `POST /api/photos`，回 400 `{"error": "這次送出的內容無法處理，請重新整理頁面後再試一次。"}`，1.28 s。任務服務印一行 `submit_rejected`（`invalid_request`，400）。
    3. **照片函式**（`/aws/lambda/naver-blog-image-downloader`）：
       - 部署完成之後 `submission_forward` 0 筆，部署前 1 小時也沒有提交。
       - 只被呼叫一次，是 `07a0af53` 的擷取 worker：Init 459.06 ms、Duration 8,411.07 ms、683 MB。
       - `job_service_call`：`claim` ok 303 ms、`complete` queued 96 ms、`save_extraction_log` ok 207 ms。
       - 沒有 `extraction_skipped`、`extraction_rejected`、`worker_event_ignored`、`extraction_log_not_saved`、`result_too_large`，沒有錯誤。
    4. **任務服務**（`/aws/lambda/prod-photo-resources-python-jobs`）：
       - REPORT 8 行（`Invocations` 8）。`curl` 那次是冷啟動：Init 539.24 ms、Duration 1.64 ms。提交（含派送）300.61 ms，其他呼叫 26.49–92.28 ms，80–85 MB。
       - `job_result_ignored`（`op = "complete"`，`expired` 或 `not_processing` 且 `status = "failed"`）0 筆、`job_result_failed` 0 筆，沒有錯誤。
       - `Errors`、`Throttles`、`AsyncEventsDropped` 都是 0。

  驗證結果：Platform CD 建立 `platform-v1.3.1`；Deploy Test 已恢復並部署 `main`；四項正式確認都通過。

## 3. 進度記錄

- [x] 3.1 [after: 2.3] 依 roadmap 進度記在 issue 樹的做法，在 #69 留言寫出 05 已完成：
  - `POST /api/photos` 直接由任務服務處理。
  - 06 要注意的事：照片函式已不接任何路由，可以刪除轉送、`PythonFunctionArn` 匯出與權限；平台的回復下限已記錄。

  驗證：以 `gh issue view 69 --comments` 確認留言內容。

  **留言紀錄（2026-12-18 UTC）**：#69 issuecomment-7848665631（17:46:53Z），寫出 05 已完成（平台 1.3.1、PR #182、正式確認的四項與耗時）與給 06 的交接：可刪除的轉送與路由程式、可收回的 `PythonFunctionArn` 匯出與照片函式不再使用的權限與環境變數、移除匯出前兩個環境都要已套用平台 1.3.1、回復下限與回復 1.3.1 時要加回 `DependsOn`。同時編輯 #69 本文，勾選「`POST /api/photos` 改接任務服務」，並更新 #75 步驟表的 C 列。以 `gh issue view 69 --json comments,body` 確認留言與勾選。
